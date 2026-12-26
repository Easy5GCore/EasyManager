// Package netcfg gives EasyManager its own routed (L3) network. It ports the
// ePDG deploy kit's single-routed-host model (deploy/network.sh): a transit
// interface in systemd-networkd, policy routing so replies from the service
// /32 leave through the transit router, a svc0 dummy holding the service /32,
// and FRR running OSPF on the transit link.
//
// The API runs without privileges. It only writes settings and a request file;
// the root helper (easymanagerctl network, started by a systemd path unit)
// renders the files, applies them and arms an automatic revert until the
// change is confirmed.
package netcfg

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
)

// Target paths of the files EasyManager writes.
const (
	NetworkdDir   = "/etc/systemd/network"
	KeepForeign   = "/etc/systemd/networkd.conf.d/10-keep-foreign.conf"
	FRRConf       = "/etc/frr/frr.conf"
	FRRDaemons    = "/etc/frr/daemons"
	svc0Netdev    = NetworkdDir + "/10-svc0.netdev"
	svc0Network   = NetworkdDir + "/10-svc0.network"
	loop0Netdev   = NetworkdDir + "/10-loop0.netdev"
	loop0Network  = NetworkdDir + "/10-loop0.network"
	Svc0Interface = "svc0"
)

// File is one rendered file.
type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Mode    uint32 `json:"mode"`
	// Group is the file's group ("" root), frr for the FRR configuration.
	Group string `json:"group,omitempty"`
}

// TransitNetwork is the transit interface's .network file.
func TransitNetwork(iface string) string { return fmt.Sprintf("%s/20-%s.network", NetworkdDir, iface) }

// TransitMTU is the transit interface's MTU drop-in.
func TransitMTU(iface string) string {
	return fmt.Sprintf("%s/20-%s.network.d/40-mtu.conf", NetworkdDir, iface)
}

// Render returns the files an L3 network needs, in a stable order. Management-
// only renders none. The settings must be valid (appconfig.Network.Validate).
func Render(n appconfig.Network, hostname string) []File { return RenderHA(n, hostname, nil) }

