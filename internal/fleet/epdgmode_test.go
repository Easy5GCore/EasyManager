package fleet

import (
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

func heldBy(k *fakeKit) string {
	var s []string
	for _, b := range k.b {
		s = append(s, b.holder)
	}
	return strings.Join(s, ",")
}

func TestModeToDualActiveHappyPath(t *testing.T) {
	k := newKit()
	m := k.modeSwitch("dual-active")
	if _, failed, err := runSteps(m.Steps()); err != nil {
		t.Fatalf("failed at %q: %v\n%s", failed, err, k.order())
	}
	if k.roles() != "a=standby/dual-active b=active/dual-active" {
		t.Fatalf("roles: %s", k.roles())
	}
	// every bucket at its preferred node: a holds 0 and 2, b holds 1 and 3
	if got := heldBy(k); got != "a,b,a,b" {
		t.Fatalf("holders %s\n%s", got, k.order())
	}
	// the order: the standby first, then the control role, then the old control node, then hand back, then the core
	o := k.calls
	i1, i2, i3, i4, i5 := idx(o, "mode b dual-active"), idx(o, "switchover a"), idx(o, "mode a dual-active"), idx(o, "handback"), idx(o, "core deploy")
	if !(i1 >= 0 && i1 < i2 && i2 < i3 && i3 < i4 && i4 < i5) {
		t.Fatalf("wrong order:\n%s", k.order())
	}
	// the core plan: DNS answers the other buckets (the ePDG address itself is ims.epdg)
	ims := k.coreSite["ims"].(map[string]any)
	if got := ims["epdg_swu"]; len(got.([]any)) != 3 || got.([]any)[0] != "192.0.2.40" {
		t.Fatalf("ims.epdg_swu = %v", got)
	}
	if !strings.Contains(k.order(), "core deploy expect=e1 ack=[]") {
		t.Fatalf("the deploy carries the preview's expect and the acknowledged risks:\n%s", k.order())
	}
}

func TestModeToDualActiveMidwayFailureRollsBack(t *testing.T) {
	k := newKit()
	// the old control node cannot render dual-active: steps 2 and 3 are done, step 5 fails
	k.n["a"].refuseMode = true
	m := k.modeSwitch("dual-active")
	details, failed, err := runSteps(m.Steps())
	if err == nil || !strings.Contains(failed, "old control node") || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("want a refusal at the old control node, got %q %v", failed, err)
	}
	// the rollback: the control role goes back to a, then b is rendered active-standby again
	if k.roles() != "a=active/active-standby b=standby/active-standby" {
		t.Fatalf("not rolled back: %s\n%s\n%v", k.roles(), k.order(), details)
	}
	o := k.calls
	if !(idx(o, "switchover a") < idx(o, "switchover b") && idx(o, "switchover b") < idx(o, "mode b active-standby")) {
		t.Fatalf("rollback order wrong:\n%s", k.order())
	}
	if idx(o, "core deploy") >= 0 {
		t.Fatalf("the core plan must not be touched before the nodes are done:\n%s", k.order())
	}
}

func TestModeToDualActiveCoreFailureRollsBackEverythingAndRestoresPlan(t *testing.T) {
	k := newKit()
	k.coreFail = true
	m := k.modeSwitch("dual-active")
	_, failed, err := runSteps(m.Steps())
	if err == nil || !strings.Contains(failed, "Core plan") {
		t.Fatalf("want the core step to fail, got %q %v", failed, err)
	}
	if k.roles() != "a=active/active-standby b=standby/active-standby" {
		t.Fatalf("not rolled back: %s\n%s", k.roles(), k.order())
	}
	if _, has := k.coreSite["ims"].(map[string]any)["epdg_swu"]; has {
		t.Fatalf("the plan in force still has epdg_swu: %v", k.coreSite)
	}
}

