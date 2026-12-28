package fleet

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestBalanceSplitMatchesTheKit(t *testing.T) {
	for _, c := range []struct {
		k, wa, wb int
		want      string
	}{{4, 50, 50, "a b a b"}, {4, 75, 25, "a b a a"}, {4, 0, 100, "b b b b"}, {4, 100, 0, "a a a a"}, {4, 1, 99, "a b b b"}, {2, 50, 50, "a b"}, {6, 50, 50, "a b a b a b"}} {
		if got := strings.Join(BalanceSplit(c.k, c.wa, c.wb), " "); got != c.want {
			t.Errorf("%d buckets %d/%d: %s want %s", c.k, c.wa, c.wb, got, c.want)
		}
	}
}

func TestParseAndValuesRoundTrip(t *testing.T) {
	buckets := strings.Fields(strings.Join(bucketAddrs, " "))
	b := DefaultBalance()
	b.WeightA, b.WeightB, b.AutoHandback, b.HoldDownMin = 70, 30, false, 120
	b.Preferred = map[string]string{}
	for i, a := range buckets {
		b.Preferred[a] = []string{"a", "a", "a", "b"}[i%4]
	}
	v := b.Values(buckets)
	if v[KeyHoldDown] != "2h" || v[KeyAutoHB] != "off" || v[KeyWeightA] != "70" {
		t.Fatalf("%v", v)
	}
	back := ParseBalance(v, buckets)
	if back.WeightA != 70 || back.AutoHandback || back.HoldDownMin != 120 || back.Preferred[buckets[3]] != "b" {
		t.Fatalf("%+v", back)
	}
	b.Preferred = nil
	if v := b.Values(buckets); v[KeyPreferred] != "" {
		t.Fatal("no overrides empties SWU_PREFERRED")
	}
}

func TestBalanceValidate(t *testing.T) {
	buckets := bucketAddrs
	ok := DefaultBalance()
	if err := ok.Validate(buckets); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*BalanceSettings){
		"weights both 0": func(b *BalanceSettings) { b.WeightA, b.WeightB = 0, 0 },
		"weight 101":     func(b *BalanceSettings) { b.WeightA = 101 },
		"hold 0":         func(b *BalanceSettings) { b.HoldDownMin = 0 },
		"moves 0":        func(b *BalanceSettings) { b.MaxMoves = 0 },
		"quiet 0":        func(b *BalanceSettings) { b.QuietSec = 0 },
		"rtp 0":          func(b *BalanceSettings) { b.RTPBps = 0 },
		"partial pref":   func(b *BalanceSettings) { b.Preferred = map[string]string{buckets[0]: "a"} },
	} {
		b := DefaultBalance()
		mut(&b)
		if err := b.Validate(buckets); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestSaveBalanceWritesBothNodesAndAppliesLive(t *testing.T) {
	k := dualKit()
	in := DefaultBalance()
	in.WeightA, in.WeightB = 80, 20
	v, err := SaveBalance(context.Background(), k, k.clk, time.Millisecond, in)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Supported || !v.InSync || v.Settings.WeightA != 80 {
		t.Fatalf("%+v", v)
	}
	for _, n := range []string{"a", "b"} {
		if len(k.n[n].applied) != 1 || k.n[n].applied[0] != "[]" {
			t.Fatalf("node %s apply %v: restart must be empty", n, k.n[n].applied)
		}
	}
}

func TestSaveBalanceRefusesActiveStandby(t *testing.T) {
	k := newKit()
	if _, err := SaveBalance(context.Background(), k, k.clk, time.Millisecond, DefaultBalance()); err != ErrBalanceNotDual {
		t.Fatal(err)
	}
}

func TestFillSharesComputesTheDeviation(t *testing.T) {
	kb := &KitBuckets{Mode: "dual-active", Serving: map[string]KitServing{"a": {Ready: true, Sessions: 90, Weight: ip(50)}, "b": {Ready: true, Sessions: 10, Weight: ip(50)}}}
	st := kb.EpdgState("a")
	if st.Balance == nil || st.Balance.Target["a"] != 50 || st.Balance.Actual["a"] != 90 || st.Balance.DeviationPct != 40 {
		t.Fatalf("%+v", st.Balance)
	}
	// the kit gives fractions
	f := func(x float64) *float64 { return &x }
	kb.Serving = map[string]KitServing{"a": {Sessions: 3, Weight: ip(50), TargetShare: f(0.5), ActualShare: f(0.75)}, "b": {Sessions: 1, Weight: ip(50), TargetShare: f(0.5), ActualShare: f(0.25)}}
	st = kb.EpdgState("a")
	if st.Serving["a"].TargetShare != 50 || st.Serving["a"].ActualShare != 75 || st.Balance.DeviationPct != 25 {
		t.Fatalf("%+v %+v", st.Serving, st.Balance)
	}
}

func ip(i int) *int { return &i }
