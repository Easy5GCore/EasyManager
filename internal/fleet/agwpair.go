package fleet

// The Wi-Fi gateway pair as one EasyManager job, made the way an operator makes it: the canonical join-code pairing of
// the core, IMS and DNS nodes, through the nodes' own API (not the ePDG kit's pair order, epdgbootstrap.go).
//
//	node B makes a one-time join code (POST /ha/pairing/offer); node A greets B over HTTPS pinned to B's confirmed
//	fingerprint, runs the pre-checks and the dry run (POST /ha/pairing/session); on the confirmation
//	(POST /ha/pairing/session/confirm) node A adopts, seals the pair bundle and B joins as the standby.
//
// The join code is held in memory only, between the offer and the session: never in the job, a log or an error.
// A run that finds the pairing half done picks it up: a running session is followed, a failed one on an adopted node A
// is retried, and a pair that is made already succeeds.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

const (
	agwPairingPath  = "/api/v1/ha/pairing"
	agwOfferPath    = agwPairingPath + "/offer"
	agwSessionPath  = agwPairingPath + "/session"
	agwConfirmPath  = agwSessionPath + "/confirm"
	agwRetryPath    = agwSessionPath + "/retry"
	agwProgressPath = agwPairingPath + "/progress"
	// The controller's status (a standby serves it too); /api/v1/ha is the gateway API's own view, the fallback.
	agwHAStatusPath = "/api/v1/ha/status"
	agwHAPath       = "/api/v1/ha"
)

// AgwPairAPI is what the pairing needs: the nodes' management APIs, each with its own owner token.
type AgwPairAPI interface {
	agwCalls
	AgwCallTimeout(ctx context.Context, letter, method, path string, in, out any, timeout time.Duration) error
}

// AgwPair is one pairing: node a becomes the active node, node b its standby.
type AgwPair struct {
	API   AgwPairAPI
	Clock Clock
	// A and B are what each node's site file does not have: Loopback and LinkIP (UpstreamRID and WGPort are not read).
	A, B EpdgBootstrapNode
	// UpstreamRID is the pair's upstream router (OSPF router ID).
	UpstreamRID string
	Log         *slog.Logger

	Poll time.Duration
	// SessionTimeout: node A answers the session only after the greeting, the pre-checks and the dry run.
	SessionTimeout time.Duration
	// JoinTimeout: from the confirmation to node B being a standby that can take over.
	JoinTimeout time.Duration

	paired    bool // the pair is made already: nothing to start
	following bool // a session runs (or ended well) already: only wait for it
	retry     bool // node A is adopted and its session failed: resume it

	own, peer         agwHAIdentity
	code, fingerprint string
}

// NewAgwPair has the production timings.
func NewAgwPair(api AgwPairAPI, req EpdgBootstrapRequest) *AgwPair {
	return &AgwPair{API: api, Clock: realClock{}, A: req.A, B: req.B, UpstreamRID: req.A.UpstreamRID,
		Poll: 3 * time.Second, SessionTimeout: 10 * time.Minute, JoinTimeout: time.Hour}
}

// checkAgwPairRequest is the ePDG request's address checks, plus: a pair has one upstream router.
func checkAgwPairRequest(r EpdgBootstrapRequest) error {
	if err := checkBootstrapRequest(r); err != nil {
		return err
	}
	if r.A.UpstreamRID != r.B.UpstreamRID {
		return errors.New("a gateway pair has one upstream router: give both nodes the same upstream_rid")
	}
	return nil
}

// ---- the nodes' JSON (the shapes of the IMS's agentapi, as far as EasyManager reads or writes them)

type agwHAIdentity struct {
	ID           string `json:"id"`
	Hostname     string `json:"hostname"`
	Management   string `json:"management"`
	Transit      string `json:"transit"`
	Loopback     string `json:"loopback"`
	Link         string `json:"link"`
	WireGuardKey string `json:"wireguard_public_key,omitempty"`
}

type agwHAOffer struct {
	ID          string    `json:"id"`
	State       string    `json:"state"`
	Code        string    `json:"code,omitempty"`
	Fingerprint string    `json:"fingerprint"`
	Expires     time.Time `json:"expires"`
}

type agwHAPairStart struct {
	Mode        string        `json:"mode"`
	PeerAddress string        `json:"peer_address"`
	Fingerprint string        `json:"fingerprint"`
	Code        string        `json:"code"`
	UpstreamRID string        `json:"upstream_rid"`
	Own         agwHAIdentity `json:"own"`
	Peer        agwHAIdentity `json:"peer"`
}

