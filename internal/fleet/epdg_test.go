package fleet

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func epdgNodes(t *testing.T) (*Service, *ownedNode, *ownedNode) {
	t.Helper()
	ver := "v0.4.0"
	s := ownService(t, &ver)
	a, b := newOwnedNode(t, EpdgSpec, false), newOwnedNode(t, EpdgSpec, false)
	a.role, b.role = "active", "standby"
	return s, a, b
}

func TestEpdgIsOwnedNodeByNode(t *testing.T) {
	ctx := context.Background()
	s, a, b := epdgNodes(t)
	// no cluster is adopted here, so the pair is not part of one; claiming makes it owned all the same
	if o := stateOf(t, s, "epdg"); o.State != OwnerStateAbsent {
		t.Fatalf("before: %+v", o)
	}
	if _, err := s.Own(ctx, OwnRequest{Product: "epdg", Code: a.code()}); err == nil {
		t.Fatal("a claim without a node was accepted")
	}
	// the core's code is refused by the ePDG spec (another prefix)
	if _, err := s.Own(ctx, OwnRequest{Product: "epdg", Node: "a", Code: "eo5gs-owner1:AAAA"}); err == nil {
		t.Fatal("a core code was accepted for the ePDG")
	}
	res, err := s.Own(ctx, OwnRequest{Product: "epdg", Node: "a", Code: a.code()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Ownership.State != OwnerStatePartly || res.Ownership.Label != "Partly Owned" {
		t.Fatalf("one node: %+v", res.Ownership)
	}
	if got := a.lastPut(); got.Product != "easymanager" {
		t.Errorf("the owner record was not sent to node a: %+v", got)
	}
	if _, err := s.Own(ctx, OwnRequest{Product: "epdg", Node: "a", Code: a.code()}); !errors.Is(err, ErrOwned) {
		t.Errorf("second claim of the same node: %v", err)
	}
	res, err = s.Own(ctx, OwnRequest{Product: "epdg", Node: "b", Code: b.code()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Ownership.State != OwnerStateOwned || res.Ownership.Label != "Owned" || len(res.Ownership.Nodes) != 2 || !res.Ownership.Nodes[1].Owned {
		t.Fatalf("both nodes: %+v", res.Ownership)
	}
	// core and IMS are not touched by the ePDG claims
	if o := stateOf(t, s, "core"); o.State == OwnerStateOwned {
		t.Errorf("core: %+v", o)
	}
	// releasing one node: partly owned again, the other keeps its token
	if _, err := s.Release(ctx, "epdg-b"); err != nil {
		t.Fatal(err)
	}
	if o := stateOf(t, s, "epdg"); o.State != OwnerStatePartly {
		t.Errorf("after releasing b: %+v", o)
	}
	if err := s.EpdgCall(ctx, "b", http.MethodGet, "/api/v1/status", nil, nil); !errors.Is(err, ErrEpdgNodeNotOwned) {
		t.Errorf("a call to the released node: %v", err)
	}
}

func TestEpdgSwitchoverGoesToTheActiveNodeOrTheCore(t *testing.T) {
	ctx := context.Background()
	s, a, b := epdgNodes(t)
	for _, c := range []struct {
		n    *ownedNode
		node string
	}{{a, "a"}, {b, "b"}} {
		if _, err := s.Own(ctx, OwnRequest{Product: "epdg", Node: c.node, Code: c.n.code()}); err != nil {
			t.Fatal(err)
		}
	}
	// Make Active b: node a (active) is asked to hand over
	out, err := s.Switchover(ctx, "epdg", "b")
	if err != nil || !out.Accepted || a.switched != 1 || b.switched != 0 {
		t.Fatalf("switchover: %+v %v (a=%d b=%d)", out, err, a.switched, b.switched)
	}
	// Make Active a: it is active already, nothing is called
	out, err = s.Switchover(ctx, "epdg", "a")
	if err != nil || !out.Accepted || a.switched != 1 {
		t.Fatalf("already active: %+v %v", out, err)
	}
	// the active node refuses (standby not eligible): the refusal is the answer, the core is not asked
	a.mu.Lock()
	a.switchStatus = 409
	a.mu.Unlock()
	out, err = s.Switchover(ctx, "epdg", "b")
	if err != nil || out.Accepted || !strings.Contains(out.Reason, "not eligible") {
		t.Fatalf("refused: %+v %v", out, err)
	}
	// only the standby is owned: the active node is not held, so the core's path is used (no cluster adopted here)
	if _, err := s.Release(ctx, "epdg-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Switchover(ctx, "epdg", "b"); !errors.Is(err, ErrNotAdopted) {
		t.Fatalf("through the core: %v", err)
	}
}

func TestEpdgOwnerTokenStaysOutOfTheJobLog(t *testing.T) {
	ctx := context.Background()
	s, a, _ := epdgNodes(t)
	code := a.code()
	res, err := s.Own(ctx, OwnRequest{Product: "epdg", Node: "a", Code: code})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.o.DB.QueryContext(ctx, `SELECT CONCAT(message, ' ', CAST(body AS CHAR)) FROM job_events WHERE job_id = ?`, res.JobID)
	if err != nil {
		t.Skipf("job events not readable here: %v", err)
	}
	defer rows.Close()
	blob := ""
	for rows.Next() {
		var m string
		_ = rows.Scan(&m)
		blob += m + "\n"
	}
	if blob == "" {
		t.Skip("no job events")
	}
	if strings.Contains(blob, "ownertokensecret") || strings.Contains(blob, code) {
		t.Fatal("the job log holds a secret")
	}
}

func TestEpdgPathAllowed(t *testing.T) {
	for _, c := range []struct {
		m, p string
		ok   bool
	}{
		{"GET", "/api/v1/status", true}, {"GET", "/api/v1/settings", true}, {"PUT", "/api/v1/settings", true},
		{"POST", "/api/v1/backups/full", true}, {"POST", "/api/v1/upgrade", true}, {"GET", "/api/v1/jobs/1-2", true},
		{"GET", "/api/v1/owner", false}, {"POST", "/api/v1/owner/rotate", false}, {"POST", "/api/v1/owner/release", false},
		{"GET", "/api/v1/health", false}, {"DELETE", "/api/v1/status", false}, {"GET", "/api/v1/../x", false},
		{"GET", "/other", false}, {"GET", "/api/v1/logs?unit=x", false},
	} {
		if got := EpdgPathAllowed(c.m, c.p); got != c.ok {
			t.Errorf("%s %s = %v", c.m, c.p, got)
		}
	}
}

// A single-node cluster has one ePDG node: claimed, it is the whole ePDG, so
// Owned and not Partly Owned. A pair with only one node claimed stays Partly.
func TestSingleEpdgNodeIsOwned(t *testing.T) {
	ctx := context.Background()
	s, a, _ := epdgNodes(t)
	if _, err := s.Own(ctx, OwnRequest{Product: "epdg", Node: "a", Code: a.code()}); err != nil {
		t.Fatal(err)
	}
	of := func(pairs []Pair) Ownership {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, o := range s.ownershipsLocked(pairs) {
			if o.Product == "epdg" {
				return o
			}
		}
		t.Fatal("no ePDG ownership")
		return Ownership{}
	}
	single := []Pair{{Kind: "epdg", State: "ok", Paired: false, Nodes: []Node{{Letter: "a", Role: "single"}}}}
	if o := of(single); o.State != OwnerStateOwned || o.Label != "Owned" || len(o.Nodes) != 1 || !o.Nodes[0].Owned || !o.RecordOK {
		t.Fatalf("single ePDG node claimed: %+v", o)
	}
	pair := []Pair{{Kind: "epdg", State: "ok", Paired: true, Nodes: []Node{{Letter: "a"}, {Letter: "b"}}}}
	if o := of(pair); o.State != OwnerStatePartly || len(o.Nodes) != 2 {
		t.Fatalf("pair with one node claimed: %+v", o)
	}
	if o := of(nil); o.State != OwnerStatePartly {
		t.Fatalf("pair not known yet: %+v", o)
	}
}

// A single node is the node its owner code named, also when the cluster view
// carries no management address for it: the console opens it.
func TestClaimedLetterOfASingleNode(t *testing.T) {
	st := &ownState{nodeURL: "https://192.0.2.50:8443"}
	if got := claimedLetter(&Pair{Kind: "ims", Nodes: []Node{{Letter: "a"}}}, st); got != "a" {
		t.Errorf("single node without an address: %q", got)
	}
	if got := claimedLetter(&Pair{Kind: "ims", Paired: true, Nodes: []Node{{Letter: "a"}, {Letter: "b", Management: "192.0.2.50"}}}, st); got != "b" {
		t.Errorf("pair, matched by address: %q", got)
	}
	if got := claimedLetter(&Pair{Kind: "ims", Paired: true, Nodes: []Node{{Letter: "a"}, {Letter: "b"}}}, st); got != "" {
		t.Errorf("pair without addresses guesses nothing: %q", got)
	}
}
