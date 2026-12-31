package fleet

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// coreCallTimeout bounds one call to a core node (a switchover waits for the
// pair's own checks).
const coreCallTimeout = 30 * time.Second

// coreFor is the pinned client of one core node (kept for reuse).
func (s *Service) coreFor(ep endpoint) (*Core, error) {
	key := ep.url + "|" + ep.pin
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.clients[key]; ok {
		return c, nil
	}
	c, err := NewCore(ep.url, ep.pin, s.token, coreCallTimeout)
	if err != nil {
		return nil, err
	}
	s.clients[key] = c
	return c, nil
}

// failsOver is the read rule: another core node is tried after a failed
// connection or a 502, 503 (a standby) or 504 answer.
func failsOver(err error) bool {
	var ce *CoreError
	if errors.As(err, &ce) {
		return ce.Status == http.StatusBadGateway || ce.Status == http.StatusServiceUnavailable || ce.Status == http.StatusGatewayTimeout
	}
	return true
}

// switchFailsOver is the switchover's rule, narrower: the other node is
// asked only when the first certainly did not take the request (a 503, as
// the standby answers, or a connection that was never made).
func switchFailsOver(err error) bool {
	var ce *CoreError
	if errors.As(err, &ce) {
		return ce.Status == http.StatusServiceUnavailable
	}
	if errors.Is(err, ErrFingerprint) {
		return true
	}
	var oe *net.OpError
	return errors.As(err, &oe) && oe.Op == "dial"
}

// try runs fn against the core nodes with a pinned certificate, the one in
// use first, and moves on to the other when failover says the first did
// not serve. It returns the URL of the node that answered.
func (s *Service) try(ctx context.Context, failover func(error) bool, fn func(*Core) error) (string, error) {
	s.mu.Lock()
	a, reading := s.cur, s.reading
	var eps []endpoint
	if a != nil {
		for _, ep := range a.endpoints() {
			if ep.pin == "" {
				continue
			}
			if ep.url == reading {
				eps = append([]endpoint{ep}, eps...)
			} else {
				eps = append(eps, ep)
			}
		}
	}
	s.mu.Unlock()
	if a == nil {
		return "", ErrNotAdopted
	}
	var last error
	for _, ep := range eps {
		c, err := s.coreFor(ep)
		if err != nil {
			last = err
			continue
		}
		err = fn(c)
		if err == nil {
			s.mu.Lock()
			if s.cur == a {
				s.reading = ep.url
			}
			s.mu.Unlock()
			return ep.url, nil
		}
		last = err
		if !failover(err) || ctx.Err() != nil {
			return ep.url, err
		}
	}
	return "", last
}

// activeCoreURL is the endpoint of the core pair's active node in m, when
// it is a pinned one.
func activeEndpoint(a *adoption, m *cluster.Model) (endpoint, bool) {
	for _, p := range m.Pairs {
		if p.Kind != cluster.KindCore || p.Active == "" {
			continue
		}
		for _, n := range p.Nodes {
			if n.ID != p.Active || n.Management == "" {
				continue
			}
			for _, ep := range a.endpoints() {
				if u, err := url.Parse(ep.url); err == nil && sameHost(u.Hostname(), n.Management) && ep.pin != "" {
					return ep, true
				}
			}
		}
	}
	return endpoint{}, false
}

// preferActive points reads and switchovers at the core pair's active node
// when it is a pinned one other than the node in use; true when it moved.
func (s *Service) preferActive(m *cluster.Model) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil {
		return false
	}
	ep, ok := activeEndpoint(s.cur, m)
	if !ok || ep.url == s.reading {
		return false
	}
	s.reading = ep.url
	return true
}

// readStatuses reads each pinned core node's HA status (its alerts), best
// effort: a node that does not answer is simply not in the result.
func (s *Service) readStatuses(ctx context.Context, a *adoption) map[string]*HAStatus {
	out := map[string]*HAStatus{}
	s.mu.Lock()
	eps := a.endpoints()
	s.mu.Unlock()
	for _, ep := range eps {
		if ep.pin == "" || ctx.Err() != nil {
			continue
		}
		c, err := s.coreFor(ep)
		if err != nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
		st, err := c.Status(cctx)
		cancel()
		if err == nil {
			out[ep.url] = st
		}
	}
	return out
}

