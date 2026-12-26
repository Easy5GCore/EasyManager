package fleet

import "testing"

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
