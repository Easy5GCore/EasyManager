package fleet

import (
	"context"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"
)

// fakeImsNode is one node of an IMS pair: a standby answers GET /owner/nodes
// (its standby scope) but refuses PUT /owner; the active node takes both.
type fakeImsNode struct {
	mu      sync.Mutex
	standby bool
	puts    int
	lists   int
	nodes   string // the body of GET /owner/nodes
}

func (n *fakeImsNode) serve(t *testing.T) (string, string) {
	t.Helper()
	srv := otherServer(t)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		defer n.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == PathOwnerNodes:
			n.lists++
			_, _ = io.WriteString(w, n.nodes)
		case r.Method == http.MethodPut && r.URL.Path == PathOwner && n.standby:
			w.WriteHeader(503)
			_, _ = io.WriteString(w, `{"code":"ha.standby","detail":"this node is the standby of a high-availability pair: use the active node"}`)
		case r.Method == http.MethodPut && r.URL.Path == PathOwner:
			n.puts++
			_, _ = io.WriteString(w, `{}`)
		default:
			w.WriteHeader(404)
		}
	})
	return srv.URL, Fingerprint(srv.Certificate().Raw)
}

func (n *fakeImsNode) counts() (puts, lists int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.puts, n.lists
}

// imsPairRig is an IMS pair whose claimed node a is the standby and whose
// node b is active, with nothing learned (as after a restart of EasyManager).
func imsPairRig(t *testing.T) (s *Service, st *ownState, a, b *fakeImsNode, ub, pb string) {
	t.Helper()
	ctx := context.Background()
	s, db := newService(t)
	adopt(t, s, newFakeCore(t))
	a, b = &fakeImsNode{standby: true}, &fakeImsNode{}
	ua, pa := a.serve(t)
	ub, pb = b.serve(t)
	list := `{"nodes":[{"letter":"a","name":"ims-a","url":"` + ua + `","fingerprint":"` + pa + `"},{"letter":"b","name":"ims-b","url":"` + ub + `","fingerprint":"` + pb + `"}]}`
	a.nodes, b.nodes = list, list
	if _, err := db.ExecContext(ctx, `UPDATE nodes SET mgmt_address = '127.0.0.1' WHERE pair_id = (SELECT id FROM pairs WHERE kind = 'ims')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE pairs SET active = 'b', paired = TRUE WHERE kind = 'ims'`); err != nil {
		t.Fatal(err)
	}
	st = &ownState{product: "ims", token: "eims_tok", nodeURL: ua, nodePin: pa}
	s.mu.Lock()
	s.owners["ims"] = st
	s.mu.Unlock()
	return
}

// After a restart nothing is learned and the claimed node is the standby: one
// refresh from the claimed node's /owner/nodes (which a standby serves) finds
// the active node and the owner record goes there.
func TestOwnerRecordFindsTheActiveNodeAfterARestart(t *testing.T) {
	ctx := context.Background()
	s, st, a, b, ub, pb := imsPairRig(t)
	if err := s.putRecord(ctx, st, s.identity()); err != nil || st.recordErr != "" {
		t.Fatalf("putRecord: %v %q", err, st.recordErr)
	}
	if puts, _ := b.counts(); puts != 1 {
		t.Fatalf("the active node took %d records, want 1", puts)
	}
	if puts, lists := a.counts(); puts != 0 || lists != 1 {
		t.Fatalf("the standby: %d records, %d lists", puts, lists)
	}
	s.mu.Lock()
	l := s.learned["ims-b"]
	s.mu.Unlock()
	if l.base != ub || l.pin != pb {
		t.Fatalf("learned b: %+v", l)
	}
	// The next call needs no ask.
	if err := s.putRecord(ctx, st, s.identity()); err != nil {
		t.Fatal(err)
	}
	if _, lists := a.counts(); lists != 1 {
		t.Fatalf("the standby was asked %d times", lists)
	}
}

// What was learned survives a restart (a new Service on the same database),
// and ConsoleForget drops it from the database too.
func TestLearnedNodesSurviveARestart(t *testing.T) {
	ctx := context.Background()
	s, st, _, _, ub, pb := imsPairRig(t)
	if err := s.refreshPeers(ctx, st); err != nil {
		t.Fatal(err)
	}
	s2 := New(s.o)
	s2.loadLearned(ctx)
	s2.mu.Lock()
	l := s2.learned["ims-b"]
	s2.mu.Unlock()
	if l.base != ub || l.pin != pb {
		t.Fatalf("after the restart: %+v", l)
	}
	s.ConsoleForget(&ConsoleTarget{Product: "ims", Node: "b"})
	s3 := New(s.o)
	s3.loadLearned(ctx)
	if len(s3.learned) != 0 {
		t.Fatalf("a forgotten node came back: %+v", s3.learned)
	}
	// Releasing a product drops its nodes.
	s.learn(ctx, "ims", "b", ub, pb)
	s.unlearn(ctx, "ims", "")
	s4 := New(s.o)
	s4.loadLearned(ctx)
	if len(s4.learned) != 0 {
		t.Fatalf("a released product's node came back: %+v", s4.learned)
	}
}

// A claimed node that does not answer is asked at most once per interval.
func TestPeerRefreshIsRateLimited(t *testing.T) {
	ctx := context.Background()
	s, st, a, _, _, _ := imsPairRig(t)
	now := time.Now()
	s.o.Now = func() time.Time { return now }
	a.mu.Lock()
	a.nodes = `{"nodes":[]}` // lists nothing: the active node stays unknown
	a.mu.Unlock()
	for range 3 {
		_ = s.putRecord(ctx, st, s.identity())
	}
	if _, lists := a.counts(); lists != 1 {
		t.Fatalf("asked %d times within the interval, want 1", lists)
	}
	now = now.Add(peerRefreshEvery + time.Second)
	_ = s.putRecord(ctx, st, s.identity())
	if _, lists := a.counts(); lists != 2 {
		t.Fatalf("asked %d times after the interval, want 2", lists)
	}
}
