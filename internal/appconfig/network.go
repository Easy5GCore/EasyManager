package appconfig

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

var (
	ifaceRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,15}$`)
	areaRe  = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,3}$`)
)

// Normalized returns the settings with the defaults filled in: the mode, the
// OSPF area, a bare service address as a /32, and service networks in their
// canonical (masked) form.
func (n Network) Normalized() Network {
	if n.Mode == "" {
		n.Mode = NetworkManagementOnly
	}
	if n.OSPF.Area == "" {
		n.OSPF.Area = "0.0.0.0"
	}
	n.Transit.Interface = strings.TrimSpace(n.Transit.Interface)
	n.Transit.Address = strings.TrimSpace(n.Transit.Address)
	n.Transit.Gateway = strings.TrimSpace(n.Transit.Gateway)
	n.ServiceAddress = strings.TrimSpace(n.ServiceAddress)
	if a, err := netip.ParseAddr(n.ServiceAddress); err == nil {
		n.ServiceAddress = netip.PrefixFrom(a, 32).String()
	}
	n.Loopback = strings.TrimSpace(n.Loopback)
	if a, err := netip.ParseAddr(n.Loopback); err == nil {
		n.Loopback = netip.PrefixFrom(a, 32).String()
	}
	nets := make([]string, 0, len(n.ServiceNetworks))
	for _, s := range n.ServiceNetworks {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			s = p.Masked().String()
		}
		nets = append(nets, s)
	}
	n.ServiceNetworks = nets
	return n
}

// TransitPrefix is the transit address with its prefix length.
func (n Network) TransitPrefix() (netip.Prefix, error) { return netip.ParsePrefix(n.Transit.Address) }

// TransitIP is the transit address without its prefix.
func (n Network) TransitIP() string {
	if p, err := n.TransitPrefix(); err == nil {
		return p.Addr().String()
	}
	return ""
}

// ServiceIP is the service address without its /32.
func (n Network) ServiceIP() string {
	if p, err := netip.ParsePrefix(n.ServiceAddress); err == nil {
		return p.Addr().String()
	}
	return ""
}

// LoopbackIP is the node loopback without its /32 ("" when none is set).
func (n Network) LoopbackIP() string {
	if p, err := netip.ParsePrefix(n.Loopback); err == nil {
		return p.Addr().String()
	}
	return ""
}

