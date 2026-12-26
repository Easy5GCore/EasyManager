package hanet

import (
	"context"
	"fmt"
	"net/netip"
	"slices"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/ospfview"
)

const vtysh = "vtysh"

func sortedAddrs(set map[netip.Addr]bool) []netip.Addr {
	out := make([]netip.Addr, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b netip.Addr) int { return a.Compare(b) })
	return out
}

// floatingSet is the pair's floating /32 set: the service address. It is the
// same on both nodes (the pair's identity includes it).
func (n *Net) floatingSet() map[netip.Addr]bool { return map[netip.Addr]bool{n.service: true} }

func (n *Net) isFloating(a netip.Addr) bool { return a == n.service }

// Routing reads this node's view of the area from vtysh (the router- and
// network-LSAs, the transit interface's DR), the floating set, and the
// floating addresses present on this node's interfaces. Any failure is an
// "unknown" reading.
func (n *Net) Routing(ctx context.Context) (ha.Routing, error) {
	rj, err := n.run.Run(ctx, vtysh, "-c", "show ip ospf database router json")
	if err != nil {
		return ha.Routing{}, err
	}
	nj, err := n.run.Run(ctx, vtysh, "-c", "show ip ospf database network json")
	if err != nil {
		return ha.Routing{}, err
	}
	db, err := ospfview.ParseLSDB(rj, nj)
	if err != nil {
		return ha.Routing{}, err
	}
	fl := n.floatingSet()
	out := ha.Routing{LSDB: db, Floating: sortedAddrs(fl)}
	// The DR is informational (an alert when it is not the upstream router):
	// a failed reading leaves it unknown.
	if ij, err := n.run.Run(ctx, vtysh, "-c", "show ip ospf interface json"); err == nil {
		out.DR, _ = ospfview.ParseTransitDR(ij, n.node.Transit)
	}
	all, err := n.allAddrs()
	if err != nil {
		return ha.Routing{}, fmt.Errorf("list the addresses: %w", err)
	}
	for _, iface := range sortedKeys(all) {
		for _, p := range all[iface] {
			if fl[p.Addr()] && !slices.Contains(out.Local, p.Addr()) {
				out.Local = append(out.Local, p.Addr())
			}
		}
	}
	return out, nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
