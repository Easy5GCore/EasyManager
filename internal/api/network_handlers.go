package api

// System > Network: EasyManager's own routed (L3) network. The API runs
// without privileges: it validates and saves the settings, reads the live
// state (ip, vtysh) and asks the root helper (easymanagerctl network, started
// by a systemd path unit) to apply, confirm or revert, through a request file.
// The helper's answers come back in state.json. See internal/netcfg.

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"reflect"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/hostinfo"
	"github.com/Easy5GCore/EasyManager/internal/netcfg"
)

// NetworkInterface is one host interface the transit can be chosen from.
type NetworkInterface struct {
	Name       string   `json:"name" example:"ens19"`
	Up         bool     `json:"up"`
	Addresses  []string `json:"addresses" doc:"IPv4 and IPv6 addresses in CIDR form"`
	Management bool     `json:"management" doc:"The web UI is served on this interface: it cannot be the transit"`
}

// NetworkView is the Network page.
type NetworkView struct {
	Settings appconfig.Network  `json:"settings" doc:"The settings as saved (what Apply uses)"`
	Applied  *appconfig.Network `json:"applied,omitempty" required:"false" doc:"The settings in effect on the host; absent until a network was applied"`
	// Unapplied: the saved settings differ from the applied ones.
	Unapplied      bool               `json:"unapplied" doc:"The saved settings differ from the applied ones: press Apply"`
	Live           netcfg.Status      `json:"live" doc:"The live state read now: the transit interface, svc0 and OSPF"`
	Last           *netcfg.Result     `json:"last,omitempty" required:"false" doc:"The helper's last action and its outcome"`
	Pending        *netcfg.Pending    `json:"pending,omitempty" required:"false" doc:"An applied change waiting for Confirm; at the deadline the previous network is restored on its own"`
	SecondsLeft    int                `json:"seconds_left" doc:"Seconds until the automatic revert (0: none waits)"`
	Waiting        bool               `json:"waiting" doc:"A request is queued for the helper and it has not started yet (is the helper's path unit installed?)"`
	ConfirmSeconds int                `json:"confirm_seconds" doc:"How long an applied change waits for Confirm"`
	Interfaces     []NetworkInterface `json:"interfaces"`
	Management     []string           `json:"management" doc:"The management prefixes: the service address and networks must stay outside them"`
}

// NetworkRequestResult is the answer to Apply, Confirm and Revert.
type NetworkRequestResult struct {
	ID string `json:"id" doc:"The request id: the result carries it in last.id once the helper has run"`
}

func (s *Server) netExec() netcfg.Exec {
	if s.d.NetExec != nil {
		return s.d.NetExec
	}
	return netcfg.OSExec{}
}

func (s *Server) netNow() time.Time {
	if s.d.Now != nil {
		return s.d.Now()
	}
	return time.Now()
}

// mgmtPrefixes are the management prefixes: every interface but the transit one.
func (s *Server) mgmtPrefixes(ctx context.Context, transit string) []netip.Prefix {
	p, err := netcfg.ManagementPrefixes(ctx, s.netExec(), transit)
	if err != nil {
		return nil
	}
	return p
}

func (s *Server) networkView(ctx context.Context) (*NetworkView, error) {
	if s.d.Network == nil {
		return nil, problem(http.StatusServiceUnavailable, "network.unavailable", "the network store is not configured")
	}
	n, err := s.d.Network.Effective(s.d.Config)
	if err != nil {
		return nil, problem(http.StatusInternalServerError, "network.settings_unreadable", err.Error())
	}
	st, _ := s.d.Network.State()
	now := s.netNow()
	var applied *appconfig.Network
	if st.AppliedSettings != nil {
		m := st.AppliedSettings.WithMaskedKey()
		applied = &m
	}
	v := &NetworkView{Settings: n.WithMaskedKey(), Applied: applied, Live: netcfg.Collect(ctx, s.netExec(), n, now),
		Last: st.Last, Pending: st.Pending, Waiting: s.d.Network.Waiting(), ConfirmSeconds: int(netcfg.DefaultRevert.Seconds()),
		Interfaces: []NetworkInterface{}, Management: []string{}}
	switch {
	case st.AppliedSettings != nil:
		v.Unapplied = !reflect.DeepEqual(st.AppliedSettings.Normalized(), n)
	default:
		v.Unapplied = n.Mode == appconfig.NetworkL3
	}
	if st.Pending != nil {
		if d := int(st.Pending.Deadline.Sub(now).Seconds()); d > 0 {
			v.SecondsLeft = d
		}
	}
	h := readHost()
	listen := s.d.Config.HTTP.Listen
	for _, i := range h.Interfaces {
		if i.Loopback {
			continue
		}
		ni := NetworkInterface{Name: i.Name, Up: i.Up, Addresses: i.Addresses}
		ni.Management = holdsListen(i, listen)
		v.Interfaces = append(v.Interfaces, ni)
	}
	for _, p := range s.mgmtPrefixes(ctx, n.Transit.Interface) {
		v.Management = append(v.Management, p.Masked().String())
	}
	return v, nil
}

func holdsListen(i hostinfo.Interface, listen string) bool {
	host := listen
	if ap, err := netip.ParseAddrPort(listen); err == nil {
		host = ap.Addr().String()
	}
	for _, a := range i.Addresses {
		if p, err := netip.ParsePrefix(a); err == nil && p.Addr().String() == host {
			return true
		}
	}
	return false
}

