package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/release"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
)

const (
	oldCommit = "1111111111111111111111111111111111111111"
	newCommit = "2222222222222222222222222222222222222222"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time { return c.t }
func (c *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	c.t = c.t.Add(d)
	return nil
}

type fakeNode struct {
	role, commit  string
	eligible      bool
	eligibleAfter int // ha reads of the standby before it can take over
	haReads       int
	eligibleFn    func(reads int) bool // when set, decides eligibility by the ha read count
	jobPolls      int
	jobFail       bool
	jobLost       bool // the job list is gone after the upgrade (the API restarted)
	jobCut        bool // the kit kept its jobs and marked the upgrade's job interrupted by the restart
	pending       bool
	unhealthy     bool // the HA check fails
	clients       int
	ctl           string   // the kit's controller report: "" (an older kit says nothing), "stale" or "current"
	stopFailed    []string // units a stop left "failed": shown while the node is standby (a start on the active node resets them)
	broken        []string // units that show "failed" whatever the role
}

// fakePair is two ePDG nodes' management APIs.
type fakePair struct {
	mu         sync.Mutex
	clk        *fakeClock
	n          map[string]*fakeNode
	calls      []string
	refuseSw   bool
	breakNew   bool
	switched   bool
	reconnects int // clients on the new active node after the switchover
	single     bool
}

func newPair() *fakePair {
	return &fakePair{clk: &fakeClock{t: time.Unix(1000, 0)}, reconnects: 40, n: map[string]*fakeNode{
		"a": {role: "active", commit: oldCommit, eligible: false, clients: 40},
		"b": {role: "standby", commit: oldCommit, eligibleAfter: 2},
	}}
}

func (f *fakePair) EpdgOwnedNodes() []string {
	if f.single {
		return []string{"a"}
	}
	return []string{"a", "b"}
}

func (f *fakePair) log(s string) { f.calls = append(f.calls, s) }

func notFound() error    { return &EpdgError{Status: 404, Detail: "no such job"} }
func unavailable() error { return &EpdgError{Status: 503, Detail: "standby"} }

func (f *fakePair) EpdgCall(_ context.Context, letter, method, path string, in, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	nd := f.n[letter]
	put := func(v any) error {
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, out)
	}
	switch method + " " + path {
	case "GET /api/v1/status":
		units := []map[string]any{}
		if nd.role != "standby" || !slices.Contains(nd.stopFailed, "epdg-main.service") {
			units = append(units, map[string]any{"name": "epdg-main.service", "active": "active"})
		}
		if nd.role == "standby" {
			for _, n := range nd.stopFailed {
				units = append(units, map[string]any{"name": n, "active": "failed"})
			}
		}
		for _, n := range nd.broken {
			units = append(units, map[string]any{"name": n, "active": "failed"})
		}
		return put(map[string]any{"role": nd.role, "kit": map[string]any{"commit": nd.commit, "dirty": false}, "units": units})
	case "GET /api/v1/ha":
		if nd.role == "standby" {
			nd.haReads++
			nd.eligible = nd.haReads > nd.eligibleAfter
			if nd.eligibleFn != nil {
				nd.eligible = nd.eligibleFn(nd.haReads)
			}
		}
		if f.single {
			// a single node runs no HA pair
			return put(map[string]any{"paired": false, "status": map[string]any{"role": nd.role}, "check": map[string]any{"ok": false}})
		}
		po := f.n[map[string]string{"a": "b", "b": "a"}[letter]]
		peer := map[string]any{"role": po.role, "eligible": po.eligible || po.role == "active", "caught_up": true, "identity_ok": true}
		h := map[string]any{"paired": true, "status": map[string]any{"role": nd.role, "eligible": nd.eligible, "not_eligible": "Image Missing", "peer": peer}, "check": map[string]any{"ok": !nd.unhealthy, "output": "check failed"}}
		if nd.ctl != "" {
			h["controller"] = map[string]any{"running": true, "stale": nd.ctl == "stale", "installed_version": "v0.5.6"}
		}
		return put(h)
	case "GET /api/v1/epdg/health":
		if nd.role == "standby" {
			return unavailable()
		}
		return put(map[string]any{"status": "ok"})
	case "GET /api/v1/epdg/status":
		if nd.role == "standby" {
			return unavailable()
		}
		c := nd.clients
		if f.single && nd.commit == newCommit {
			c = f.reconnects
		}
		if f.switched {
			c = f.reconnects
		}
		return put(map[string]any{"active_clients": c})
	case "POST /api/v1/upgrade":
		f.log(fmt.Sprintf("upgrade %s %v", letter, in))
		nd.pending = true
		nd.jobPolls = 0
		return put(map[string]any{"job_id": "j-" + letter})
	case "GET /api/v1/jobs/j-" + letter:
		nd.jobPolls++
		if nd.jobPolls == 1 {
			return put(map[string]any{"state": "running"})
		}
		if nd.jobFail {
			return put(map[string]any{"state": "failed", "error": "install.sh failed", "log": []string{"boom"}})
		}
		nd.commit, nd.pending = newCommit, false
		if nd.jobLost {
			return notFound()
		}
		if nd.jobCut {
			return put(map[string]any{"state": "failed", "error": "the API restarted while this job ran, so its result is unknown: check the node"})
		}
		return put(map[string]any{"state": "done"})
	case "POST /api/v1/ha/restart-controller":
		f.log("restart-controller " + letter)
		if nd.role == "active" {
			return &EpdgError{Status: 409, Code: "ha.active", Detail: "this node is the active node"}
		}
		if nd.ctl != "" {
			nd.ctl = "current"
		}
		return put(map[string]any{"job_id": "rc-" + letter})
	case "GET /api/v1/jobs/rc-" + letter:
		return put(map[string]any{"state": "done"})
	case "POST /api/v1/ha/switchover":
		f.log("switchover " + letter)
		if f.refuseSw {
			return put(map[string]any{"accepted": false, "reason": "the standby is not caught up"})
		}
		o := f.n[map[string]string{"a": "b", "b": "a"}[letter]]
		nd.role, o.role, f.switched = "standby", "active", true
		o.unhealthy = f.breakNew
		return put(map[string]any{"accepted": true})
	}
	return fmt.Errorf("fake: unexpected %s %s", method, path)
}

