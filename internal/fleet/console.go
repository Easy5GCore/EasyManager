package fleet

// The console (design section 10): EasyManager shows each product's own
// pages in its shell through a reverse proxy (internal/console). This file is
// the cluster side of it: which node a /p/<product>[-a|b] path means, the
// certificate that node is pinned to, and the owner SSO that signs the
// current EasyManager user in to it.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
)

// PathDNSSSO is the core's relay to EasyDNS's own owner SSO.
const PathDNSSSO = "/api/v1/owner/dns/sso"

var consoleSeg = regexp.MustCompile(`^(core|ims|dns)(?:-([ab]))?$`)

// NotOwnedError: the product cannot be proxied because EasyManager does not
// own it (or, for EasyDNS, does not own the core that owns it).
type NotOwnedError struct {
	Product string
	// Needs is the product whose ownership is missing (core for EasyDNS).
	Needs string
}

func (e *NotOwnedError) Error() string {
	if e.Needs != e.Product {
		return "EasyManager opens EasyDNS through the packet core, and does not own the core yet: take ownership of the core on Adopt and Own"
	}
	return fmt.Sprintf("EasyManager does not own %s yet: take ownership of it on Adopt and Own to open its pages here", productName(e.Product))
}

// ConsoleTarget is the node a proxied path goes to.
type ConsoleTarget struct {
	Product string // core, ims or dns
	Node    string // a or b (the pair's active node when the path names none)
	// Base and Pin are the node's API/web base URL and certificate pin;
	// Known false: not learned yet (the sign-in learns them).
	Base  string
	Pin   string
	Known bool
	// Standby: the pair's live view says this node is the standby. A standby
	// serves no pages (it answers 503, /owner/sso included), so the proxy does
	// not sign in to it.
	Standby bool
}

// ConsoleUser is the signed-in EasyManager user the product session is for.
type ConsoleUser struct {
	Name, DisplayName string
	Roles             []string
}

// ConsoleTicket is a one-time sign-in to redeem at the node.
type ConsoleTicket struct {
	Base string
	Pin  string
	// Path is the relative URL to GET (/sso?ticket=...).
	Path string
}

type learnedNode struct{ base, pin string }

// claimedLetter is the node of the product's pair the owner code named.
func claimedLetter(pair *Pair, st *ownState) string {
	u, err := url.Parse(st.nodeURL)
	if err != nil || pair == nil {
		return ""
	}
	for _, n := range pair.Nodes {
		if sameHost(u.Hostname(), n.Management) {
			return n.Letter
		}
	}
	// A single node is the only node there is: its owner code named it, also
	// when the cluster view does not carry its management address.
	if len(pair.Nodes) == 1 && !pair.Paired {
		return pair.Nodes[0].Letter
	}
	return ""
}

func findPair(pairs []Pair, kind string) *Pair {
	for i := range pairs {
		if pairs[i].Kind == kind {
			return &pairs[i]
		}
	}
	return nil
}

// ConsoleTarget resolves a path segment (core, ims-b, dns...).
func (s *Service) ConsoleTarget(ctx context.Context, seg string) (*ConsoleTarget, error) {
	m := consoleSeg.FindStringSubmatch(seg)
	if m == nil {
		return nil, &InputError{"unknown product: use core, ims or dns, with -a or -b for a node"}
	}
	product, letter := m[1], m[2]
	c, pairs, err := loadModel(ctx, s.o.DB)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, ErrNotAdopted
	}
	needs := s.consoleOwner(product)
	s.mu.Lock()
	st := s.owners[needs]
	s.mu.Unlock()
	if st == nil {
		return nil, &NotOwnedError{Product: product, Needs: needs}
	}
	pair := findPair(pairs, product)
	if letter == "" {
		if pair != nil {
			letter = pair.Active
		}
		if letter == "" {
			letter = "a"
		}
	}
	t := &ConsoleTarget{Product: product, Node: letter}
	if pair != nil {
		for _, n := range pair.Nodes {
			if n.Letter == letter && n.Role == "standby" {
				t.Standby = true
			}
		}
	}
	s.fillTarget(t, pair, st)
	if !t.Known && needs == cluster.KindDNS {
		// EasyDNS lists no nodes: the core that claimed them names them.
		if err := s.learnDNSNodes(ctx); err != nil {
			return nil, err
		}
		s.fillTarget(t, pair, st)
	} else if !t.Known && product != cluster.KindDNS {
		// A node EasyManager does not know yet: the owned product names both
		// of its pair's nodes (GET /owner/nodes).
		if err := s.refreshPeers(ctx, st); err != nil {
			return nil, err
		}
		s.fillTarget(t, pair, st)
	}
	return t, nil
}

