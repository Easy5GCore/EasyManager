// Package console is EasyManager's reverse proxy to the products' own web
// UIs (design section 10): /p/{core|ims|dns}[-{a|b}]/* goes to that product
// node over its pinned certificate, with the product's session kept on the
// server, keyed by the EasyManager session, so the browser never holds a
// product cookie. A missing or expired product session is made with the
// product's owner SSO (a one-time ticket redeemed here, not in the browser).
package console

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// Limits of the proxy.
const (
	maxRequestBody  = 64 << 20
	maxRetryBody    = 4 << 20
	headerTimeout   = 30 * time.Second
	dialTimeout     = 10 * time.Second
	idleSessionTTL  = 45 * time.Minute
	sweepEvery      = 5 * time.Minute
	redeemTimeout   = 15 * time.Second
	prefixPath      = "/p/"
	embedHeader     = "X-Easy-Embed"
	forwardedPrefix = "X-Forwarded-Prefix"
)

// Backend is the cluster side: which node a path means, and the sign-in.
// *fleet.Service implements it.
type Backend interface {
	ConsoleTarget(ctx context.Context, seg string) (*fleet.ConsoleTarget, error)
	ConsoleSignIn(ctx context.Context, t *fleet.ConsoleTarget, u fleet.ConsoleUser, returnTo string) (*fleet.ConsoleTicket, error)
	ConsoleForget(t *fleet.ConsoleTarget)
}

// Session is the signed-in EasyManager user a request belongs to.
type Session struct {
	// Key identifies the EasyManager session (its hash, hex).
	Key         string
	CSRF        string
	User        string
	DisplayName string
	Roles       []string
}

// Options configure the proxy.
type Options struct {
	Backend Backend
	// Session returns the EasyManager session of a request (false: none, or
	// not a browser session).
	Session func(*http.Request) (*Session, bool)
	// CSRFOK checks the EasyManager CSRF token of an unsafe request.
	CSRFOK func(s *Session, header string) bool
	Log    *slog.Logger
	Now    func() time.Time
}

// Proxy is the http.Handler of /p/.
type Proxy struct {
	o Options

	mu      sync.Mutex
	entries map[string]*entry
	trs     map[string]*http.Transport
}

// entry is one product session held for an EasyManager session.
type entry struct {
	mu       sync.Mutex
	jar      *cookiejar.Jar
	base     string // the node the jar's cookies are for
	signedAt time.Time
	lastUsed time.Time
}

// New returns the proxy.
func New(o Options) *Proxy {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Proxy{o: o, entries: map[string]*entry{}, trs: map[string]*http.Transport{}}
}

// Run drops product sessions that were not used for a while, until ctx ends.
func (p *Proxy) Run(ctx context.Context) {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.sweep()
		}
	}
}

func (p *Proxy) sweep() {
	now := p.o.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, e := range p.entries {
		e.mu.Lock()
		idle := now.Sub(e.lastUsed) > idleSessionTTL
		e.mu.Unlock()
		if idle {
			delete(p.entries, k)
		}
	}
}

// DropSession forgets every product session of an EasyManager session (it
// ended: sign-out, or a password change).
func (p *Proxy) DropSession(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.entries {
		if strings.HasPrefix(k, key+"|") {
			delete(p.entries, k)
		}
	}
}

// Sessions counts the product sessions held (tests, metrics).
func (p *Proxy) Sessions() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

func (p *Proxy) entryFor(key, product, node string) *entry {
	k := key + "|" + product + "|" + node
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.entries[k]
	if e == nil {
		jar, _ := cookiejar.New(nil)
		e = &entry{jar: jar}
		p.entries[k] = e
	}
	return e
}

// transport is the pinned transport of a node (kept for reuse).
func (p *Proxy) transport(base, pin string) (*http.Transport, error) {
	k := base + "|" + pin
	p.mu.Lock()
	defer p.mu.Unlock()
	if t := p.trs[k]; t != nil {
		return t, nil
	}
	c, err := fleet.PinnedClient(pin, 0)
	if err != nil {
		return nil, err
	}
	t := c.Transport.(*http.Transport)
	t.ResponseHeaderTimeout = headerTimeout
	t.TLSHandshakeTimeout = dialTimeout
	p.trs[k] = t
	return t, nil
}

