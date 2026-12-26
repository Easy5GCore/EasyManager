package api

// The management NIC (PUT /system/network/management), the re-addressing protocol of the API coverage plan §2.3:
//
//  1. read the NIC the API listens on and plan the change (oscfg.PlanChange);
//  2. when the node's address changes, tell EVERY owned product (and so the pair) the new address FIRST: it goes into
//     the owner records' caller_addresses next to the old one, and a product that does not accept it stops the change;
//  3. queue net.mgmt: the root helper arms the revert timer, adopts the NIC into systemd-networkd (netplan stops
//     owning it, its file is kept), and the API listens on the old AND the new address;
//  4. the operator confirms on the NEW address (POST /system/hostjobs/{id}/confirm); the old address is dropped from the
//     callers only after that. No confirm in 120 s: everything is put back, also after a crash or a reboot.

import (
	"context"
	"net/http"
	"net/netip"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/oshost"
)

// MgmtView is GET /system/network/management.
type MgmtView struct {
	Management oscfg.Management `json:"management" doc:"The NIC the web UI and API are served on, as the host has it now"`
	Resolvers  []string         `json:"resolvers"`
	Listen     string           `json:"listen" doc:"http.listen"`
	Adopted    bool             `json:"adopted" doc:"The NIC is managed by this API (systemd-networkd file written); false: still netplan's (the first change adopts it)"`
	Pending    *HostJobView     `json:"pending,omitempty" required:"false" doc:"A change waiting for its confirm"`
}

// MgmtPut is the body of PUT /system/network/management.
type MgmtPut struct {
	Management oscfg.Management `json:"management"`
	Resolvers  *oscfg.Resolvers `json:"resolvers,omitempty" required:"false" doc:"Omit to keep the host's resolvers"`
}

func listenParts(listen string) (host string, port int) {
	h, p, err := splitHostPort(listen)
	if err != nil {
		return "", 0
	}
	return h, p
}

func splitHostPort(s string) (string, int, error) {
	ap, err := netip.ParseAddrPort(s)
	if err != nil {
		return "", 0, err
	}
	return ap.Addr().String(), int(ap.Port()), nil
}

// currentManagement reads the NIC that holds the listen address.
func (s *Server) currentManagement(ctx context.Context) (oscfg.Management, []string, bool) {
	var m oscfg.Management
	for _, i := range readHost().Interfaces {
		if i.Loopback || !holdsListen(i, s.d.Config.HTTP.Listen) {
			continue
		}
		m = oscfg.Management{Interface: i.Name}
		for _, a := range i.Addresses {
			if p, err := netip.ParsePrefix(a); err == nil && !p.Addr().IsLinkLocalUnicast() {
				m.Addresses = append(m.Addresses, a)
			}
		}
	}
	if out, err := s.netExec().Run(ctx, "ip", "-4", "route", "show", "default"); err == nil {
		f := strings.Fields(string(out))
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "via" {
				m.Gateway = f[i+1]
				break
			}
		}
	}
	var dns []string
	if out, err := s.netExec().Run(ctx, "resolvectl", "dns"); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			if _, rest, ok := strings.Cut(l, "):"); ok {
				for _, a := range strings.Fields(rest) {
					if _, err := netip.ParseAddr(a); err == nil && !slices_contains(dns, a) {
						dns = append(dns, a)
					}
				}
			}
		}
	}
	_, adopted := s.d.OS.Env.Sys.Read(oscfg.PathManagement)
	return m, dns, adopted == nil
}

func slices_contains(l []string, x string) bool {
	for _, y := range l {
		if y == x {
			return true
		}
	}
	return false
}

