package fleet

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/release"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
)

type fnode struct {
	role, version  string
	prev           string
	staged         bool
	eligible       bool
	maintenance    bool
	unhealthy      bool
	unhealthyAfter bool // becomes unhealthy once its install finished
	jobState       string
	jobErr         string
	rolledBack     bool
	restartPolls   int // Progress and State answer with an error this many times (the API restarts)
	pushFail       error
	installFail    error
	newVersion     string // set while a job runs
}

type fnodes struct {
	clk      *fakeClock
	n        map[string]*fnode
	single   bool
	calls    []string
	load     Load
	loadBack Load // the load after the switchover
	switched bool
	refuseSw bool
	maintErr error
	maint    bool
}

func newFnodes(from string) *fnodes {
	return &fnodes{clk: &fakeClock{t: time.Unix(1000, 0)},
		n: map[string]*fnode{
			"a": {role: "active", version: from, eligible: false},
			"b": {role: "standby", version: from, eligible: true},
		},
		load: Load{Sessions: 40, Calls: 3, Known: true}, loadBack: Load{Sessions: 40, Calls: 2, Known: true}}
}

func (f *fnodes) log(format string, a ...any) { f.calls = append(f.calls, fmt.Sprintf(format, a...)) }

func (f *fnodes) Letters() []string {
	if f.single {
		return []string{"a"}
	}
	return []string{"a", "b"}
}

func (f *fnodes) State(_ context.Context, node, version string) (NodeState, error) {
	n := f.n[node]
	if n.restartPolls > 0 {
		n.restartPolls--
		return NodeState{}, errors.New("connection refused")
	}
	role := n.role
	if f.single {
		role = "single"
	}
	return NodeState{Role: role, Version: n.version, Staged: n.staged, Eligible: n.eligible || n.role == "active", Maintenance: n.maintenance}, nil
}

func (f *fnodes) Push(_ context.Context, node string, rel *relstore.Release) error {
	if err := f.n[node].pushFail; err != nil {
		return err
	}
	f.log("push %s %s", node, rel.Version)
	f.n[node].staged = true
	return nil
}

func (f *fnodes) Install(_ context.Context, node string, o InstallOpts) (string, error) {
	n := f.n[node]
	if n.installFail != nil {
		return "", n.installFail
	}
	if n.role == "active" && !f.single && !o.Force {
		return "", errors.New("the active node refuses an upgrade without force")
	}
	verb := "install"
	if o.Rollback {
		verb = "rollback"
	}
	f.log("%s %s %s force=%v", verb, node, o.Version, o.Force)
	n.jobState = "running"
	n.newVersion = o.Version
	if o.Rollback {
		n.newVersion = n.prev
	}
	n.restartPolls = 2
	return "j-" + node, nil
}

func (f *fnodes) Progress(_ context.Context, node, _ string) (NodeJob, error) {
	n := f.n[node]
	if n.restartPolls > 0 {
		n.restartPolls--
		return NodeJob{}, errors.New("connection refused")
	}
	switch {
	case n.jobErr != "":
		return NodeJob{State: "failed", Error: n.jobErr, RolledBack: n.rolledBack}, nil
	default:
		if n.jobState == "running" {
			n.jobState = "succeeded"
			n.prev, n.version = n.version, n.newVersion
			n.unhealthy = n.unhealthyAfter
		}
		return NodeJob{State: n.jobState}, nil
	}
}

func (f *fnodes) Health(_ context.Context, node string) error {
	if f.n[node].unhealthy {
		return errors.New("the HA check fails")
	}
	return nil
}

func (f *fnodes) Maintenance(_ context.Context, on bool, reason string) error {
	if f.maintErr != nil && on {
		return f.maintErr
	}
	f.log("maintenance %v", on)
	f.maint = on
	for _, n := range f.n {
		n.maintenance = on
	}
	return nil
}

func (f *fnodes) MakeActive(_ context.Context, node string) error {
	if f.refuseSw {
		return errors.New("peer not caught up")
	}
	f.log("switchover %s", node)
	for l, n := range f.n {
		if l == node {
			n.role = "active"
		} else {
			n.role = "standby"
			n.eligible = true
		}
	}
	f.switched = true
	return nil
}

func (f *fnodes) Load(context.Context) (Load, error) {
	if f.switched {
		return f.loadBack, nil
	}
	return f.load, nil
}

