package fleet

import (
	"strings"
	"testing"
	"time"
)

func (k *fakeKit) upgrade() *EpdgUpgrade {
	u := NewEpdgUpgrade(k, "main", newCommit)
	u.Clock, u.Poll, u.Dual = k.clk, time.Second, true
	u.RestartSettle = time.Second
	return u
}

func TestDualUpgradeOrder(t *testing.T) {
	k := dualKit() // node a holds the control role
	details, failed, err := runSteps(k.upgrade().Steps())
	if err != nil {
		t.Fatalf("failed at %q: %v\n%s", failed, err, k.order())
	}
	o := k.calls
	// the node without the control role goes first: drain b, upgrade b, undrain b; then the control role moves to b;
	// then node a: drain a, upgrade a, undrain a
	want := []string{"drain b", "upgrade b", "undrain b", "switchover a", "drain a", "upgrade a", "undrain a"}
	last := -1
	for _, w := range want {
		i := idx(o[last+1:], w)
		if i < 0 {
			t.Fatalf("%q missing or out of order in:\n%s", w, k.order())
		}
		last += i + 1
	}
	if k.n["a"].commit != newCommit || k.n["b"].commit != newCommit {
		t.Fatalf("commits %s %s", k.n["a"].commit, k.n["b"].commit)
	}
	if k.n["a"].draining || k.n["b"].draining {
		t.Fatal("a node is left drained")
	}
	if got := heldBy(k); got != "a,b,a,b" {
		t.Fatalf("buckets are back at their preferred nodes: %s", got)
	}
	// the final check names the node that holds the control role at the end (b, after the switchover), not a
	final := ""
	for _, d := range details {
		if strings.HasPrefix(d, "Final checks on both nodes: ") {
			final = d
		}
	}
	if !strings.Contains(final, "Node B holds the control role") {
		t.Fatalf("final check: %q (roles a=%s b=%s)", final, k.n["a"].role, k.n["b"].role)
	}
}

func TestDualUpgradeControlOnB(t *testing.T) {
	k := dualKit()
	k.n["a"].role, k.n["b"].role = "standby", "active"
	if _, failed, err := runSteps(k.upgrade().Steps()); err != nil {
		t.Fatalf("%q %v", failed, err)
	}
	if idx(k.calls, "drain a") > idx(k.calls, "switchover b") || idx(k.calls, "upgrade a") > idx(k.calls, "switchover b") {
		t.Fatalf("a (no control role) is first:\n%s", k.order())
	}
}

func TestDualUpgradeRefusesMixedKits(t *testing.T) {
	k := dualKit()
	k.n["b"].noBuckets = true
	_, failed, err := runSteps(k.upgrade().Steps())
	if err == nil || !strings.Contains(failed, "Check") || !strings.Contains(err.Error(), "never mix") {
		t.Fatalf("%q %v", failed, err)
	}
	if idx(k.calls, "drain") >= 0 || idx(k.calls, "upgrade") >= 0 {
		t.Fatalf("nothing is touched:\n%s", k.order())
	}
	// one node not in dual-active mode
	k = dualKit()
	k.n["a"].mode = ""
	if _, _, err := runSteps(k.upgrade().Steps()); err == nil || !strings.Contains(err.Error(), "not dual-active") {
		t.Fatalf("%v", err)
	}
}

func TestDualUpgradeWaitsForCallsThenStopsDrained(t *testing.T) {
	k := dualKit()
	k.b[1].calls = 1 // node b (first) holds a bucket with a call: it cannot drain
	u := k.upgrade()
	u.DrainTimeout = 20 * time.Second
	_, failed, err := runSteps(u.Steps())
	if err == nil || !strings.Contains(failed, "Drain") || !strings.Contains(err.Error(), "still holds") {
		t.Fatalf("%q %v", failed, err)
	}
	if idx(k.calls, "upgrade") >= 0 {
		t.Fatalf("a node with a call is not upgraded:\n%s", k.order())
	}
	// the drain undid itself in the rollback: b takes buckets again
	if k.n["b"].draining {
		t.Fatal("b still drained")
	}
}

