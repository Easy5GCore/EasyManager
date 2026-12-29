package fleet

// The release-push upgrade of one product (the packet core, EasyIMS, EasyDNS or EasyManager's own pair) as one job.
// The release was uploaded to the release store and verified there; the nodes verify it again. The order is the
// manifest's pair_order: standby-first (the default) upgrades the standby while the active node serves, Makes Active
// the upgraded node, then upgrades the other node; active-first (a release the old and the new version cannot run
// together) upgrades the active node first and says up front that service has a short outage.
//
//	preflight      both nodes read, roles, versions, health, not in maintenance, the release installable, the load
//	push           the release is pushed to and staged on every node that needs it (both, or none: the first failure stops)
//	maintenance    on for the pair (no automatic failover while it is being worked on)
//	standby        install, wait for the API to come back, reconcile from the installed version, health, eligible
//	quiet moment   the live sessions and registrations once more, against the limit the caller gave
//	Make Active    the upgraded node takes over, health, the traffic comes back
//	other node     install, wait, reconcile, health
//	final          maintenance off, both nodes at the release, active one serving, standby eligible
//
// The first failure stops the job and leaves the pair in maintenance with the reason: nothing is switched back by
// itself. A single node is upgraded in place (an outage the caller confirmed). The same skeleton runs a rollback: the
// nodes that run the release are rolled back to their previous release, the standby first.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/release"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
)

// NodeState is what the orchestrator reads of one node.
type NodeState struct {
	Role        string // active, standby or single
	Version     string // the installed release version
	Staged      bool   // the release in question is staged on the node already
	Eligible    bool   // a standby that can take over
	NotEligible string
	Maintenance bool
}

// Load is the live service on a product, from the Overview's service data.
type Load struct {
	Sessions int64  `json:"sessions" doc:"UEs and data sessions (core), registrations (IMS), tunnels (ePDG)"`
	Calls    int64  `json:"calls" doc:"Calls in progress, when the product reports them"`
	Known    bool   `json:"known" doc:"The load could be read: when false the quiet-moment check cannot run and says so"`
	Note     string `json:"note,omitempty" required:"false" doc:"What is not reported, when something is not"`
}

// NodeJob is the state of a node's install job.
type NodeJob struct {
	State      string // running, succeeded, failed, reverted (the node rolled itself back) or unknown
	Error      string
	Step       string
	RolledBack bool
}

// InstallOpts asks a node to install a release or to roll back.
type InstallOpts struct {
	Version  string
	Force    bool // the node is the active one of a pair
	Rollback bool
}

// UpgradeNodes is how the orchestrator reaches the nodes of one product (the Service for a cluster, a fake in tests).
type UpgradeNodes interface {
	Letters() []string
	State(ctx context.Context, node, version string) (NodeState, error)
	Push(ctx context.Context, node string, rel *relstore.Release) error
	Install(ctx context.Context, node string, o InstallOpts) (jobID string, err error)
	Progress(ctx context.Context, node, jobID string) (NodeJob, error)
	Health(ctx context.Context, node string) error
	Maintenance(ctx context.Context, on bool, reason string) error
	MakeActive(ctx context.Context, node string) error
	Load(ctx context.Context) (Load, error)
}

// UpgradeCaps are optional properties of a product's nodes. EasyManager's own pair has them: the job runs on one of the
// two nodes, so it cannot follow that node's own install (the API restarts) nor outlive its switchover (the node
// becomes a read-only standby), and EasyManager is never in the cluster's data path, so a pair needs no maintenance mode.
type UpgradeCaps interface {
	// StopAfterSwitch ends the job once the upgraded node has taken over: the new active node upgrades the rest.
	StopAfterSwitch() bool
	// Detached: the node's install restarts the API this job runs in, so the job hands it over and ends.
	Detached(node string) bool
	// NoMaintenance: the pair has no maintenance mode to turn on.
	NoMaintenance() bool
}

var errNothingToDo = errors.New("every node runs this release already")

