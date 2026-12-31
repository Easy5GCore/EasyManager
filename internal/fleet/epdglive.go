package fleet

// The ePDG's admin API as live status (design: one live-status design for every app). The pair's ACTIVE node serves
// the ePDG's read-only admin API (clients, sessions, stats, health); EasyManager reads it through the node's
// management API (GET /api/v1/epdg/...) and pushes it over the websocket hub as the topics
//
//	status:epdg-clients   status:epdg-sessions   status:epdg-stats   status:epdg-health
//
// at 2 s while somebody is subscribed, and only when the answer changed (the stats carry their sample time, so
// they go out every sample: the page computes rates from successive samples).

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/ws"
)

// Topic names of the ePDG live status.
const (
	TopicEpdgPrefix   = "status:epdg-"
	TopicEpdgClients  = "status:epdg-clients"
	TopicEpdgSessions = "status:epdg-sessions"
	TopicEpdgStats    = "status:epdg-stats"
	TopicEpdgHealth   = "status:epdg-health"
	// TopicEpdgBuckets is declared in epdgbuckets.go.
)

// EpdgLiveTopics are the topics and what each reads.
var EpdgLiveTopics = map[string]string{
	TopicEpdgClients: "clients", TopicEpdgSessions: "sessions", TopicEpdgStats: "stats", TopicEpdgHealth: "health",
	TopicEpdgBuckets: "buckets",
}

// EpdgLivePeriod is how often a subscribed topic is read.
const EpdgLivePeriod = 2 * time.Second

// EpdgCaller is what the live reader needs from the cluster service (the Service; a fake in tests).
type EpdgCaller interface {
	EpdgCall(ctx context.Context, letter, method, path string, in, out any) error
	EpdgOwnedNodes() []string
}

// EpdgOwnedNodes are the ePDG nodes EasyManager holds, a before b.
func (s *Service) EpdgOwnedNodes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, l := range []string{"a", "b"} {
		if s.owners[EpdgKey(l)] != nil {
			out = append(out, l)
		}
	}
	return out
}

// EpdgReader reads the ePDG's admin API from the pair's active node, falling back to the other node when the first
// answers 503 (a standby has no admin API) or cannot be reached.
type EpdgReader struct {
	C    EpdgCaller
	mu   sync.Mutex
	last string // the node that answered last: tried first
	Now  func() time.Time
	// Control says which node holds the ePDG's control role (the buckets view carries it); nil: not known.
	Control func() string
	// Calls24 gives the calls of the last 24 hours per node and per SWu address, from the call history; nil: not known.
	Calls24 func(ctx context.Context) (byNode, byAddress map[string]int)
}

// order is the nodes to try: the last good one first.
func (r *EpdgReader) order() []string {
	nodes := r.C.EpdgOwnedNodes()
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, n := range nodes {
		if n == r.last && i > 0 {
			return append([]string{n}, append(append([]string{}, nodes[:i]...), nodes[i+1:]...)...)
		}
	}
	return nodes
}

func fallbackWorthy(err error) bool {
	var ee *EpdgError
	if errors.As(err, &ee) {
		return ee.Status == http.StatusServiceUnavailable || ee.Status == http.StatusBadGateway
	}
	var re *ReachError
	return errors.As(err, &re)
}

// Get reads path (below /api/v1/epdg/) into out and says which node answered.
func (r *EpdgReader) Get(ctx context.Context, path string, out any) (string, error) {
	nodes := r.order()
	if len(nodes) == 0 {
		return "", ErrEpdgNodeNotOwned
	}
	var last error
	for _, n := range nodes {
		err := r.C.EpdgCall(ctx, n, http.MethodGet, "/api/v1/epdg/"+path, nil, out)
		if err == nil {
			r.mu.Lock()
			r.last = n
			r.mu.Unlock()
			return n, nil
		}
		last = err
		if !fallbackWorthy(err) {
			return "", err
		}
	}
	return "", last
}