// Validate checks the network settings. mgmt are the host's management
// prefixes (every address that is not the transit interface's): the service
// address and the service networks must stay outside them. Pass nil when they
// are not known. Management-only needs nothing else set.
func (n Network) Validate(mgmt []netip.Prefix) error {
	n = n.Normalized()
	switch n.Mode {
	case NetworkManagementOnly:
		return nil
	case NetworkL3:
	default:
		return fmt.Errorf("network.mode %q: use %s or %s", n.Mode, NetworkL3, NetworkManagementOnly)
	}
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if !ifaceRe.MatchString(n.Transit.Interface) {
		bad("network.transit.interface %q is not an interface name", n.Transit.Interface)
	}
	tp, err := n.TransitPrefix()
	switch {
	case err != nil || !tp.Addr().Is4():
		bad("network.transit.address %q is not an IPv4 address in CIDR form (198.51.100.2/24)", n.Transit.Address)
	case tp.Bits() < 8 || tp.Bits() > 30:
		bad("network.transit.address %q: the prefix length must be 8 to 30", n.Transit.Address)
	}
	gw, gerr := netip.ParseAddr(n.Transit.Gateway)
	switch {
	case gerr != nil || !gw.Is4():
		bad("network.transit.gateway %q is not an IPv4 address", n.Transit.Gateway)
	case err == nil && tp.Addr().Is4():
		if !tp.Masked().Contains(gw) {
			bad("network.transit.gateway %s is not inside the transit network %s", gw, tp.Masked())
		} else if gw == tp.Addr() {
			bad("network.transit.gateway %s is the transit address itself", gw)
		}
	}
	if m := n.Transit.MTU; m != 0 && (m < 576 || m > 9216) {
		bad("network.transit.mtu %d: use 576 to 9216, or 0 to leave it", m)
	}
	if !areaRe.MatchString(n.OSPF.Area) {
		bad("network.ospf.area %q is not an area number or a dotted area id", n.OSPF.Area)
	}
	if k := n.OSPF.AuthKey; k != "" && k != OSPFKeyMask && !ospfKeyRe.MatchString(k) {
		bad("network.ospf.auth_key: 1 to 16 letters, digits, dots, dashes or underscores")
	}
	if h := n.OSPF.Hello; h < 0 || h > 65535 || (h != 0 && h < 1) {
		bad("network.ospf.hello %d: use 1 to 65535 seconds, or 0 for the default", h)
	}
	if d := n.OSPF.Dead; d < 0 || d > 65535 {
		bad("network.ospf.dead %d: use 2 to 65535 seconds, or 0 for the default", d)
	}
	if n.OSPF.Hello != 0 && n.OSPF.Dead != 0 && n.OSPF.Dead <= n.OSPF.Hello {
		bad("network.ospf.dead %d must be larger than hello %d", n.OSPF.Dead, n.OSPF.Hello)
	}
	if c := n.OSPF.Cost; c < 0 || c > 65535 {
		bad("network.ospf.cost %d: use 1 to 65535, or 0 for the default", c)
	}
	sp, serr := netip.ParsePrefix(n.ServiceAddress)
	switch {
	case serr != nil || !sp.Addr().Is4() || sp.Bits() != 32:
		bad("network.service_address %q is not an IPv4 /32 (203.0.113.30/32)", n.ServiceAddress)
	default:
		if err == nil && tp.Addr().Is4() && tp.Masked().Contains(sp.Addr()) {
			bad("network.service_address %s is inside the transit network %s", sp.Addr(), tp.Masked())
		}
		for _, m := range mgmt {
			if m.Masked().Contains(sp.Addr()) {
				bad("network.service_address %s is inside the management network %s", sp.Addr(), m.Masked())
			}
		}
	}
	if n.Loopback != "" {
		lp, lerr := netip.ParsePrefix(n.Loopback)
		switch {
		case lerr != nil || !lp.Addr().Is4() || lp.Bits() != 32:
			bad("network.loopback %q is not an IPv4 /32 (203.0.113.31/32)", n.Loopback)
		case serr == nil && lp.Addr() == sp.Addr():
			bad("network.loopback %s is the service address: a node's own loopback differs from the service /32 that floats", lp.Addr())
		default:
			if err == nil && tp.Addr().Is4() && tp.Masked().Contains(lp.Addr()) {
				bad("network.loopback %s is inside the transit network %s", lp.Addr(), tp.Masked())
			}
			for _, m := range mgmt {
				if m.Masked().Contains(lp.Addr()) {
					bad("network.loopback %s is inside the management network %s", lp.Addr(), m.Masked())
				}
			}
		}
	}
	if len(n.ServiceNetworks) == 0 {
		bad("network.service_networks needs at least one network to import /32s from")
	}
	seen := map[string]bool{}
	for _, s := range n.ServiceNetworks {
		p, perr := netip.ParsePrefix(s)
		switch {
		case perr != nil || !p.Addr().Is4():
			bad("network.service_networks: %q is not an IPv4 network in CIDR form", s)
			continue
		case p.Bits() < 8 || p.Bits() > 30:
			bad("network.service_networks: %s: the prefix length must be 8 to 30 (never a default route)", s)
			continue
		}
		if seen[s] {
			bad("network.service_networks: %s is listed twice", s)
		}
		seen[s] = true
		if err == nil && tp.Addr().Is4() && overlaps(p, tp.Masked()) {
			bad("network.service_networks: %s overlaps the transit network %s", s, tp.Masked())
		}
		for _, m := range mgmt {
			if overlaps(p, m.Masked()) {
				bad("network.service_networks: %s overlaps the management network %s", s, m.Masked())
			}
		}
	}
	return errors.Join(errs...)
}

func overlaps(a, b netip.Prefix) bool { return a.Contains(b.Addr()) || b.Contains(a.Addr()) }

var ospfKeyRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,16}$`)

// WithMaskedKey returns n with a saved OSPF key replaced by OSPFKeyMask (for what the API returns).
func (n Network) WithMaskedKey() Network {
	if n.OSPF.AuthKey != "" {
		n.OSPF.AuthKey = OSPFKeyMask
	}
	return n
}

// KeepKey returns n with the OSPF key of old when n carries the mask.
func (n Network) KeepKey(old Network) Network {
	if n.OSPF.AuthKey == OSPFKeyMask {
		n.OSPF.AuthKey = old.OSPF.AuthKey
	}
	return n
}