func relEntry(version, order string) *relstore.Release {
	m := &release.Manifest{Product: "easyims", Version: version, PairOrder: order}
	return &relstore.Release{ID: "ims-" + version, Product: "ims", Version: version, SHA256: strings.Repeat("ab", 32), Manifest: m}
}

func (f *fnodes) run(rel *relstore.Release, mut ...func(*ClusterUpgrade)) ([]string, error) {
	u := NewClusterUpgrade("ims", rel, f)
	u.Clock = f.clk
	for _, m := range mut {
		m(u)
	}
	var details []string
	for _, st := range u.Steps() {
		name := st.Name
		err := st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(s string) { details = append(details, name+": "+s) }})
		f.log("step %s", name)
		if err != nil {
			f.log("FAILED %s", name)
			return details, err
		}
	}
	return details, nil
}

func (f *fnodes) order() string { return strings.Join(f.calls, "\n") }

func at(calls []string, prefix string) int {
	for i, c := range calls {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}
	return -1
}

func TestPairStandbyFirstHappyPath(t *testing.T) {
	f := newFnodes("1.0.0")
	details, err := f.run(relEntry("1.1.0", ""))
	if err != nil {
		t.Fatalf("%v\n%s", err, f.order())
	}
	pb, pa := at(f.calls, "push b"), at(f.calls, "push a")
	mOn, ib, sw, ia, mOff := at(f.calls, "maintenance true"), at(f.calls, "install b"), at(f.calls, "switchover b"), at(f.calls, "install a"), at(f.calls, "maintenance false")
	if !(pb >= 0 && pa >= 0 && mOn > pb && mOn > pa && ib > mOn && sw > ib && ia > sw && mOff > ia) {
		t.Fatalf("order is push both, maintenance on, standby install, switch, other install, maintenance off:\n%s", f.order())
	}
	if !strings.Contains(f.calls[ia], "force=false") || !strings.Contains(f.calls[ib], "force=false") {
		t.Fatalf("a standby is never forced (the old active node is one by then): %s / %s", f.calls[ia], f.calls[ib])
	}
	if f.n["a"].version != "1.1.0" || f.n["b"].version != "1.1.0" || f.n["b"].role != "active" || f.maint {
		t.Fatalf("end state a=%+v b=%+v maint=%v", f.n["a"], f.n["b"], f.maint)
	}
	if !strings.Contains(strings.Join(details, "\n"), "40 of 40 sessions are back") {
		t.Fatalf("traffic wait is reported: %v", details)
	}
	if f.clk.t.Equal(time.Unix(1000, 0)) {
		t.Fatal("waits ran on the fake clock")
	}
}

func TestPairStandbyIsFirstWhenBIsActive(t *testing.T) {
	f := newFnodes("1.0.0")
	f.n["a"].role, f.n["a"].eligible = "standby", true
	f.n["b"].role = "active"
	if _, err := f.run(relEntry("1.1.0", "")); err != nil {
		t.Fatal(err)
	}
	if at(f.calls, "install a") > at(f.calls, "install b") || at(f.calls, "switchover a") < 0 {
		t.Fatalf("the standby (a) goes first and takes over:\n%s", f.order())
	}
}

