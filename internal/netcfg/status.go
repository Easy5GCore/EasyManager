package netcfg

import (
	"context"
	"encoding/json"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
)

// Neighbor is one OSPF neighbour.
type Neighbor struct {
	RouterID  string `json:"router_id" example:"192.0.2.1"`
	Address   string `json:"address" example:"198.51.100.1"`
	Interface string `json:"interface" example:"ens19"`
	State     string `json:"state" example:"Full" doc:"The adjacency state (Full, 2-Way, Init ...); the role (DR, Backup, DROther) is dropped"`
	Role      string `json:"role,omitempty" required:"false" example:"DR"`
	Full      bool   `json:"full" doc:"The adjacency is Full (or 2-Way with a router that is not a DR or BDR)"`
}

// Route is one route OSPF learned.
type Route struct {
	Prefix    string `json:"prefix" example:"203.0.113.31/32"`
	Nexthop   string `json:"nexthop,omitempty" required:"false" example:"198.51.100.1"`
	Interface string `json:"interface,omitempty" required:"false" example:"ens19"`
	Installed bool   `json:"installed"`
}

// Status is the live network state.
type Status struct {
	At   time.Time `json:"at"`
	Mode string    `json:"mode"`
	// TransitUp: the transit interface exists and is up.
	TransitPresent   bool     `json:"transit_present"`
	TransitUp        bool     `json:"transit_up"`
	TransitAddresses []string `json:"transit_addresses"`
	TransitMTU       int      `json:"transit_mtu,omitempty" required:"false"`
	// ServiceOnHost: svc0 holds the service /32.
	ServiceOnHost bool `json:"service_on_host"`
	// ServiceAnnounced: the service /32 is on svc0 and svc0 is an OSPF interface of a running ospfd.
	ServiceAnnounced bool       `json:"service_announced"`
	OSPFRunning      bool       `json:"ospf_running"`
	Neighbors        []Neighbor `json:"neighbors"`
	Routes           []Route    `json:"routes"`
	// Errors: what could not be read (vtysh not reachable, FRR not installed ...), each in words.
	Errors []string `json:"errors"`
}

type ipAddr struct {
	Ifname    string   `json:"ifname"`
	Flags     []string `json:"flags"`
	Operstate string   `json:"operstate"`
	MTU       int      `json:"mtu"`
	AddrInfo  []struct {
		Family    string `json:"family"`
		Local     string `json:"local"`
		Prefixlen int    `json:"prefixlen"`
	} `json:"addr_info"`
}

func readAddrs(ctx context.Context, ex Exec) ([]ipAddr, error) {
	out, err := ex.Run(ctx, "ip", "-j", "addr")
	if err != nil {
		return nil, err
	}
	var a []ipAddr
	return a, json.Unmarshal(out, &a)
}

func (a ipAddr) v4() []string {
	var o []string
	for _, i := range a.AddrInfo {
		if i.Family == "inet" {
			o = append(o, netip.PrefixFrom(netip.MustParseAddr(i.Local), i.Prefixlen).String())
		}
	}
	return o
}

func hasFlag(f []string, want string) bool {
	for _, x := range f {
		if x == want {
			return true
		}
	}
	return false
}

