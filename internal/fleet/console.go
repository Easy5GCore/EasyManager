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

	"github.com/Easy5GCore/EasyManager/internal/cluster"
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
	needs := product
	if product == cluster.KindDNS {
		needs = cluster.KindCore
	}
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
	}
	return t, nil
}

// ConsoleForget drops what was learned about a node (its certificate
// changed): the next sign-in learns it again.
func (s *Service) ConsoleForget(t *ConsoleTarget) {
	s.mu.Lock()
	delete(s.learned, t.Product+"-"+t.Node)
	s.mu.Unlock()
}

// ssoRelay is the answer of an owner SSO: the ticket URL and, when the
// product vouches for the node that will redeem it, that node.
type ssoRelay struct {
	URL  string `json:"url"`
	Node *struct {
		Name        string `json:"name"`
		URL         string `json:"url"`
		Fingerprint string `json:"fingerprint"`
	} `json:"node"`
}

// issuerCall runs an owner call on the product that issues the ticket: the
// claimed IMS node, or the core's nodes (the active one first) for the core
// and for EasyDNS.
func (s *Service) issuerCall(ctx context.Context, st *ownState, path string, body, out any) error {
	s.mu.Lock()
	tok := st.token
	var eps []endpoint
	if st.product == cluster.KindCore && s.cur != nil {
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
	} else {
		eps = []endpoint{{st.nodeURL, st.nodePin}}
	}
	s.mu.Unlock()
	var last error
	for _, ep := range eps {
		cl, err := NewCore(ep.url, ep.pin, tok, s.o.Timeout)
		if err != nil {
			last = err
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
		err = cl.do(cctx, http.MethodPost, path, body, out, 1<<20, "the owner token")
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

// ConsoleSignIn asks the product (EasyDNS: the core) for a one-time sign-in
// of the user on the target node, learns the node's pin from the answer
// when the product vouches for it, and returns the ticket to redeem.
func (s *Service) ConsoleSignIn(ctx context.Context, t *ConsoleTarget, u ConsoleUser, returnTo string) (*ConsoleTicket, error) {
	rt, err := SafeReturnTo(returnTo)
	if err != nil {
		return nil, err
	}
	if u.Name == "" {
		return nil, &InputError{"the signed-in user is required"}
	}
	needs := t.Product
	path := PathOwnerSSO
	if t.Product == cluster.KindDNS {
		needs, path = cluster.KindCore, PathDNSSSO
	}
	s.mu.Lock()
	st := s.owners[needs]
	s.mu.Unlock()
	if st == nil {
		return nil, &NotOwnedError{Product: t.Product, Needs: needs}
	}
	body := map[string]string{"user": u.Name, "display_name": u.DisplayName, "role": ProductRole(u.Roles), "return_to": rt, "node": t.Node}
	var r ssoRelay
	if err := s.issuerCall(ctx, st, path, body, &r); err != nil {
		return nil, err
	}
	base, pin := t.Base, t.Pin
	if r.Node != nil && r.Node.URL != "" && r.Node.Fingerprint != "" {
		nb, err := s.vouchedBase(ctx, t.Product, st, r.Node.URL)
		if err != nil {
			return nil, err
		}
		fp, err := NormFingerprint(r.Node.Fingerprint)
		if err != nil {
			return nil, &ReachError{fmt.Errorf("%s vouched for a node with an unusable fingerprint: %w", productName(t.Product), err)}
		}
		base, pin = nb, fp
		s.mu.Lock()
		s.learned[t.Product+"-"+t.Node] = learnedNode{base, pin}
		s.mu.Unlock()
	}
	if base == "" || pin == "" {
		return nil, &ReachError{fmt.Errorf("%s did not say which node (and certificate) signs you in, and EasyManager has not pinned this node", productName(t.Product))}
	}
	tp, err := ticketPath(r.URL, base)
	if err != nil {
		return nil, err
	}
	return &ConsoleTicket{Base: base, Pin: pin, Path: tp}, nil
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