// A failure at each step stops the job where it is; nothing later runs and the pair stays in maintenance once on.
func TestFailureAtEachStep(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(*fnodes)
		failIn   string
		contain  string
		notAfter string // a call that must not appear
		maint    bool   // the pair is left in maintenance
	}{
		{"node unreadable", func(f *fnodes) { f.n["b"].restartPolls = 100 }, "Check both nodes and the release", "cannot be read", "push", false},
		{"node unhealthy", func(f *fnodes) { f.n["a"].unhealthy = true }, "Check both nodes and the release", "not healthy", "push", false},
		{"already in maintenance", func(f *fnodes) { f.n["a"].maintenance = true }, "Check both nodes and the release", "maintenance", "push", false},
		{"standby not eligible", func(f *fnodes) { f.n["b"].eligible = false }, "Check both nodes and the release", "not eligible", "push", false},
		{"over the limit", func(f *fnodes) { f.load.Sessions = 500 }, "Check both nodes and the release", "above the limit", "push", false},
		{"push to the standby fails", func(f *fnodes) { f.n["b"].pushFail = errors.New("sha256 mismatch") }, "Push the release to the nodes", "sha256 mismatch", "install", false},
		{"push to the active fails (nothing installed anywhere)", func(f *fnodes) { f.n["a"].pushFail = errors.New("disk full") }, "Push the release to the nodes", "nothing is installed anywhere", "install", false},
		{"maintenance refused", func(f *fnodes) { f.maintErr = errors.New("not the active node") }, "Turn maintenance on", "nothing is installed", "install", false},
		{"standby refuses the install", func(f *fnodes) { f.n["b"].installFail = errors.New("min_upgrade_from") }, "Upgrade the first node", "refused", "switchover", true},
		{"standby install job fails", func(f *fnodes) { f.n["b"].jobErr = "migration failed" }, "Upgrade the first node", "migration failed", "switchover", true},
		{"standby rolls itself back", func(f *fnodes) { f.n["b"].jobErr, f.n["b"].rolledBack = "health gate failed", true }, "Upgrade the first node", "rolled itself back", "switchover", true},
		{"standby unhealthy after the install", func(f *fnodes) { f.n["b"].unhealthyAfter = true }, "Check the first node", "not healthy", "switchover", true},
		{"switchover refused", func(f *fnodes) { f.refuseSw = true }, "Make Active: the other node takes over", "old active node keeps serving", "install a", true},
		{"active install fails", func(f *fnodes) { f.n["a"].jobErr = "disk full" }, "Upgrade the other node", "disk full", "maintenance false", true},
		{"traffic does not return", func(f *fnodes) { f.loadBack = Load{Sessions: 5, Known: true} }, "Wait for the service to come back", "5 of 40", "install a", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFnodes("1.0.0")
			c.setup(f)
			_, err := f.run(relEntry("1.1.0", ""), func(u *ClusterUpgrade) {
				u.CheckTimeout, u.ReconnectTimeout, u.InstallTimeout = 30*time.Second, 30*time.Second, 2*time.Minute
			}, func(u *ClusterUpgrade) { u.MaxSessions = 100 })
			if err == nil {
				t.Fatalf("no failure:\n%s", f.order())
			}
			if !strings.Contains(err.Error(), c.contain) {
				t.Fatalf("error %q lacks %q", err, c.contain)
			}
			if !strings.Contains(f.order(), "FAILED "+c.failIn) {
				t.Fatalf("failed in the wrong step (want %q):\n%s", c.failIn, f.order())
			}
			if c.notAfter != "" && at(f.calls, c.notAfter) >= 0 {
				t.Fatalf("%q ran after the failure:\n%s", c.notAfter, f.order())
			}
			if c.maint != f.maint {
				t.Fatalf("maintenance left %v, want %v:\n%s", f.maint, c.maint, f.order())
			}
			if c.maint && !strings.Contains(err.Error(), "stays in maintenance") {
				t.Fatalf("the error does not say the pair stays in maintenance: %v", err)
			}
		})
	}
}

func TestAPIRestartMidInstallIsFollowed(t *testing.T) {
	f := newFnodes("1.0.0")
	if _, err := f.run(relEntry("1.1.0", "")); err != nil {
		t.Fatalf("%v\n%s", err, f.order())
	}
	// a node whose job list is gone after the restart (no answer for the job) is settled by its installed version
	f2 := newFnodes("1.0.0")
	if _, err := f2.run(relEntry("1.1.0", ""), func(u *ClusterUpgrade) { u.Poll = time.Second }); err != nil {
		t.Fatal(err)
	}
}

func TestNeverComesBack(t *testing.T) {
	f := newFnodes("1.0.0")
	// the node's API never answers again after the install starts
	g := &neverBack{fnodes: f}
	u := NewClusterUpgrade("ims", relEntry("1.1.0", ""), g)
	u.Clock = f.clk
	u.InstallTimeout, u.CheckTimeout = time.Minute, time.Minute
	var err error
	for _, st := range u.Steps() {
		if err = st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(string) {}}); err != nil {
			break
		}
	}
	if err == nil || !strings.Contains(err.Error(), "gave up") || !strings.Contains(err.Error(), "stays in maintenance") {
		t.Fatalf("got %v", err)
	}
}

type neverBack struct{ *fnodes }

func (n *neverBack) Progress(context.Context, string, string) (NodeJob, error) {
	return NodeJob{}, errors.New("connection refused")
}