// ManagementPrefixes are the IPv4 prefixes on every interface that is not the
// transit interface, svc0, loopback or a dummy: the management side.
func ManagementPrefixes(ctx context.Context, ex Exec, transit string) ([]netip.Prefix, error) {
	addrs, err := readAddrs(ctx, ex)
	if err != nil {
		return nil, err
	}
	var out []netip.Prefix
	for _, a := range addrs {
		if a.Ifname == transit || a.Ifname == Svc0Interface || a.Ifname == "lo" || strings.HasPrefix(a.Ifname, "dummy") || hasFlag(a.Flags, "LOOPBACK") {
			continue
		}
		for _, s := range a.v4() {
			if p, err := netip.ParsePrefix(s); err == nil {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

// Collect reads the live network state: the interfaces from ip, OSPF from
// vtysh. Anything unreadable is listed in Errors and the rest is still given.
func Collect(ctx context.Context, ex Exec, n appconfig.Network, now time.Time) Status {
	n = n.Normalized()
	st := Status{At: now, Mode: n.Mode, TransitAddresses: []string{}, Neighbors: []Neighbor{}, Routes: []Route{}, Errors: []string{}}
	if n.Mode != appconfig.NetworkL3 {
		return st
	}
	addrs, err := readAddrs(ctx, ex)
	if err != nil {
		st.Errors = append(st.Errors, "reading the interfaces (ip -j addr): "+err.Error())
	}
	svc := n.ServiceAddress
	for _, a := range addrs {
		switch a.Ifname {
		case n.Transit.Interface:
			st.TransitPresent = true
			st.TransitUp = hasFlag(a.Flags, "UP") && (a.Operstate == "UP" || a.Operstate == "UNKNOWN") && !hasFlag(a.Flags, "NO-CARRIER")
			st.TransitAddresses = a.v4()
			st.TransitMTU = a.MTU
		case Svc0Interface:
			for _, s := range a.v4() {
				if s == svc {
					st.ServiceOnHost = true
				}
			}
		}
	}
	ifaces, err := ex.Run(ctx, "vtysh", "-c", "show ip ospf interface json")
	if err != nil {
		st.Errors = append(st.Errors, "OSPF (vtysh): "+oneLine(string(ifaces), err))
		return st
	}
	st.OSPFRunning = true
	if ospfHasInterface(ifaces, Svc0Interface) && st.ServiceOnHost {
		st.ServiceAnnounced = true
	}
	if out, err := ex.Run(ctx, "vtysh", "-c", "show ip ospf neighbor json"); err != nil {
		st.Errors = append(st.Errors, "OSPF neighbours: "+oneLine(string(out), err))
	} else {
		st.Neighbors = ParseNeighbors(out)
	}
	if out, err := ex.Run(ctx, "vtysh", "-c", "show ip route ospf json"); err != nil {
		st.Errors = append(st.Errors, "OSPF routes: "+oneLine(string(out), err))
	} else {
		st.Routes = ParseRoutes(out)
	}
	return st
}

func oneLine(out string, err error) string {
	s := strings.Join(strings.Fields(out), " ")
	if s == "" {
		s = err.Error()
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func ospfHasInterface(b []byte, name string) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return false
	}
	if _, ok := m[name]; ok {
		return true
	}
	// Newer FRR nests the interfaces under "interfaces", and again per VRF.
	for _, v := range m {
		var in map[string]json.RawMessage
		if json.Unmarshal(v, &in) == nil {
			if _, ok := in[name]; ok {
				return true
			}
			for _, vv := range in {
				var in2 map[string]json.RawMessage
				if json.Unmarshal(vv, &in2) == nil {
					if _, ok := in2[name]; ok {
						return true
					}
				}
			}
		}
	}
	return false
}

// ParseNeighbors reads `show ip ospf neighbor json` (FRR 8 to 10: the
// neighbours keyed by router id, each a list; the state is "Full/DR").
func ParseNeighbors(b []byte) []Neighbor {
	out := []Neighbor{}
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) != nil {
		return out
	}
	raw := top
	if n, ok := top["neighbors"]; ok {
		raw = map[string]json.RawMessage{}
		_ = json.Unmarshal(n, &raw)
	}
	type nb struct {
		State     string `json:"state"`
		NbrState  string `json:"nbrState"`
		Converged string `json:"converged"`
		Address   string `json:"address"`
		IfaceAddr string `json:"ifaceAddress"`
		IfaceName string `json:"ifaceName"`
	}
	for rid, v := range raw {
		var list []nb
		if json.Unmarshal(v, &list) != nil {
			var one nb
			if json.Unmarshal(v, &one) != nil {
				continue
			}
			list = []nb{one}
		}
		for _, x := range list {
			state := x.NbrState
			if state == "" {
				state = x.State
			}
			if state == "" {
				state = x.Converged
			}
			n := Neighbor{RouterID: rid, Address: x.IfaceAddr, Interface: x.IfaceName}
			if n.Address == "" {
				n.Address = x.Address
			}
			if i := strings.Index(n.Interface, ":"); i >= 0 {
				n.Interface = n.Interface[:i]
			}
			n.State, n.Role, _ = strings.Cut(state, "/")
			n.Full = n.State == "Full"
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RouterID < out[j].RouterID })
	return out
}

// ParseRoutes reads `show ip route ospf json` (prefix -> list of entries).
func ParseRoutes(b []byte) []Route {
	out := []Route{}
	var m map[string][]struct {
		Installed bool `json:"installed"`
		Nexthops  []struct {
			IP        string `json:"ip"`
			Interface string `json:"interfaceName"`
		} `json:"nexthops"`
	}
	if json.Unmarshal(b, &m) != nil {
		return out
	}
	for p, es := range m {
		for _, e := range es {
			r := Route{Prefix: p, Installed: e.Installed}
			if len(e.Nexthops) > 0 {
				r.Nexthop, r.Interface = e.Nexthops[0].IP, e.Nexthops[0].Interface
			}
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := netip.ParsePrefix(out[i].Prefix)
		c, _ := netip.ParsePrefix(out[j].Prefix)
		if a.Addr() != c.Addr() {
			return a.Addr().Less(c.Addr())
		}
		return a.Bits() < c.Bits()
	})
	return out
}