// coreAccessLocked describes the core's nodes for the view (mu held).
func (s *Service) coreAccessLocked(pairs []Pair) CoreAccess {
	out := CoreAccess{Nodes: []CoreEndpoint{}}
	var core *Pair
	for i := range pairs {
		if pairs[i].Kind == cluster.KindCore {
			core = &pairs[i]
		}
	}
	for i, ep := range s.cur.endpoints() {
		e := CoreEndpoint{URL: ep.url, Adopted: i == 0, Pinned: ep.pin != "", Fingerprint: ep.pin, Reading: ep.url == s.reading}
		if u, err := url.Parse(ep.url); err == nil && core != nil {
			for _, n := range core.Nodes {
				if sameHost(u.Hostname(), n.Management) {
					e.Letter, e.Hostname, e.Role = n.Letter, n.Hostname, n.Role
				}
			}
		}
		if e.Reading {
			out.Reading = e.Letter
		}
		if !e.Pinned {
			out.Waiting = true
		}
		out.Nodes = append(out.Nodes, e)
	}
	return out
}

// SwitchOutcome is a switchover the core answered.
type SwitchOutcome struct {
	Accepted bool
	Reason   string
	// Via is the core node the request went through (its API URL).
	Via string
}

// Switchover asks the core to make a node of a pair active. It is sent
// once: another core node is asked only when the first answered 503 (a
// standby) or could not be reached at all, so a request is never repeated.
func (s *Service) Switchover(ctx context.Context, pair, node string) (*SwitchOutcome, error) {
	if !validKind(pair) {
		return nil, &InputError{"the pair is core, ims, epdg, dns or agw"}
	}
	if node != "a" && node != "b" {
		return nil, &InputError{"the node is a or b"}
	}
	if pair == cluster.KindEPDG {
		// A claimed ePDG switches over through its own API; one EasyManager does not hold goes through the core.
		if out, handled, err := s.epdgSwitchover(ctx, node); handled {
			return out, err
		}
	}
	if pair == cluster.KindAGW {
		// EasyManager owns the Wi-Fi gateway: it switches the pair through the nodes' own API, never through the core.
		if out, handled, err := s.agwSwitchover(ctx, node); handled {
			return out, err
		}
	}
	if pair == cluster.KindDNS {
		// EasyManager owns EasyDNS: it switches the pair itself with its owner token, never through the core.
		if out, handled, err := s.dnsSwitchover(ctx, node); handled {
			return out, err
		}
	}
	var r *SwitchResult
	cctx, cancel := context.WithTimeout(ctx, coreCallTimeout)
	defer cancel()
	via, err := s.try(cctx, switchFailsOver, func(c *Core) error {
		var e error
		r, e = c.Switchover(cctx, pair, node)
		return e
	})
	if err != nil {
		var ce *CoreError
		if errors.Is(err, ErrNotAdopted) || errors.As(err, &ce) {
			return &SwitchOutcome{Via: via}, err
		}
		if errors.Is(err, ErrFingerprint) {
			return &SwitchOutcome{Via: via}, ErrPinChanged
		}
		return &SwitchOutcome{Via: via}, &ReachError{err}
	}
	if r.Accepted {
		s.mu.Lock()
		s.fastUntil = s.o.Now().Add(followWindow)
		s.mu.Unlock()
		s.PollSoon()
	}
	return &SwitchOutcome{Accepted: r.Accepted, Reason: r.Reason, Via: via}, nil
}

// otherEndpoint is the not-yet-pinned core node a confirmation is for
// (letter a or b), with its API URL.
func (s *Service) otherEndpoint(ctx context.Context, letter string) (*adoption, string, error) {
	v, err := s.View(ctx)
	if err != nil {
		return nil, "", err
	}
	if !v.Adopted {
		return nil, "", ErrNotAdopted
	}
	s.mu.Lock()
	a := s.cur
	var alt string
	if a != nil {
		alt = a.altURL
	}
	s.mu.Unlock()
	if alt == "" {
		return nil, "", &InputError{"the cluster view does not name a second core node (a single core, or the adopted address is not a node's own)"}
	}
	for _, e := range v.Core.Nodes {
		if e.URL == alt && e.Letter != "" && e.Letter != strings.ToLower(letter) {
			return nil, "", &InputError{"core node " + strings.ToUpper(letter) + " is not the one to confirm: the other core node is " + strings.ToUpper(e.Letter)}
		}
	}
	return a, alt, nil
}

// ProbeOther makes a TLS handshake with the core's other node and returns
// its certificate (nothing else is sent: the token stays here).
func (s *Service) ProbeOther(ctx context.Context, letter string) (string, *Certificate, error) {
	_, alt, err := s.otherEndpoint(ctx, letter)
	if err != nil {
		return "", nil, err
	}
	c, err := Probe(ctx, alt, s.o.Timeout)
	if err != nil {
		return alt, nil, &ReachError{err}
	}
	return alt, c, nil
}

