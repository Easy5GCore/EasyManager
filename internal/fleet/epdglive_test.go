package fleet

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/ws"
)

type fakeEpdg struct {
	mu    sync.Mutex
	nodes []string
	down  map[string]bool // node -> answers 503
	calls []string
	data  map[string]string // path -> JSON
}

func (f *fakeEpdg) EpdgOwnedNodes() []string { return f.nodes }
func (f *fakeEpdg) EpdgCall(_ context.Context, letter, _, path string, _, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, letter+" "+path)
	if f.down[letter] {
		return &EpdgError{Status: http.StatusServiceUnavailable, Detail: "standby"}
	}
	d, ok := f.data[path]
	if !ok {
		return &EpdgError{Status: 404, Detail: "none"}
	}
	return json.Unmarshal([]byte(d), out)
}

func newFake() *fakeEpdg {
	return &fakeEpdg{nodes: []string{"a", "b"}, down: map[string]bool{}, data: map[string]string{
		"/api/v1/epdg/clients": `[{"imsi":"001010000000001"}]`, "/api/v1/epdg/sessions": `[]`, "/api/v1/epdg/health": `{"status":"ok"}`,
		"/api/v1/epdg/status": `{"active_clients":1}`, "/api/v1/epdg/stats": `{"active_clients":1}`, "/api/v1/epdg/stats/bpf": `{}`,
		"/api/v1/epdg/stats/gtpu": `{}`, "/api/v1/epdg/stats/ipsec": `{"esp_bytes_in":5}`,
	}}
}

func TestEpdgReaderActiveFirstThenFallbackAndRemembers(t *testing.T) {
	f := newFake()
	r := &EpdgReader{C: f}
	var v json.RawMessage
	if n, err := r.Get(context.Background(), "clients", &v); err != nil || n != "a" {
		t.Fatalf("first read: %s %v", n, err)
	}
	// the active node moves to b: a answers 503, b answers, and b is tried first from then on
	f.down["a"] = true
	if n, err := r.Get(context.Background(), "clients", &v); err != nil || n != "b" {
		t.Fatalf("fallback: %s %v", n, err)
	}
	f.calls = nil
	if _, err := r.Get(context.Background(), "clients", &v); err != nil || f.calls[0] != "b /api/v1/epdg/clients" || len(f.calls) != 1 {
		t.Fatalf("remembered order: %v %v", f.calls, err)
	}
	// both down: the error is the 503, not a hang
	f.down["b"] = true
	if _, err := r.Get(context.Background(), "clients", &v); err == nil {
		t.Fatal("both nodes down answered")
	}
	// a 404 (no such subscriber) is an answer, not a reason to ask the other node
	f.down = map[string]bool{}
	f.calls = nil
	if _, err := r.Get(context.Background(), "nothing", &v); err == nil || len(f.calls) != 1 {
		t.Fatalf("404 fell back: %v %v", f.calls, err)
	}
	// no owned node
	f.nodes = nil
	if _, err := r.Get(context.Background(), "clients", &v); err != ErrEpdgNodeNotOwned {
		t.Fatalf("no nodes: %v", err)
	}
}

func TestEpdgProduceShapes(t *testing.T) {
	f := newFake()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	r := &EpdgReader{C: f, Now: func() time.Time { return now }}
	for _, what := range []string{"clients", "sessions", "health", "stats"} {
		v, err := r.Produce(context.Background(), what)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		b, _ := json.Marshal(v)
		var m map[string]json.RawMessage
		_ = json.Unmarshal(b, &m)
		if string(m["node"]) != `"a"` {
			t.Fatalf("%s: %s", what, b)
		}
	}
	v, _ := r.Produce(context.Background(), "stats")
	if v.(map[string]any)["sampled_at"] != "2026-12-26T10:00:00Z" {
		t.Fatalf("stats carry no sample time: %v", v)
	}
	if _, err := r.Produce(context.Background(), "bogus"); err == nil {
		t.Fatal("a bogus view was produced")
	}
}

func TestRunPollerPublishesOnChangeOnlyAndErrorsOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var n int
	var got []string
	step := make(chan struct{}, 100)
	produce := func(context.Context) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		defer func() { step <- struct{}{} }()
		switch {
		case n <= 3: // same value three times: one update
			return map[string]int{"a": 1}, nil
		case n == 4:
			return map[string]int{"a": 2}, nil
		case n <= 6: // the same error twice: one error event
			return nil, context.DeadlineExceeded
		default:
			return map[string]int{"a": 2}, nil // recovered with a value it had before the error: published again
		}
	}
	pub := func(typ string, _ any) { mu.Lock(); got = append(got, typ); mu.Unlock() }
	done := make(chan struct{})
	go func() { RunPoller(ctx, time.Millisecond, produce, pub); close(done) }()
	for i := 0; i < 7; i++ {
		<-step
	}
	time.Sleep(50 * time.Millisecond) // let the 7th publish land
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	want := []string{"update", "update", "error", "update"}
	if len(got) < len(want) {
		t.Fatalf("events %v", got)
	}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("events %v, want %v first", got, want)
		}
	}
}

func TestLiveStarterRunsOnlyWhileSubscribedAndRejectsOtherTopics(t *testing.T) {
	f := newFake()
	h := ws.NewHub(nil)
	h.HandleTopics(TopicEpdgPrefix, LiveStarter(&EpdgReader{C: f}, 5*time.Millisecond))
	start := LiveStarter(&EpdgReader{C: f}, 5*time.Millisecond)
	if _, err := start(context.Background(), "status:epdg-bogus", func(ws.Event) {}); err == nil {
		t.Fatal("a topic that is no live view started")
	}
	var mu sync.Mutex
	var evs []ws.Event
	stop, err := start(context.Background(), TopicEpdgClients, func(e ws.Event) { mu.Lock(); evs = append(evs, e); mu.Unlock() })
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	stop()
	mu.Lock()
	n := len(evs)
	mu.Unlock()
	if n != 1 || evs[0].Topic != TopicEpdgClients || evs[0].Type != "update" {
		t.Fatalf("events: %+v", evs)
	}
	f.mu.Lock()
	calls := len(f.calls)
	f.mu.Unlock()
	time.Sleep(40 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != calls {
		t.Fatalf("the poller kept reading after stop: %d -> %d", calls, len(f.calls))
	}
}