// RenderHA is Render for a node of an HA pair (ha nil: Render). The node's
// identity (node.yaml) is the authority for its own addresses: the transit
// address, the node loopback on loop0 and the pair link ha0 (WireGuard). The
// service /32 floats: it is NOT in the persistent svc0 file, the active node
// adds it under /run while it is active, and its OSPF cost is the role's.
func RenderHA(n appconfig.Network, hostname string, ha *HA) []File {
	n = n.Normalized()
	if n.Mode != appconfig.NetworkL3 {
		return nil
	}
	tp, _ := n.TransitPrefix()
	transitNet := tp.Masked().String()
	svc := n.ServiceIP()
	tip := n.TransitIP()
	loop := n.LoopbackIP()
	if ha != nil {
		tip = ha.Node.Transit.String()
		tp = netip.PrefixFrom(ha.Node.Transit, tp.Bits())
		loop = ha.Node.Loopback.String()
	}
	area := n.OSPF.Area
	t := n.Transit.Interface

	var files []File
	files = append(files, File{Path: KeepForeign, Mode: 0o644, Content: "" +
		"# FRR (OSPF) installs routes and rules of its own: networkd never flushes them.\n" +
		"[Network]\nManageForeignRoutes=no\nManageForeignRoutingPolicyRules=no\n"})
	files = append(files, File{Path: svc0Netdev, Mode: 0o644, Content: "[NetDev]\nName=svc0\nKind=dummy\n"})
	if ha != nil {
		files = append(files, File{Path: svc0Network, Mode: 0o644, Content: fmt.Sprintf(""+
			"# EasyManager's service /32 floats (%s/32): the active node adds it under /run while it is active,\n"+
			"# announced into OSPF area %s. It is never in a persistent file of an HA node.\n"+
			"[Match]\nName=svc0\n\n[Network]\nConfigureWithoutCarrier=yes\n", svc, area)})
	} else {
		files = append(files, File{Path: svc0Network, Mode: 0o644, Content: fmt.Sprintf(""+
			"# EasyManager's service /32, announced into OSPF area %s\n"+
			"[Match]\nName=svc0\n\n[Network]\nConfigureWithoutCarrier=yes\nAddress=%s/32\n", area, svc)})
	}
	if loop != "" {
		files = append(files, File{Path: loop0Netdev, Mode: 0o644, Content: "[NetDev]\nName=loop0\nKind=dummy\n"})
		files = append(files, File{Path: loop0Network, Mode: 0o644, Content: fmt.Sprintf(""+
			"# This node's own /32, announced into OSPF area %s (always, by each node)\n"+
			"[Match]\nName=loop0\n\n[Network]\nConfigureWithoutCarrier=yes\nAddress=%s/32\n", area, loop)})
	}
	if ha != nil {
		files = append(files, ha.LinkFiles()...)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Transit: the OSPF link (%s)\n", t)
	fmt.Fprintf(&b, "[Match]\nName=%s\n\n[Network]\nAddress=%s\nLinkLocalAddressing=no\nIPv6AcceptRA=no\n\n", t, tp.String())
	b.WriteString("# Traffic sourced from the service /32 leaves on transit (table 200), except to the service networks and transit (main: OSPF routes)\n")
	fmt.Fprintf(&b, "[Route]\nGateway=%s\nTable=200\n", n.Transit.Gateway)
	for _, s := range n.ServiceNetworks {
		fmt.Fprintf(&b, "\n[RoutingPolicyRule]\nTo=%s\nTable=main\nPriority=90\n", s)
	}
	fmt.Fprintf(&b, "\n[RoutingPolicyRule]\nTo=%s\nTable=main\nPriority=91\n", transitNet)
	fmt.Fprintf(&b, "\n[RoutingPolicyRule]\nFrom=%s/32\nTable=200\nPriority=100\n", svc)
	if loop != "" {
		fmt.Fprintf(&b, "\n[RoutingPolicyRule]\nFrom=%s/32\nTable=200\nPriority=101\n", loop)
	}
	files = append(files, File{Path: TransitNetwork(t), Mode: 0o644, Content: b.String()})
	if n.Transit.MTU != 0 {
		files = append(files, File{Path: TransitMTU(t), Mode: 0o644, Content: fmt.Sprintf(""+
			"# The transit network's MTU. OSPF on %s has ip ospf mtu-ignore for a mismatch.\n[Link]\nMTUBytes=%d\n", t, n.Transit.MTU)})
	}

	b.Reset()
	fmt.Fprintf(&b, "! EasyManager, %s. OSPF area %s on transit (%s), no auth, default timers, broadcast.\n", hostname, area, t)
	if loop != "" {
		b.WriteString("! Announced: the service /32 and this node's loopback. Never management.\n")
	} else {
		b.WriteString("! Announced: only the service /32. Never management.\n")
	}
	b.WriteString("frr defaults traditional\n")
	fmt.Fprintf(&b, "hostname %s\n", hostname)
	b.WriteString("log syslog informational\nservice integrated-vtysh-config\n!\n")
	b.WriteString("! Import: install only /32s of the service networks from OSPF; everything else (a default\n")
	b.WriteString("! route, management, UE pools) is denied.\n")
	for i, p := range n.ServiceNetworks {
		fmt.Fprintf(&b, "ip prefix-list SVC-NETS seq %d permit %s ge 32\n", 5*(i+1), p)
	}
	b.WriteString("!\n")
	src := svc
	if loop != "" {
		// A source address that is always on this host (the service /32 floats).
		src = loop
	}
	fmt.Fprintf(&b, "route-map OSPF-IMPORT permit 20\n match ip address prefix-list SVC-NETS\n set src %s\nexit\n", src)
	b.WriteString("route-map OSPF-IMPORT deny 30\nexit\n!\nip protocol ospf route-map OSPF-IMPORT\n")
	fmt.Fprintf(&b, "interface %s\n ip ospf area %s\n ip ospf mtu-ignore\n ip ospf network broadcast\n ip ospf priority 0\n", t, area)
	if o := n.OSPF; o.AuthKey != "" {
		fmt.Fprintf(&b, " ip ospf authentication message-digest\n ip ospf message-digest-key 1 md5 %s\n", o.AuthKey)
	}
	if o := n.OSPF; o.Hello != 0 {
		fmt.Fprintf(&b, " ip ospf hello-interval %d\n", o.Hello)
	}
	if o := n.OSPF; o.Dead != 0 {
		fmt.Fprintf(&b, " ip ospf dead-interval %d\n", o.Dead)
	}
	if o := n.OSPF; o.Cost != 0 {
		fmt.Fprintf(&b, " ip ospf cost %d\n", o.Cost)
	}
	b.WriteString("exit\n!\n")
	if ha != nil {
		fmt.Fprintf(&b, "interface svc0\n ip ospf area %s\n ip ospf cost %d\n ip ospf passive\nexit\n!\n", area, ha.floatCost())
	} else {
		fmt.Fprintf(&b, "interface svc0\n ip ospf area %s\n ip ospf passive\nexit\n!\n", area)
	}
	if loop != "" {
		fmt.Fprintf(&b, "interface loop0\n ip ospf area %s\n ip ospf passive\nexit\n!\n", area)
	}
	fmt.Fprintf(&b, "router ospf\n ospf router-id %s\nexit\n!\nend\n", tip)
	files = append(files, File{Path: FRRConf, Mode: 0o640, Group: "frr", Content: b.String()})
	return files
}

// isNetworkd reports whether p is a systemd-networkd file.
func isNetworkd(p string) bool { return strings.HasPrefix(p, "/etc/systemd/") }

// isFRR reports whether p is an FRR file.
func isFRR(p string) bool { return strings.HasPrefix(p, "/etc/frr/") }

// transitFile reports whether p is a transit interface file (its .network or
// drop-in) or a networkd.conf.d file: a change that makes the kernel drop
// zebra's nexthop groups, so FRR is restarted too.
func transitFile(p string) bool {
	return strings.HasPrefix(p, "/etc/systemd/networkd.conf.d/") || strings.HasPrefix(p, NetworkdDir+"/20-")
}

// ifaceOf returns the interface a networkd file configures ("" if none).
func ifaceOf(p string) string {
	if !strings.HasPrefix(p, NetworkdDir+"/") {
		return ""
	}
	rest := strings.TrimPrefix(p, NetworkdDir+"/")
	rest = strings.SplitN(rest, "/", 2)[0]
	rest = strings.TrimSuffix(strings.TrimSuffix(rest, ".network.d"), ".network")
	rest = strings.TrimSuffix(rest, ".netdev")
	if i := strings.Index(rest, "-"); i >= 0 {
		return rest[i+1:]
	}
	return ""
}