// ClusterUpgrade is one product's upgrade (or rollback) job.
type ClusterUpgrade struct {
	Product  string
	Release  *relstore.Release
	Nodes    UpgradeNodes
	Clock    Clock
	Rollback bool
	// MaxSessions and MaxCalls: when above zero, the upgrade refuses to switch while the live load is higher.
	MaxSessions, MaxCalls int64

	Poll             time.Duration
	PushTimeout      time.Duration
	InstallTimeout   time.Duration
	RestartSettle    time.Duration
	CheckTimeout     time.Duration
	SwitchTimeout    time.Duration
	ReconnectTimeout time.Duration
	// warn records a warning in the job log (the running step's); set by each step.
	warn func(string)

	order       string
	single      bool
	nodes       map[string]NodeState
	first       string // the node worked on first
	second      string // the other node ("" for a single node)
	load        Load
	maintenance bool   // this job turned maintenance on
	activeNeeds bool   // the node that was active at the start still has to be worked on
	handed      string // set when the rest of the job belongs to another process: what was handed over, and to whom
	caps        UpgradeCaps
}

// NewClusterUpgrade has the production timings.
func NewClusterUpgrade(product string, rel *relstore.Release, nodes UpgradeNodes) *ClusterUpgrade {
	return &ClusterUpgrade{Product: product, Release: rel, Nodes: nodes, Clock: realClock{},
		Poll: 3 * time.Second, PushTimeout: 20 * time.Minute, InstallTimeout: 45 * time.Minute, RestartSettle: 10 * time.Second,
		CheckTimeout: 3 * time.Minute, SwitchTimeout: 3 * time.Minute, ReconnectTimeout: 5 * time.Minute}
}

func pname(product string) string {
	switch product {
	case relstore.KindCore:
		return "Packet Core"
	case relstore.KindIMS:
		return "EasyIMS"
	case relstore.KindDNS:
		return "EasyDNS"
	case relstore.KindManager:
		return "EasyManager"
	}
	return product
}

func (u *ClusterUpgrade) verb() string {
	if u.Rollback {
		return "Roll back"
	}
	return "Upgrade"
}

// Steps are the job's steps for the nodes the product has.
func (u *ClusterUpgrade) Steps() []jobs.Step {
	st := func(name string, f func(context.Context, func(string)) error) jobs.Step {
		return jobs.Step{Name: name, Do: func(sc *jobs.StepContext) error {
			u.warn = sc.Detail
			if sc.Log != nil {
				u.warn = sc.Log.Warn
			}
			return f(sc, sc.Detail)
		}}
	}
	if c, ok := u.Nodes.(UpgradeCaps); ok {
		u.caps = c
	}
	// after a hand-over the rest of the job belongs to another process
	after := func(f func(context.Context, func(string)) error) func(context.Context, func(string)) error {
		return func(ctx context.Context, d func(string)) error {
			if u.handed != "" {
				d(u.handed)
				return nil
			}
			return f(ctx, d)
		}
	}
	first := func(ctx context.Context, d func(string)) error { return u.installNode(ctx, d, u.first) }
	if len(u.Nodes.Letters()) == 1 {
		return []jobs.Step{
			st("Check the node and the release", u.preflight),
			st("Push the release to the node", u.pushAll),
			st(u.verb()+" the node in place", first),
			st("Check the node", after(func(ctx context.Context, d func(string)) error { return u.verify(ctx, d, u.first) })),
			st("Wait for the service to come back", after(u.waitTraffic)),
		}
	}
	steps := []jobs.Step{
		st("Check both nodes and the release", u.preflight),
		st("Push the release to the nodes", u.pushAll),
	}
	if u.caps == nil || !u.caps.NoMaintenance() {
		steps = append(steps, st("Turn maintenance on", u.maintenanceOn))
	}
	return append(steps,
		st(u.verb()+" the first node", first),
		st("Check the first node", u.checkFirst),
		st("Check the quiet moment", u.quiet),
		st("Make Active: the other node takes over", u.switchover),
		st("Wait for the service to come back", after(u.waitTraffic)),
		st(u.verb()+" the other node", after(func(ctx context.Context, d func(string)) error { return u.installNode(ctx, d, u.second) })),
		st("Final checks and maintenance off", after(u.finalChecks)),
	)
}

// needs: the node must be worked on (it runs another release than the target, or for a rollback runs this one).
func (u *ClusterUpgrade) needs(s NodeState) bool {
	if u.Rollback {
		return s.Version == u.Release.Version
	}
	return s.Version != u.Release.Version
}