func TestDualUpgradeTargetKitWithoutBucketsStopsDrained(t *testing.T) {
	k := dualKit()
	// the target kit has no bucket API: b becomes a kit without buckets once upgraded
	u := k.upgrade()
	u.ReadyTimeout = 10 * time.Second
	// simulate: after the upgrade job the node answers 404 on /buckets
	steps := u.Steps()
	var err error
	var failed string
	for _, st := range steps {
		if strings.HasPrefix(st.Name, "Wait for") {
			k.n["b"].noBuckets = true
		}
		if e := st.Do(testStepCtx()); e != nil {
			failed, err = st.Name, e
			break
		}
	}
	if err == nil || !strings.Contains(failed, "to serve") || !strings.Contains(err.Error(), "never mix") || !strings.Contains(err.Error(), "stays drained") {
		t.Fatalf("%q %v", failed, err)
	}
}

func TestDualUpgradeActiveStandbyKeepsTheOldPath(t *testing.T) {
	// a pair that is not dual-active uses the unchanged steps: the same names as before
	f := newPair()
	u := NewEpdgUpgrade(f, "main", newCommit)
	names := []string{}
	for _, s := range u.Steps() {
		names = append(names, s.Name)
	}
	if len(names) != 12 || names[0] != "Check both nodes and the target commit" || names[5] != "Make Active: the standby takes over" {
		t.Fatalf("%v", names)
	}
}

// The lab, 2026-12-30 (job 48): the new files make the node's controller restart the serving daemon right after the
// upgrade; the kit's own undrain was refused as busy and its job failed although the new kit was in, and this job's
// undrain was refused the same way. The kit's failure after the commit is no failure here, and the undrain waits.
func TestDualUpgradeWaitsOutABusyController(t *testing.T) {
	k := dualKit()
	k.n["b"].kitUndrainFails = true
	k.undrainBusy = 2
	details, failed, err := runSteps(k.upgrade().Steps())
	if err != nil {
		t.Fatalf("failed at %q: %v\n%s", failed, err, k.order())
	}
	if k.n["a"].commit != newCommit || k.n["b"].commit != newCommit || k.n["a"].draining || k.n["b"].draining {
		t.Fatalf("not upgraded and undrained:\n%s", k.order())
	}
	if n := strings.Count(k.order(), "undrain b"); n < 3 {
		t.Fatalf("the undrain of b is asked again while busy (%d asks):\n%s", n, k.order())
	}
	note := false
	for _, d := range details {
		note = note || strings.Contains(d, "this job undrains the node once it serves")
	}
	if !note {
		t.Fatalf("no note of the kit's failure: %v", details)
	}
}

func TestDualUpgradeRestartsADaemonLeftOnTheOldImage(t *testing.T) {
	k := dualKit()
	k.n["a"].staleImage, k.n["b"].staleImage = true, true
	_, failed, err := runSteps(k.upgrade().Steps())
	if err != nil {
		t.Fatalf("failed at %q: %v\n%s", failed, err, k.order())
	}
	if k.n["a"].restarts != 1 || k.n["b"].restarts != 1 {
		t.Fatalf("restarts a=%d b=%d, want one each:\n%s", k.n["a"].restarts, k.n["b"].restarts, k.order())
	}
	// each restart comes while the node is drained, before its undrain
	o := k.calls
	for _, n := range []string{"b", "a"} {
		if i, j := idx(o, "restart "+n), idx(o, "undrain "+n); i < 0 || j < 0 || i > j {
			t.Fatalf("restart %s not before its undrain:\n%s", n, k.order())
		}
	}
	// a kit that restarts by itself is not restarted again
	k2 := dualKit()
	if _, _, err := runSteps(k2.upgrade().Steps()); err != nil || k2.n["a"].restarts+k2.n["b"].restarts != 0 {
		t.Fatalf("current kits: %v, restarts %d", err, k2.n["a"].restarts+k2.n["b"].restarts)
	}
}