// PinOther pins the confirmed certificate of the core's other node. The
// node must still present it.
func (s *Service) PinOther(ctx context.Context, letter, fingerprint string) (string, error) {
	fp, err := NormFingerprint(fingerprint)
	if err != nil {
		return "", &InputError{"the confirmed fingerprint: " + err.Error()}
	}
	a, alt, err := s.otherEndpoint(ctx, letter)
	if err != nil {
		return "", err
	}
	cert, err := Probe(ctx, alt, s.o.Timeout)
	if err != nil {
		return alt, &ReachError{err}
	}
	if cert.Fingerprint != fp {
		return alt, ErrPinChanged
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if _, err := s.o.DB.ExecContext(ctx, `UPDATE clusters SET core_alt_pin = ? WHERE id = ? AND core_alt_url = ?`, fp, a.clusterID, alt); err != nil {
		return alt, err
	}
	s.mu.Lock()
	if s.cur == a && a.altURL == alt {
		a.altPin = fp
	}
	s.mu.Unlock()
	s.PollSoon()
	return alt, nil
}

// managerHealth fills EasyManager's own node: uptime, its database and the
// last read of the core.
func (s *Service) managerHealth(ctx context.Context, m Manager, live Live) Manager {
	if !m.StartedAt.IsZero() {
		m.UptimeSeconds = int64(s.o.Now().Sub(m.StartedAt).Seconds())
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	m.DBOK = s.o.DB.PingContext(pctx) == nil
	m.LastPollOK, m.LastPollAt = live.OK, live.PolledAt
	return m
}

// dnsSwitchover makes node (a or b) the active EasyDNS node with EasyManager's own owner token (POST
// /ha/cluster/switchover on the active EasyDNS node, with EasyManager named as the origin so EasyDNS audits it).
// handled is false when EasyManager does not own EasyDNS: the core, which does, is asked instead.
func (s *Service) dnsSwitchover(ctx context.Context, node string) (out *SwitchOutcome, handled bool, err error) {
	s.mu.Lock()
	st := s.owners[cluster.KindDNS]
	var tok string
	if st != nil {
		tok = st.token
	}
	s.mu.Unlock()
	if st == nil {
		return nil, false, nil
	}
	v, err := s.View(ctx)
	if err != nil {
		return nil, true, err
	}
	var pair *Pair
	for i := range v.Pairs {
		if v.Pairs[i].Kind == cluster.KindDNS && len(v.Pairs[i].Nodes) > 0 {
			pair = &v.Pairs[i]
		}
	}
	active := "a"
	if pair != nil && pair.Active != "" {
		active = pair.Active
	}
	if pair != nil && !pair.Paired && len(pair.Nodes) == 1 {
		return &SwitchOutcome{Accepted: false, Reason: "EasyDNS is a single node: there is nothing to switch to", Via: "EasyDNS"}, true, nil
	}
	if active == node {
		return &SwitchOutcome{Accepted: true, Reason: "node " + node + " is the active EasyDNS node already", Via: "EasyDNS node " + active}, true, nil
	}
	origin := map[string]string{"product": "EasyManager", "host": v.Manager.Hostname, "user": "EasyManager"}
	other := map[string]string{"a": "b", "b": "a"}[active]
	var lastErr error
	for _, letter := range []string{active, other} {
		t, terr := s.ConsoleTarget(ctx, "dns-"+letter)
		if terr != nil {
			return nil, true, terr
		}
		if !t.Known || t.Base == "" || t.Pin == "" {
			lastErr = &ReachError{errors.New("the address and certificate of EasyDNS node " + strings.ToUpper(letter) + " are not known yet")}
			continue
		}
		cl, cerr := NewCore(t.Base, t.Pin, tok, coreCallTimeout)
		if cerr != nil {
			lastErr = &ReachError{cerr}
			continue
		}
		var r SwitchResult
		cctx, cancel := context.WithTimeout(ctx, coreCallTimeout)
		e := cl.do(cctx, http.MethodPost, PathSwitchover, map[string]any{"pair": cluster.KindDNS, "node": node, "origin": origin}, &r, 1<<20, "the owner token")
		cancel()
		var ce *CoreError
		switch {
		case e == nil:
			if r.Accepted {
				s.mu.Lock()
				s.fastUntil = s.o.Now().Add(followWindow)
				s.mu.Unlock()
				s.PollSoon()
			}
			return &SwitchOutcome{Accepted: r.Accepted, Reason: r.Reason, Via: "EasyDNS node " + letter}, true, nil
		case errors.As(e, &ce) && ce.Status == http.StatusServiceUnavailable:
			// a standby serves no signed-in API: the other node is the active one
			lastErr = e
			continue
		case errors.As(e, &ce):
			return &SwitchOutcome{Via: "EasyDNS node " + letter}, true, e
		case errors.Is(e, ErrFingerprint):
			return &SwitchOutcome{Via: "EasyDNS node " + letter}, true, ErrPinChanged
		default:
			lastErr = &ReachError{e}
		}
	}
	return &SwitchOutcome{Via: "EasyDNS"}, true, lastErr
}