func (u *ClusterUpgrade) until(ctx context.Context, timeout time.Duration, f func() error) error {
	deadline := u.Clock.Now().Add(timeout)
	for {
		err := f()
		if err == nil {
			return nil
		}
		var stop *stopError
		if errors.As(err, &stop) {
			return stop.err
		}
		if !u.Clock.Now().Before(deadline) {
			return fmt.Errorf("gave up after %s: %w", timeout, err)
		}
		if serr := u.Clock.Sleep(ctx, u.Poll); serr != nil {
			return serr
		}
	}
}

func upn(n string) string { return strings.ToUpper(n) }

// stay says what state the pair is left in, appended to a failure after maintenance was turned on.
func (u *ClusterUpgrade) stay(err error) error {
	if err == nil || !u.maintenance {
		return err
	}
	return fmt.Errorf("%w (the pair stays in maintenance: no automatic failover; check it, then end maintenance on the %s HA page)", err, pname(u.Product))
}

func (u *ClusterUpgrade) preflight(ctx context.Context, detail func(string)) error {
	if u.Release == nil {
		return errors.New("no release")
	}
	if k, err := relstore.KindOf(u.Release.Manifest.Product); err != nil || k != u.Product || u.Release.Product != u.Product {
		return fmt.Errorf("release %s is for %s, not for %s", u.Release.ID, u.Release.Manifest.Product, pname(u.Product))
	}
	letters := u.Nodes.Letters()
	if len(letters) == 0 {
		return errors.New("EasyManager knows no node of this product: adopt the cluster and take ownership first")
	}
	u.single = len(letters) == 1
	u.nodes = map[string]NodeState{}
	for _, n := range letters {
		s, err := u.Nodes.State(ctx, n, u.Release.Version)
		if err != nil {
			return fmt.Errorf("node %s cannot be read, so nothing is changed: %w", upn(n), err)
		}
		if err := u.Nodes.Health(ctx, n); err != nil {
			return fmt.Errorf("node %s is not healthy, so nothing is changed: %w", upn(n), err)
		}
		if s.Maintenance {
			return fmt.Errorf("node %s is in maintenance: end it first", upn(n))
		}
		u.nodes[n] = s
		if !u.Rollback {
			if err := u.installable(s.Version); err != nil {
				return fmt.Errorf("node %s: %w", upn(n), err)
			}
		}
	}
	m := u.Release.Manifest
	u.order = m.Order()
	if u.single {
		n := letters[0]
		if !u.needs(u.nodes[n]) {
			return fmt.Errorf("%w (node %s runs %s)", errNothingToDo, upn(n), u.nodes[n].Version)
		}
		u.first = n
		l, _ := u.Nodes.Load(ctx)
		u.load = l
		detail(fmt.Sprintf("Single Node: %s is down while it is %s (an outage you confirmed). Node %s runs %s, Target: %s%s", pname(u.Product), strings.ToLower(u.verb())+"d", upn(n), u.nodes[n].Version, u.Release.Version, loadText(l)))
		return nil
	}
	act, stb := "", ""
	for _, n := range letters {
		switch u.nodes[n].Role {
		case "active":
			act = n
		case "standby":
			stb = n
		}
	}
	if act == "" || stb == "" {
		return fmt.Errorf("the pair must have one active and one standby node (A is %q, B is %q)", u.nodes["a"].Role, u.nodes["b"].Role)
	}
	if !u.nodes[stb].Eligible && !u.Rollback {
		return fmt.Errorf("node %s is not eligible to take over (%s): the pair is not ready to be upgraded", upn(stb), orStr(u.nodes[stb].NotEligible, "not caught up"))
	}
	needAct, needStb := u.needs(u.nodes[act]), u.needs(u.nodes[stb])
	if !needAct && !needStb {
		return errNothingToDo
	}
	u.activeNeeds = needAct
	if u.order == release.ActiveFirst {
		u.first, u.second = act, stb
		detail(fmt.Sprintf("This release is installed active-first: node %s, the active node, is %sd first and %s has a short outage", upn(act), strings.ToLower(u.verb()), pname(u.Product)))
	} else {
		// a standby that is done already (a repeated run, or the first half of an upgrade) is skipped by its install
		// step and takes over, so the active node is never upgraded while it serves
		u.first, u.second = stb, act
	}
	l, _ := u.Nodes.Load(ctx)
	u.load = l
	if over := u.overLimit(l); over != "" {
		return fmt.Errorf("the live service is above the limit you set (%s): nothing was changed; try again at a quieter moment", over)
	}
	detail(fmt.Sprintf("Active: Node %s (%s), Standby: Node %s (%s), Target: %s, Order: %s%s", upn(act), u.nodes[act].Version, upn(stb), u.nodes[stb].Version, u.Release.Version, u.order, loadText(l)))
	return nil
}