func (f *fakePair) run(t *testing.T) ([]string, error) {
	t.Helper()
	u := NewEpdgUpgrade(f, "main", newCommit)
	u.Clock = f.clk
	var details []string
	for _, st := range u.Steps() {
		name := st.Name
		err := st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(s string) { details = append(details, name+": "+s) }})
		f.log("step " + name)
		if err != nil {
			f.log("FAILED " + name)
			return details, err
		}
	}
	return details, nil
}

func (f *fakePair) order() string { return strings.Join(f.calls, "\n") }

func idx(calls []string, prefix string) int {
	for i, c := range calls {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}
	return -1
}

func TestUpgradeHappyPathOrder(t *testing.T) {
	f := newPair()
	details, err := f.run(t)
	if err != nil {
		t.Fatalf("upgrade failed: %v\n%s", err, f.order())
	}
	up1, sw, up2 := idx(f.calls, "upgrade a"), idx(f.calls, "switchover a"), idx(f.calls, "upgrade b")
	if up1 < 0 || sw < 0 || up2 < 0 || !(up1 < sw && sw < up2) {
		t.Fatalf("the order is active upgrade, switchover, other upgrade: %d %d %d\n%s", up1, sw, up2, f.order())
	}
	if !strings.Contains(f.calls[up1], "expected_commit") {
		t.Fatalf("the ref is pinned: %s", f.calls[up1])
	}
	if f.n["a"].commit != newCommit || f.n["b"].commit != newCommit || f.n["b"].role != "active" {
		t.Fatalf("end state: %+v %+v", f.n["a"], f.n["b"])
	}
	if !strings.Contains(strings.Join(details, "\n"), "40 of 40 clients") {
		t.Fatalf("the reconnect is reported: %v", details)
	}
	if f.clk.t.Equal(time.Unix(1000, 0)) {
		t.Fatal("the waits ran on the fake clock")
	}
}

func TestUpgradeStartsWithTheStandbyActiveB(t *testing.T) {
	f := newPair()
	f.n["a"].role, f.n["b"].role = "standby", "active"
	f.n["a"].eligibleAfter, f.n["b"].clients = 0, 40
	if _, err := f.run(t); err != nil {
		t.Fatal(err)
	}
	if idx(f.calls, "upgrade b") > idx(f.calls, "switchover b") || idx(f.calls, "switchover b") > idx(f.calls, "upgrade a") {
		t.Fatalf("B is active, so B first:\n%s", f.order())
	}
}