func (r *EpdgReader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Produce reads one live view: what is clients, sessions, stats or health.
func (r *EpdgReader) Produce(ctx context.Context, what string) (any, error) {
	var node string
	var err error
	switch what {
	case "buckets":
		return r.producesBuckets(ctx)
	case "clients":
		var v json.RawMessage
		if node, err = r.Get(ctx, "clients", &v); err != nil {
			return nil, err
		}
		return map[string]any{"node": node, "clients": v}, nil
	case "sessions":
		var v json.RawMessage
		if node, err = r.Get(ctx, "sessions", &v); err != nil {
			return nil, err
		}
		return map[string]any{"node": node, "sessions": v}, nil
	case "health":
		var h, st json.RawMessage
		if node, err = r.Get(ctx, "health", &h); err != nil {
			return nil, err
		}
		if err = r.C.EpdgCall(ctx, node, http.MethodGet, "/api/v1/epdg/status", nil, &st); err != nil {
			return nil, err
		}
		return map[string]any{"node": node, "health": h, "status": st}, nil
	case "stats":
		var a, b, g, i json.RawMessage
		if node, err = r.Get(ctx, "stats", &a); err != nil {
			return nil, err
		}
		for p, out := range map[string]*json.RawMessage{"stats/bpf": &b, "stats/gtpu": &g, "stats/ipsec": &i} {
			if err = r.C.EpdgCall(ctx, node, http.MethodGet, "/api/v1/epdg/"+p, nil, out); err != nil {
				return nil, err
			}
		}
		return map[string]any{"node": node, "sampled_at": r.now().UTC().Format(time.RFC3339Nano), "stats": a, "bpf": b, "gtpu": g, "ipsec": i}, nil
	}
	return nil, fmt.Errorf("no live view %q", what)
}

// ---- the poller

// LiveStarter is a ws.StreamStarter for the ePDG topics: one shared poller per topic, running only while the hub has a
// subscriber (the hub calls it for the first and stops it after the last).
func LiveStarter(r *EpdgReader, period time.Duration) ws.StreamStarter {
	return func(_ context.Context, topic string, emit func(ws.Event)) (func(), error) {
		what, ok := EpdgLiveTopics[topic]
		if !ok {
			return nil, fmt.Errorf("no such live topic %q", topic)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunPoller(ctx, period, func(c context.Context) (any, error) { return r.Produce(c, what) },
				func(typ string, data any) { emit(ws.Event{Topic: topic, Type: typ, TS: time.Now().UTC(), Data: data}) })
		}()
		return func() { cancel(); <-done }, nil
	}
}

// RunPoller calls produce every period until ctx ends. It publishes {update} when the JSON of the answer changed (and
// the first time), and {error} once per distinct message; after an error it backs off (doubling, up to 10 s).
func RunPoller(ctx context.Context, period time.Duration, produce func(context.Context) (any, error), publish func(typ string, data any)) {
	var lastHash [32]byte
	have := false
	lastErr := ""
	wait := period
	for {
		c, cancel := context.WithTimeout(ctx, 8*time.Second)
		v, err := produce(c)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if msg := err.Error(); msg != lastErr {
				lastErr = msg
				publish("error", map[string]any{"message": msg})
				have = false
			}
			if wait *= 2; wait > 10*time.Second || wait < period {
				wait = 10 * time.Second
			}
		} else {
			wait = period
			lastErr = ""
			if b, merr := json.Marshal(v); merr == nil {
				h := sha256.Sum256(b)
				if !have || h != lastHash {
					lastHash, have = h, true
					publish("update", v)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// EpdgLiveWhat maps a REST name ("clients") to itself when it is a live view.
func EpdgLiveWhat(what string) bool {
	for _, w := range EpdgLiveTopics {
		if strings.EqualFold(w, what) {
			return true
		}
	}
	return false
}