var segRe = regexp.MustCompile(`^(core|ims|dns)(-[ab])?$`)

// split reads /p/<seg>/<rest>.
func split(path string) (seg, rest string, ok bool) {
	t := strings.TrimPrefix(path, prefixPath)
	if t == path {
		return "", "", false
	}
	seg, rest, _ = strings.Cut(t, "/")
	if !segRe.MatchString(seg) {
		return "", "", false
	}
	return seg, "/" + rest, true
}

// sameOrigin is the browser's own statement that a request comes from this
// site: Sec-Fetch-Site, or an Origin equal to the Host.
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin":
		return true
	case "":
	default:
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func isUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	seg, rest, ok := split(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	sess, ok := p.o.Session(r)
	if !ok {
		fail(w, r, http.StatusUnauthorized, "Sign in to EasyManager first.")
		return
	}
	// The proxy's own CSRF rules. Product pages cannot know EasyManager's
	// CSRF token, so a write also passes when the browser says it is a
	// same-origin request (the session cookie is SameSite=Strict besides);
	// a websocket must come from this origin.
	switch {
	case isUpgrade(r):
		if !sameOrigin(r) {
			fail(w, r, http.StatusForbidden, "A websocket to a product must be opened from EasyManager's own pages.")
			return
		}
	case r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions:
		if !(p.o.CSRFOK != nil && p.o.CSRFOK(sess, r.Header.Get("X-CSRF-Token"))) && !sameOrigin(r) {
			fail(w, r, http.StatusForbidden, "missing or invalid CSRF token")
			return
		}
	}
	t, err := p.o.Backend.ConsoleTarget(r.Context(), seg)
	if err != nil {
		p.targetError(w, r, err)
		return
	}
	if t.Standby {
		fail(w, r, http.StatusConflict, "Node "+strings.ToUpper(t.Node)+" is the standby of its pair. A standby serves no pages of its own: open the active node, or make this one active.", "console.standby")
		return
	}
	e := p.entryFor(sess.Key, t.Product, t.Node)
	user := fleet.ConsoleUser{Name: sess.User, DisplayName: sess.DisplayName, Roles: sess.Roles}
	started := p.o.Now()
	if !t.Known || !e.hasCookies() {
		if err := p.signIn(r.Context(), e, t, user, started, true); err != nil {
			p.targetError(w, r, err)
			return
		}
	}
	e.mu.Lock()
	e.lastUsed = started
	e.mu.Unlock()
	// The sign-in may have learned the node.
	if !t.Known {
		if t2, err := p.o.Backend.ConsoleTarget(r.Context(), seg); err == nil {
			t = t2
		}
	}
	// The product's page sends the product's own CSRF token (from its /auth/me, read through this proxy): it goes on,
	// so a save passes the product's check against the session this proxy holds. EasyManager's own token never
	// leaves EasyManager.
	if tok := r.Header.Get("X-CSRF-Token"); tok != "" && p.o.CSRFOK != nil && p.o.CSRFOK(sess, tok) {
		r.Header.Del("X-CSRF-Token")
	}
	p.forward(w, r, seg, rest, t, e, user, started)
}

func (e *entry) hasCookies() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.base == "" {
		return false
	}
	u, _ := url.Parse(e.base)
	return len(e.jar.Cookies(u)) > 0
}

