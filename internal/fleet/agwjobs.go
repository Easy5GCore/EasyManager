package fleet

// The Wi-Fi gateway's jobs: the pair bootstrap, the kit upgrade by ref (and its rollback). The gateway kit's
// management API has the ePDG kit's HA and upgrade calls (EasyCore-HA's kit API, the same jobs list), so the jobs reuse
// the ePDG's code through agwKit, which speaks to the gateway nodes in the ePDG caller's terms.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// AgwKitRepo is the repository a gateway node fetches its kit from; AgwLatestURL is where its newest main commit is
// read (a test replaces it).
const AgwKitRepo = "github.com/Easy5GCore/EasyAGW"

var AgwLatestURL = "https://api.github.com/repos/Easy5GCore/EasyAGW/commits/main"

// ErrAgwJobRunning: one gateway job (pair, upgrade, rollback, setup) runs at a time.
var ErrAgwJobRunning = errors.New("a Wi-Fi gateway job is running already: wait for it to finish")

// agwKit drives the gateway nodes through the ePDG job code (EpdgCaller, EpdgBootstrapAPI).
type agwKit struct{ s agwCalls }

// agwCalls is what agwKit needs (the Service; a fake in tests).
type agwCalls interface {
	AgwCall(ctx context.Context, letter, method, path string, in, out any) error
	AgwOwnedNodes() []string
}

func (k agwKit) EpdgCall(ctx context.Context, letter, method, path string, in, out any) error {
	err := k.s.AgwCall(ctx, letter, method, path, in, out)
	var ae *AgwError
	if errors.As(err, &ae) {
		return &EpdgError{Status: ae.Status, Code: ae.Code, Detail: ae.Detail}
	}
	return err
}

func (k agwKit) EpdgOwnedNodes() []string { return k.s.AgwOwnedNodes() }

// PutEpdgSwitchoverKey is never called for the gateway (AgwProfile.HandKey is false: EasyManager switches it itself).
func (k agwKit) PutEpdgSwitchoverKey(context.Context, string) error { return nil }

// AgwProfile is the gateway kit's bootstrap profile.
var AgwProfile = BootProfile{
	Name: "Wi-Fi gateway", SettingsPage: "Wi-Fi Gateway Site Settings page",
	StackKeys: []string{"TWAG_IP", "AAA_IP", "PGW_GTPC_IP", "PGW_GTPU_IP", "MCC", "MNC", "DEFAULT_APN", "ACCESS_MODE", "RADIUS_SECRET", "AP_SUBNETS"},
	MustHave:  []string{"NODE_NAME", "MGMT_IP", "TRANSIT_IF", "TRANSIT_IP", "TRANSIT_GW", "TWAG_IP", "AAA_IP", "PGW_GTPC_IP", "MCC", "MNC"},
	Unit:      "easyagw.service",
}

// agwJobRunning is the id of a gateway job that has not ended (0: none).
func (s *Service) agwJobRunning(ctx context.Context) uint64 {
	s.upgradeMu.Lock()
	ids := []uint64{s.agwBootJob, s.agwUpgradeJob, s.agwSetupJob}
	s.upgradeMu.Unlock()
	if s.o.Jobs == nil {
		return 0
	}
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if j, err := s.o.Jobs.Get(ctx, id); err == nil && j.FinishedAt == nil {
			return id
		}
	}
	return 0
}

// ---- pair bootstrap

// AgwBootstrapView reads both gateway nodes and says whether the pair can be built now.
func (s *Service) AgwBootstrapView(ctx context.Context) *EpdgBootstrapView {
	v := &EpdgBootstrapView{Nodes: []EpdgBootstrapNodeView{}}
	owned := s.AgwOwnedNodes()
	b := &EpdgBootstrap{API: agwKit{s}, Prof: &AgwProfile}
	for _, n := range owned {
		nv := EpdgBootstrapNodeView{Node: n}
		if h, err := b.haView(ctx, n); err != nil {
			nv.Error = err.Error()
		} else {
			nv.Paired, nv.Role = h.Paired, h.Status.Role
		}
		if sv, err := b.settings(ctx, n); err == nil {
			nv.Name, nv.Management, nv.Transit, nv.Loopback = sv.Values["NODE_NAME"], sv.Values["MGMT_IP"], sv.Values["TRANSIT_IP"], sv.Values["NODE_LOOPBACK"]
		} else if nv.Error == "" {
			nv.Error = err.Error()
		}
		v.Nodes = append(v.Nodes, nv)
	}
	v.RunningJob = s.agwJobRunning(ctx)
	switch {
	case len(owned) != 2:
		v.Why = "EasyManager must own both Wi-Fi gateway nodes, each claimed as a single node (A and B), to pair them."
	case v.RunningJob != 0:
		v.Why = "A Wi-Fi gateway job is running."
	default:
		v.Can = true
		for _, n := range v.Nodes {
			switch {
			case n.Error != "":
				v.Can, v.Why = false, "Node "+up(n.Node)+" cannot be read: "+n.Error
			case n.Paired:
				v.Can, v.Why = false, "Node "+up(n.Node)+" is part of a pair already."
			}
		}
	}
	return v
}