func TestUpgradeFirstNodeJobFailsLeavesOldActive(t *testing.T) {
	f := newPair()
	f.n["a"].jobFail = true
	_, err := f.run(t)
	if err == nil || !strings.Contains(err.Error(), "install.sh failed") {
		t.Fatalf("the failure is reported: %v", err)
	}
	if idx(f.calls, "switchover") >= 0 || idx(f.calls, "upgrade b") >= 0 {
		t.Fatalf("nothing else runs after a failed step:\n%s", f.order())
	}
	if f.n["a"].role != "active" {
		t.Fatal("the old active keeps serving")
	}
}

func TestUpgradeStandbyNeverGetsTheImage(t *testing.T) {
	f := newPair()
	f.n["b"].eligibleAfter = 1 << 30
	_, err := f.run(t)
	if err == nil || !strings.Contains(err.Error(), "Image Missing") || !strings.Contains(err.Error(), "keeps serving") {
		t.Fatalf("the wait times out and says why: %v", err)
	}
	if idx(f.calls, "switchover") >= 0 || f.n["a"].role != "active" {
		t.Fatalf("no switchover without the image:\n%s", f.order())
	}
}

func TestUpgradeSwitchoverRefused(t *testing.T) {
	f := newPair()
	f.refuseSw = true
	_, err := f.run(t)
	if err == nil || !strings.Contains(err.Error(), "not caught up") {
		t.Fatalf("the refusal is reported: %v", err)
	}
	if idx(f.calls, "upgrade b") >= 0 || f.n["a"].role != "active" {
		t.Fatal("the old active serves and the other node is not touched")
	}
}

func TestUpgradeNewActiveUnhealthyStopsBeforeTheSecondNode(t *testing.T) {
	f := newPair()
	f.n["b"].unhealthy = true
	f.n["b"].eligibleAfter = 0
	// the check fails on B from the start: the pair is refused before anything changes
	_, err := f.run(t)
	if err == nil || !strings.Contains(err.Error(), "node B") {
		t.Fatalf("a failing node stops the upgrade: %v", err)
	}
	if idx(f.calls, "switchover") >= 0 {
		t.Fatalf("no switchover onto an unhealthy node:\n%s", f.order())
	}
}

func TestUpgradeClientsDoNotReconnect(t *testing.T) {
	f := newPair()
	f.reconnects = 3
	_, err := f.run(t)
	if err == nil || !strings.Contains(err.Error(), "3 of 40 clients are back") {
		t.Fatalf("the reconnect check fails: %v", err)
	}
	if idx(f.calls, "upgrade b") >= 0 {
		t.Fatal("the second node waits until the clients are back")
	}
	if f.n["b"].role != "active" {
		t.Fatal("the new active keeps serving")
	}
}

func TestUpgradeJobListLostAfterAPIRestart(t *testing.T) {
	f := newPair()
	f.n["a"].jobLost = true
	if _, err := f.run(t); err != nil {
		t.Fatalf("a restarted node API that runs the new commit is a success: %v", err)
	}
}

func TestUpgradeJobInterruptedByItsOwnRestart(t *testing.T) {
	f := newPair()
	f.n["a"].jobCut = true
	if _, err := f.run(t); err != nil {
		t.Fatalf("a job the restart cut short, on a node now at the new commit, is a success: %v", err)
	}
}

func TestUpgradeRefusesTwoActives(t *testing.T) {
	f := newPair()
	f.n["b"].role = "active"
	_, err := f.run(t)
	if err == nil || !strings.Contains(err.Error(), "one active and one standby") {
		t.Fatalf("got %v", err)
	}
}

func TestUpgradeIgnoresAStandbysStoppedActiveOnlyUnits(t *testing.T) {
	// The lab, 2026-12-29: older units left epdg-main "failed" on the standby after every switchover (docker compose up
	// exits 130 when its container stops) and the upgrade that fixes the units refused to start because of it.
	f := newPair()
	f.n["b"].stopFailed = []string{"epdg-main.service", "epdg-aaa.service"}
	f.n["a"].broken = []string{"epdg-serve.service"} // active-standby: nothing runs it
	if _, err := f.run(t); err != nil {
		t.Fatalf("a standby's stopped active-only unit is no fault: %v\n%s", err, f.order())
	}
}

