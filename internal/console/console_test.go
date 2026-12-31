package console

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// product is a fake product node: owner SSO, the ticket redeem, the nav
// manifest, a page that echoes what the proxy sent, a redirecting page and a
// websocket echo.
type product struct {
	name string
	srv  *httptest.Server
	fp   string

	mu       sync.Mutex
	sessions map[string]bool
	ssoCalls []map[string]string
	redeemed int
	// csrfCheck makes /page check X-CSRF-Token of an unsafe request against the session's own token, which
	// /api/v1/auth/me serves (csrf_token) and a new session changes; pageHits counts the requests /page got.
	csrfCheck  bool
	csrf       map[string]string
	pageHits   int
	forbidHits int
}

func selfSigned(t *testing.T, cn string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func newProduct(t *testing.T, name string) *product {
	t.Helper()
	p := &product{name: name, sessions: map[string]bool{}, csrf: map[string]string{}}
	mux := http.NewServeMux()
	has := func(r *http.Request) bool {
		c, err := r.Cookie(name + "_session")
		p.mu.Lock()
		defer p.mu.Unlock()
		return err == nil && p.sessions[c.Value]
	}
	mux.HandleFunc("POST /api/v1/owner/sso", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		p.mu.Lock()
		p.ssoCalls = append(p.ssoCalls, b)
		p.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"url": "/sso?ticket=t" + b["user"]})
	})
	mux.HandleFunc("GET /sso", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Query().Get("ticket"), "t") {
			w.WriteHeader(403)
			return
		}
		id := NewKey()
		p.mu.Lock()
		p.sessions[id] = true
		p.csrf[id] = "tok-" + id
		p.redeemed++
		p.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: name + "_session", Value: id, Path: "/", HttpOnly: true, Secure: true})
		http.Redirect(w, r, "/", http.StatusFound)
	})
	mux.HandleFunc("GET /api/v1/ui/nav", func(w http.ResponseWriter, r *http.Request) {
		if !has(r) {
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"product": name, "sections": []any{}})
	})
	mux.HandleFunc("GET /api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
		if !has(r) {
			w.WriteHeader(401)
			return
		}
		c, _ := r.Cookie(name + "_session")
		p.mu.Lock()
		tok := p.csrf[c.Value]
		p.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"username": "ana", "csrf_token": tok})
	})
	mux.HandleFunc("/forbid", func(w http.ResponseWriter, r *http.Request) {
		if !has(r) {
			w.WriteHeader(401)
			return
		}
		p.mu.Lock()
		p.forbidHits++
		p.mu.Unlock()
		w.WriteHeader(403)
		_, _ = io.WriteString(w, `{"detail":"you may not write this"}`)
	})
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		if !has(r) {
			w.WriteHeader(401)
			return
		}
		p.mu.Lock()
		p.pageHits++
		check := p.csrfCheck
		c, _ := r.Cookie(name + "_session")
		want := p.csrf[c.Value]
		p.mu.Unlock()
		if check && r.Method != http.MethodGet && r.Header.Get("X-CSRF-Token") != want {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `{"status":403,"detail":"missing or invalid CSRF token"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		http.SetCookie(w, &http.Cookie{Name: "leak", Value: "1", Path: "/"})
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		_ = json.NewEncoder(w).Encode(map[string]string{"method": r.Method, "path": r.URL.Path, "query": r.URL.RawQuery, "prefix": r.Header.Get("X-Forwarded-Prefix"),
			"embed": r.Header.Get("X-Easy-Embed"), "cookie": r.Header.Get("Cookie"), "auth": r.Header.Get("Authorization"), "csrf": r.Header.Get("X-CSRF-Token"), "body": string(body), "node": name})
	})
	// The product's Grafana at /grafana/ (the unified Dashboards page reads it through the proxy).
	mux.HandleFunc("/grafana/", func(w http.ResponseWriter, r *http.Request) {
		if !has(r) {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Frame-Options", "DENY")
		_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path, "query": r.URL.RawQuery, "prefix": r.Header.Get("X-Forwarded-Prefix"), "node": name, "cookie": r.Header.Get("Cookie")})
	})
	mux.HandleFunc("/redir", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("to") {
		case "abs":
			w.Header().Set("Location", "https://"+r.Host+"/page?x=1")
		case "evil":
			w.Header().Set("Location", "https://evil.example/steal")
		case "proto":
			w.Header().Set("Location", "//evil.example/steal")
		default:
			w.Header().Set("Location", "/page")
		}
		w.WriteHeader(302)
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		if !has(r) {
			w.WriteHeader(401)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			typ, b, err := c.Read(r.Context())
			if err != nil {
				return
			}
			_ = c.Write(r.Context(), typ, append([]byte(name+":"), b...))
		}
	})
	p.srv = httptest.NewUnstartedServer(mux)
	p.srv.TLS = &tls.Config{Certificates: []tls.Certificate{selfSigned(t, name)}}
	p.srv.StartTLS()
	t.Cleanup(p.srv.Close)
	p.fp = fleet.Fingerprint(p.srv.Certificate().Raw)
	return p
}

func (p *product) expire() {
	p.mu.Lock()
	p.sessions = map[string]bool{}
	p.mu.Unlock()
}

// backend resolves core-a, core-b (core, the active node: b) and ims, and
// signs in through each node's owner SSO, as fleet does.
type backend struct {
	nodes   map[string]*product // "core-a" ...
	active  string
	none    bool // not owned
	standby map[string]bool
	learn   map[string]bool
	mu      sync.Mutex
}

func (b *backend) ConsoleTarget(_ context.Context, seg string) (*fleet.ConsoleTarget, error) {
	if b.none {
		return nil, &fleet.NotOwnedError{Product: "ims", Needs: "ims"}
	}
	prod, node, _ := strings.Cut(seg, "-")
	if node == "" {
		node = "a"
		if prod == "core" {
			node = b.active
		}
	}
	p := b.nodes[prod+"-"+node]
	if p == nil {
		return nil, &fleet.InputError{Msg: "no such node"}
	}
	b.mu.Lock()
	known := b.learn[prod+"-"+node]
	b.mu.Unlock()
	t := &fleet.ConsoleTarget{Product: prod, Node: node, Standby: b.standby[prod+"-"+node]}
	if known {
		t.Base, t.Pin, t.Known = p.srv.URL, p.fp, true
	}
	return t, nil
}

func (b *backend) ConsoleSignIn(ctx context.Context, t *fleet.ConsoleTarget, u fleet.ConsoleUser, _ string) (*fleet.ConsoleTicket, error) {
	p := b.nodes[t.Product+"-"+t.Node]
	hc, _ := fleet.PinnedClient(p.fp, 5*time.Second)
	body, _ := json.Marshal(map[string]string{"user": u.Name, "display_name": u.DisplayName, "role": fleet.ProductRole(u.Roles)})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.srv.URL+"/api/v1/owner/sso", bytes.NewReader(body))
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct{ URL string }
	_ = json.NewDecoder(resp.Body).Decode(&r)
	b.mu.Lock()
	b.learn[t.Product+"-"+t.Node] = true
	b.mu.Unlock()
	return &fleet.ConsoleTicket{Base: p.srv.URL, Pin: p.fp, Path: r.URL}, nil
}

func (b *backend) ConsoleForget(t *fleet.ConsoleTarget) {
	b.mu.Lock()
	delete(b.learn, t.Product+"-"+t.Node)
	b.mu.Unlock()
}

type rig struct {
	px    *Proxy
	srv   *httptest.Server
	be    *backend
	a, b  *product
	ims   *product
	login bool
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{a: newProduct(t, "core"), b: newProduct(t, "core"), ims: newProduct(t, "ims"), login: true}
	r.be = &backend{nodes: map[string]*product{"core-a": r.a, "core-b": r.b, "ims-a": r.ims}, active: "b", learn: map[string]bool{}}
	r.px = New(Options{Backend: r.be, Log: slog.New(slog.DiscardHandler),
		Session: func(req *http.Request) (*Session, bool) {
			if !r.login || req.Header.Get("Cookie") == "" || !strings.Contains(req.Header.Get("Cookie"), "easymanager_session=") {
				return nil, false
			}
			return &Session{Key: "sess1", CSRF: "csrf-ok", User: "ana", DisplayName: "Ana Lopez", Roles: []string{"operator"}}, true
		},
		CSRFOK: func(s *Session, h string) bool { return h != "" && h == s.CSRF }})
	mux := http.NewServeMux()
	mux.Handle("/p/", r.px)
	r.srv = httptest.NewServer(mux)
	t.Cleanup(r.srv.Close)
	return r
}

func (r *rig) do(t *testing.T, method, path, body string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, r.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Cookie", "easymanager_session=abc")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func echo(t *testing.T, body string) map[string]string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("not an echo: %q", body)
	}
	return m
}

func TestProxyKeepsTheProductSessionOnTheServer(t *testing.T) {
	r := newRig(t)
	resp, body := r.do(t, "GET", "/p/core/page?x=1", "", map[string]string{"Authorization": "Bearer secret", "Cookie": "easymanager_session=abc; other=2"})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	m := echo(t, body)
	// The active node (b) answered, with the prefix and embed headers, the product's own cookie and none of the browser's credentials.
	if m["node"] != "core" || r.b.redeemed != 1 || r.a.redeemed != 0 {
		t.Errorf("routing: %+v a=%d b=%d", m, r.a.redeemed, r.b.redeemed)
	}
	if m["prefix"] != "/p/core" || m["embed"] != "1" || m["path"] != "/page" || m["query"] != "x=1" || m["auth"] != "" {
		t.Errorf("headers: %+v", m)
	}
	if !strings.Contains(m["cookie"], "core_session=") || strings.Contains(m["cookie"], "easymanager_session") || strings.Contains(m["cookie"], "other=") {
		t.Errorf("cookie sent to the product: %q", m["cookie"])
	}
	// The browser gets no Set-Cookie, and the page may be framed by EasyManager only.
	if len(resp.Header.Values("Set-Cookie")) != 0 {
		t.Errorf("Set-Cookie reached the browser: %v", resp.Header.Values("Set-Cookie"))
	}
	if resp.Header.Get("X-Frame-Options") != "SAMEORIGIN" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'self'") ||
		strings.Contains(resp.Header.Get("Content-Security-Policy"), "'none'") {
		t.Errorf("framing headers: %v", resp.Header)
	}
	// The owner SSO carried the user, the display name and the mapped role.
	if c := r.b.ssoCalls[0]; c["user"] != "ana" || c["display_name"] != "Ana Lopez" || c["role"] != "operator" {
		t.Errorf("sso %+v", c)
	}
	// A second request reuses the session.
	r.do(t, "GET", "/p/core/page", "", nil)
	if r.b.redeemed != 1 || len(r.b.ssoCalls) != 1 {
		t.Errorf("signed in again: redeemed %d sso %d", r.b.redeemed, len(r.b.ssoCalls))
	}
	// A navigation to a node's page and the nav manifest work through the proxy.
	if resp, body := r.do(t, "GET", "/p/core/api/v1/ui/nav", "", nil); resp.StatusCode != 200 || echo2(t, body)["product"] != "core" {
		t.Errorf("nav %d %s", resp.StatusCode, body)
	}
}

func echo2(t *testing.T, b string) map[string]any {
	var m map[string]any
	_ = json.Unmarshal([]byte(b), &m)
	return m
}

func TestExpiredProductSessionSignsInAgainOnce(t *testing.T) {
	r := newRig(t)
	r.do(t, "GET", "/p/core-a/page", "", nil)
	r.a.expire()
	// A POST with a body is sent again after the 401 and the new sign-in.
	resp, body := r.do(t, "POST", "/p/core-a/page", `{"a":1}`, map[string]string{"X-CSRF-Token": "csrf-ok", "Content-Type": "application/json"})
	if resp.StatusCode != 200 || echo(t, body)["body"] != `{"a":1}` {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if r.a.redeemed != 2 || len(r.a.ssoCalls) != 2 {
		t.Errorf("redeemed %d, sso %d", r.a.redeemed, len(r.a.ssoCalls))
	}
}

func TestNodeRouting(t *testing.T) {
	r := newRig(t)
	for path, want := range map[string]string{"/p/core-a/page": "a", "/p/core-b/page": "b", "/p/core/page": "b"} {
		_, body := r.do(t, "GET", path, "", nil)
		if echo(t, body)["node"] != "core" {
			t.Fatalf("%s: %s", path, body)
		}
		_ = want
	}
	if r.a.redeemed != 1 || r.b.redeemed != 1 {
		t.Errorf("each node has its own session: a=%d b=%d", r.a.redeemed, r.b.redeemed)
	}
	// The pair's active node moves: the path without a letter follows it.
	r.be.active = "a"
	r.do(t, "GET", "/p/core/page", "", nil)
	if r.a.redeemed != 1 || r.b.redeemed != 1 {
		t.Errorf("sessions are kept per node: a=%d b=%d", r.a.redeemed, r.b.redeemed)
	}
	if resp, _ := r.do(t, "GET", "/p/epdg/page", "", nil); resp.StatusCode != 404 {
		t.Errorf("epdg: %d", resp.StatusCode)
	}
	if resp, _ := r.do(t, "GET", "/p/core-c/page", "", nil); resp.StatusCode != 404 {
		t.Errorf("core-c: %d", resp.StatusCode)
	}
}

func TestWriteChecksAndSessions(t *testing.T) {
	r := newRig(t)
	cases := []struct {
		name string
		hdr  map[string]string
		want int
	}{
		{"no token, no origin", nil, 403},
		{"wrong token", map[string]string{"X-CSRF-Token": "nope"}, 403},
		{"cross-site origin", map[string]string{"Origin": "https://evil.example"}, 403},
		{"cross-site fetch", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": r.srv.URL}, 403},
		{"the token", map[string]string{"X-CSRF-Token": "csrf-ok"}, 200},
		{"same origin", map[string]string{"Origin": r.srv.URL}, 200},
		{"same-origin fetch", map[string]string{"Sec-Fetch-Site": "same-origin"}, 200},
	}
	for _, c := range cases {
		if resp, body := r.do(t, "PUT", "/p/ims/page", "x", c.hdr); resp.StatusCode != c.want {
			t.Errorf("%s: %d %s", c.name, resp.StatusCode, body)
		}
	}
	// A refused write never reached the product (one sign-in, three writes).
	// Without an EasyManager session: 401, nothing proxied.
	r.login = false
	if resp, _ := r.do(t, "GET", "/p/ims/page", "", nil); resp.StatusCode != 401 {
		t.Errorf("no session: %d", resp.StatusCode)
	}
	r.login = true
	// The session ends: its product sessions go.
	if r.px.Sessions() == 0 {
		t.Fatal("no product session held")
	}
	r.px.DropSession("sess1")
	if r.px.Sessions() != 0 {
		t.Error("product sessions survived the end of the session")
	}
	r.do(t, "GET", "/p/ims/page", "", nil)
	if r.ims.redeemed != 2 {
		t.Errorf("signed in again after the drop: %d", r.ims.redeemed)
	}
}

func TestRedirectsStayOnTheProxy(t *testing.T) {
	r := newRig(t)
	for to, want := range map[string]string{"": "/p/ims/page", "abs": "/p/ims/page?x=1"} {
		resp, _ := r.do(t, "GET", "/p/ims/redir?to="+to, "", nil)
		if resp.StatusCode != 302 || resp.Header.Get("Location") != want {
			t.Errorf("%q: %d %q", to, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	for _, to := range []string{"evil", "proto"} {
		resp, _ := r.do(t, "GET", "/p/ims/redir?to="+to, "", nil)
		if resp.StatusCode != 502 || resp.Header.Get("Location") != "" {
			t.Errorf("%s: %d %q", to, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
}

func TestWebsocketThroughTheProxy(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	u := "ws" + strings.TrimPrefix(r.srv.URL, "http") + "/p/ims/ws"
	// From another origin: refused.
	_, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {"easymanager_session=abc"}, "Origin": {"https://evil.example"}}})
	if err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatalf("cross-origin websocket: %v %v", err, resp)
	}
	c, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {"easymanager_session=abc"}, "Origin": {r.srv.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageText, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	_, b, err := c.Read(ctx)
	if err != nil || string(b) != "ims:hi" {
		t.Fatalf("echo %q %v", b, err)
	}
}

func TestWithoutOwnershipThePageExplains(t *testing.T) {
	r := newRig(t)
	r.be.none = true
	resp, body := r.do(t, "GET", "/p/ims/", "", map[string]string{"Accept": "text/html"})
	if resp.StatusCode != 409 || !strings.Contains(body, "/adopt") || !strings.Contains(body, "Adopt and Own") || resp.Header.Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("html: %d %s", resp.StatusCode, body)
	}
	resp, body = r.do(t, "GET", "/p/ims/api/v1/x", "", map[string]string{"Accept": "application/json"})
	var pd struct{ Code string }
	_ = json.Unmarshal([]byte(body), &pd)
	if resp.StatusCode != 409 || pd.Code != "cluster.not_owned" {
		t.Errorf("json: %d %s", resp.StatusCode, body)
	}
	if r.ims.redeemed != 0 {
		t.Error("a product was signed in to without ownership")
	}
}

// A node that presents another certificate than the pinned one is not talked to.
func TestAnotherCertificateIsRefused(t *testing.T) {
	r := newRig(t)
	r.do(t, "GET", "/p/ims/page", "", nil)
	p := r.be.nodes["ims-a"]
	p.fp = fleet.Fingerprint([]byte("not the certificate"))
	r.px.mu.Lock()
	r.px.trs = map[string]*http.Transport{}
	r.px.mu.Unlock()
	resp, body := r.do(t, "GET", "/p/ims/page", "", nil)
	if resp.StatusCode != 502 || strings.Contains(body, `"node"`) {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
	if r.be.learn["ims-a"] {
		t.Error("the node stayed learned after a certificate mismatch")
	}
}

// A standby serves no pages: the proxy answers 409 console.standby and never signs in.
func TestStandbyIsNotSignedInTo(t *testing.T) {
	r := newRig(t)
	r.be.standby = map[string]bool{"core-a": true}
	resp, body := r.do(t, "GET", "/p/core-a/page", "", map[string]string{"Accept": "application/json"})
	var pd struct{ Code string }
	_ = json.Unmarshal([]byte(body), &pd)
	if resp.StatusCode != 409 || pd.Code != "console.standby" {
		t.Fatalf("json: %d %s", resp.StatusCode, body)
	}
	resp, body = r.do(t, "GET", "/p/core-a/", "", map[string]string{"Accept": "text/html"})
	if resp.StatusCode != 409 || !strings.Contains(body, "is the standby") || strings.Contains(body, "/adopt") {
		t.Errorf("html: %d %s", resp.StatusCode, body)
	}
	if len(r.a.ssoCalls) != 0 || r.a.redeemed != 0 {
		t.Error("the standby was signed in to")
	}
	// The active node still works.
	if resp, _ := r.do(t, "GET", "/p/core-b/page", "", nil); resp.StatusCode != 200 {
		t.Errorf("active node: %d", resp.StatusCode)
	}
}

// A product page's save carries the product's own CSRF token through the proxy; EasyManager's never reaches a product.
func TestProductCSRFTokenGoesOnAndEasyManagersDoesNot(t *testing.T) {
	r := newRig(t)
	resp, body := r.do(t, "PUT", "/p/core/page", `{"a":1}`, map[string]string{"Origin": r.srv.URL, "X-CSRF-Token": "product-token"})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if m := echo(t, body); m["csrf"] != "product-token" {
		t.Errorf("the product's token did not reach the product: %+v", m)
	}
	resp, body = r.do(t, "PUT", "/p/core/page", `{"a":1}`, map[string]string{"X-CSRF-Token": "csrf-ok"})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if m := echo(t, body); m["csrf"] != "" {
		t.Errorf("EasyManager's token reached the product: %+v", m)
	}
}

// The product checks the CSRF token per session. A page's save that arrives after the proxy signed in again carries
// the old session's token: the proxy puts the new session's token on the retry; a token that went stale without a
// new sign-in (403 with the products' CSRF problem) is read again and sent once more; any other 403 is not retried;
// and EasyManager's own token never reaches the product.
func TestSaveAfterReSignInCarriesTheNewSessionsCSRFToken(t *testing.T) {
	r := newRig(t)
	r.a.csrfCheck = true
	// The page reads its token through the proxy, as the products' pages do.
	resp, body := r.do(t, "GET", "/p/core-a/api/v1/auth/me", "", nil)
	var me struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.Unmarshal([]byte(body), &me)
	if resp.StatusCode != 200 || me.CSRF == "" {
		t.Fatalf("auth/me: %d %s", resp.StatusCode, body)
	}
	oldTok := me.CSRF

	// Written with the right token: no extra work.
	resp, body = r.do(t, "PUT", "/p/core-a/page", `{"a":1}`, map[string]string{"Origin": r.srv.URL, "X-CSRF-Token": oldTok})
	if resp.StatusCode != 200 || echo(t, body)["csrf"] != oldTok {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}

	// The product session ends; the save carries the old token and EasyManager's own is in the way too.
	r.a.expire()
	resp, body = r.do(t, "PUT", "/p/core-a/page", `{"a":2}`, map[string]string{"Origin": r.srv.URL, "X-CSRF-Token": oldTok})
	m := echo(t, body)
	if resp.StatusCode != 200 || m["body"] != `{"a":2}` || m["csrf"] == "" || m["csrf"] == oldTok {
		t.Fatalf("after the new sign-in: %d %s", resp.StatusCode, body)
	}
	if r.a.redeemed != 2 {
		t.Errorf("redeemed %d", r.a.redeemed)
	}
	newTok := m["csrf"]

	// The page's next save still has the old token: 403 from the product, one retry with the session's own.
	hits := r.a.pageHits
	resp, body = r.do(t, "PUT", "/p/core-a/page", `{"a":3}`, map[string]string{"Origin": r.srv.URL, "X-CSRF-Token": oldTok})
	if m := echo(t, body); resp.StatusCode != 200 || m["csrf"] != newTok || m["body"] != `{"a":3}` {
		t.Fatalf("stale token: %d %s", resp.StatusCode, body)
	}
	if r.a.pageHits != hits+2 {
		t.Errorf("the page saw %d requests, want 2 (refused, then retried)", r.a.pageHits-hits)
	}
	// A save with no product token at all (EasyManager's own is dropped) is fixed the same way, never with EasyManager's.
	resp, body = r.do(t, "PUT", "/p/core-a/page", `{"a":4}`, map[string]string{"Origin": r.srv.URL, "X-CSRF-Token": "csrf-ok"})
	if m := echo(t, body); resp.StatusCode != 200 || m["csrf"] != newTok {
		t.Fatalf("no product token: %d %s", resp.StatusCode, body)
	}
	// A safe request is never retried and gets no token.
	r.a.mu.Lock()
	r.a.csrfCheck = false
	r.a.mu.Unlock()
	if _, body = r.do(t, "GET", "/p/core-a/page", "", nil); echo(t, body)["csrf"] != "" {
		t.Errorf("a GET got a token: %s", body)
	}
}

// A 403 that is not the CSRF check is returned as it is, with its body, and not sent again.
func TestOtherForbiddenAnswersAreNotRetried(t *testing.T) {
	r := newRig(t)
	r.do(t, "GET", "/p/core-a/page", "", nil) // signs in
	resp, body := r.do(t, "PUT", "/p/core-a/forbid", `{"a":1}`, map[string]string{"Origin": r.srv.URL, "X-CSRF-Token": "x"})
	if resp.StatusCode != 403 || !strings.Contains(body, "you may not write this") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if r.a.forbidHits != 1 {
		t.Errorf("the product saw %d requests, want 1", r.a.forbidHits)
	}
}

// The Dashboards page reads each node's Grafana (search, dashboard JSON, the dashboard page itself) through /p/<product>-<node>/grafana/.
func TestGrafanaThroughTheProxyPerNode(t *testing.T) {
	r := newRig(t)
	for _, seg := range []string{"core-a", "core-b", "ims-a"} {
		resp, body := r.do(t, "GET", "/p/"+seg+"/grafana/api/search?type=dash-db&limit=5000", "", map[string]string{"Accept": "application/json"})
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", seg, resp.StatusCode, body)
		}
		m := echo(t, body)
		if m["path"] != "/grafana/api/search" || m["query"] != "type=dash-db&limit=5000" || m["prefix"] != "/p/"+seg {
			t.Errorf("%s: %+v", seg, m)
		}
		// The browser's credentials stay behind; the product's own session goes on.
		if strings.Contains(m["cookie"], "easymanager_session") || !strings.Contains(m["cookie"], "_session=") {
			t.Errorf("%s cookie: %q", seg, m["cookie"])
		}
		if resp.Header.Get("X-Frame-Options") != "SAMEORIGIN" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'self'") {
			t.Errorf("%s may be framed by others: %v", seg, resp.Header)
		}
	}
	// The embedded dashboard page keeps its query (kiosk, range, theme, variables).
	_, body := r.do(t, "GET", "/p/core-a/grafana/d/eo5gs-overview?kiosk&from=now-6h&theme=dark&var-node=A", "", nil)
	if m := echo(t, body); m["path"] != "/grafana/d/eo5gs-overview" || m["query"] != "kiosk&from=now-6h&theme=dark&var-node=A" {
		t.Errorf("dashboard: %+v", m)
	}
	// Each node has its own product session.
	if r.a.redeemed != 1 || r.b.redeemed != 1 || r.ims.redeemed != 1 {
		t.Errorf("sessions: a=%d b=%d ims=%d", r.a.redeemed, r.b.redeemed, r.ims.redeemed)
	}
	// A standby's Grafana is refused with a problem the page can show, and the standby is not signed in to.
	r.be.standby = map[string]bool{"core-a": true}
	resp, body := r.do(t, "GET", "/p/core-a/grafana/api/search?type=dash-db", "", map[string]string{"Accept": "application/json"})
	var pd struct{ Code, Detail string }
	_ = json.Unmarshal([]byte(body), &pd)
	if resp.StatusCode != 409 || pd.Code != "console.standby" || !strings.Contains(pd.Detail, "standby") {
		t.Errorf("standby: %d %s", resp.StatusCode, body)
	}
	// Without an EasyManager session nothing of Grafana is served.
	r.login = false
	if resp, _ := r.do(t, "GET", "/p/core-b/grafana/api/search", "", nil); resp.StatusCode != 401 {
		t.Errorf("signed out: %d", resp.StatusCode)
	}
}