func (u *ClusterUpgrade) installable(current string) error {
	if current == u.Release.Version {
		return nil
	}
	return u.Release.Manifest.CheckInstallable(manifestProduct(u.Release), current, false)
}

func manifestProduct(e *relstore.Release) string { return e.Manifest.Product }

func loadText(l Load) string {
	if !l.Known {
		return ". Live Service: not known"
	}
	return fmt.Sprintf(". Live Service: %d sessions, %d calls", l.Sessions, l.Calls)
}

func (u *ClusterUpgrade) overLimit(l Load) string {
	if !l.Known {
		return ""
	}
	switch {
	case u.MaxSessions > 0 && l.Sessions > u.MaxSessions:
		return fmt.Sprintf("%d sessions, limit %d", l.Sessions, u.MaxSessions)
	case u.MaxCalls > 0 && l.Calls > u.MaxCalls:
		return fmt.Sprintf("%d calls, limit %d", l.Calls, u.MaxCalls)
	}
	return ""
}

// pushAll pushes the release to every node that needs it and has not got it. Both or none: the first failure stops.
func (u *ClusterUpgrade) pushAll(ctx context.Context, detail func(string)) error {
	if u.Rollback {
		detail("A rollback reinstalls the node's previous release from the node itself: nothing is pushed")
		return nil
	}
	pushed := 0
	for _, n := range u.Nodes.Letters() {
		s := u.nodes[n]
		if !u.needs(s) {
			continue
		}
		if s.Staged {
			detail(fmt.Sprintf("Node %s has the release staged already", upn(n)))
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, u.PushTimeout)
		err := u.Nodes.Push(pctx, n, u.Release)
		cancel()
		if err != nil {
			return fmt.Errorf("node %s did not take the release, so nothing is installed anywhere: %w", upn(n), err)
		}
		pushed++
		detail(fmt.Sprintf("Node %s verified and staged %s (sha256 %s)", upn(n), u.Release.Version, u.Release.SHA256[:12]))
	}
	if pushed == 0 {
		detail("Every node has the release already")
	}
	return nil
}

func (u *ClusterUpgrade) maintenanceOn(ctx context.Context, detail func(string)) error {
	if err := u.Nodes.Maintenance(ctx, true, u.verb()+"d to "+u.Release.Version+" by EasyManager"); err != nil {
		return fmt.Errorf("maintenance mode could not be turned on, so nothing is installed: %w", err)
	}
	u.maintenance = true
	detail("Maintenance is on: no automatic failover while the nodes are worked on")
	return nil
}

// installNode asks the node to install (or roll back), follows its job through the API restart and reconciles from
// the installed version.
func (u *ClusterUpgrade) installNode(ctx context.Context, detail func(string), node string) error {
	if node == "" {
		return errors.New("the first step did not choose the nodes")
	}
	s, err := u.Nodes.State(ctx, node, u.Release.Version)
	if err != nil {
		return u.stay(fmt.Errorf("node %s: %w", upn(node), err))
	}
	if !u.needs(s) {
		detail(fmt.Sprintf("Node %s runs %s already", upn(node), s.Version))
		return nil
	}
	force := len(u.Nodes.Letters()) > 1 && s.Role == "active"
	job, err := u.Nodes.Install(ctx, node, InstallOpts{Version: u.Release.Version, Force: force, Rollback: u.Rollback})
	if err != nil {
		return u.stay(fmt.Errorf("node %s refused the %s: %w", upn(node), strings.ToLower(u.verb()), err))
	}
	detail(fmt.Sprintf("Node %s: job %s started", upn(node), job))
	if u.caps != nil && u.caps.Detached(node) {
		u.handed = fmt.Sprintf("Handed over: node %s installs in its own unit and its API restarts, which ends this job. Follow it on System > Upgrade (job %s); it rolls itself back if the new release does not come up", upn(node), job)
		return nil
	}
	var failure error
	err = u.until(ctx, u.InstallTimeout, func() error {
		j, err := u.Nodes.Progress(ctx, node, job)
		if err != nil {
			// the node's API restarts itself during the install: keep asking
			return fmt.Errorf("node %s does not answer yet: %w", upn(node), err)
		}
		switch j.State {
		case "succeeded":
			return nil
		case "unknown", "":
			// the node's job record is gone (its API restarted and lost it): the installed version tells
			if s, err := u.Nodes.State(ctx, node, u.Release.Version); err == nil && !u.needs(s) {
				return nil
			}
		case "failed", "reverted":
			failure = fmt.Errorf("node %s: the %s failed: %s", upn(node), strings.ToLower(u.verb()), orStr(j.Error, "no reason given"))
			if j.RolledBack || j.State == "reverted" {
				failure = fmt.Errorf("%w (the node rolled itself back to %s)", failure, orStr(s.Version, "its previous release"))
			}
			return &stopError{failure}
		}
		return errors.New("the install job is " + orStr(j.State, "unknown") + orStr(" ("+j.Step+")", ""))
	})
	if err != nil {
		return u.stay(fmt.Errorf("node %s: %w", upn(node), err))
	}
	if serr := u.Clock.Sleep(ctx, u.RestartSettle); serr != nil {
		return serr
	}
	err = u.until(ctx, u.CheckTimeout, func() error {
		s, err := u.Nodes.State(ctx, node, u.Release.Version)
		if err != nil {
			return fmt.Errorf("node %s does not answer yet: %w", upn(node), err)
		}
		if u.needs(s) {
			return fmt.Errorf("node %s runs %s, not %s", upn(node), s.Version, u.target())
		}
		return nil
	})
	if err != nil {
		return u.stay(err)
	}
	detail(fmt.Sprintf("Node %s runs %s (read back from the node)", upn(node), u.target()))
	return nil
}