// fillTarget sets the node's base and pin from what is known.
func (s *Service) fillTarget(t *ConsoleTarget, pair *Pair, st *ownState) {
	product, letter := t.Product, t.Node
	s.mu.Lock()
	l, ok := s.learned[product+"-"+letter]
	s.mu.Unlock()
	switch {
	case ok:
		t.Base, t.Pin, t.Known = l.base, l.pin, true
	case product == cluster.KindCore:
		if ep, ok := s.coreEndpoint(letter); ok {
			t.Base, t.Pin, t.Known = ep.url, ep.pin, true
		}
	case product == cluster.KindIMS:
		if claimedLetter(pair, st) == letter {
			t.Base, t.Pin, t.Known = st.nodeURL, st.nodePin, true
		}
	case product == cluster.KindDNS && st.product == cluster.KindDNS:
		// EasyManager owns EasyDNS: the claimed node, or one the core named.
		if claimedLetter(pair, st) == letter {
			t.Base, t.Pin, t.Known = st.nodeURL, st.nodePin, true
		}
	}
}

// consoleOwner is the product whose owner token opens a console product:
// EasyDNS's own once EasyManager owns it, else the core's (the relay).
func (s *Service) consoleOwner(product string) string {
	if product != cluster.KindDNS {
		return product
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.owners[cluster.KindDNS] != nil {
		return cluster.KindDNS
	}
	return cluster.KindCore
}

// ConsoleForget drops what was learned about a node (its certificate
// changed): the next sign-in learns it again.
func (s *Service) ConsoleForget(t *ConsoleTarget) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.unlearn(ctx, t.Product, t.Node)
}

// ssoRelay is the answer of an owner SSO: the ticket URL and, for EasyDNS
// only, the node the core vouches for.
type ssoRelay struct {
	URL  string `json:"url"`
	Node *struct {
		Name        string `json:"name"`
		URL         string `json:"url"`
		Fingerprint string `json:"fingerprint"`
	} `json:"node"`
}

// PathOwnerNodes lists both nodes of a pair with their certificate pins.
const PathOwnerNodes = "/api/v1/owner/nodes"

type peerNodes struct {
	Nodes []struct {
		Letter      string `json:"letter"`
		Name        string `json:"name"`
		URL         string `json:"url"`
		Fingerprint string `json:"fingerprint"`
		SPKI        string `json:"spki"`
	} `json:"nodes"`
}

// samePinKey reports whether the key (SPKI) a product lists for a node is the one EasyManager learned for the pin: the
// node's certificate was renewed with the same key, which is not a change.
func samePinKey(pin, spki string) bool {
	b := pinBook.Load()
	if b == nil || pin == "" || spki == "" {
		return false
	}
	want, err := tlsutil.NormPin(spki)
	if err != nil {
		return false
	}
	cur := b.Pin(pin).SPKI
	return cur != "" && cur == want
}

// refreshPeers asks the claimed node, over its pinned connection with the
// owner token, for both nodes of its pair, and learns each node's address
// and certificate pin from the answer. For the core the other node's pin is
// also stored as its second core node (core_alt_pin), so failover needs no
// manual confirmation; a pin the user already confirmed is never replaced
// (a different one is reported on the Cluster page instead).
func (s *Service) refreshPeers(ctx context.Context, st *ownState) error {
	cl, err := s.ownerClient(ctx, st, s.o.Timeout)
	if err != nil {
		return &InputError{err.Error()}
	}
	err = s.refreshPeersWith(ctx, st, cl)
	if err == nil || cl.Base == st.nodeURL {
		return err
	}
	// The active node did not answer: the claimed node serves the list too,
	// also as a standby.
	s.mu.Lock()
	direct, derr := st.client(s.o.Timeout)
	s.mu.Unlock()
	if derr != nil {
		return err
	}
	return s.refreshPeersWith(ctx, st, direct)
}

