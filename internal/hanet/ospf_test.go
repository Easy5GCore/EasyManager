package hanet

import (
	"net/netip"
	"os"
	"slices"
	"testing"
)

func sample(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The router sample is FRR 10.5.1's real output (show ip ospf database router
// json) from another appliance, with the addresses replaced by documentation
// ranges: the node's transit address is 198.51.100.229 and the DR 203.0.113.201.
func TestRoutingFromVtysh(t *testing.T) {
	h, n := newHost(t)
	n.node.Transit = netip.MustParseAddr("198.51.100.229")
	n.service = netip.MustParseAddr("192.0.2.32")
	h.out["vtysh -c show ip ospf database router json"] = sample(t, "ospf-database-router.json")
	h.out["vtysh -c show ip ospf database network json"] = sample(t, "ospf-database-network.json")
	h.out["vtysh -c show ip ospf interface json"] = `{"interfaces":{"ens19":{"ipAddress":"198.51.100.229","drId":"203.0.113.201"}}}`
	h.stray["svc0"] = []netip.Prefix{netip.MustParsePrefix("192.0.2.32/32"), netip.MustParsePrefix("203.0.113.30/32")}
	r, err := n.Routing(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.LSDB.Routers) != 6 || len(r.LSDB.Networks) != 2 || r.DR != netip.MustParseAddr("203.0.113.201") {
		t.Fatalf("routing %d/%d DR %s", len(r.LSDB.Routers), len(r.LSDB.Networks), r.DR)
	}
	if !slices.Equal(r.Floating, []netip.Addr{netip.MustParseAddr("192.0.2.32")}) {
		t.Fatalf("floating %v", r.Floating)
	}
	if !slices.Equal(r.Local, []netip.Addr{netip.MustParseAddr("192.0.2.32")}) {
		t.Fatalf("local floating addresses %v", r.Local)
	}
	// ospfd down: an unknown reading.
	h.out["vtysh -c show ip ospf database network json"] = ""
	n.run = failing{h, "vtysh -c show ip ospf database network json"}
	if _, err := n.Routing(t.Context()); err == nil {
		t.Fatal("a failed vtysh read must be an unknown reading")
	}
}