func (u *ClusterUpgrade) target() string {
	if u.Rollback {
		return "its previous release"
	}
	return u.Release.Version
}

func (u *ClusterUpgrade) healthy(ctx context.Context, node string) error {
	return u.until(ctx, u.CheckTimeout, func() error { return u.Nodes.Health(ctx, node) })
}

func (u *ClusterUpgrade) verify(ctx context.Context, detail func(string), node string) error {
	if err := u.healthy(ctx, node); err != nil {
		return u.stay(fmt.Errorf("node %s runs the new release but is not healthy: %w", upn(node), err))
	}
	detail(fmt.Sprintf("Node %s is healthy", upn(node)))
	return nil
}

func (u *ClusterUpgrade) checkFirst(ctx context.Context, detail func(string)) error {
	if err := u.healthy(ctx, u.first); err != nil {
		return u.stay(fmt.Errorf("node %s is not healthy after the install: %w", upn(u.first), err))
	}
	n := u.first
	// the node that was upgraded first must still hold its role, and a standby must be able to take over
	err := u.until(ctx, u.CheckTimeout, func() error {
		s, err := u.Nodes.State(ctx, n, u.Release.Version)
		if err != nil {
			return err
		}
		if s.Role == "standby" && !s.Eligible {
			return fmt.Errorf("node %s cannot take over yet: %s", upn(n), orStr(s.NotEligible, "not caught up"))
		}
		return nil
	})
	if err != nil {
		return u.stay(err)
	}
	detail(fmt.Sprintf("Node %s is healthy and ready", upn(n)))
	return nil
}

// quiet is the last look at the load before the switch drops it (the active-first order has no switch).
func (u *ClusterUpgrade) quiet(ctx context.Context, detail func(string)) error {
	l, _ := u.Nodes.Load(ctx)
	if over := u.overLimit(l); over != "" {
		return u.stay(fmt.Errorf("the live service is above the limit you set (%s): the pair stays on the old release on one node; run the upgrade again at a quieter moment, it continues from here", over))
	}
	u.load = l
	detail("Quiet moment:" + strings.TrimPrefix(loadText(l), "."))
	return nil
}