func (s *Server) registerNetwork() {
	tags := []string{"system"}
	huma.Register(s.api, huma.Operation{OperationID: "getNetwork", Method: http.MethodGet, Path: "/system/network", Tags: tags,
		Summary: "EasyManager's network: the settings, the live state and the last apply",
		Description: "EasyManager is on its management network only, or on the cluster's routed (L3) transit network: a transit " +
			"address, a service /32 announced into OSPF and policy routing. The live state is read now (ip, vtysh): the transit interface, " +
			"the OSPF neighbours (Full is good), whether the service /32 is announced and the routes learned."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body *NetworkView }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			v, err := s.networkView(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body *NetworkView }{Body: v}, nil
		})

	type putIn struct{ Body appconfig.Network }
	huma.Register(s.api, huma.Operation{OperationID: "putNetwork", Method: http.MethodPut, Path: "/system/network", Tags: tags,
		Summary: "Validate and save the network settings (nothing changes on the host until Apply)",
		Description: "Saves the settings after checking them against this host: the service address and the service networks must stay " +
			"outside the management and transit networks, the gateway inside the transit network, and the transit interface must exist."},
		func(ctx context.Context, in *putIn) (*struct{ Body *NetworkView }, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			if s.d.Network == nil {
				return nil, problem(http.StatusServiceUnavailable, "network.unavailable", "the network store is not configured")
			}
			n := in.Body.Normalized()
			if cur, cerr := s.d.Network.Effective(s.d.Config); cerr == nil {
				n = n.KeepKey(cur)
			}
			if verr := n.Validate(s.mgmtPrefixes(ctx, n.Transit.Interface)); verr != nil {
				s.auditWrite(ctx, audit.Entry{Action: "network.save", TargetType: "network", Result: audit.ResultFailure, Error: verr.Error()})
				return nil, problem(http.StatusUnprocessableEntity, "network.invalid", verr.Error())
			}
			if serr := s.d.Network.Save(n); serr != nil {
				return nil, s.internal(serr)
			}
			s.auditWrite(ctx, audit.Entry{Action: "network.save", TargetType: "network", TargetID: n.Mode, Result: audit.ResultSuccess,
				Details: map[string]any{"mode": n.Mode, "transit_interface": n.Transit.Interface, "transit_address": n.Transit.Address,
					"service_address": n.ServiceAddress, "service_networks": n.ServiceNetworks, "area": n.OSPF.Area, "by": p.Username}})
			v, err := s.networkView(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body *NetworkView }{Body: v}, nil
		})

	type reqOut = struct{ Body NetworkRequestResult }
	huma.Register(s.api, huma.Operation{OperationID: "applyNetwork", Method: http.MethodPost, Path: "/system/network/apply", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Apply the saved settings on the host (the root helper), with an automatic revert",
		Description: "Queues the apply for the root helper: it writes the systemd-networkd and FRR files, restarts only what changed and arms an automatic revert. " +
			"Unless Confirm comes within the confirm window (120 s) the previous files are restored. A change to the transit can cut off the browser: " +
			"then nothing confirms and the host returns to its previous network on its own."},
		func(ctx context.Context, _ *struct{}) (*reqOut, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			return s.submitNetwork(ctx, p, netcfg.ActionApply)
		})
	huma.Register(s.api, huma.Operation{OperationID: "confirmNetwork", Method: http.MethodPost, Path: "/system/network/confirm", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Keep the applied change (cancels the automatic revert)", Description: "Queues the confirm for the root helper."},
		func(ctx context.Context, _ *struct{}) (*reqOut, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			return s.submitNetwork(ctx, p, netcfg.ActionConfirm)
		})
	huma.Register(s.api, huma.Operation{OperationID: "revertNetwork", Method: http.MethodPost, Path: "/system/network/revert", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Restore the network as it was before the last apply", Description: "Queues the revert for the root helper; it restores the files the last apply changed."},
		func(ctx context.Context, _ *struct{}) (*reqOut, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			return s.submitNetwork(ctx, p, netcfg.ActionRevert)
		})
}

// submitNetwork queues a request for the root helper and audits it.
func (s *Server) submitNetwork(ctx context.Context, p *auth.Principal, action string) (*struct{ Body NetworkRequestResult }, error) {
	if s.d.Network == nil {
		return nil, problem(http.StatusServiceUnavailable, "network.unavailable", "the network store is not configured")
	}
	if action == netcfg.ActionApply {
		n, err := s.d.Network.Effective(s.d.Config)
		if err != nil {
			return nil, problem(http.StatusInternalServerError, "network.settings_unreadable", err.Error())
		}
		if verr := n.Validate(s.mgmtPrefixes(ctx, n.Transit.Interface)); verr != nil {
			return nil, problem(http.StatusUnprocessableEntity, "network.invalid", verr.Error())
		}
	}
	rq, err := s.d.Network.Submit(action, p.Username, s.netNow())
	if errors.Is(err, netcfg.ErrBusy) {
		return nil, problem(http.StatusConflict, "network.busy", err.Error())
	}
	if err != nil {
		s.auditWrite(ctx, audit.Entry{Action: "network." + action, TargetType: "network", Result: audit.ResultFailure, Error: err.Error()})
		return nil, s.internal(err)
	}
	s.auditWrite(ctx, audit.Entry{Action: "network." + action, TargetType: "network", TargetID: rq.ID, Result: audit.ResultSuccess})
	return &struct{ Body NetworkRequestResult }{Body: NetworkRequestResult{ID: rq.ID}}, nil
}