func TestUpgradeRefusesAFailedUnitThatMatters(t *testing.T) {
	for _, c := range []struct{ node, unit string }{
		{"a", "epdg-main.service"},         // the active node's ePDG
		{"b", "easycore-epdg-api.service"}, // a unit that runs on every node
	} {
		f := newPair()
		f.n[c.node].broken = []string{c.unit}
		_, err := f.run(t)
		if err == nil || !strings.Contains(err.Error(), "unit "+c.unit+" has failed") {
			t.Fatalf("node %s, %s: got %v", c.node, c.unit, err)
		}
	}
}

func TestUpgradeNeedsAPinnedCommit(t *testing.T) {
	f := newPair()
	u := NewEpdgUpgrade(f, "main", "main")
	u.Clock = f.clk
	err := u.preflight(context.Background(), func(string) {})
	if err == nil {
		t.Fatal("an unpinned ref is refused")
	}
}

func TestLatestKitCommit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/vnd.github.sha" {
			http.Error(w, "x", 400)
			return
		}
		_, _ = w.Write([]byte(newCommit + "\n"))
	}))
	defer srv.Close()
	old := EpdgLatestURL
	EpdgLatestURL = srv.URL
	defer func() { EpdgLatestURL = old }()
	var c latestCache
	got, err := c.get(context.Background(), time.Unix(0, 0))
	if err != nil || got != newCommit {
		t.Fatalf("got %q %v", got, err)
	}
	srv.Close()
	if got, err = c.get(context.Background(), time.Unix(10, 0)); err != nil || got != newCommit {
		t.Fatalf("the answer is cached for a minute: %q %v", got, err)
	}
	if _, err = c.get(context.Background(), time.Unix(100, 0)); err == nil || errors.Is(err, nil) {
		t.Fatal("after the cache the failure shows")
	}
}

func TestUpgradeNewActiveBreaksAfterSwitchover(t *testing.T) {
	f := newPair()
	f.breakNew = true
	_, err := f.run(t)
	if err == nil || !strings.Contains(err.Error(), "node B: the HA check fails") || !strings.Contains(err.Error(), "the upgrade stops here") {
		t.Fatalf("got %v", err)
	}
	if idx(f.calls, "upgrade b") >= 0 {
		t.Fatal("the second node is not touched after a bad switchover")
	}
}

func newSingle() *fakePair {
	return &fakePair{single: true, clk: &fakeClock{t: time.Unix(1000, 0)}, reconnects: 40, n: map[string]*fakeNode{
		"a": {role: "single", commit: oldCommit, clients: 40},
	}}
}

func (f *fakePair) runSingle(t *testing.T) ([]string, error) {
	t.Helper()
	u := NewEpdgUpgrade(f, "main", newCommit)
	if !u.Single {
		t.Fatal("one owned node is a single-node upgrade")
	}
	u.Clock = f.clk
	var details []string
	for _, st := range u.Steps() {
		name := st.Name
		err := st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(s string) { details = append(details, name+": "+s) }})
		f.log("step " + name)
		if err != nil {
			f.log("FAILED " + name)
			return details, err
		}
	}
	return details, nil
}

func TestSingleNodeUpgradesInPlace(t *testing.T) {
	f := newSingle()
	details, err := f.runSingle(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, f.order())
	}
	if idx(f.calls, "switchover") >= 0 {
		t.Fatalf("a single node has nothing to switch to:\n%s", f.order())
	}
	if f.n["a"].commit != newCommit {
		t.Fatal("the node is upgraded")
	}
	all := strings.Join(details, "\n")
	for _, want := range []string{"Single Node: Wi-Fi Calling is down during the upgrade", "Connected Clients: 40", "40 of 40 clients are connected again"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	if f.clk.t.Equal(time.Unix(1000, 0)) {
		t.Fatal("the node API restart settle ran on the fake clock")
	}
	if !strings.Contains(f.calls[idx(f.calls, "upgrade a")], "expected_commit") {
		t.Fatal("the commit is pinned")
	}
}

func TestSingleNodeSurvivesTheAPIRestart(t *testing.T) {
	f := newSingle()
	f.n["a"].jobLost = true
	if _, err := f.runSingle(t); err != nil {
		t.Fatalf("a restarted node API that runs the new commit is a success: %v", err)
	}
}