// signIn makes the product session: the owner SSO, then the ticket redeemed
// here. force false skips it when another request signed in after this one
// started.
func (p *Proxy) signIn(ctx context.Context, e *entry, t *fleet.ConsoleTarget, u fleet.ConsoleUser, started time.Time, force bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !force && e.signedAt.After(started) {
		return nil // another request signed in after this one started
	}
	tk, err := p.o.Backend.ConsoleSignIn(ctx, t, u, "/")
	if err != nil {
		return err
	}
	tr, err := p.transport(tk.Base, tk.Pin)
	if err != nil {
		return err
	}
	jar, _ := cookiejar.New(nil)
	base, _ := url.Parse(tk.Base)
	cl := &http.Client{Transport: tr, Jar: jar, Timeout: redeemTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tk.Base+tk.Path, nil)
	if err != nil {
		return err
	}
	req.Header.Set(embedHeader, "1")
	resp, err := cl.Do(req)
	if err != nil {
		if errors.Is(err, fleet.ErrFingerprint) || strings.Contains(err.Error(), fleet.ErrFingerprint.Error()) {
			p.o.Backend.ConsoleForget(t)
			return &fleet.ReachError{Err: fleet.ErrFingerprint}
		}
		return &fleet.ReachError{Err: fmt.Errorf("redeeming the sign-in ticket: %w", scrub(err))}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return &fleet.ReachError{Err: fmt.Errorf("the %s node refused the sign-in ticket (%d)", t.Product, resp.StatusCode)}
	}
	if len(jar.Cookies(base)) == 0 {
		return &fleet.ReachError{Err: fmt.Errorf("the %s node started no session for the sign-in ticket", t.Product)}
	}
	e.jar, e.base, e.signedAt = jar, tk.Base, p.o.Now()
	return nil
}

func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}

type ctxKey struct{}

// reqState travels with an outgoing request to the transport.
type reqState struct {
	t       *fleet.ConsoleTarget
	e       *entry
	user    fleet.ConsoleUser
	started time.Time
	p       *Proxy
}

// forward proxies the request to the node.
func (p *Proxy) forward(w http.ResponseWriter, r *http.Request, seg, rest string, t *fleet.ConsoleTarget, e *entry, user fleet.ConsoleUser, started time.Time) {
	target, err := url.Parse(t.Base)
	if err != nil {
		fail(w, r, http.StatusBadGateway, "the node's address is unusable")
		return
	}
	tr, err := p.transport(t.Base, t.Pin)
	if err != nil {
		fail(w, r, http.StatusBadGateway, err.Error())
		return
	}
	prefix := "/p/" + seg
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	st := &reqState{t: t, e: e, user: user, started: started, p: p}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Scheme, out.URL.Host = target.Scheme, target.Host
			out.URL.Path, out.URL.RawPath = rest, ""
			out.URL.RawQuery = r.URL.RawQuery
			// EasyManager's host stays: the node sees the address the browser used.
			out.Host = pr.In.Host
			// Nothing of the browser's credentials goes to the product.
			for _, h := range []string{"Cookie", "Authorization", forwardedPrefix, embedHeader} {
				out.Header.Del(h)
			}
			// X-CSRF-Token goes on: it is the product's own token for the session this proxy holds (ServeHTTP
			// took EasyManager's out).
			pr.SetXForwarded()
			out.Header.Set(forwardedPrefix, prefix)
			out.Header.Set(embedHeader, "1")
			if out.Body != nil && out.Body != http.NoBody && out.GetBody == nil && out.ContentLength > 0 && out.ContentLength <= maxRetryBody && !isUpgrade(out) {
				b, err := io.ReadAll(out.Body)
				if err == nil {
					out.Body = io.NopCloser(bytes.NewReader(b))
					out.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }
				}
			}
			pr.Out = out.WithContext(context.WithValue(out.Context(), ctxKey{}, st))
		},
		Transport:     &signedTransport{base: tr, target: target},
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			return p.fixResponse(resp, prefix, target)
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			var re *fleet.ReachError
			switch {
			case errors.Is(err, fleet.ErrFingerprint) || strings.Contains(err.Error(), fleet.ErrFingerprint.Error()):
				p.o.Backend.ConsoleForget(t)
				fail(w, r, http.StatusBadGateway, "the node presented another certificate than the one EasyManager pinned")
			case errors.As(err, &re):
				fail(w, r, http.StatusBadGateway, re.Error())
			default:
				var mb *http.MaxBytesError
				if errors.As(err, &mb) {
					fail(w, r, http.StatusRequestEntityTooLarge, "the request is larger than the proxy allows")
					return
				}
				p.o.Log.Warn("console: the node did not answer", "product", t.Product, "node", t.Node, "err", scrub(err))
				fail(w, r, http.StatusBadGateway, "the "+t.Product+" node did not answer")
			}
		},
	}
	rp.ServeHTTP(w, r)
}

// signedTransport adds the product session's cookies, keeps the cookies the
// node sets (the browser never sees them) and signs in again once on a 401.
type signedTransport struct {
	base   *http.Transport
	target *url.URL
}

