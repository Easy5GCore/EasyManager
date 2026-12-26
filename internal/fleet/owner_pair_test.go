package fleet

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
)

// A pair's identity puts both API nodes (with their pins) into the owner
// record, the floating /32 as its address and every caller address; a single
// node still sends one node.
func TestIdentityRecordPair(t *testing.T) {
	single := Identity{Name: "manager", WebURL: "https://192.0.2.20:8443", APIURL: "https://192.0.2.20:8443", Pin: "AA", Callers: []string{"192.0.2.20"}}
	if r := single.record(); len(r.Nodes) != 1 || r.Nodes[0].Fingerprint != "AA" {
		t.Fatalf("single: %+v", r.Nodes)
	}
	pair := single
	pair.Address = "203.0.113.30"
	pair.Callers = []string{"192.0.2.20", "192.0.2.21", "203.0.113.30"}
	pair.Nodes = []IdentityNode{{Name: "manager-a", URL: "https://192.0.2.20:8443", Pin: "AA"}, {Name: "manager-b", URL: "https://192.0.2.21:8443", Pin: "BB"}}
	r := pair.record()
	if len(r.Nodes) != 2 || r.Nodes[0].Name != "manager-a" || r.Nodes[1].Fingerprint != "BB" || r.Nodes[1].URL != "https://192.0.2.21:8443" ||
		r.Address != "203.0.113.30" || len(r.CallerAddresses) != 3 {
		t.Fatalf("pair: %+v", r)
	}
	if single.record().hash() == r.hash() {
		t.Fatal("a pair's record must differ from a single node's (it is re-sent when the pair forms)")
	}
}

// The record carries each node's role, addresses and health to the products.
func TestRecordCarriesRoles(t *testing.T) {
	id := Identity{Name: "manager", WebURL: "https://192.0.2.20:8443", APIURL: "https://192.0.2.20:8443", Pin: "AA"}
	id.Nodes = []IdentityNode{
		{Name: "manager-a", URL: "https://192.0.2.20:8443", Pin: "AA", Role: "active", Health: "ok", Management: "192.0.2.20", Transit: "198.51.100.20", Loopback: "203.0.113.20"},
		{Name: "manager-b", URL: "https://192.0.2.21:8443", Pin: "BB", Role: "standby", Health: "failing"}}
	b, _ := json.Marshal(id.record())
	var raw struct {
		Nodes []map[string]string `json:"nodes"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	a, c := raw.Nodes[0], raw.Nodes[1]
	if a["role"] != "active" || a["health"] != "ok" || a["transit"] != "198.51.100.20" || a["loopback"] != "203.0.113.20" || a["management"] != "192.0.2.20" ||
		a["fingerprint"] != "AA" || c["role"] != "standby" || c["health"] != "failing" {
		t.Fatalf("record nodes: %v", raw.Nodes)
	}
	h := id.record().hash()
	id.Nodes[0].Role, id.Nodes[1].Role = "standby", "active"
	if id.record().hash() == h {
		t.Fatal("a role change must change the record (it is re-sent at once)")
	}
}

// A role change reaches an owned product within seconds (WatchRecord), not at
// the next poll, and an unchanged record is re-sent every ResendEvery so the
// products can tell a stale record from a live one.
func TestRoleChangeIsSentPromptlyAndRecordIsResent(t *testing.T) {
	ver := "v1"
	s := ownService(t, &ver)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := time.Now()
	var nmu sync.Mutex
	s.o.Now = func() time.Time { nmu.Lock(); defer nmu.Unlock(); return now }
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, s, core)
	ims := newOwnedNode(t, ownerclaim.EasyIMS, false)
	if _, err := s.Own(ctx, OwnRequest{Product: "ims", Code: ims.code()}); err != nil {
		t.Fatal(err)
	}
	var rmu sync.Mutex
	roleA := "active"
	s.o.Identity = func() Identity {
		rmu.Lock()
		defer rmu.Unlock()
		b := "standby"
		if roleA == "standby" {
			b = "active"
		}
		return Identity{Name: "EASYMANAGER", Version: ver, WebURL: "https://192.0.2.50:8443", APIURL: "https://192.0.2.50:8443", Pin: "AA", Callers: []string{"192.0.2.50"},
			Nodes: []IdentityNode{{Name: "a", URL: "https://192.0.2.50:8443", Pin: "AA", Role: roleA, Health: "ok"}, {Name: "b", URL: "https://192.0.2.51:8443", Pin: "BB", Role: b, Health: "ok"}}}
	}
	s.syncOwners(ctx) // the first record with the roles
	if got := ims.lastPut().Nodes; len(got) != 2 || got[0].Role != "active" {
		t.Fatalf("first record: %+v", got)
	}
	go s.WatchRecord(ctx)
	rmu.Lock()
	roleA = "standby"
	rmu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got := ims.lastPut().Nodes; len(got) == 2 && got[0].Role == "standby" && got[1].Role == "active" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the role change was not sent within 5 s: %+v", ims.lastPut().Nodes)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Unchanged: not re-sent early, re-sent after ResendEvery.
	ims.mu.Lock()
	n := len(ims.puts)
	ims.mu.Unlock()
	s.syncOwners(ctx)
	ims.mu.Lock()
	same := len(ims.puts) == n
	ims.mu.Unlock()
	if !same {
		t.Fatal("an unchanged record was sent again at once")
	}
	nmu.Lock()
	now = now.Add(ResendEvery + time.Second)
	nmu.Unlock()
	s.syncOwners(ctx)
	ims.mu.Lock()
	again := len(ims.puts) == n+1
	ims.mu.Unlock()
	if !again {
		t.Fatal("the unchanged record was not re-sent after the resend interval")
	}
}