// StartAgwBootstrap starts the gateway pair bootstrap job.
func (s *Service) StartAgwBootstrap(ctx context.Context, in EpdgBootstrapRequest) (uint64, error) {
	if err := checkBootstrapRequest(in); err != nil {
		return 0, &InputError{err.Error()}
	}
	if len(s.AgwOwnedNodes()) != 2 {
		return 0, &InputError{"EasyManager must own both Wi-Fi gateway nodes to pair them: claim each single node on Adopt and Own (as node A and node B)"}
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.agwJobRunning(ctx) != 0 {
		return 0, ErrAgwJobRunning
	}
	in.NoCore = true
	b := NewEpdgBootstrap(agwKit{s}, in)
	b.Prof = &AgwProfile
	id, err := s.o.Jobs.Start(ctx, jobs.Spec{
		Kind: "agw.bootstrap", Title: "Pair the two Wi-Fi gateway nodes", CreatedBy: in.By, Trigger: "Wi-Fi Gateway High Availability page",
		Input: map[string]any{"a": in.A, "b": in.B}, Steps: b.Steps(),
		Result: func(*jobs.StepContext) any { s.agwSites.forget(); return map[string]any{"paired": true} },
	})
	if err != nil {
		return 0, err
	}
	s.upgradeMu.Lock()
	s.agwBootJob = id
	s.upgradeMu.Unlock()
	return id, nil
}

// ---- upgrade and rollback

// AgwUpgradeView is what the gateway's Upgrade page shows before it asks.
type AgwUpgradeView struct {
	Nodes       []AgwNodeKit `json:"nodes"`
	Latest      string       `json:"latest"`
	LatestError string       `json:"latest_error,omitempty"`
	Repo        string       `json:"repo"`
	UpToDate    bool         `json:"up_to_date"`
	Single      bool         `json:"single" doc:"One gateway node: the upgrade runs in place and Wi-Fi access stops while the daemon restarts"`
	Sessions    int          `json:"sessions" doc:"Wi-Fi sessions on the serving node now"`
	RunningJob  uint64       `json:"running_job,omitempty"`
}

// AgwNodeKit is one node's kit as the upgrade sees it.
type AgwNodeKit struct {
	Node             string `json:"node"`
	Role             string `json:"role,omitempty"`
	Commit           string `json:"commit,omitempty"`
	Describe         string `json:"describe,omitempty"`
	Dirty            bool   `json:"dirty,omitempty"`
	Previous         string `json:"previous,omitempty" doc:"The commit a rollback returns to"`
	RollbackPossible bool   `json:"rollback_possible"`
	Error            string `json:"error,omitempty"`
}

// agwUpgradeState is the node's GET /api/v1/upgrade.
type agwUpgradeState struct {
	Installed        map[string]any `json:"installed"`
	Previous         map[string]any `json:"previous"`
	RollbackPossible bool           `json:"rollback_possible"`
}

func commitOf(m map[string]any) string {
	if m == nil {
		return ""
	}
	for _, k := range []string{"commit", "kit_commit", "sha"} {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// AgwUpgradeView reads both nodes' kits and the newest commit of the kit's main branch.
func (s *Service) AgwUpgradeView(ctx context.Context) *AgwUpgradeView {
	v := &AgwUpgradeView{Repo: AgwKitRepo, Nodes: []AgwNodeKit{}}
	for _, n := range s.AgwOwnedNodes() {
		nk := AgwNodeKit{Node: n}
		var st agwStatus
		if err := s.AgwCall(ctx, n, http.MethodGet, "/api/v1/status", nil, &st); err != nil {
			nk.Error = err.Error()
		} else {
			nk.Commit, nk.Describe, nk.Dirty = st.Kit.Commit, st.Kit.Describe, st.Kit.Dirty
			var h agwHA
			if s.AgwCall(ctx, n, http.MethodGet, "/api/v1/ha", nil, &h) == nil {
				nk.Role = h.role()
			}
			if nk.Role == "" {
				nk.Role = st.Role
			}
			if st.Twag != nil && (nk.Role == "active" || nk.Role == "single" || nk.Role == "") {
				v.Sessions = st.Twag.Sessions.Total
			}
			var us agwUpgradeState
			if s.AgwCall(ctx, n, http.MethodGet, "/api/v1/upgrade", nil, &us) == nil {
				nk.Previous, nk.RollbackPossible = commitOf(us.Previous), us.RollbackPossible
			}
		}
		v.Nodes = append(v.Nodes, nk)
	}
	latest, err := s.agwLatest.from(AgwLatestURL).get(ctx, s.o.Now())
	v.Latest = latest
	if err != nil {
		v.LatestError = err.Error()
	}
	v.UpToDate = latest != "" && len(v.Nodes) > 0
	for _, n := range v.Nodes {
		v.UpToDate = v.UpToDate && n.Commit == latest
	}
	v.Single = len(v.Nodes) == 1
	v.RunningJob = s.agwJobRunning(ctx)
	return v
}

// from sets the URL the cache reads.
func (c *latestCache) from(url string) *latestCache {
	c.mu.Lock()
	c.url = url
	c.mu.Unlock()
	return c
}

// AgwUpgrade is one gateway upgrade (or rollback) job.
type AgwUpgrade struct {
	API agwCalls
	U   *EpdgUpgrade // the kit's upgrade and wait helpers, through agwKit
	// Switch makes a node active (the Service's agwSwitchover; a fake in tests).
	Switch func(ctx context.Context, node string) (*SwitchOutcome, error)
	// Rollback: return each node to its previous kit instead of upgrading.
	Rollback bool

	first, second string
}

// NewAgwUpgrade has the production timings.
func NewAgwUpgrade(api agwCalls, ref, commit string) *AgwUpgrade {
	u := NewEpdgUpgrade(agwKit{api}, ref, commit)
	return &AgwUpgrade{API: api, U: u}
}

// Steps: the standby node first, then Make Active, then the other node (a single node: in place).
func (a *AgwUpgrade) Steps() []jobs.Step {
	st := func(name string, f func(context.Context, func(string)) error) jobs.Step {
		return jobs.Step{Name: name, Do: func(sc *jobs.StepContext) error { return f(sc, sc.Detail) }}
	}
	verb := "Upgrade"
	if a.Rollback {
		verb = "Roll back"
	}
	out := []jobs.Step{st("Check the nodes", a.preflight)}
	if a.U.Single {
		return append(out,
			st(verb+" the node in place", func(ctx context.Context, d func(string)) error { return a.node(ctx, d, a.first) }),
			st("Check the gateway serves again", a.finalCheck))
	}
	return append(out,
		st(verb+" the standby node first", func(ctx context.Context, d func(string)) error { return a.node(ctx, d, a.first) }),
		st("Make Active: the updated node takes over", a.switchover),
		st(verb+" the other node", func(ctx context.Context, d func(string)) error { return a.node(ctx, d, a.second) }),
		st("Final checks on both nodes", a.finalCheck))
}

func (a *AgwUpgrade) preflight(ctx context.Context, detail func(string)) error {
	owned := a.API.AgwOwnedNodes()
	if len(owned) == 0 {
		return ErrAgwNodeNotOwned
	}
	roles := map[string]string{}
	for _, n := range owned {
		var h agwHA
		if err := a.API.AgwCall(ctx, n, http.MethodGet, "/api/v1/ha", nil, &h); err != nil {
			return fmt.Errorf("node %s cannot be read, so nothing was changed: %w", up(n), err)
		}
		roles[n] = h.role()
		if a.Rollback {
			var us agwUpgradeState
			if err := a.API.AgwCall(ctx, n, http.MethodGet, "/api/v1/upgrade", nil, &us); err != nil {
				return fmt.Errorf("node %s: %w", up(n), err)
			}
			if !us.RollbackPossible {
				return fmt.Errorf("node %s has no previous kit to return to", up(n))
			}
		}
	}
	if a.U.Single || len(owned) == 1 {
		a.U.Single, a.first = true, owned[0]
		detail(fmt.Sprintf("One node (%s): it is updated in place, Wi-Fi access stops while its daemon restarts", up(a.first)))
		return nil
	}
	a.first, a.second = "b", "a"
	if roles["a"] == "standby" || roles["b"] == "active" {
		a.first, a.second = "a", "b"
	}
	detail(fmt.Sprintf("Node %s (%s) first, then node %s (%s) after it takes over", up(a.first), orUnknown(roles[a.first]), up(a.second), orUnknown(roles[a.second])))
	return nil
}

func orUnknown(r string) string {
	if r == "" {
		return "role unknown"
	}
	return r
}

// node upgrades (or rolls back) one node and waits until it answers at the new kit.
func (a *AgwUpgrade) node(ctx context.Context, detail func(string), node string) error {
	if !a.Rollback {
		return a.U.upgradeNode(ctx, detail, node)
	}
	var before agwStatus
	if err := a.API.AgwCall(ctx, node, http.MethodGet, "/api/v1/status", nil, &before); err != nil {
		return fmt.Errorf("node %s: %w", up(node), err)
	}
	var r struct {
		JobID string `json:"job_id"`
	}
	if err := a.API.AgwCall(ctx, node, http.MethodPost, "/api/v1/upgrade/rollback", map[string]any{}, &r); err != nil {
		return fmt.Errorf("node %s refused the rollback: %w", up(node), err)
	}
	detail(fmt.Sprintf("Node %s: rollback job %s started", up(node), r.JobID))
	u := a.U
	err := u.until(ctx, u.JobTimeout, func() error {
		var j struct {
			State string   `json:"state"`
			Error string   `json:"error"`
			Log   []string `json:"log"`
		}
		if err := u.get(ctx, node, "/api/v1/jobs/"+r.JobID, &j); err != nil {
			if agwStatusIs(err, http.StatusNotFound) || epdgStatusIs(err, http.StatusNotFound) {
				return &stopError{errJobLost}
			}
			return err
		}
		switch j.State {
		case "done":
			return nil
		case "failed":
			if strings.HasPrefix(j.Error, epdgJobInterrupted) {
				return &stopError{errJobLost}
			}
			return &stopError{fmt.Errorf("node %s: the rollback job failed: %s", up(node), strings.TrimSpace(j.Error+" "+lastLines(j.Log, 3)))}
		}
		return errors.New("the rollback job is " + j.State)
	})
	var stop *stopError
	if errors.As(err, &stop) && !errors.Is(stop.err, errJobLost) {
		return stop.err
	} else if err != nil && !errors.As(err, &stop) {
		return fmt.Errorf("node %s: %w", up(node), err)
	}
	if serr := u.Clock.Sleep(ctx, u.RestartSettle); serr != nil {
		return serr
	}
	return u.until(ctx, u.CheckTimeout, func() error {
		var st agwStatus
		if err := a.API.AgwCall(ctx, node, http.MethodGet, "/api/v1/status", nil, &st); err != nil {
			return fmt.Errorf("node %s does not answer yet: %w", up(node), err)
		}
		if st.Kit.Commit == before.Kit.Commit {
			return fmt.Errorf("node %s is still at %s", up(node), short(st.Kit.Commit))
		}
		detail(fmt.Sprintf("Node %s is back at %s", up(node), short(st.Kit.Commit)))
		return nil
	})
}

func epdgStatusIs(err error, code int) bool {
	var ee *EpdgError
	return errors.As(err, &ee) && ee.Status == code
}

func (a *AgwUpgrade) switchover(ctx context.Context, detail func(string)) error {
	if a.Switch == nil {
		detail("No switchover path: the other node is updated in place")
		return nil
	}
	out, err := a.Switch(ctx, a.first)
	if err != nil {
		return fmt.Errorf("the switchover to node %s failed: %w (node %s still serves; nothing else was changed)", up(a.first), err, up(a.second))
	}
	if !out.Accepted {
		detail("No switchover (" + out.Reason + "): node " + up(a.second) + " is updated in place, Wi-Fi access stops while its daemon restarts")
		return nil
	}
	err = a.U.until(ctx, a.U.SwitchTimeout, func() error {
		var h agwHA
		if err := a.API.AgwCall(ctx, a.first, http.MethodGet, "/api/v1/ha", nil, &h); err != nil {
			return err
		}
		if h.role() != "active" {
			return fmt.Errorf("node %s is %q, not active yet", up(a.first), h.role())
		}
		return nil
	})
	if err != nil {
		return err
	}
	detail("Node " + up(a.first) + " is active and serves the gateway's address")
	return nil
}

// finalCheck waits until the serving node's daemon answers with STa open.
func (a *AgwUpgrade) finalCheck(ctx context.Context, detail func(string)) error {
	var last string
	err := a.U.until(ctx, a.U.CheckTimeout, func() error {
		for _, n := range a.API.AgwOwnedNodes() {
			var st agwStatus
			if err := a.API.AgwCall(ctx, n, http.MethodGet, "/api/v1/status", nil, &st); err != nil {
				return fmt.Errorf("node %s: %w", up(n), err)
			}
			if !a.Rollback && a.U.Commit != "" && st.Kit.Commit != a.U.Commit {
				return fmt.Errorf("node %s is at %s, not %s", up(n), short(st.Kit.Commit), short(a.U.Commit))
			}
			var h agwHA
			_ = a.API.AgwCall(ctx, n, http.MethodGet, "/api/v1/ha", nil, &h)
			if r := h.role(); r == "standby" {
				continue
			}
			if st.Twag == nil {
				return fmt.Errorf("node %s: the gateway daemon does not answer: %s", up(n), st.TwagError)
			}
			if !st.Twag.staUp() {
				return fmt.Errorf("node %s: STa to the AAA is not open yet (%s)", up(n), st.Twag.STa.State)
			}
			last = fmt.Sprintf("Node %s serves: STa open, %d sessions", up(n), st.Twag.Sessions.Total)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if last != "" {
		detail(last)
	}
	return nil
}

// AgwUpgradeRequest asks for the gateway upgrade (Ref and Commit) or a rollback.
type AgwUpgradeRequest struct {
	Ref, Commit string
	Rollback    bool
	By          uint64
}

// StartAgwUpgrade starts the gateway upgrade (or rollback) job.
func (s *Service) StartAgwUpgrade(ctx context.Context, in AgwUpgradeRequest) (uint64, error) {
	if !in.Rollback {
		if !fullCommit.MatchString(in.Commit) {
			return 0, &InputError{"commit is the full 40-character commit the ref must resolve to"}
		}
		if in.Ref == "" {
			in.Ref = in.Commit
		}
	}
	owned := s.AgwOwnedNodes()
	if len(owned) == 0 {
		return 0, &InputError{"EasyManager must own the Wi-Fi gateway to upgrade it: claim it on Adopt and Own"}
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.agwJobRunning(ctx) != 0 {
		return 0, ErrAgwJobRunning
	}
	a := NewAgwUpgrade(s, in.Ref, in.Commit)
	a.Rollback = in.Rollback
	a.U.Single = len(owned) == 1
	a.Switch = func(ctx context.Context, node string) (*SwitchOutcome, error) {
		out, _, err := s.agwSwitchover(ctx, node)
		return out, err
	}
	title := "Upgrade the Wi-Fi gateway to " + short(in.Commit)
	input := map[string]any{"ref": in.Ref, "commit": in.Commit}
	kind := "agw.upgrade"
	if in.Rollback {
		title, input, kind = "Roll back the Wi-Fi gateway to its previous kit", map[string]any{"rollback": true}, "agw.rollback"
	}
	id, err := s.o.Jobs.Start(ctx, jobs.Spec{
		Kind: kind, Title: title, CreatedBy: in.By, Trigger: "Wi-Fi Gateway Upgrade page",
		Input: input, Steps: a.Steps(),
		Result: func(*jobs.StepContext) any { s.agwSites.forget(); return input },
	})
	if err != nil {
		return 0, err
	}
	s.upgradeMu.Lock()
	s.agwUpgradeJob = id
	s.upgradeMu.Unlock()
	return id, nil
}

// agwWaitJob waits for a node job to end (the setup's apply, a unit action).
func agwWaitJob(ctx context.Context, u *EpdgUpgrade, node, id, what string, timeout time.Duration) error {
	return u.until(ctx, timeout, func() error {
		var j struct {
			State string   `json:"state"`
			Error string   `json:"error"`
			Log   []string `json:"log"`
		}
		if err := u.get(ctx, node, "/api/v1/jobs/"+id, &j); err != nil {
			return err
		}
		switch j.State {
		case "done":
			return nil
		case "failed":
			return &stopError{fmt.Errorf("node %s: %s failed: %s", up(node), what, strings.TrimSpace(j.Error+" "+lastLines(j.Log, 3)))}
		}
		return fmt.Errorf("node %s: %s is %s", up(node), what, j.State)
	})
}