func TestSingleNodeJobFailureStops(t *testing.T) {
	f := newSingle()
	f.n["a"].jobFail = true
	_, err := f.runSingle(t)
	if err == nil || !strings.Contains(err.Error(), "install.sh failed") {
		t.Fatalf("got %v", err)
	}
}

func TestSingleNodeClientsDoNotReconnect(t *testing.T) {
	f := newSingle()
	f.reconnects = 5
	_, err := f.runSingle(t)
	if err == nil || !strings.Contains(err.Error(), "5 of 40 clients are back") {
		t.Fatalf("got %v", err)
	}
}

func TestSingleNodeRefusals(t *testing.T) {
	f := newSingle()
	f.n["a"].unhealthy = true // not paired, so the HA check is not used: units decide
	if _, err := f.runSingle(t); err != nil {
		t.Fatalf("an unpaired node is not failed for the HA check: %v", err)
	}
	g := newSingle()
	u := NewEpdgUpgrade(g, "main", "main")
	u.Clock = g.clk
	if err := u.preflight(context.Background(), func(string) {}); err == nil {
		t.Fatal("an unpinned ref is refused")
	}
}

// ---- release bundles

func bundleEntry(commit string) *relstore.Release {
	m := &release.Manifest{Product: "easycore-epdg", Version: "1.5.0+easycore.222222222222", Commit: commit}
	return &relstore.Release{ID: "epdg-1.5.0+easycore.222222222222", Product: relstore.KindEPDG, Version: m.Version, SHA256: strings.Repeat("cd", 32), Manifest: m}
}

func (f *fakePair) runBundle(rel *relstore.Release, push func(string) error) ([]string, error) {
	u := NewEpdgUpgrade(f, "", "")
	u.Clock = f.clk
	u.Bundle, u.RestartController = rel, true
	u.Push = func(_ context.Context, node string, r *relstore.Release) error {
		f.log("push " + node + " " + r.Version)
		return push(node)
	}
	var details []string
	for _, st := range u.Steps() {
		name := st.Name
		err := st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(s string) { details = append(details, name+": "+s) }})
		f.log("step " + name)
		if err != nil {
			f.log("FAILED " + name)
			return details, err
		}
	}
	return details, nil
}

func TestBundleUpgradeUploadsThenInstallsByRelease(t *testing.T) {
	f := newPair()
	_, err := f.runBundle(bundleEntry(newCommit), func(string) error { return nil })
	if err != nil {
		t.Fatalf("%v\n%s", err, f.order())
	}
	pa, ua, sw, pb, ub, rc := idx(f.calls, "push a"), idx(f.calls, "upgrade a"), idx(f.calls, "switchover a"), idx(f.calls, "push b"), idx(f.calls, "upgrade b"), idx(f.calls, "restart-controller")
	if !(pa >= 0 && pa < ua && ua < sw && sw < pb && pb < ub && ub < rc) {
		t.Fatalf("order: push, upgrade the active node, switchover, push, upgrade the other, restart the controller:\n%s", f.order())
	}
	if !strings.Contains(f.calls[ua], "release:1.5.0+easycore.222222222222") || strings.Contains(f.calls[ua], "ref") {
		t.Fatalf("the install names the staged release, not a ref: %s", f.calls[ua])
	}
	if !strings.HasPrefix(f.calls[rc], "restart-controller a") {
		t.Fatalf("the old active node (the standby now) restarts its controller: %s", f.calls[rc])
	}
}

func TestBundleRefusals(t *testing.T) {
	f := newPair()
	if _, err := f.runBundle(bundleEntry(""), func(string) error { return nil }); err == nil || !strings.Contains(err.Error(), "full 40-character commit") {
		t.Fatalf("a bundle with no commit: %v", err)
	}
	f = newPair()
	r := bundleEntry(newCommit)
	r.Product = relstore.KindIMS
	if _, err := f.runBundle(r, func(string) error { return nil }); err == nil {
		t.Fatal("a non-ePDG release was accepted")
	}
	f = newPair()
	_, err := f.runBundle(bundleEntry(newCommit), func(string) error { return errors.New("sha256 mismatch") })
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") || idx(f.calls, "upgrade") >= 0 {
		t.Fatalf("a failed push stops before any install: %v\n%s", err, f.order())
	}
}