func (s *signedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	st := req.Context().Value(ctxKey{}).(*reqState)
	resp, err := s.once(req, st)
	if err != nil || isUpgrade(req) || !resendable(req) {
		return resp, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err := st.p.signIn(req.Context(), st.e, st.t, st.user, st.started, false); err != nil {
			return nil, err
		}
		retry, err := s.again(req, st, false)
		if err != nil {
			return nil, err
		}
		resp, err = s.once(retry, st)
		if err != nil || resp.StatusCode != http.StatusForbidden {
			return resp, err
		}
		// The new session may have refused a token it did not issue: see below, with its own token.
		return s.csrfRetry(req, st, resp)
	}
	if resp.StatusCode == http.StatusForbidden {
		return s.csrfRetry(req, st, resp)
	}
	return resp, nil
}

// resendable says the request can be sent again: it has no body, or a body that can be read again.
func resendable(req *http.Request) bool {
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

func unsafeMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return false
	}
	return true
}

// csrfProblem is what the products answer to a write with no token, or with a token of another session.
const csrfProblem = "missing or invalid CSRF token"

// csrfRetry handles a 403 of an unsafe request. When it is the products' CSRF check (the page's token belongs to
// a session this proxy no longer holds), it reads the token of the current session and sends the request once more
// with it. Any other 403, and a body that is not readable, is returned as it came.
func (s *signedTransport) csrfRetry(req *http.Request, st *reqState, resp *http.Response) (*http.Response, error) {
	if !unsafeMethod(req.Method) {
		return resp, nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	// Whatever the answer is, the caller gets the whole body back unless it is retried.
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(b), resp.Body), resp.Body}
	if !strings.Contains(string(b), csrfProblem) {
		return resp, nil
	}
	tok := s.freshCSRF(req, st)
	if tok == "" {
		return resp, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	retry, err := s.again(req, st, true)
	if err != nil {
		return nil, err
	}
	retry.Header.Set("X-CSRF-Token", tok)
	return s.once(retry, st)
}

// again is req for another try: the same request with a fresh body. After a new sign-in an unsafe request also
// gets the new session's CSRF token (the page's token was the old session's); EasyManager's own token never gets
// here (ServeHTTP took it out). skipToken says the caller sets the header itself.
func (s *signedTransport) again(req *http.Request, st *reqState, skipToken bool) (*http.Request, error) {
	retry := req.Clone(req.Context())
	if req.GetBody != nil {
		b, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		retry.Body = b
	}
	if !skipToken && unsafeMethod(req.Method) {
		if tok := s.freshCSRF(req, st); tok != "" {
			retry.Header.Set("X-CSRF-Token", tok)
		}
	}
	return retry, nil
}

// freshCSRF reads the CSRF token of the session this proxy holds now (GET /api/v1/auth/me, which the products
// answer with csrf_token). "" when it cannot be read.
func (s *signedTransport) freshCSRF(req *http.Request, st *reqState) string {
	me := req.Clone(req.Context())
	me.Method, me.Body, me.GetBody, me.ContentLength = http.MethodGet, nil, nil, 0
	u := *req.URL
	u.Path, u.RawPath, u.RawQuery = "/api/v1/auth/me", "", ""
	me.URL = &u
	me.Header.Del("Content-Type")
	me.Header.Del("Content-Length")
	me.Header.Del("X-CSRF-Token")
	me.Header.Set("Accept", "application/json")
	resp, err := s.once(me, st)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body) != nil {
		return ""
	}
	return body.CSRFToken
}

func (s *signedTransport) once(req *http.Request, st *reqState) (*http.Response, error) {
	st.e.mu.Lock()
	jar, base := st.e.jar, st.e.base
	st.e.mu.Unlock()
	bu := s.target
	if base != "" {
		if u, err := url.Parse(base); err == nil {
			bu = u
		}
	}
	req = req.Clone(req.Context())
	req.Header.Del("Cookie")
	for _, c := range jar.Cookies(bu) {
		req.AddCookie(c)
	}
	resp, err := s.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if cs := resp.Cookies(); len(cs) > 0 {
		jar.SetCookies(bu, cs)
	}
	resp.Header.Del("Set-Cookie")
	return resp, nil
}

