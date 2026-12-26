package netcfg

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	_ "github.com/Easy5GCore/EasyManager/internal/haprod" // the HA module's EasyManager names, before any path is read
)

// HA is a node of an HA pair as the renderer sees it: its identity and the
// role the host was last made to match.
type HA struct {
	Node hanode.Node
	// Active: the node is the active one; Cost is then its floating OSPF cost
	// (60000 - term). A standby (and a node with no recorded role) announces
	// the service /32's stub at ha.CostStandby, so it never outranks an
	// active node.
	Active bool
	Cost   int
}

// floatCost is the OSPF cost of the floating interface.
func (h *HA) floatCost() int {
	if h == nil || !h.Active || h.Cost < 1 {
		return ha.CostStandby
	}
	return h.Cost
}

// Prefix32 is a /32 in CIDR form.
func prefix32(a netip.Addr) string { return netip.PrefixFrom(a, 32).String() }

// LinkFiles are the pair link's networkd files: WireGuard ha0 to the peer's
// transit address, with the node-unique link /32s inside (never announced).
func (h *HA) LinkFiles() []File {
	n := h.Node
	var nd, nw strings.Builder
	nd.WriteString("# EasyManager HA pair link (encrypted): heartbeat and database replication only.\n")
	nd.WriteString("[NetDev]\nName=" + hanode.LinkInterface + "\nKind=wireguard\nDescription=EasyManager HA pair link (encrypted)\n\n")
	fmt.Fprintf(&nd, "[WireGuard]\nPrivateKeyFile=%s\nListenPort=%d\n\n", hanode.WireGuardKeyFile, hanode.WireGuardPort)
	fmt.Fprintf(&nd, "[WireGuardPeer]\nPublicKey=%s\nEndpoint=%s:%d\nAllowedIPs=%s\nPersistentKeepalive=10\n",
		n.Peer.WireGuardKey, n.Peer.Transit, hanode.WireGuardPort, prefix32(n.Peer.Link))
	nw.WriteString("# EasyManager HA pair link: heartbeat and database replication only; never announced.\n")
	fmt.Fprintf(&nw, "[Match]\nName=%s\n\n[Link]\nRequiredForOnline=no\n\n", hanode.LinkInterface)
	nw.WriteString("[Network]\nDescription=EasyManager HA pair link\nDHCP=no\nLinkLocalAddressing=no\nIPv6AcceptRA=no\n")
	fmt.Fprintf(&nw, "Address=%s\n\n[Route]\nDestination=%s\n", prefix32(n.Link), prefix32(n.Peer.Link))
	return []File{
		{Path: NetworkdDir + "/10-" + hanode.LinkInterface + ".netdev", Mode: 0o644, Content: nd.String()},
		{Path: NetworkdDir + "/10-" + hanode.LinkInterface + ".network", Mode: 0o644, Content: nw.String()},
	}
}

// LoadHA reads the node identity at nodePath and the role last applied (at
// appliedPath, under /run: none after a reboot, which is a standby). nil for
// a single node.
func LoadHA(nodePath, appliedPath string) (*HA, error) {
	n, err := hanode.LoadOrNil(nodePath)
	if err != nil || n == nil {
		return nil, err
	}
	h := &HA{Node: *n}
	if a, ok := hanode.ReadApplied(appliedPath); ok {
		h.Active, h.Cost = a.Active, a.Cost
	}
	return h, nil
}