type agwHACheck struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Warning bool   `json:"warning,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

type agwHAProgress struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	Steps []struct {
		Name  string `json:"name"`
		State string `json:"state"`
	} `json:"steps"`
}

type agwHASession struct {
	Phase       string       `json:"phase"`
	Stage       string       `json:"stage,omitempty"`
	PeerAddress string       `json:"peer_address"`
	Checks      []agwHACheck `json:"checks"`
	Error       string       `json:"error,omitempty"`
}

type agwHAPairing struct {
	Session *agwHASession `json:"session,omitempty"`
}

// agwPairState is GET /ha/status (or GET /ha, which has the role at the top).
type agwPairState struct {
	Paired bool   `json:"paired"`
	Stale  bool   `json:"stale"`
	Role   string `json:"role"`
	Status struct {
		Role        string `json:"role"`
		Eligible    *bool  `json:"eligible"`
		NotEligible string `json:"not_eligible"`
		Peer        struct {
			Role       string `json:"role"`
			Management string `json:"management"`
			Eligible   *bool  `json:"eligible"`
		} `json:"peer"`
	} `json:"status"`
}

func (s *agwPairState) role() string { return firstNonEmpty(s.Status.Role, s.Role) }

func isTrue(b *bool) bool { return b != nil && *b }

// ---- calls

func (p *AgwPair) call(ctx context.Context, n, method, path string, in, out any) error {
	return p.API.AgwCall(ctx, n, method, path, in, out)
}

func (p *AgwPair) state(ctx context.Context, n string) (*agwPairState, error) {
	var s agwPairState
	first := p.call(ctx, n, http.MethodGet, agwHAStatusPath, nil, &s)
	if first == nil {
		return &s, nil
	}
	s = agwPairState{}
	if err := p.call(ctx, n, http.MethodGet, agwHAPath, nil, &s); err != nil {
		return nil, first
	}
	return &s, nil
}

func (p *AgwPair) pairing(ctx context.Context, n string) (*agwHAPairing, error) {
	var v agwHAPairing
	if err := p.call(ctx, n, http.MethodGet, agwPairingPath, nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func (p *AgwPair) settings(ctx context.Context, n string) (*settingsView, error) {
	var v settingsView
	if err := p.call(ctx, n, http.MethodGet, "/api/v1/settings", nil, &v); err != nil {
		return nil, fmt.Errorf("node %s: its settings cannot be read: %w", up(n), err)
	}
	return &v, nil
}

func (p *AgwPair) debug(msg string, args ...any) {
	l := p.Log
	if l == nil {
		l = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	l.Debug("agw pairing: "+msg, args...)
}

// scrub keeps the join code out of a node's error text.
func (p *AgwPair) scrub(err error) error {
	if err == nil || p.code == "" || !strings.Contains(err.Error(), p.code) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), p.code, "[join code]"))
}

// ---- steps

// Steps are the job's steps: the check, the canonical happy path, the wait.
func (p *AgwPair) Steps() []jobs.Step {
	st := func(name string, f func(context.Context, func(string)) error) jobs.Step {
		return jobs.Step{Name: name, Do: func(sc *jobs.StepContext) error { return f(sc, sc.Detail) }}
	}
	return []jobs.Step{
		st("Check both nodes", p.preflight),
		st("Make a join code on node B", p.offer),
		st("Check the pairing from node A", p.session),
		st("Run the pairing", p.confirm),
		st("Wait for node A to be active and node B its standby", p.wait),
	}
}

func (p *AgwPair) preflight(ctx context.Context, detail func(string)) error {
	p.paired, p.following, p.retry, p.code, p.fingerprint = false, false, false, "", ""
	if len(p.API.AgwOwnedNodes()) != 2 {
		return errors.New("EasyManager must own both Wi-Fi gateway nodes: claim each single node on Adopt and Own (node A and node B) first")
	}
	a, err := p.state(ctx, "a")
	if err != nil {
		return fmt.Errorf("node A cannot be read, so nothing was changed: %w", err)
	}
	var sess *agwHASession
	if v, err := p.pairing(ctx, "a"); err == nil {
		sess = v.Session
	} else if !a.Paired {
		return fmt.Errorf("node A's pairing state cannot be read, so nothing was changed: %w", err)
	}
	if sess != nil && sess.Phase == "running" {
		p.following = true
		detail("A pairing with " + sess.PeerAddress + " runs on node A already: following it")
		return nil
	}
	b, err := p.state(ctx, "b")
	failed := a.Paired && sess != nil && sess.Phase == "failed"
	// A join can fail after node B has its identity: both say paired, so the session decides unless B can take over.
	if failed && (err != nil || !b.Paired || !isTrue(b.Status.Eligible)) {
		p.retry = true
		detail("Node A is adopted and the last pairing failed: it is resumed")
		return nil
	}
	if err != nil {
		return fmt.Errorf("node B cannot be read, so nothing was changed: %w", err)
	}
	switch {
	case a.Paired && b.Paired:
		if v, err := p.settings(ctx, "b"); err == nil {
			if m, seen := v.Values["MGMT_IP"], a.Status.Peer.Management; m != "" && seen != "" && m != seen {
				return fmt.Errorf("both nodes are paired, but not with each other: node A's peer is %s, node B is %s", seen, m)
			}
		}
		p.paired = true
		detail(fmt.Sprintf("The nodes are a pair already (node A %s, node B %s)", orUnknown(a.role()), orUnknown(b.role())))
		return nil
	case b.Paired:
		return errors.New("node B is part of a pair that node A is not in: leave that pair first")
	case a.Paired:
		switch {
		case sess != nil && sess.Phase == "done":
			p.following = true
			detail("Node A's pairing is done: waiting for node B")
		default:
			return errors.New("node A is part of a pair that node B is not in, and holds no pairing to resume: leave the pair on node A, or replace its peer on node A's High Availability page")
		}
		return nil
	}
	return p.identities(ctx, detail)
}

// identities reads both site files for what the session records of each node.
func (p *AgwPair) identities(ctx context.Context, detail func(string)) error {
	site := map[string]map[string]string{}
	for _, n := range []string{"a", "b"} {
		v, err := p.settings(ctx, n)
		if err != nil {
			return err
		}
		if v.PendingConfirm != nil {
			return fmt.Errorf("node %s waits for a network confirm: confirm or revert it first", up(n))
		}
		for _, k := range AgwProfile.MustHave {
			if v.Values[k] == "" {
				return fmt.Errorf("node %s has no %s in its settings: set it on the %s first", up(n), k, AgwProfile.SettingsPage)
			}
		}
		site[n] = v.Values
	}
	for _, k := range AgwProfile.StackKeys {
		if a, b := site["a"][k], site["b"][k]; a != b {
			// RADIUS_SECRET is one of the keys: the values are not shown.
			return fmt.Errorf("the two nodes differ in %s: a pair shares one gateway, set it the same on both first", k)
		}
	}
	for _, k := range []string{"NODE_NAME", "MGMT_IP", "TRANSIT_IP"} {
		if site["a"][k] == site["b"][k] {
			return fmt.Errorf("both nodes have the same %s (%s): they must differ", k, site["a"][k])
		}
	}
	id := func(n string, v EpdgBootstrapNode) agwHAIdentity {
		return agwHAIdentity{ID: n, Hostname: site[n]["NODE_NAME"], Management: site[n]["MGMT_IP"], Transit: site[n]["TRANSIT_IP"], Loopback: v.Loopback, Link: v.LinkIP}
	}
	p.own, p.peer = id("a", p.A), id("b", p.B)
	detail(fmt.Sprintf("Node A: %s (%s), node B: %s (%s). Both are single nodes; the pair link is %s and %s", p.own.Hostname, p.own.Management, p.peer.Hostname, p.peer.Management, p.own.Link, p.peer.Link))
	return nil
}

func (p *AgwPair) resuming() bool { return p.paired || p.following || p.retry }

func (p *AgwPair) offer(ctx context.Context, detail func(string)) error {
	if p.resuming() {
		detail("Not needed: the pairing is made or under way")
		return nil
	}
	var o agwHAOffer
	if err := p.call(ctx, "b", http.MethodPost, agwOfferPath, nil, &o); err != nil {
		return fmt.Errorf("node B cannot make a join code: %w", err)
	}
	if o.Code == "" || o.Fingerprint == "" {
		return errors.New("node B answered the join code request without a code or a certificate fingerprint")
	}
	p.code, p.fingerprint = o.Code, o.Fingerprint
	p.debug("node b made a join code", "management", p.peer.Management, "fingerprint", o.Fingerprint, "expires", o.Expires)
	detail("Node B made a one-time join code; its certificate fingerprint goes to node A")
	return nil
}

func (p *AgwPair) session(ctx context.Context, detail func(string)) error {
	if p.resuming() {
		detail("Not needed: the pairing is made or under way")
		return nil
	}
	if p.code == "" {
		return errors.New("there is no join code: run the pairing again")
	}
	req := agwHAPairStart{Mode: "pair", PeerAddress: p.peer.Management, Fingerprint: p.fingerprint, Code: p.code, UpstreamRID: p.UpstreamRID, Own: p.own, Peer: p.peer}
	var s agwHASession
	err := p.scrub(p.API.AgwCallTimeout(ctx, "a", http.MethodPost, agwSessionPath, req, &s, p.SessionTimeout))
	p.code = ""
	if err != nil {
		return fmt.Errorf("node A could not check the pairing: %w", err)
	}
	var failed []string
	for _, c := range s.Checks {
		switch {
		case c.OK:
		case c.Warning:
			detail("Warning: " + c.Name + ": " + c.Detail)
		default:
			failed = append(failed, c.Name+": "+c.Detail)
		}
	}
	if len(failed) > 0 {
		// forget the session: it holds the code and cannot be confirmed
		_ = p.call(ctx, "a", http.MethodDelete, agwSessionPath, nil, nil)
		return fmt.Errorf("the pairing's pre-checks failed, nothing was changed: %s", strings.Join(failed, "; "))
	}
	if s.Phase != "checked" {
		return fmt.Errorf("node A's pairing session is %q, not checked: %s", s.Phase, s.Error)
	}
	detail(fmt.Sprintf("Node A greeted node B; %d checks and the dry run pass", len(s.Checks)))
	return nil
}

func (p *AgwPair) confirm(ctx context.Context, detail func(string)) error {
	if p.paired || p.following {
		detail("Not needed: the pairing is made or under way")
		return nil
	}
	path := agwConfirmPath
	if p.retry {
		path = agwRetryPath
	}
	var s agwHASession
	if err := p.call(ctx, "a", http.MethodPost, path, nil, &s); err != nil {
		return fmt.Errorf("node A did not start the pairing: %w", err)
	}
	detail("The pairing runs on node A")
	return nil
}

// wait polls both nodes until the pair is in place. Calls that fail are tried again: the nodes' APIs restart while
// node A adopts and node B joins.
func (p *AgwPair) wait(ctx context.Context, detail func(string)) error {
	u := &EpdgUpgrade{Clock: p.Clock, Poll: p.Poll}
	last := ""
	say := func(s string) {
		if s != "" && s != last {
			last = s
			detail(s)
		}
	}
	var done string
	err := u.until(ctx, p.JoinTimeout, func() error {
		// node A's session says how the pairing goes (a standby does not serve it)
		if v, err := p.pairing(ctx, "a"); err == nil && v.Session != nil && !p.paired {
			s := v.Session
			switch s.Phase {
			case "failed", "cancelled":
				return &stopError{fmt.Errorf("the pairing %s on node A at %q: %s (fix the cause and run it again)", s.Phase, s.Stage, s.Error)}
			case "running":
				var j agwHAProgress
				step := ""
				if p.call(ctx, "b", http.MethodGet, agwProgressPath, nil, &j) == nil {
					for _, x := range j.Steps {
						if x.State == "running" {
							step = "; node B: " + x.Name
						}
					}
				}
				say("Pairing: " + s.Stage + step)
				return errors.New("the pairing is running (" + s.Stage + ")")
			}
		}
		a, err := p.state(ctx, "a")
		if err != nil {
			return fmt.Errorf("node A: %w", err)
		}
		b, berr := p.state(ctx, "b")
		if berr != nil {
			// what node A hears of its peer stands in
			b = &agwPairState{Paired: a.Paired, Role: a.Status.Peer.Role}
			b.Status.Eligible = a.Status.Peer.Eligible
		}
		if !a.Paired || !b.Paired || a.Stale || b.Stale {
			return fmt.Errorf("the pair is not in place yet (node A paired: %t, node B paired: %t)", a.Paired, b.Paired)
		}
		act, sby, actName, sbyName := a, b, "A", "B"
		if p.paired && a.role() == "standby" {
			act, sby, actName, sbyName = b, a, "B", "A" // switched over since it was made
		}
		if act.role() != "active" {
			return fmt.Errorf("node %s is %q, not active", actName, act.role())
		}
		if sby.role() != "standby" {
			return fmt.Errorf("node %s is %q, not standby", sbyName, sby.role())
		}
		if !isTrue(sby.Status.Eligible) && !isTrue(act.Status.Peer.Eligible) {
			return fmt.Errorf("node %s cannot take over yet %s", sbyName, sby.Status.NotEligible)
		}
		done = fmt.Sprintf("Node %s is active; node %s is its standby and can take over", actName, sbyName)
		return nil
	})
	var stop *stopError
	if errors.As(err, &stop) {
		return stop.err
	}
	if err != nil {
		return fmt.Errorf("the pair did not come up: %w", err)
	}
	detail(done)
	return nil
}
