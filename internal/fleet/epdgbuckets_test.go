package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

func TestBucketsLiveFromKit(t *testing.T) {
	k := dualKit()
	k.b[1].calls, k.b[1].sessions = 2, 5
	r := &EpdgReader{C: k, Control: func() string { return "a" }}
	v, err := r.Produce(context.Background(), "buckets")
	if err != nil {
		t.Fatal(err)
	}
	live := v.(EpdgBucketsLive)
	e := live.Epdg
	if !live.Supported || e.Mode != "dual-active" || e.ControlActive != "a" || len(e.Buckets) != 4 {
		t.Fatalf("%+v", live)
	}
	if sv := e.Serving["b"]; !sv.Ready || sv.Held != 2 || sv.Calls != 2 || sv.Sessions != 5 {
		t.Fatalf("serving b: %+v", sv)
	}
	if b := e.Buckets[1]; b.Address != "192.0.2.40" || b.Preferred != "b" || b.Holder != "b" || b.State != "held" {
		t.Fatalf("bucket 1: %+v", b)
	}
	if live.Alerts == nil {
		t.Fatal("alerts is a list, never null")
	}
}

func TestBucketsLiveActiveStandbyKit(t *testing.T) {
	// a kit without buckets (404 on both nodes): supported false, mode active-standby, nothing else
	k := newKit()
	k.n["a"].noBuckets, k.n["b"].noBuckets = true, true
	v, err := (&EpdgReader{C: k}).Produce(context.Background(), "buckets")
	if err != nil {
		t.Fatal(err)
	}
	live := v.(EpdgBucketsLive)
	if live.Supported || live.Epdg.Mode != "active-standby" || len(live.Epdg.Buckets) != 0 || live.Epdg.Serving != nil {
		t.Fatalf("%+v", live)
	}
	// a kit with buckets that runs active-standby: supported, mode active-standby, no bucket list
	k = newKit()
	v, _ = (&EpdgReader{C: k}).Produce(context.Background(), "buckets")
	if l := v.(EpdgBucketsLive); !l.Supported || l.Epdg.Mode != "active-standby" || len(l.Epdg.Buckets) != 0 {
		t.Fatalf("%+v", l)
	}
}

func TestReadBucketsFallsBackToTheOtherNode(t *testing.T) {
	k := dualKit()
	f := &downFake{fakeKit: k, down: "a"}
	node, kb, ok, err := (&EpdgReader{C: f}).ReadBuckets(context.Background())
	if err != nil || !ok || node != "b" || !kb.DualActive() {
		t.Fatalf("%s %v %v", node, ok, err)
	}
	f.down = "ab"
	if _, _, _, err := (&EpdgReader{C: f}).ReadBuckets(context.Background()); err == nil {
		t.Fatal("no node answers: an error, not 'no buckets'")
	}
}

type downFake struct {
	*fakeKit
	down string
}

func (d *downFake) EpdgCall(ctx context.Context, letter, method, path string, in, out any) error {
	if strings.Contains(d.down, letter) {
		return &ReachError{errors.New("connection refused")}
	}
	return d.fakeKit.EpdgCall(ctx, letter, method, path, in, out)
}

func TestAttachEpdgIsAdditive(t *testing.T) {
	m := &cluster.Model{Pairs: []cluster.Pair{{Kind: "core"}, {Kind: "epdg", Active: "b"}}}
	before, _ := json.Marshal(m)
	attachEpdg(m, nil)
	after, _ := json.Marshal(m)
	if string(before) != string(after) || strings.Contains(string(after), `"epdg":{`) {
		t.Fatalf("no state: the model is unchanged\n%s", after)
	}
	st := cluster.EpdgState{Mode: "dual-active"}
	attachEpdg(m, &st)
	if m.Pairs[0].Epdg != nil || m.Pairs[1].Epdg == nil || m.Pairs[1].Epdg.ControlActive != "b" {
		t.Fatalf("the ePDG pair carries it, the core does not: %+v", m.Pairs)
	}
}