// refreshPeersWith is refreshPeers over the client given.
func (s *Service) refreshPeersWith(ctx context.Context, st *ownState, cl *Core) error {
	var r peerNodes
	cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	if err := cl.do(cctx, http.MethodGet, PathOwnerNodes, nil, &r, 1<<20, "the owner token"); err != nil {
		return ownerCallError(productName(st.product), err)
	}
	cu, _ := url.Parse(st.nodeURL)
	for _, n := range r.Nodes {
		if n.Letter != "a" && n.Letter != "b" {
			continue
		}
		base, err := s.vouchedBase(ctx, st.product, st, n.URL)
		if err != nil {
			s.o.Log.Warn("cluster: a node the product listed was refused", "product", st.product, "err", err)
			continue
		}
		fp, err := NormFingerprint(n.Fingerprint)
		if err != nil {
			continue
		}
		bu, _ := url.Parse(base)
		if cu != nil && bu.Host == cu.Host {
			// The claimed node: its pin is the one in the owner code.
			if fp != st.nodePin && !samePinKey(st.nodePin, n.SPKI) {
				s.notePeer(st.product, n.Letter, "The node's certificate differs from the one in the owner code: the product lists "+fp+".")
			}
			continue
		}
		s.learn(ctx, st.product, n.Letter, base, fp)
		if st.product == cluster.KindCore {
			s.pinCoreAlt(ctx, base, fp, n.SPKI, n.Letter)
		}
	}
	return nil
}

// notePeer records a pin mismatch for the Cluster page (empty text clears it).
func (s *Service) notePeer(product, letter, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if text == "" {
		delete(s.peerNotes, product+"-"+letter)
		return
	}
	s.peerNotes[product+"-"+letter] = text
}