var frameAncestors = regexp.MustCompile(`(?i)(^|;)\s*frame-ancestors[^;]*`)

// fixResponse makes a product answer safe to serve under /p: redirects stay
// on the proxy (and never leave to another host), and the page may be
// framed by EasyManager only.
func (p *Proxy) fixResponse(resp *http.Response, prefix string, target *url.URL) error {
	h := resp.Header
	if loc := h.Get("Location"); loc != "" {
		u, err := url.Parse(loc)
		switch {
		case err != nil:
			h.Del("Location")
		case u.IsAbs() && (u.Host == target.Host || (resp.Request != nil && u.Host == resp.Request.Host)):
			u.Scheme, u.Host = "", ""
			h.Set("Location", prefix+u.RequestURI())
		case u.IsAbs() || strings.HasPrefix(loc, "//"):
			// To another host: never followed through the proxy.
			h.Del("Location")
			resp.StatusCode, resp.Status = http.StatusBadGateway, "502 Bad Gateway"
			resp.Body = io.NopCloser(strings.NewReader("EasyManager does not follow a redirect to another host.\n"))
			resp.ContentLength = -1
			h.Del("Content-Length")
			h.Set("Content-Type", "text/plain; charset=utf-8")
		case strings.HasPrefix(loc, "/"):
			h.Set("Location", prefix+loc)
		}
	}
	h.Set("X-Frame-Options", "SAMEORIGIN")
	if csp := h.Get("Content-Security-Policy"); csp != "" {
		csp = frameAncestors.ReplaceAllString(csp, "$1")
		csp = strings.Trim(strings.TrimSpace(csp), ";")
		h.Set("Content-Security-Policy", strings.TrimLeft(csp+"; frame-ancestors 'self'", "; "))
	} else {
		h.Set("Content-Security-Policy", "frame-ancestors 'self'")
	}
	h.Set("Cache-Control", "no-store")
	return nil
}

// targetError answers a request whose node could not be resolved or signed
// in to: a page that explains it (for the iframe), or a problem.
func (p *Proxy) targetError(w http.ResponseWriter, r *http.Request, err error) {
	var no *fleet.NotOwnedError
	var ie *fleet.InputError
	var re *fleet.ReachError
	switch {
	case errors.As(err, &no):
		fail(w, r, http.StatusConflict, no.Error(), "cluster.not_owned")
	case errors.Is(err, fleet.ErrNotAdopted):
		fail(w, r, http.StatusNotFound, err.Error(), "cluster.not_adopted")
	case errors.As(err, &ie):
		fail(w, r, http.StatusBadRequest, ie.Msg)
	case errors.As(err, &re):
		fail(w, r, http.StatusBadGateway, re.Error(), "cluster.core_unreachable")
	default:
		var or *fleet.OwnerRefused
		if errors.As(err, &or) {
			fail(w, r, http.StatusBadGateway, or.Error(), "cluster.owner_refused")
			return
		}
		p.o.Log.Error("console", "err", err)
		fail(w, r, http.StatusInternalServerError, "internal error; see the easymanager-api log")
	}
}

// fail answers an error: a small page for a browser navigation, a problem
// document for everything else.
func fail(w http.ResponseWriter, r *http.Request, status int, detail string, code ...string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	if strings.Contains(r.Header.Get("Accept"), "text/html") && r.Header.Get("Upgrade") == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'self'")
		w.WriteHeader(status)
		link := ""
		if len(code) > 0 && code[0] == "cluster.not_owned" {
			link = `<p><a href="/adopt" target="_top">Open Adopt and Own</a></p>`
		}
		fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>EasyManager</title><body style="font:14px system-ui;margin:2rem;color:#334155"><h2 style="font-size:16px">%s</h2><p>%s</p>%s</body>`,
			html.EscapeString(http.StatusText(status)), html.EscapeString(detail), link)
		return
	}
	c := ""
	if len(code) > 0 {
		c = code[0]
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"title":%q,"status":%d,"code":%q,"detail":%q}`, http.StatusText(status), status, c, detail)
}

// NewKey makes a random session key (tests).
func NewKey() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