func TestHashablePairsDropsCounters(t *testing.T) {
	a := []cluster.Pair{{Kind: "epdg", Epdg: &cluster.EpdgState{Mode: "dual-active", Serving: map[string]cluster.EpdgServing{"a": {Ready: true, Sessions: 3}}, Buckets: []cluster.EpdgBucket{{Index: 0, Holder: "a", Sessions: 3, Calls: 1}}}}}
	b := []cluster.Pair{{Kind: "epdg", Epdg: &cluster.EpdgState{Mode: "dual-active", Serving: map[string]cluster.EpdgServing{"a": {Ready: true, Sessions: 90}}, Buckets: []cluster.EpdgBucket{{Index: 0, Holder: "a", Sessions: 90, Calls: 7}}}}}
	ja, _ := json.Marshal(hashablePairs(a))
	jb, _ := json.Marshal(hashablePairs(b))
	if string(ja) != string(jb) {
		t.Fatalf("session counts must not change the cluster hash:\n%s\n%s", ja, jb)
	}
	b[0].Epdg.Buckets[0].Holder = "b"
	jb, _ = json.Marshal(hashablePairs(b))
	if string(ja) == string(jb) {
		t.Fatal("a holder change must change the hash")
	}
	if a[0].Epdg.Buckets[0].Sessions != 3 {
		t.Fatal("the original is untouched")
	}
}

func TestPairWithoutEpdgStateHasNoKey(t *testing.T) {
	b, _ := json.Marshal(cluster.Pair{Kind: "epdg"})
	if strings.Contains(string(b), "epdg\":") && strings.Contains(string(b), `"epdg":{`) {
		t.Fatalf("%s", b)
	}
	if strings.Contains(string(b), `"epdg":null`) {
		t.Fatalf("%s", b)
	}
}

func TestBucketActions(t *testing.T) {
	k := dualKit()
	rd := &EpdgReader{C: k}
	ctx := context.Background()
	res, err := RunBucketAction(ctx, rd, BucketAction{Kind: BucketMove, Address: "192.0.2.40", To: "a"})
	if err != nil || !res.Accepted || len(res.Moved) != 1 || k.b[1].holder != "a" {
		t.Fatalf("%+v %v\n%s", res, err, k.order())
	}
	// a bucket with a call is skipped, and the answer says so
	k.b[0].calls = 1
	res, err = RunBucketAction(ctx, rd, BucketAction{Kind: BucketMove, Address: "192.0.2.30", To: "b"})
	if err != nil || len(res.SkippedCalls) != 1 || k.b[0].holder != "a" {
		t.Fatalf("skipped because of calls: %+v %v", res, err)
	}
	// Force moves it
	res, _ = RunBucketAction(ctx, rd, BucketAction{Kind: BucketMove, Address: "192.0.2.30", To: "b", Force: true})
	if k.b[0].holder != "b" || len(res.Moved) != 1 {
		t.Fatalf("force: %+v", res)
	}
	for _, a := range []BucketAction{{Kind: BucketDrain, Node: "a"}, {Kind: BucketUndrain, Node: "a"}, {Kind: BucketHandback}, {Kind: BucketRebalance}} {
		if res, err := RunBucketAction(ctx, rd, a); err != nil || !res.Accepted {
			t.Fatalf("%s: %+v %v", a.Describe(), res, err)
		}
	}
	if _, err := RunBucketAction(ctx, rd, BucketAction{Kind: BucketRestart, Node: "both"}); err != nil || idx(k.calls, "restart both") < 0 {
		t.Fatalf("restart: %v\n%s", err, k.order())
	}
}

func TestBucketActionValidation(t *testing.T) {
	for _, a := range []BucketAction{
		{Kind: "nope"}, {Kind: BucketMove, Address: "x", To: "a"}, {Kind: BucketMove, Address: "192.0.2.30", To: "c"},
		{Kind: BucketMove, Address: "2001:db8::1", To: "a"}, {Kind: BucketDrain, Node: "both"}, {Kind: BucketRestart, Node: "c"},
	} {
		var ie *InputError
		if err := a.Validate(); !errors.As(err, &ie) {
			t.Errorf("%+v accepted", a)
		}
	}
}

