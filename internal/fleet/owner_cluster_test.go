package fleet

import (
	"slices"
	"testing"
	"time"
)

// In cluster mode (EasyManager is a pair) every owned product gets the pair's
// nodes and caller addresses in its record: EasyDNS and both ePDG nodes too.
func TestClusterRecordReachesEveryOwnedProduct(t *testing.T) {
	r := newDNSRig(t)
	pair := func() Identity {
		return Identity{Name: "EASYMANAGER-00101", Version: "v0.3.0", WebURL: "https://192.0.2.50:8443", APIURL: "https://192.0.2.50:8443", Pin: "AA",
			Callers: []string{"192.0.2.50", "192.0.2.51", "203.0.113.50"},
			Nodes:   []IdentityNode{{Name: "em-a", URL: "https://192.0.2.50:8443", Pin: "AA"}, {Name: "em-b", URL: "https://192.0.2.51:8443", Pin: "BB"}}}
	}
	r.s.o.Identity = pair
	if _, err := r.s.TransferDNS(r.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Own(r.ctx, OwnRequest{Product: "dns", Fingerprint: r.fp}); err != nil {
		t.Fatal(err)
	}
	ea, eb := newOwnedNode(t, EpdgSpec, false), newOwnedNode(t, EpdgSpec, false)
	for _, c := range []struct {
		node string
		n    *ownedNode
	}{{"a", ea}, {"b", eb}} {
		if _, err := r.s.Own(r.ctx, OwnRequest{Product: "epdg", Node: c.node, Code: c.n.code()}); err != nil {
			t.Fatal(err)
		}
	}
	// the poller sends the changed record to the product claimed before the pair existed
	r.s.mu.Lock()
	for _, st := range r.s.owners {
		st.lastTry = time.Time{}
	}
	r.s.mu.Unlock()
	r.s.syncOwners(r.ctx)
	for name, n := range map[string]*ownedNode{"core": r.core, "dns": r.dnsA, "epdg-a": ea, "epdg-b": eb} {
		rec := n.lastPut()
		if len(rec.Nodes) != 2 || rec.Nodes[1].Fingerprint != "BB" || !slices.Equal(rec.CallerAddresses, pair().Callers) {
			t.Errorf("%s record without the pair: %+v", name, rec)
		}
	}
}
