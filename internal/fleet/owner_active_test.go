package fleet

import (
	"context"
	"io"
	"net/http"
	"sync"
	"testing"
)

// fakeOwnerNode answers PUT /api/v1/owner as a pair node does: a standby
// refuses it (it serves only its standby scope).
type fakeOwnerNode struct {
	mu      sync.Mutex
	standby bool
	puts    int
}

func ownerNode(t *testing.T, n *fakeOwnerNode) (string, string) {
	t.Helper()
	srv := otherServer(t)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		defer n.mu.Unlock()
		if r.Method != http.MethodPut || r.URL.Path != PathOwner {
			w.WriteHeader(404)
			return
		}
		if n.standby {
			w.WriteHeader(503)
			_, _ = io.WriteString(w, `{"code":"ha.standby","detail":"this node is the standby of a high-availability pair: use the active node"}`)
			return
		}
		n.puts++
		_, _ = io.WriteString(w, `{}`)
	})
	return srv.URL, Fingerprint(srv.Certificate().Raw)
}

func (n *fakeOwnerNode) count() int { n.mu.Lock(); defer n.mu.Unlock(); return n.puts }

// After a switchover the owner record goes to the node that is active now,
// not the claimed one (which became the standby and refuses it); an unknown
// active node falls back to the claimed node.
func TestOwnerRecordFollowsTheActiveNode(t *testing.T) {
	ctx := context.Background()
	s, db := newService(t)
	adopt(t, s, newFakeCore(t))
	a, b := &fakeOwnerNode{}, &fakeOwnerNode{standby: true}
	ua, pa := ownerNode(t, a)
	ub, pb := ownerNode(t, b)
	st := &ownState{product: "dns", token: "edns_tok", nodeURL: ua, nodePin: pa}
	s.mu.Lock()
	s.owners["dns"] = st
	s.learned["dns-a"] = learnedNode{base: ua, pin: pa}
	s.learned["dns-b"] = learnedNode{base: ub, pin: pb}
	s.mu.Unlock()
	id := s.identity()

	// node a is active: the claimed node takes the record
	if err := s.putRecord(ctx, st, id); err != nil || a.count() != 1 || st.recordErr != "" {
		t.Fatalf("before: %v puts=%d %q", err, a.count(), st.recordErr)
	}
	// planned switchover: b is active, a is the standby and refuses PUT /owner
	if _, err := db.Exec(`UPDATE pairs SET active = 'b' WHERE kind = 'dns'`); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.standby = true
	a.mu.Unlock()
	b.mu.Lock()
	b.standby = false
	b.mu.Unlock()
	if err := s.putRecord(ctx, st, id); err != nil || b.count() != 1 || st.recordErr != "" {
		t.Fatalf("after the switchover: %v b puts=%d record_err=%q", err, b.count(), st.recordErr)
	}
	// the active node is not known: the claimed node is tried (and refuses)
	s.mu.Lock()
	delete(s.learned, "dns-b")
	s.mu.Unlock()
	if err := s.putRecord(ctx, st, id); err == nil || b.count() != 1 {
		t.Fatalf("unknown active node: err=%v b puts=%d", err, b.count())
	}
	// switched back: the claimed node is active again and recovers
	if _, err := db.Exec(`UPDATE pairs SET active = 'a' WHERE kind = 'dns'`); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.standby = false
	a.mu.Unlock()
	if err := s.putRecord(ctx, st, id); err != nil || a.count() != 2 {
		t.Fatalf("switched back: %v a puts=%d", err, a.count())
	}
}