func (u *ClusterUpgrade) switchover(ctx context.Context, detail func(string)) error {
	if u.order == release.ActiveFirst {
		detail("Active-first: nothing is switched; the standby is upgraded next")
		return nil
	}
	s, err := u.Nodes.State(ctx, u.first, u.Release.Version)
	if err != nil {
		return u.stay(err)
	}
	if s.Role == "active" {
		detail(fmt.Sprintf("Node %s is the active node already: nothing to switch", upn(u.first)))
		return nil
	}
	if !u.activeNeeds {
		detail(fmt.Sprintf("Node %s, the active node, %s already: nothing to switch", upn(u.second), u.doneText()))
		return nil
	}
	if err := u.Nodes.MakeActive(ctx, u.first); err != nil {
		return u.stay(fmt.Errorf("the switchover to node %s was refused, so the old active node keeps serving: %w", upn(u.first), err))
	}
	err = u.until(ctx, u.SwitchTimeout, func() error {
		s, err := u.Nodes.State(ctx, u.first, u.Release.Version)
		if err != nil {
			return err
		}
		if s.Role != "active" {
			return fmt.Errorf("node %s is still %q", upn(u.first), s.Role)
		}
		return nil
	})
	if err != nil {
		return u.stay(fmt.Errorf("%w (check the pair before doing anything else)", err))
	}
	if err := u.healthy(ctx, u.first); err != nil {
		return u.stay(fmt.Errorf("node %s is active on the new release but is not healthy: %w", upn(u.first), err))
	}
	detail(fmt.Sprintf("Node %s is active on %s", upn(u.first), u.target()))
	if u.caps != nil && u.caps.StopAfterSwitch() {
		u.handed = fmt.Sprintf("Handed over: node %s serves and node %s still has to be %sd. This node is a read-only standby now, so it cannot carry the job on: run the upgrade again on node %s (it continues from here)", upn(u.first), upn(u.second), strings.ToLower(u.verb()), upn(u.first))
	}
	return nil
}

func (u *ClusterUpgrade) doneText() string {
	if u.Rollback {
		return "does not run the release"
	}
	return "runs the release"
}

// waitTraffic waits for the sessions to come back to nine tenths of what they were (or all but one, for a small
// population). Devices re-attach on their own schedule, and some only when they have traffic: on the lab core 9 of 13
// were back after 5 minutes and all 14 a few minutes later. So at the timeout the job goes on with a warning when at
// least half are back (the new node evidently serves), and stays in maintenance for a check only below that.
func (u *ClusterUpgrade) waitTraffic(ctx context.Context, detail func(string)) error {
	if !u.load.Known || u.load.Sessions == 0 {
		detail("No service was running before: nothing to wait for")
		return nil
	}
	want := u.load.Sessions
	var got int64
	counted := false
	err := u.until(ctx, u.ReconnectTimeout, func() error {
		l, err := u.Nodes.Load(ctx)
		if err != nil {
			return err
		}
		if !l.Known {
			return errors.New("the live service is not readable yet")
		}
		got, counted = l.Sessions, true
		if !trafficBack(got, want) {
			return fmt.Errorf("%d of %d sessions are back", got, want)
		}
		return nil
	})
	if err != nil && counted && got*2 >= want {
		w := fmt.Sprintf("%d of %d sessions are back after %s: the new node serves, and the other devices reconnect on their own schedule (some re-attach only when they have traffic). The upgrade goes on", got, want, u.ReconnectTimeout)
		if u.warn != nil {
			u.warn(w)
		} else {
			detail(w)
		}
		return nil
	}
	if err != nil {
		return u.stay(fmt.Errorf("%w (fewer than half are back: check the new node; the devices reconnect on their own schedule)", err))
	}
	detail(fmt.Sprintf("%d of %d sessions are back", got, want))
	return nil
}

// trafficBack: nine tenths of the sessions, or all but one.
func trafficBack(got, want int64) bool {
	return got*10 >= want*9 || want-got <= 1
}

func (u *ClusterUpgrade) finalChecks(ctx context.Context, detail func(string)) error {
	for _, n := range u.Nodes.Letters() {
		if err := u.healthy(ctx, n); err != nil {
			return u.stay(err)
		}
		s, err := u.Nodes.State(ctx, n, u.Release.Version)
		if err != nil {
			return u.stay(fmt.Errorf("node %s: %w", upn(n), err))
		}
		if u.needs(s) {
			return u.stay(fmt.Errorf("node %s runs %s, not %s", upn(n), s.Version, u.target()))
		}
		if s.Role == "standby" && !s.Eligible {
			return u.stay(fmt.Errorf("node %s is a standby that cannot take over yet: %s", upn(n), orStr(s.NotEligible, "not caught up")))
		}
	}
	if u.maintenance {
		if err := u.Nodes.Maintenance(ctx, false, ""); err != nil {
			return u.stay(fmt.Errorf("the checks pass but maintenance could not be turned off: %w", err))
		}
		u.maintenance = false
	}
	detail(fmt.Sprintf("Both nodes run %s, maintenance is off", u.Release.Version))
	return nil
}