func (s *Server) registerMgmt() {
	tags := []string{"system"}
	huma.Register(s.api, huma.Operation{OperationID: "getSystemNetworkManagement", Method: http.MethodGet, Path: "/system/network/management", Summary: "The management NIC: address, gateway and resolvers", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body MgmtView }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.osOrErr()
			if err != nil {
				return nil, err
			}
			m, dns, adopted := s.currentManagement(ctx)
			v := MgmtView{Management: m, Resolvers: append([]string{}, dns...), Listen: s.d.Config.HTTP.Listen, Adopted: adopted}
			if jobs, err := svc.Submitter.Store.NonTerminal(); err == nil {
				for _, j := range jobs {
					if j.Request.Kind == oshost.KindMgmt {
						hv := s.hostjobView(j)
						v.Pending = &hv
					}
				}
			}
			return &struct{ Body MgmtView }{Body: v}, nil
		})
	type putIn struct {
		idemHeader
		Body MgmtPut
	}
	huma.Register(s.api, huma.Operation{OperationID: "putSystemNetworkManagement", Method: http.MethodPut, Path: "/system/network/management", Summary: "Change the management NIC (address, gateway, MTU, resolvers) with a 120 s confirm", Tags: tags, DefaultStatus: http.StatusAccepted,
		Description: "Re-addressing: every owned product is told the new address first (a product that does not accept it stops the change); the API then listens on the old and the new address, " +
			"and the change is kept only when POST /system/hostjobs/{id}/confirm arrives on the NEW address within 120 s. Otherwise the old settings come back on their own. " + "A pair's other node keeps reaching this one over the pair link, which does not change."},
		func(ctx context.Context, in *putIn) (*struct{ Body HostJobRef }, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			svc, err := s.osOrErr()
			if err != nil {
				return nil, err
			}
			old, _, _ := s.currentManagement(ctx)
			if old.Interface == "" {
				return nil, problem(http.StatusConflict, "os.mgmt_unknown", "the NIC the API listens on was not found: http.listen must be the address of one interface")
			}
			if in.Body.Management.Interface == "" && in.Body.Management.MAC == "" {
				in.Body.Management.Interface = old.Interface
			}
			_, port := listenParts(s.d.Config.HTTP.Listen)
			args := oshost.MgmtArgs{Old: old, New: in.Body.Management, Resolvers: in.Body.Resolvers, Port: port}
			if err := args.Validate(); err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "os.invalid", err.Error())
			}
			ch, _ := oscfg.PlanChange(old, args.New)
			if ch.Readdressed() {
				if err := s.announceNewAddresses(ctx, svc, ch); err != nil {
					s.auditWrite(ctx, audit.Entry{Action: "system.network_management", TargetType: "system", Result: audit.ResultFailure, Error: err.Error()})
					return nil, problem(http.StatusConflict, "os.announce", err.Error()+": nothing was changed")
				}
			}
			var on []string
			for _, a := range ch.Added {
				on = append(on, a.String())
			}
			return s.osQueue(ctx, p, oshost.KindMgmt, "system.network_management", args, in.Idem, true,
				map[string]any{"interface": args.New.Interface, "addresses": args.New.Addresses, "readdressed": ch.Readdressed()}, on...)
		})
}

// announceNewAddresses is step 2 of the protocol: the new addresses join the callers and every owned product accepts them.
func (s *Server) announceNewAddresses(ctx context.Context, svc *oshost.Service, ch oscfg.Change) error {
	c := oshost.LoadCallers(svc.Env.StateDir)
	for _, a := range ch.Added {
		if !slices_contains(c.Add, a.String()) {
			c.Add = append(c.Add, a.String())
		}
	}
	c.Remove = nil
	if err := oshost.SaveCallers(svc.Env.StateDir, c); err != nil {
		return err
	}
	var an interface {
		AnnounceCallers(ctx context.Context) error
	}
	switch {
	case s.d.Announcer != nil:
		an = s.d.Announcer
	case s.d.Fleet != nil:
		an = s.d.Fleet
	default:
		return nil
	}
	if err := an.AnnounceCallers(ctx); err != nil {
		// put the callers back: the products keep the new address (harmless) but this node does not claim it
		_ = oshost.SaveCallers(svc.Env.StateDir, oshost.Callers{})
		return err
	}
	return nil
}