func TestBucketActionsRefusedOutsideDualActive(t *testing.T) {
	ctx := context.Background()
	// active-standby kit with buckets support, and a kit without
	for _, noB := range []bool{false, true} {
		k := newKit()
		k.n["a"].noBuckets, k.n["b"].noBuckets = noB, noB
		rd := &EpdgReader{C: k}
		for _, a := range []BucketAction{{Kind: BucketDrain, Node: "a"}, {Kind: BucketHandback}, {Kind: BucketMove, Address: "192.0.2.30", To: "b"}} {
			if _, err := RunBucketAction(ctx, rd, a); !errors.Is(err, ErrNotDualActive) {
				t.Fatalf("%s: %v", a.Describe(), err)
			}
		}
		if len(k.calls) != 0 {
			t.Fatalf("nothing is sent to the node: %v", k.calls)
		}
		// restart is today's restart in active-standby: it is allowed
		if _, err := RunBucketAction(ctx, rd, BucketAction{Kind: BucketRestart, Node: "a"}); err != nil && !noB {
			t.Fatal(err)
		}
	}
}

func TestBucketHelpers(t *testing.T) {
	k := dualKit()
	kb, _ := (&EpdgUpgrade{API: k}).readBuckets(context.Background(), "a")
	if !kb.balanced() || kb.held("a") != 2 {
		t.Fatalf("%+v", kb)
	}
	k.b[0].holder = "b"
	kb, _ = (&EpdgUpgrade{API: k}).readBuckets(context.Background(), "a")
	if kb.balanced() || !kb.allHeld() {
		t.Fatal("not balanced, still all held")
	}
	k.b[0].holder = ""
	kb, _ = (&EpdgUpgrade{API: k}).readBuckets(context.Background(), "a")
	if kb.allHeld() {
		t.Fatal("a free bucket")
	}
}

func TestBucketRefusalIsAnAnswerWithTheControllersJSON(t *testing.T) {
	k := dualKit()
	k.refuseBuckets = "calls active"
	res, err := RunBucketAction(context.Background(), &EpdgReader{C: k}, BucketAction{Kind: BucketDrain, Node: "a"})
	if err != nil {
		t.Fatalf("a 409 buckets.refused is an answer, not an error: %v", err)
	}
	if res.Accepted || res.Reason != "calls active" || len(res.SkippedCalls) != 1 || res.SkippedCalls[0] != "192.0.2.31" {
		t.Fatalf("%+v", res)
	}
}

func TestRestartIsAKitJob(t *testing.T) {
	k := dualKit()
	res, err := RunBucketAction(context.Background(), &EpdgReader{C: k}, BucketAction{Kind: BucketRestart, Node: "both"})
	if err != nil || !res.Accepted || res.JobID != "r-1" || res.Mode != "dual-active" || res.Node == "" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestAPinnedBucketIsHeld(t *testing.T) {
	k := &KitBuckets{Buckets: []KitBucket{{Holder: "a", Preferred: "a", State: "pinned"}, {Holder: "b", Preferred: "b", State: "held"}}}
	if !k.allHeld() || !k.balanced() {
		t.Fatal("a bucket the flap guard pinned at its holder is held")
	}
	k.Buckets[1].State = "moving"
	if k.allHeld() {
		t.Fatal("a moving bucket is not held yet")
	}
}

func TestBucketsLiveCarriesCallsOfTheLast24Hours(t *testing.T) {
	k := dualKit()
	r := &EpdgReader{C: k, Calls24: func(context.Context) (map[string]int, map[string]int) {
		return map[string]int{"a": 5, "b": 2}, map[string]int{"192.0.2.40": 2}
	}}
	v, err := r.Produce(context.Background(), "buckets")
	if err != nil {
		t.Fatal(err)
	}
	e := v.(EpdgBucketsLive).Epdg
	if e.Serving["a"].Calls24h != 5 || e.Serving["b"].Calls24h != 2 || e.Buckets[1].Calls24h != 2 || e.Buckets[0].Calls24h != 0 {
		t.Fatalf("%+v", e)
	}
	b, _ := json.Marshal(e.Serving["a"])
	if !strings.Contains(string(b), `"calls_24h":5`) {
		t.Fatal(string(b))
	}
}