func TestInstalledVersionDecidesAfterAJobOutlivesItsRecord(t *testing.T) {
	// the node's job record is gone (its API restarted): Progress says unknown forever, but State shows the new version
	f := newFnodes("1.0.0")
	g := &lostRecord{fnodes: f}
	u := NewClusterUpgrade("ims", relEntry("1.1.0", ""), g)
	u.Clock = f.clk
	u.InstallTimeout = time.Minute
	for _, st := range u.Steps() {
		if err := st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(string) {}}); err != nil {
			t.Fatalf("%s: %v\n%s", st.Name, err, f.order())
		}
	}
	if f.n["a"].version != "1.1.0" {
		t.Fatalf("a runs %s", f.n["a"].version)
	}
}

type lostRecord struct{ *fnodes }

func (l *lostRecord) Progress(ctx context.Context, node, _ string) (NodeJob, error) {
	n := l.n[node]
	if n.jobState == "running" {
		n.jobState = "done"
		n.prev, n.version = n.version, n.newVersion
	}
	return NodeJob{State: "unknown"}, nil
}

func TestSingleNodeInPlace(t *testing.T) {
	f := newFnodes("1.0.0")
	f.single = true
	details, err := f.run(relEntry("1.1.0", ""))
	if err != nil {
		t.Fatalf("%v\n%s", err, f.order())
	}
	if at(f.calls, "maintenance") >= 0 || at(f.calls, "switchover") >= 0 {
		t.Fatalf("a single node has no maintenance or switchover:\n%s", f.order())
	}
	if !strings.Contains(f.calls[at(f.calls, "install a")], "force=false") {
		t.Fatalf("single nodes are not forced: %v", f.calls)
	}
	if !strings.Contains(strings.Join(details, "\n"), "Single Node") || f.n["a"].version != "1.1.0" {
		t.Fatalf("details %v, a=%+v", details, f.n["a"])
	}
}

func TestSingleNodeFailureStops(t *testing.T) {
	f := newFnodes("1.0.0")
	f.single = true
	f.n["a"].jobErr = "disk full"
	_, err := f.run(relEntry("1.1.0", ""))
	if err == nil || !strings.Contains(err.Error(), "disk full") || at(f.calls, "step Check the node\n") >= 0 {
		t.Fatalf("got %v\n%s", err, f.order())
	}
	f2 := newFnodes("1.0.0")
	f2.single = true
	f2.n["a"].unhealthy = true
	if _, err := f2.run(relEntry("1.1.0", "")); err == nil {
		t.Fatal("an unhealthy single node was upgraded")
	}
}

func TestActiveFirstOrder(t *testing.T) {
	f := newFnodes("1.0.0")
	details, err := f.run(relEntry("2.0.0", release.ActiveFirst))
	if err != nil {
		t.Fatalf("%v\n%s", err, f.order())
	}
	if at(f.calls, "install a") > at(f.calls, "install b") || at(f.calls, "switchover") >= 0 {
		t.Fatalf("active first, no switchover:\n%s", f.order())
	}
	if !strings.Contains(f.calls[at(f.calls, "install a")], "force=true") {
		t.Fatalf("the active node needs the force flag: %v", f.calls)
	}
	if !strings.Contains(strings.Join(details, "\n"), "short outage") {
		t.Fatalf("the outage is declared: %v", details)
	}
}

func TestRefusals(t *testing.T) {
	f := newFnodes("1.1.0")
	if _, err := f.run(relEntry("1.1.0", "")); !errors.Is(err, errNothingToDo) {
		t.Fatalf("same version: %v", err)
	}
	f = newFnodes("1.2.0")
	if _, err := f.run(relEntry("1.1.0", "")); err == nil || !strings.Contains(err.Error(), "not newer") {
		t.Fatalf("downgrade: %v", err)
	}
	f = newFnodes("1.0.0")
	f.n["b"].role = "active"
	if _, err := f.run(relEntry("1.1.0", "")); err == nil || !strings.Contains(err.Error(), "one active and one standby") {
		t.Fatalf("two actives: %v", err)
	}
	f = newFnodes("1.0.0")
	rel := relEntry("1.1.0", "")
	rel.Manifest.MinUpgradeFrom = "1.0.5"
	if _, err := f.run(rel); err == nil || !strings.Contains(err.Error(), "go to 1.0.5 first") {
		t.Fatalf("min_upgrade_from: %v", err)
	}
	f = newFnodes("1.0.0")
	rel = relEntry("1.1.0", "")
	rel.Manifest.Product = "easydns"
	if _, err := f.run(rel); err == nil {
		t.Fatal("a release for another product was accepted")
	}
}