func TestModeCoreRisksNeedAcknowledgement(t *testing.T) {
	k := newKit()
	k.coreRisks = true
	_, failed, err := runSteps(k.modeSwitch("dual-active").Steps())
	if err == nil || !strings.Contains(failed, "Core plan") || !strings.Contains(err.Error(), "risks") {
		t.Fatalf("want the risks to stop the step, got %q %v", failed, err)
	}
	k = newKit()
	k.coreRisks = true
	m := k.modeSwitch("dual-active")
	m.Req.AcknowledgeCoreRisks = true
	if _, failed, err := runSteps(m.Steps()); err != nil {
		t.Fatalf("acknowledged: %q %v", failed, err)
	}
	if !strings.Contains(k.order(), "ack=[r1]") {
		t.Fatalf("the risk id is acknowledged:\n%s", k.order())
	}
}

func TestModeNoCoreLeavesThePlanAlone(t *testing.T) {
	k := newKit()
	k.coreNoRead = true // the core cannot even be read
	m := k.modeSwitch("dual-active")
	m.Req.NoCore = true
	if _, failed, err := runSteps(m.Steps()); err != nil {
		t.Fatalf("%q %v", failed, err)
	}
	if strings.Contains(k.order(), "core ") {
		t.Fatalf("the core was called:\n%s", k.order())
	}
}

func TestModePreflightRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		mut  func(k *fakeKit)
		want string
	}{
		"old kit":        {func(k *fakeKit) { k.n["b"].noBuckets = true }, "without buckets"},
		"no buckets set": {func(k *fakeKit) { k.n["a"].swu, k.n["b"].swu = "", "" }, "SWU_BUCKETS is not set"},
		"differs":        {func(k *fakeKit) { k.n["b"].swu = "192.0.2.30 192.0.2.40" }, "differs"},
		"odd count": {func(k *fakeKit) {
			k.n["a"].swu, k.n["b"].swu = "192.0.2.30 192.0.2.40 192.0.2.31", "192.0.2.30 192.0.2.40 192.0.2.31"
		}, "even number"},
		"first is not epdg": {func(k *fakeKit) { k.n["a"].epdgIP, k.n["b"].epdgIP = "192.0.2.99", "192.0.2.99" }, "EPDG_IP"},
		"unhealthy":         {func(k *fakeKit) { k.n["b"].unhealthy = true }, "HA check fails"},
		"already dual":      {func(k *fakeKit) { k.n["a"].mode, k.n["b"].mode = "dual-active", "dual-active" }, "starts from active-standby"},
		"core unreadable":   {func(k *fakeKit) { k.coreNoRead = true }, "core's plan cannot be read"},
		"two actives":       {func(k *fakeKit) { k.n["b"].role = "active" }, "one active and one standby"},
	} {
		t.Run(name, func(t *testing.T) {
			k := newKit()
			tc.mut(k)
			_, failed, err := runSteps(k.modeSwitch("dual-active").Steps())
			if err == nil || !strings.Contains(failed, "Check") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want a refusal containing %q at the check, got %q %v", tc.want, failed, err)
			}
			for _, c := range k.calls {
				if strings.HasPrefix(c, "mode ") || strings.HasPrefix(c, "switchover") {
					t.Fatalf("a refused preflight changed something: %s", c)
				}
			}
		})
	}
}

func TestModeNodeJobFailureIsUndone(t *testing.T) {
	k := newKit()
	k.n["b"].modeFail = true // the first render (the control standby) runs a job that fails
	_, failed, err := runSteps(k.modeSwitch("dual-active").Steps())
	if err == nil || !strings.Contains(failed, "control standby") || !strings.Contains(err.Error(), "render failed") {
		t.Fatalf("%q %v", failed, err)
	}
	// the failed step undid itself: b is told active-standby again
	if !strings.Contains(k.order(), "mode b active-standby") {
		t.Fatalf("no self-undo:\n%s", k.order())
	}
}

func TestModeSwitchoverNeverMovesIsRolledBack(t *testing.T) {
	k := newKit()
	k.swFailsTo = "b"
	m := k.modeSwitch("dual-active")
	m.SwitchTimeout = 10 * 1e9
	_, failed, err := runSteps(m.Steps())
	if err == nil || !strings.Contains(failed, "Make Active") {
		t.Fatalf("%q %v", failed, err)
	}
	if k.roles() != "a=active/active-standby b=standby/active-standby" {
		t.Fatalf("not rolled back: %s\n%s", k.roles(), k.order())
	}
}