// pinCoreAlt stores the pin of the core's second node when none is confirmed;
// a confirmed pin that differs is kept and reported.
func (s *Service) pinCoreAlt(ctx context.Context, base, fp, spki, letter string) {
	s.mu.Lock()
	a := s.cur
	if a == nil {
		s.mu.Unlock()
		return
	}
	au, _ := url.Parse(a.coreURL)
	bu, _ := url.Parse(base)
	switch {
	case au != nil && bu != nil && au.Host == bu.Host:
		s.mu.Unlock()
		return
	case a.altURL != "" && !sameHost(bu.Hostname(), hostOf(a.altURL)):
		s.mu.Unlock()
		s.notePeer(cluster.KindCore, letter, "The core lists its second node at "+bu.Hostname()+", not at "+hostOf(a.altURL)+" as EasyManager has it.")
		return
	case a.altPin == fp || samePinKey(a.altPin, spki):
		s.mu.Unlock()
		s.notePeer(cluster.KindCore, letter, "")
		return
	case a.altPin != "":
		confirmed := a.altPin
		s.mu.Unlock()
		s.notePeer(cluster.KindCore, letter, "The core lists "+fp+" for this node, but EasyManager keeps the confirmed pin "+confirmed+". Check the node's certificate; EasyManager did not replace the pin.")
		return
	}
	id, altURL := a.clusterID, a.altURL
	if altURL == "" {
		altURL = base
	}
	s.mu.Unlock()
	if _, err := s.o.DB.ExecContext(ctx, `UPDATE clusters SET core_alt_url = ?, core_alt_pin = ? WHERE id = ?`, altURL, fp, id); err != nil {
		s.o.Log.Error("cluster: storing the second core node's pin", "err", err)
		return
	}
	s.mu.Lock()
	if s.cur == a {
		a.altURL, a.altPin = altURL, fp
		s.clients = map[string]*Core{}
	}
	s.mu.Unlock()
	s.notePeer(cluster.KindCore, letter, "")
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// ConsoleSignIn signs the user in to the target node: its own owner SSO,
// called directly on the node over its pinned certificate. EasyDNS the same
// once EasyManager owns it; before that, the core's relay, which also names
// the DNS node and its fingerprint.
func (s *Service) ConsoleSignIn(ctx context.Context, t *ConsoleTarget, u ConsoleUser, returnTo string) (*ConsoleTicket, error) {
	rt, err := SafeReturnTo(returnTo)
	if err != nil {
		return nil, err
	}
	if u.Name == "" {
		return nil, &InputError{"the signed-in user is required"}
	}
	needs := s.consoleOwner(t.Product)
	s.mu.Lock()
	st := s.owners[needs]
	s.mu.Unlock()
	if st == nil {
		return nil, &NotOwnedError{Product: t.Product, Needs: needs}
	}
	body := map[string]string{"user": u.Name, "display_name": u.DisplayName, "role": ProductRole(u.Roles), "return_to": rt}
	var r ssoRelay
	base, pin := t.Base, t.Pin
	if t.Product == cluster.KindDNS && needs == cluster.KindCore {
		// Not claimed by EasyManager yet: the core relays EasyDNS's own SSO.
		body["node"] = t.Node
		if err := s.issuerCall(ctx, st, PathDNSSSO, body, &r); err != nil {
			return nil, err
		}
		if r.Node == nil || r.Node.URL == "" || r.Node.Fingerprint == "" {
			return nil, &ReachError{errors.New("the core did not name the EasyDNS node (and its certificate) that signs you in")}
		}
		nb, err := s.vouchedBase(ctx, t.Product, st, r.Node.URL)
		if err != nil {
			return nil, err
		}
		fp, err := NormFingerprint(r.Node.Fingerprint)
		if err != nil {
			return nil, &ReachError{fmt.Errorf("the core vouched for a node with an unusable fingerprint: %w", err)}
		}
		base, pin = nb, fp
		s.learn(ctx, t.Product, t.Node, base, pin)
	} else {
		if base == "" || pin == "" {
			return nil, &ReachError{fmt.Errorf("%s did not list this node: its address and certificate are not known", productName(t.Product))}
		}
		cl, err := NewCore(base, pin, st.token, s.o.Timeout)
		if err != nil {
			return nil, &InputError{err.Error()}
		}
		cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
		defer cancel()
		if err := cl.do(cctx, http.MethodPost, PathOwnerSSO, body, &r, 1<<20, "the owner token"); err != nil {
			return nil, ownerCallError(productName(t.Product), err)
		}
	}
	tp, err := ticketPath(r.URL, base)
	if err != nil {
		return nil, err
	}
	return &ConsoleTicket{Base: base, Pin: pin, Path: tp}, nil
}

// issuerCall runs the core's DNS relay on the core's nodes, the active one first.
func (s *Service) issuerCall(ctx context.Context, st *ownState, path string, body, out any) error {
	return s.coreCall(ctx, st, http.MethodPost, path, body, out)
}

// coreCall calls the core with its owner token on its nodes, the active one first.
func (s *Service) coreCall(ctx context.Context, st *ownState, method, path string, body, out any) error {
	s.mu.Lock()
	tok := st.token
	var eps []endpoint
	if s.cur != nil {
		for _, ep := range s.cur.endpoints() {
			if ep.pin == "" {
				continue
			}
			if ep.url == s.reading {
				eps = append([]endpoint{ep}, eps...)
			} else {
				eps = append(eps, ep)
			}
		}
	}
	s.mu.Unlock()
	var last error = errors.New("no core node with a pinned certificate")
	for _, ep := range eps {
		cl, err := NewCore(ep.url, ep.pin, tok, s.o.Timeout)
		if err != nil {
			last = err
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
		err = cl.do(cctx, method, path, body, out, 1<<20, "the owner token")
		cancel()
		if err == nil {
			return nil
		}
		last = err
		if !failsOver(err) || ctx.Err() != nil {
			break
		}
	}
	return ownerCallError(productName(st.product), last)
}

// vouchedBase accepts a node URL the product named only when its host is one
// of the pair's own addresses (or the claimed node's): a product cannot
// point EasyManager at an arbitrary host.
func (s *Service) vouchedBase(ctx context.Context, product string, st *ownState, raw string) (string, error) {
	base, err := NormCoreURL(raw)
	if err != nil {
		return "", &ReachError{fmt.Errorf("%s named an unusable node address: %w", productName(product), err)}
	}
	u, _ := url.Parse(base)
	_, pairs, err := loadModel(ctx, s.o.DB)
	if err != nil {
		return "", err
	}
	if p := findPair(pairs, product); p != nil {
		for _, n := range p.Nodes {
			if sameHost(u.Hostname(), n.Management) {
				return base, nil
			}
		}
	}
	if cu, err := url.Parse(st.nodeURL); err == nil && product != cluster.KindDNS && cu.Hostname() == u.Hostname() {
		return base, nil
	}
	return "", &ReachError{fmt.Errorf("%s named a node (%s) that is not one of the pair's addresses: refused", productName(product), u.Hostname())}
}

// ticketPath accepts a relative sign-in URL, or an absolute one on the
// node's own host.
func ticketPath(raw, base string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		return "", &ReachError{errors.New("the product answered the sign-in request without a usable URL")}
	}
	if u.IsAbs() {
		b, _ := url.Parse(base)
		if u.Host != b.Host {
			return "", &ReachError{errors.New("the product answered a sign-in URL on another host: refused")}
		}
		return u.RequestURI(), nil
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "", &ReachError{errors.New("the product answered an unusable sign-in path")}
	}
	return raw, nil
}