// A second run after the first half (the standby is done, the active node is not) continues from there.
func TestRerunContinuesAfterAnInterruptedUpgrade(t *testing.T) {
	f := newFnodes("1.0.0")
	f.n["b"].version, f.n["b"].staged = "1.1.0", true
	if _, err := f.run(relEntry("1.1.0", "")); err != nil {
		t.Fatalf("%v\n%s", err, f.order())
	}
	if at(f.calls, "install b") >= 0 || at(f.calls, "install a") < 0 {
		t.Fatalf("only the active node is installed:\n%s", f.order())
	}
	if at(f.calls, "switchover b") < 0 || at(f.calls, "switchover b") > at(f.calls, "install a") {
		t.Fatalf("the upgraded standby takes over before the active node is installed:\n%s", f.order())
	}
	if f.n["a"].version != "1.1.0" {
		t.Fatalf("a=%+v", f.n["a"])
	}
}

func TestRollbackStandbyFirst(t *testing.T) {
	f := newFnodes("1.1.0")
	f.n["a"].prev, f.n["b"].prev = "1.0.0", "1.0.0"
	details, err := f.run(relEntry("1.1.0", ""), func(u *ClusterUpgrade) { u.Rollback = true })
	if err != nil {
		t.Fatalf("%v\n%s", err, f.order())
	}
	if at(f.calls, "rollback b") < 0 || at(f.calls, "rollback b") > at(f.calls, "switchover b") || at(f.calls, "switchover b") > at(f.calls, "rollback a") {
		t.Fatalf("rollback order:\n%s", f.order())
	}
	if at(f.calls, "push") >= 0 {
		t.Fatalf("a rollback pushes nothing:\n%s", f.order())
	}
	if f.n["a"].version != "1.0.0" || f.n["b"].version != "1.0.0" {
		t.Fatalf("versions %s %s", f.n["a"].version, f.n["b"].version)
	}
	_ = details
}

func TestRollbackFailureStopsInMaintenance(t *testing.T) {
	f := newFnodes("1.1.0")
	f.n["b"].jobErr = "no previous release"
	_, err := f.run(relEntry("1.1.0", ""), func(u *ClusterUpgrade) { u.Rollback = true })
	if err == nil || !strings.Contains(err.Error(), "no previous release") || !f.maint {
		t.Fatalf("got %v maint=%v", err, f.maint)
	}
}

// ---- EasyManager's own pair: the job cannot follow its own node's install or outlive its switchover

type capsNodes struct {
	*fnodes
	stopAfter, detached, noMaint bool
	self                         string
}

func (c *capsNodes) StopAfterSwitch() bool     { return c.stopAfter }
func (c *capsNodes) Detached(node string) bool { return c.detached && node == c.self }
func (c *capsNodes) NoMaintenance() bool       { return c.noMaint }

func TestManagerPairStopsAfterTheSwitch(t *testing.T) {
	f := newFnodes("1.0.0")
	c := &capsNodes{fnodes: f, stopAfter: true, noMaint: true, self: "a"}
	u := NewClusterUpgrade("ims", relEntry("1.1.0", ""), c)
	u.Clock = f.clk
	var details []string
	for _, st := range u.Steps() {
		if st.Name == "Turn maintenance on" {
			t.Fatal("a manager pair has no maintenance step")
		}
		if err := st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(s string) { details = append(details, s) }}); err != nil {
			t.Fatalf("%s: %v\n%s", st.Name, err, f.order())
		}
	}
	if at(f.calls, "install b") < 0 || at(f.calls, "switchover b") < 0 || at(f.calls, "install a") >= 0 || at(f.calls, "maintenance") >= 0 {
		t.Fatalf("the standby is upgraded and takes over; the old active node is left for the new active node:\n%s", f.order())
	}
	if !strings.Contains(strings.Join(details, "\n"), "run the upgrade again on node B") {
		t.Fatalf("the hand-over says what is left: %v", details)
	}
	// the run on the new active node (b) upgrades node a and needs no switch back
	f.n["b"].version = "1.1.0"
	c2 := &capsNodes{fnodes: f, stopAfter: true, noMaint: true, self: "b"}
	f.calls = nil
	u2 := NewClusterUpgrade("ims", relEntry("1.1.0", ""), c2)
	u2.Clock = f.clk
	for _, st := range u2.Steps() {
		if err := st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(string) {}}); err != nil {
			t.Fatalf("%s: %v\n%s", st.Name, err, f.order())
		}
	}
	if at(f.calls, "install a") < 0 || at(f.calls, "switchover") >= 0 || f.n["a"].version != "1.1.0" {
		t.Fatalf("the second run installs a and switches nothing:\n%s", f.order())
	}
}