func TestModeBackToActiveStandby(t *testing.T) {
	k := dualKit()
	// the plan has the extra addresses
	k.coreSite = map[string]any{"ims": map[string]any{"epdg": "192.0.2.30", "epdg_swu": []any{"192.0.2.40", "192.0.2.31", "192.0.2.41"}}}
	m := k.modeSwitch("active-standby")
	if _, failed, err := runSteps(m.Steps()); err != nil {
		t.Fatalf("failed at %q: %v\n%s", failed, err, k.order())
	}
	if k.roles() != "a=standby/active-standby b=active/active-standby" {
		t.Fatalf("roles %s", k.roles())
	}
	o := k.calls
	// the written order: DNS first, the other node drained, its mode rendered, Make Active, then the old control node
	d, dr, mb, sw, ma := idx(o, "core deploy"), idx(o, "drain b"), idx(o, "mode b active-standby"), idx(o, "switchover a"), idx(o, "mode a active-standby")
	if !(d >= 0 && d < dr && dr < mb && mb < sw && sw < ma) {
		t.Fatalf("wrong order:\n%s", k.order())
	}
	if _, has := k.coreSite["ims"].(map[string]any)["epdg_swu"]; has {
		t.Fatalf("epdg_swu was not removed: %v", k.coreSite)
	}
	// 5 minutes of DNS wait passed on the fake clock (1000 s epoch start)
	if got := k.clk.Now().Unix() - 1000; got < 300 {
		t.Fatalf("waited %d s for DNS caches, want at least 300", got)
	}
}

func TestModeBackWaitsForCallsAndFailsWithTheDrainUndone(t *testing.T) {
	k := dualKit()
	k.b[1].calls = 1 // a call on a bucket node b holds: it cannot move
	m := k.modeSwitch("active-standby")
	m.Req.NoCore = true
	m.MoveTimeout = 30 * 1e9
	_, failed, err := runSteps(m.Steps())
	if err == nil || !strings.Contains(failed, "Drain") || !strings.Contains(err.Error(), "still holds") {
		t.Fatalf("want the drain to wait for the call and fail, got %q %v", failed, err)
	}
	if k.n["b"].draining {
		t.Fatalf("the failed drain was not undone:\n%s", k.order())
	}
	if k.n["a"].mode != "dual-active" || k.n["b"].mode != "dual-active" {
		t.Fatalf("a mode changed: %s", k.roles())
	}
}

func TestModeHandBackWithCallIsSoft(t *testing.T) {
	k := newKit()
	// a call on bucket 0's session set will keep it away from its preferred node after the switch
	m := k.modeSwitch("dual-active")
	m.BalanceTimeout = 20 * 1e9
	steps := m.Steps()
	// run up to the hand-back, then put a call on a bucket that must go back to a
	var details []string
	for i, st := range steps {
		if strings.HasPrefix(st.Name, "Hand back") {
			k.b[2].calls = 1
		}
		sc := &jobs.StepContext{Context: nil, Detail: func(s string) { details = append(details, s) }}
		sc.Context = bgCtx()
		if err := st.Do(sc); err != nil {
			if _, soft := err.(*jobs.SoftError); soft {
				if !strings.Contains(strings.ToLower(st.Name), "hand back") || !strings.Contains(err.Error(), "bucket(s) are not at their preferred node") {
					t.Fatalf("unexpected soft error at %d: %v", i, err)
				}
				continue
			}
			t.Fatalf("step %q: %v", st.Name, err)
		}
	}
	if got := heldBy(k); got != "b,b,b,b" && got != "a,b,b,b" {
		t.Fatalf("holders %s", got)
	}
}

func TestCheckBucketAddresses(t *testing.T) {
	if _, err := CheckBucketAddresses("192.0.2.30 192.0.2.40", "192.0.2.30"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "192.0.2.30", "192.0.2.30 192.0.2.30", "192.0.2.30 nope", strings.Repeat("192.0.2.1 ", 18)} {
		if _, err := CheckBucketAddresses(bad, ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