func TestBundleSingleNodeHasNoControllerRestart(t *testing.T) {
	f := newPair()
	f.single = true
	if _, err := f.runBundle(bundleEntry(newCommit), func(string) error { return nil }); err != nil {
		t.Fatalf("%v\n%s", err, f.order())
	}
	if idx(f.calls, "restart-controller") >= 0 || idx(f.calls, "push a") < 0 {
		t.Fatalf("\n%s", f.order())
	}
}

// The standby must stay eligible for the settle window: an eligible reading
// that is followed by a not-eligible one (the files arrived after it) does
// not count, and the window starts again.
func TestWaitSyncSettleRestartsOnNotEligible(t *testing.T) {
	f := newPair()
	// Reads 1-4 eligible (12 s at a 3 s poll), read 5 not (the image is missing now), then eligible for good.
	f.n["b"].eligibleFn = func(r int) bool { return r != 5 }
	f.run(t)
	reads := f.n["b"].haReads
	// The settle window (40 s, 3 s poll) needs 14 reads after read 5: without the restart it would be ~15 in all.
	if reads < 5+14 {
		t.Fatalf("the settle window did not restart after the not-eligible reading: %d reads", reads)
	}
	if f.n["b"].role != "active" {
		t.Fatal("the upgrade still completes")
	}
}

func TestWaitSyncSettleTimesOutWhileFlapping(t *testing.T) {
	f := newPair()
	f.n["b"].eligibleFn = func(r int) bool { return r%10 != 0 } // never eligible for 40 s in a row
	_, err := f.run(t)
	if err == nil || !strings.Contains(err.Error(), "gave up") || idx(f.calls, "switchover") >= 0 {
		t.Fatalf("err %v\n%s", err, f.order())
	}
}

func TestWaitSyncSettleDefault(t *testing.T) {
	if u := NewEpdgUpgrade(newPair(), "main", newCommit); u.SyncSettle != 40*time.Second || u.SyncSettle <= 30*time.Second+5*time.Second {
		t.Fatalf("settle %s", u.SyncSettle)
	}
}

func TestUpgradeGoesOnWhenOneSleepingPhoneIsSlow(t *testing.T) {
	f := newPair()
	f.n["a"].clients, f.reconnects = 1, 0
	details, err := f.run(t)
	if err != nil {
		t.Fatalf("one phone that has not reconnected yet, with a healthy new active node, stops the upgrade: %v", err)
	}
	if idx(f.calls, "upgrade b") < 0 {
		t.Fatal("the second node is upgraded")
	}
	if !strings.Contains(strings.Join(details, "\n"), "0 of 1 clients are back") {
		t.Fatalf("the step says why it went on: %v", details)
	}
}

func TestUpgradeStillStopsWhenManyPhonesDoNotReturn(t *testing.T) {
	f := newPair()
	f.n["a"].clients, f.reconnects = 3, 0
	if _, err := f.run(t); err == nil || !strings.Contains(err.Error(), "0 of 3 clients are back") {
		t.Fatalf("three phones that do not return stop the upgrade: %v", err)
	}
}

func (f *fakePair) runRestartStep(t *testing.T) (string, error) {
	t.Helper()
	u := NewEpdgUpgrade(f, "", "")
	u.Clock = f.clk
	u.first, u.second = "a", "b"
	f.n["a"].role, f.n["b"].role = "standby", "active" // after the switchover
	var d string
	err := u.restartController(context.Background(), func(s string) { d = s })
	return d, err
}

func TestRefUpgradeRestartsAStaleStandbyController(t *testing.T) {
	for _, ctl := range []string{"stale", ""} { // a stale one, and a kit that does not say
		f := newPair()
		f.n["a"].ctl = ctl
		f.n["b"].ctl = "stale"
		d, err := f.runRestartStep(t)
		if err != nil || idx(f.calls, "restart-controller a") < 0 {
			t.Fatalf("ctl=%q: %v\n%s", ctl, err, f.order())
		}
		if !strings.Contains(d, "node B (the active node now) still runs the old controller") && !strings.Contains(d, "Node A restarted") {
			t.Fatalf("detail: %s", d)
		}
		if !strings.Contains(d, "restarts at its next turn as standby") {
			t.Fatalf("detail names the node that keeps the old controller: %s", d)
		}
	}
}