func TestSingleManagerHandsTheInstallOver(t *testing.T) {
	f := newFnodes("1.0.0")
	f.single = true
	c := &capsNodes{fnodes: f, detached: true, self: "a"}
	u := NewClusterUpgrade("ims", relEntry("1.1.0", ""), c)
	u.Clock = f.clk
	var details []string
	for _, st := range u.Steps() {
		if err := st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(s string) { details = append(details, s) }}); err != nil {
			t.Fatalf("%s: %v", st.Name, err)
		}
	}
	if !strings.Contains(strings.Join(details, "\n"), "Handed over") || at(f.calls, "install a") < 0 {
		t.Fatalf("%v\n%s", details, f.order())
	}
}

// The products answer GET /system/releases and GET /system/upgrade with an envelope and a "last" job (their
// docs/guides/upgrade.md); a bare list or job (older shapes) reads the same.
func TestProductReleaseAndUpgradeShapesDecode(t *testing.T) {
	rows, running, err := decodeReleases([]byte(`{"releases":[{"version":"1.4.0","status":"installed"},{"version":"1.5.0","status":"staged"}],"running_version":"1.4.0","trusted_keys":["k"]}`))
	if err != nil || running != "1.4.0" || len(rows) != 2 || rows[1].Status != "staged" {
		t.Fatalf("%v %q %+v", err, running, rows)
	}
	if rows, _, err := decodeReleases([]byte(`[{"version":"1.4.0","status":"installed"}]`)); err != nil || len(rows) != 1 {
		t.Fatalf("bare list: %v %+v", err, rows)
	}
	u, run, found := decodeUpgrade([]byte(`{"running_version":"1.5.0","last":{"job_id":"j1","state":"failed","error":"release.health_failed: no. rolled back to 1.4.0"}}`))
	if !found || run != "1.5.0" || u.JobID != "j1" {
		t.Fatalf("%+v %q %v", u, run, found)
	}
	if j := mapNodeJob(u, "j1"); j.State != "failed" || !j.RolledBack {
		t.Fatalf("a failed install that rolled itself back: %+v", j)
	}
	if _, run, found := decodeUpgrade([]byte(`{"running_version":"1.5.0"}`)); found || run != "1.5.0" {
		t.Fatalf("no job yet: %q %v", run, found)
	}
	if u, _, found := decodeUpgrade([]byte(`{"job_id":"j2","state":"running"}`)); !found || u.JobID != "j2" {
		t.Fatalf("flat job: %+v", u)
	}
}

// The lab core: 13 sessions before the switch, 9 back after the wait, all of them a few minutes later. More than half
// back means the new node serves: the job warns and finishes instead of leaving the pair in maintenance.
func TestPairSlowReconnectWarnsAndFinishes(t *testing.T) {
	f := newFnodes("1.0.0")
	f.load, f.loadBack = Load{Sessions: 13, Known: true}, Load{Sessions: 9, Known: true}
	details, err := f.run(relEntry("1.1.0", ""), func(u *ClusterUpgrade) { u.ReconnectTimeout = 30 * time.Second })
	if err != nil {
		t.Fatalf("a slow reconnect with most devices back must not fail the upgrade: %v\n%s", err, f.order())
	}
	if at(f.calls, "install a") < 0 || f.maint || f.n["a"].version != "1.1.0" {
		t.Fatalf("the other node is upgraded and maintenance ends: maint=%v a=%+v\n%s", f.maint, f.n["a"], f.order())
	}
	if !strings.Contains(strings.Join(details, "\n"), "9 of 13 sessions are back after 30s: the new node serves") {
		t.Fatalf("the shortfall is reported: %v", details)
	}
}

func TestTrafficBack(t *testing.T) {
	for _, c := range []struct {
		got, want int64
		back      bool
	}{{40, 40, true}, {36, 40, true}, {35, 40, false}, {12, 13, true}, {11, 13, false}, {1, 2, true}, {0, 1, true}, {0, 2, false}} {
		if g := trafficBack(c.got, c.want); g != c.back {
			t.Errorf("trafficBack(%d, %d) = %v, want %v", c.got, c.want, g, c.back)
		}
	}
}