func TestRefUpgradeLeavesACurrentControllerAlone(t *testing.T) {
	f := newPair()
	f.n["a"].ctl, f.n["b"].ctl = "current", "current"
	d, err := f.runRestartStep(t)
	if err != nil || idx(f.calls, "restart-controller") >= 0 || !strings.Contains(d, "nothing to restart") || strings.Contains(d, "still runs the old") {
		t.Fatalf("%v %s\n%s", err, d, f.order())
	}
}

func (f *fakePair) runRefresh(t *testing.T, first string) (string, error) {
	t.Helper()
	u := NewEpdgUpgrade(f, "", "")
	u.Clock = f.clk
	u.first = first
	var d []string
	err := u.refreshControllers(context.Background(), func(s string) { d = append(d, s) })
	return strings.Join(d, "; "), err
}

func TestRefreshControllersBothCurrentDoesNothing(t *testing.T) {
	f := newPair()
	f.n["a"].ctl, f.n["b"].ctl = "current", "current"
	d, err := f.runRefresh(t, "a")
	if err != nil || len(f.calls) != 0 || !strings.Contains(d, "installed version") {
		t.Fatalf("%v %s\n%s", err, d, f.order())
	}
}

func TestRefreshControllersStaleStandbyOnlyRestartsIt(t *testing.T) {
	f := newPair()
	f.n["a"].role, f.n["b"].role = "active", "standby"
	f.n["a"].ctl, f.n["b"].ctl = "current", "stale"
	f.n["b"].eligible = true
	if _, err := f.runRefresh(t, "a"); err != nil {
		t.Fatal(err)
	}
	if idx(f.calls, "restart-controller b") < 0 || idx(f.calls, "switchover") >= 0 || idx(f.calls, "restart-controller a") >= 0 {
		t.Fatalf("\n%s", f.order())
	}
}

func TestRefreshControllersStaleActiveGoesThroughAHandoverAndBack(t *testing.T) {
	f := newPair()
	f.n["a"].role, f.n["b"].role = "standby", "active"
	f.n["a"].eligible, f.n["b"].eligible = true, true
	f.n["a"].ctl, f.n["b"].ctl = "stale", "stale" // the live case: both stale after the upgrade
	// the owner's preferred active node is b (it held the role when the upgrade ran)
	if _, err := f.runRefresh(t, "b"); err != nil {
		t.Fatalf("%v\n%s", err, f.order())
	}
	ra, sw1, rb, sw2 := idx(f.calls, "restart-controller a"), idx(f.calls, "switchover b"), idx(f.calls, "restart-controller b"), idx(f.calls, "switchover a")
	if !(ra >= 0 && ra < sw1 && sw1 < rb && rb < sw2) {
		t.Fatalf("order: standby restart, handover, old active restart, hand back:\n%s", f.order())
	}
	if f.n["b"].role != "active" || f.n["a"].role != "standby" || f.n["a"].ctl != "current" || f.n["b"].ctl != "current" {
		t.Fatalf("%+v %+v", f.n["a"], f.n["b"])
	}
	// the preferred node was the other one: the role stays where the handover left it
	f = newPair()
	f.n["a"].role, f.n["b"].role = "standby", "active"
	f.n["a"].eligible, f.n["b"].eligible = true, true
	f.n["a"].ctl, f.n["b"].ctl = "current", "stale"
	if _, err := f.runRefresh(t, "a"); err != nil {
		t.Fatal(err)
	}
	if idx(f.calls, "switchover b") < 0 || idx(f.calls, "switchover a") >= 0 {
		t.Fatalf("a was preferred but not active; the role goes to a and stays:\n%s", f.order())
	}
}

func TestRefreshControllersWaitsForTheStandbyToBeReady(t *testing.T) {
	f := newPair()
	f.n["a"].role, f.n["b"].role = "standby", "active"
	f.n["a"].eligibleFn = func(int) bool { return false } // the standby is not eligible: no handover
	f.n["a"].ctl, f.n["b"].ctl = "current", "stale"
	u := NewEpdgUpgrade(f, "", "")
	u.Clock, u.first, u.SwitchTimeout = f.clk, "b", 10*time.Second
	err := u.refreshControllers(context.Background(), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "not eligible") || idx(f.calls, "switchover") >= 0 || idx(f.calls, "restart-controller") >= 0 {
		t.Fatalf("%v\n%s", err, f.order())
	}
}
