package api

// System > High Availability: EasyManager as an active/standby pair. The API
// runs without privileges: it shows the pair (the controller's published
// status), makes the one-time join code of a node that is added, queues the
// pairing, the leave and the other root work for the helper (easymanagerctl ha
// process, started by a path unit) and asks the controller for a planned
// switchover over its control socket. The standby's API serves only the
// standby page and these status endpoints (see StandbyHandler).

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/hajoin"
	"github.com/Easy5GCore/EasyManager/internal/hapair"
	"github.com/Easy5GCore/EasyManager/internal/netcfg"
	"github.com/Easy5GCore/EasyManager/internal/version"
)

// HAControl is the controller's side the API uses (hactl.Control).
type HAControl interface {
	Role() hactl.Role
	ReadStatus() (ha.Status, bool, error)
	Switchover(ctx context.Context) (hactl.SwitchoverResult, error)
	Maintenance(ctx context.Context, on bool) (ha.Status, error)
	Reseed(ctx context.Context) (hactl.SwitchoverResult, error)
}

// HA is what the API needs for the pair (nil in Deps: the operations answer 503).
type HA struct {
	Control  HAControl
	Exchange hapair.Exchange
	Offer    *hajoin.Offer
	// NodePath is the node identity file (default hanode.Path).
	NodePath string
	// Hostname is this host's short name (default os.Hostname).
	Hostname string
	// Preflight runs the pairing's checks (nil: no pre-flight).
	Preflight func(ctx context.Context, in hapair.PairInput) []hapair.Check
	// Defaults supplies this node's own addresses for the Add Second Node form.
	Defaults func(ctx context.Context) HADefaults
	// Peer is the other node's API base URL and the pin of its certificate ("" when not known): the release-push
	// upgrade reaches the other node of the pair with it.
	Peer func() (base, pin string)
	// PeerAddressNote is the text that says the other node has not been told this node's new management address yet
	// ("" when it has been).
	PeerAddressNote func() string
}

// HADefaults are the form's suggestions, read from this node.
type HADefaults struct {
	Hostname   string `json:"hostname"`
	Management string `json:"management,omitempty" required:"false"`
	Transit    string `json:"transit,omitempty" required:"false"`
	TransitNet string `json:"transit_network,omitempty" required:"false" doc:"The transit network (both nodes sit on it), like 198.51.100.0/24"`
	Service    string `json:"service,omitempty" required:"false" doc:"The service /32 that floats"`
	Link       string `json:"link" doc:"This node's suggested pair-link address"`
	PeerLink   string `json:"peer_link" doc:"The new node's suggested pair-link address"`
	Upstream   string `json:"upstream,omitempty" required:"false" doc:"The router ID of an OSPF neighbour in state Full (the upstream router, when there is one)"`
	WebPort    int    `json:"web_port"`
	L3         bool   `json:"l3" doc:"The L3 network is set up: a pair needs it"`
}

func (h *HA) nodePath() string {
	if h.NodePath != "" {
		return h.NodePath
	}
	return hanode.Path
}

func (h *HA) hostname() string {
	if h.Hostname != "" {
		return h.Hostname
	}
	n, _ := os.Hostname()
	if i := strings.Index(n, "."); i > 0 {
		n = n[:i]
	}
	return n
}

func (h *HA) node() (*hanode.Node, error) { return hanode.LoadOrNil(h.nodePath()) }

// HANodeView is one node of the pair.
type HANodeView struct {
	ID         string `json:"id" enum:"a,b"`
	Hostname   string `json:"hostname,omitempty" required:"false"`
	Management string `json:"management"`
	Transit    string `json:"transit" doc:"The node's own transit address (its OSPF router ID)"`
	Loopback   string `json:"loopback" doc:"The node's own /32 on loop0"`
	Link       string `json:"link" doc:"The node's address inside the pair link"`
	Role       string `json:"role" doc:"active, standby, ... or unknown (not heard)"`
	Self       bool   `json:"self"`
}

// HAStatusView is the High Availability page.
type HAStatusView struct {
	Paired bool `json:"paired" doc:"This node is part of a pair"`
	// Role is this node's role: single (no pair), active, standby, promoting, demoting, fault or unknown.
	Role        string       `json:"role"`
	Term        uint64       `json:"term"`
	Fresh       bool         `json:"fresh" doc:"The controller's status is current"`
	Maintenance bool         `json:"maintenance"`
	Detail      string       `json:"detail,omitempty" required:"false" doc:"What the controller is doing or waiting for"`
	Isolated    bool         `json:"isolated"`
	Unseeded    bool         `json:"unseeded" doc:"This node joined and the active node has not seeded it yet"`
	Eligible    bool         `json:"eligible" doc:"This node may take over"`
	NotEligible string       `json:"not_eligible,omitempty" required:"false"`
	Service     string       `json:"service,omitempty" required:"false" doc:"The floating service /32"`
	Nodes       []HANodeView `json:"nodes" doc:"Node a and node b; empty on a single node"`
	PeerLost    bool         `json:"peer_lost"`
	PeerSilent  *int64       `json:"peer_silent_seconds,omitempty" required:"false"`
	Attached    bool         `json:"attached" doc:"This node's OSPF view reaches the upstream router"`
	Upstream    string       `json:"upstream,omitempty" required:"false"`
	Foreign     []string     `json:"foreign" doc:"Other routers announcing the service /32"`
	Alerts      []string     `json:"alerts"`
	Version     string       `json:"version"`
	// JoinCode is the state of this node's own join code (never the code).
	JoinCode hajoin.Info `json:"join_code"`
	// Waiting: a request is queued for the helper and it has not started.
	Waiting  bool             `json:"waiting"`
	Progress *hapair.Progress `json:"progress,omitempty" required:"false" doc:"The last pairing, join or leave"`
	Defaults *HADefaults      `json:"defaults,omitempty" required:"false" doc:"Suggestions for the Add Second Node form (single node only)"`
}

// view reads the page's data.
func (h *HA) view() HAStatusView {
	v := h.baseView()
	if h.PeerAddressNote != nil && v.Paired {
		if note := h.PeerAddressNote(); note != "" {
			v.Alerts = append(v.Alerts, note)
		}
	}
	return v
}

func (h *HA) baseView() HAStatusView {
	v := HAStatusView{Role: "single", Nodes: []HANodeView{}, Foreign: []string{}, Alerts: []string{}, Version: version.Version}
	if h.Offer != nil {
		v.JoinCode = h.Offer.Info()
	}
	v.Waiting = h.Exchange.Waiting()
	if p, ok, _ := h.Exchange.Progress(); ok {
		v.Progress = &p
	}
	n, err := h.node()
	if err != nil || n == nil {
		return v
	}
	v.Paired, v.Role = true, "unknown"
	st, fresh, _ := h.Control.ReadStatus()
	v.Fresh = fresh
	self, peer := HANodeView{ID: string(n.ID), Hostname: n.Hostname, Management: n.Management.String(), Transit: n.Transit.String(),
		Loopback: n.Loopback.String(), Link: n.Link.String(), Role: "unknown", Self: true},
		HANodeView{ID: string(n.Peer.ID), Hostname: n.Peer.Hostname, Management: n.Peer.Management.String(), Transit: n.Peer.Transit.String(),
			Loopback: n.Peer.Loopback.String(), Link: n.Peer.Link.String(), Role: "unknown"}
	if fresh {
		v.Role, self.Role, peer.Role = string(st.Role), string(st.Role), string(st.Peer.Role)
		if peer.Role == "" || st.Peer.Lost {
			peer.Role = "unknown"
		}
		v.Term, v.Maintenance, v.Detail, v.Isolated, v.Unseeded = st.Term, st.Maintenance, st.Detail, st.Isolated, st.Unseeded
		v.Eligible, v.NotEligible = st.Eligible, st.NotEligible
		v.PeerLost = st.Peer.Lost
		v.Attached, v.Upstream = st.Routing.Attached, st.Routing.Upstream
		if len(st.Routing.Floating) > 0 {
			v.Service = st.Routing.Floating[0]
		}
		v.Foreign = append(v.Foreign, st.Routing.Foreign...)
		for _, a := range st.Alerts {
			v.Alerts = append(v.Alerts, a.Text)
		}
	}
	if r := h.Control.Role(); r.PeerSilentSeconds != nil {
		v.PeerSilent = r.PeerSilentSeconds
	}
	if n.ID == hanode.A {
		v.Nodes = []HANodeView{self, peer}
	} else {
		v.Nodes = []HANodeView{peer, self}
	}
	return v
}

// HARole is the answer of GET /ha/role (public: the web UI's standby gate and
// the peer read it).
type HARole struct {
	Paired         bool   `json:"paired"`
	Node           string `json:"node,omitempty" required:"false"`
	Role           string `json:"role" doc:"single, active, standby, ... or unknown"`
	Term           uint64 `json:"term"`
	PeerManagement string `json:"peer_management,omitempty" required:"false" doc:"The other node's management address (the standby page links to it)"`
	PeerLost       bool   `json:"peer_lost"`
	Version        string `json:"version"`
}

func (h *HA) role() HARole {
	r := h.Control.Role()
	out := HARole{Paired: r.Paired, Node: r.Node, Role: r.Role, Term: r.Term, PeerManagement: r.PeerManagement, PeerLost: r.PeerLost, Version: version.Version}
	if !r.Paired {
		out.Role = "single"
	}
	return out
}

// HAEndpoint is this node's API endpoint record (public): the peer asks it over
// the pair link to keep the pin of this node's certificate current.
type HAEndpoint struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint" doc:"SHA-256 of this node's HTTPS certificate"`
	Version     string `json:"version"`
}

func (h *HA) endpoint() HAEndpoint {
	e := HAEndpoint{Name: h.hostname(), Version: version.Version}
	if h.Offer != nil {
		e.Fingerprint, _ = h.Offer.Fingerprint()
	}
	return e
}

// HAPairResult is the answer to starting a pairing, leave or other request.
type HAPairResult struct {
	ID string `json:"id" doc:"The request id: the progress carries it"`
}

// HAJoinCode is a new join code (shown once).
type HAJoinCode struct {
	Code        string    `json:"code" doc:"Enter this on the node that is already running, with this node's management address; it works once"`
	Expires     time.Time `json:"expires"`
	Fingerprint string    `json:"fingerprint" doc:"This node's HTTPS certificate: the other node checks it against the code's proof"`
	PublicKey   string    `json:"wireguard_public_key,omitempty" required:"false"`
}

// HASwitchover is the answer to a switchover.
type HASwitchover struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason"`
}

func (s *Server) haUnavailable() error {
	return problem(http.StatusServiceUnavailable, "ha.unavailable", "high availability is not configured on this node")
}

func (s *Server) haSubmit(ctx context.Context, p *auth.Principal, rq hapair.Request, action string, details map[string]any) (*struct{ Body HAPairResult }, error) {
	rq.By = p.Username
	out, err := s.d.HA.Exchange.Submit(rq, s.netNow())
	if err != nil {
		code := "ha.busy"
		status := http.StatusConflict
		if !errors.Is(err, hapair.ErrBusy) {
			code, status = "ha.request_failed", http.StatusInternalServerError
		}
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "ha", Result: audit.ResultFailure, Error: err.Error()})
		return nil, problem(status, code, err.Error())
	}
	s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "ha", TargetID: out.ID, Result: audit.ResultSuccess, Details: details})
	return &struct{ Body HAPairResult }{Body: HAPairResult{ID: out.ID}}, nil
}

// HALeaveRequest confirms turning a node back into a single node.
type HALeaveRequest struct {
	Confirm string `json:"confirm" doc:"Type LEAVE"`
	Force   bool   `json:"force,omitempty" doc:"Leave although the other node is still heard (two single nodes would announce the same service /32)"`
}

// HAMaintenanceRequest turns the pair's maintenance mode on or off.
type HAMaintenanceRequest struct {
	On bool `json:"on"`
}

// fillPairDefaults gives the form's omitted fields this node's own values.
func (s *Server) fillPairDefaults(ctx context.Context, f *hapair.PairRequest) error {
	d := s.d.HA.defaults(ctx)
	if f.OwnHostname == "" {
		f.OwnHostname = d.Hostname
	}
	if f.OwnManagement == "" {
		f.OwnManagement = d.Management
	}
	if f.OwnTransit == "" {
		f.OwnTransit = d.Transit
	}
	if f.OwnLink == "" {
		f.OwnLink = d.Link
	}
	if f.PeerLink == "" {
		f.PeerLink = d.PeerLink
	}
	if f.OwnManagement == "" {
		return errors.New("own_management: the web UI listens on all addresses: name this node's management address")
	}
	if f.OwnTransit == "" {
		return errors.New("own_transit: this node has no transit address (set up the L3 network first)")
	}
	f.WebPort = max(f.WebPort, 0)
	return nil
}

func (h *HA) defaults(ctx context.Context) HADefaults {
	d := HADefaults{Hostname: h.hostname(), Link: "169.254.59.1", PeerLink: "169.254.59.2", WebPort: hapair.DefaultWebPort}
	if h.Defaults != nil {
		d = mergeDefaults(d, h.Defaults(ctx))
	}
	return d
}

func mergeDefaults(base, over HADefaults) HADefaults {
	if over.Hostname != "" {
		base.Hostname = over.Hostname
	}
	base.Management, base.Transit, base.TransitNet, base.Service, base.Upstream, base.L3 = over.Management, over.Transit, over.TransitNet, over.Service, over.Upstream, over.L3
	if over.WebPort != 0 {
		base.WebPort = over.WebPort
	}
	return base
}

// HADefaultsFrom builds the form's suggestions from the network store and the
// listener (the server calls it at every page load).
func (s *Server) haDefaults(ctx context.Context) HADefaults {
	var d HADefaults
	if ap, err := netip.ParseAddrPort(s.d.Config.HTTP.Listen); err == nil {
		if !ap.Addr().IsUnspecified() {
			d.Management = ap.Addr().String()
		}
		d.WebPort = int(ap.Port())
	} else if host, port, err := net.SplitHostPort(s.d.Config.HTTP.Listen); err == nil {
		if a, err := netip.ParseAddr(host); err == nil && !a.IsUnspecified() {
			d.Management = a.String()
		}
		_ = port
	}
	if s.d.Network == nil {
		return d
	}
	n, err := s.d.Network.Effective(s.d.Config)
	if err != nil {
		return d
	}
	n = n.Normalized()
	if n.Mode != "l3" {
		return d
	}
	d.L3 = true
	if p, err := netip.ParsePrefix(n.Transit.Address); err == nil {
		d.Transit = p.Addr().String()
		d.TransitNet = p.Masked().String()
	}
	if p, err := netip.ParsePrefix(n.ServiceAddress); err == nil {
		d.Service = p.Addr().String()
	}
	st := netcfg.Collect(ctx, s.netExec(), n, s.netNow())
	for _, nb := range st.Neighbors {
		if strings.EqualFold(nb.State, "Full") || strings.HasPrefix(strings.ToLower(nb.State), "full") {
			d.Upstream = nb.RouterID
			break
		}
	}
	return d
}

func (s *Server) registerHA() {
	tags := []string{"system"}
	huma.Register(s.api, huma.Operation{OperationID: "getHA", Method: http.MethodGet, Path: "/ha/status", Tags: tags,
		Summary:     "The pair: this node's role, both nodes, the pair's routing view and the last pairing",
		Description: "A single node answers role single with the suggestions for adding a second node. The controller's status is current when fresh is true."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HAStatusView }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if s.d.HA == nil {
				return nil, s.haUnavailable()
			}
			v := s.d.HA.view()
			if !v.Paired {
				d := s.d.HA.defaults(ctx)
				v.Defaults = &d
			}
			return &struct{ Body HAStatusView }{Body: v}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "getHARole", Method: http.MethodGet, Path: "/ha/role", Tags: tags,
		Summary:     "This node's role (public: the web UI's standby gate reads it)",
		Description: "Answers single, active, standby, promoting, demoting, fault or unknown, with the other node's management address."},
		func(context.Context, *struct{}) (*struct{ Body HARole }, error) {
			if s.d.HA == nil {
				return &struct{ Body HARole }{Body: HARole{Role: "single", Version: version.Version}}, nil
			}
			return &struct{ Body HARole }{Body: s.d.HA.role()}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getHAEndpoint", Method: http.MethodGet, Path: "/ha/endpoint", Tags: tags,
		Summary:     "This node's API endpoint record: its certificate's fingerprint (public)",
		Description: "The other node of a pair reads it over the pair link, an authenticated tunnel, to keep the pin it tells the products current after a certificate renewal."},
		func(context.Context, *struct{}) (*struct{ Body HAEndpoint }, error) {
			if s.d.HA == nil {
				return nil, s.haUnavailable()
			}
			return &struct{ Body HAEndpoint }{Body: s.d.HA.endpoint()}, nil
		})

	type checkIn struct{ Body hapair.PairRequest }
	huma.Register(s.api, huma.Operation{OperationID: "checkHAPair", Method: http.MethodPost, Path: "/ha/pair/check", Tags: tags,
		Summary:     "Check a second node before adding it (changes nothing)",
		Description: "Checks the addresses, the new node's proof of the join code (the code itself is never sent), its version and this node's OSPF view."},
		func(ctx context.Context, in *checkIn) (*struct{ Body []hapair.Check }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.HA == nil || s.d.HA.Preflight == nil {
				return nil, s.haUnavailable()
			}
			f := in.Body
			if err := s.fillPairDefaults(ctx, &f); err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "ha.invalid", err.Error())
			}
			pin, err := f.Input()
			if err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "ha.invalid", err.Error())
			}
			return &struct{ Body []hapair.Check }{Body: s.d.HA.Preflight(ctx, pin)}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "startHAPair", Method: http.MethodPost, Path: "/ha/pair", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Add the second node: this node becomes node a of a pair",
		Description: "Queues the pairing for the root helper: it keeps this node serving, makes it node a, prepares MariaDB for replication, " +
			"starts the HA controller as active and sends the pair's secrets (sealed with the join code) to the new node, which joins as the standby " +
			"and is seeded. Watch GET /ha/status (progress)."},
		func(ctx context.Context, in *checkIn) (*struct{ Body HAPairResult }, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			if s.d.HA == nil {
				return nil, s.haUnavailable()
			}
			if n, _ := s.d.HA.node(); n != nil {
				return nil, problem(http.StatusConflict, "ha.paired", "this node is part of a pair already")
			}
			f := in.Body
			if err := s.fillPairDefaults(ctx, &f); err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "ha.invalid", err.Error())
			}
			if _, err := f.Input(); err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "ha.invalid", err.Error())
			}
			return s.haSubmit(ctx, p, hapair.Request{Action: hapair.ActionPair, Pair: &f}, "ha.pair",
				map[string]any{"peer": f.PeerAddress, "peer_transit": f.PeerTransit, "peer_loopback": f.PeerLoopback, "own_loopback": f.OwnLoopback, "upstream": f.Upstream, "by": p.Username})
		})

	huma.Register(s.api, huma.Operation{OperationID: "makeHAJoinCode", Method: http.MethodPost, Path: "/ha/join/code", Tags: tags,
		Summary:     "Make a one-time join code so this node can be added to a pair as its second node",
		Description: "Valid 15 minutes, works once, five wrong proofs burn it. Only a node that is not paired makes one. The code is shown once."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HAJoinCode }, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			if s.d.HA == nil || s.d.HA.Offer == nil {
				return nil, s.haUnavailable()
			}
			if n, _ := s.d.HA.node(); n != nil {
				return nil, problem(http.StatusConflict, "ha.paired", "this node is part of a pair: only a node that is not paired can join one")
			}
			code, exp, err := s.d.HA.Offer.Make(0)
			if err != nil {
				return nil, s.internal(err)
			}
			fp, _ := s.d.HA.Offer.Fingerprint()
			s.auditWrite(ctx, audit.Entry{Action: "ha.join_code", TargetType: "ha", Result: audit.ResultSuccess, Details: map[string]any{"expires": exp, "by": p.Username}})
			return &struct{ Body HAJoinCode }{Body: HAJoinCode{Code: code, Expires: exp, Fingerprint: fp, PublicKey: s.d.HA.Offer.Info().PublicKey}}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "revokeHAJoinCode", Method: http.MethodDelete, Path: "/ha/join/code", Tags: tags, DefaultStatus: http.StatusNoContent,
		Summary: "Revoke this node's join code"},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			if s.d.HA == nil || s.d.HA.Offer == nil {
				return nil, s.haUnavailable()
			}
			if err := s.d.HA.Offer.Revoke(); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "ha.join_code_revoke", TargetType: "ha", Result: audit.ResultSuccess, Details: map[string]any{"by": p.Username}})
			return nil, nil
		})
	s.registerHAJoin(tags)
	s.registerHAPeerAddress(tags)

	huma.Register(s.api, huma.Operation{OperationID: "switchHA", Method: http.MethodPost, Path: "/ha/switchover", Tags: tags,
		Summary: "Planned switchover: the standby becomes the active node (Make Active)",
		Description: "Asks this node's controller to hand over: the active node stops serving, the standby takes the service /32 and the data (caught up first). " +
			"Refused while the standby is not eligible (not seeded, not caught up, not attached to the upstream router) or the pair is in maintenance mode. " +
			"The browser is cut off for a moment: sign in again on the other node if its session does not follow (the sessions are in the replicated database)."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HASwitchover }, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			if s.d.HA == nil {
				return nil, s.haUnavailable()
			}
			if n, _ := s.d.HA.node(); n == nil {
				return nil, problem(http.StatusConflict, "ha.single", "this node is not part of a pair")
			}
			r, err := s.d.HA.Control.Switchover(ctx)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "ha.switchover", TargetType: "ha", Result: audit.ResultFailure, Error: err.Error()})
				return nil, problem(http.StatusBadGateway, "ha.controller", "the HA controller: "+err.Error())
			}
			res := audit.ResultSuccess
			if !r.Accepted {
				res = audit.ResultFailure
			}
			s.auditWrite(ctx, audit.Entry{Action: "ha.switchover", TargetType: "ha", Result: res, Details: map[string]any{"accepted": r.Accepted, "reason": r.Reason, "by": p.Username}})
			if !r.Accepted {
				return nil, problem(http.StatusConflict, "ha.switchover_refused", r.Reason)
			}
			return &struct{ Body HASwitchover }{Body: HASwitchover{Accepted: true, Reason: r.Reason}}, nil
		})
	type maintIn struct{ Body HAMaintenanceRequest }
	huma.Register(s.api, huma.Operation{OperationID: "setHAMaintenance", Method: http.MethodPost, Path: "/ha/maintenance", Tags: tags,
		Summary:     "Turn the pair's maintenance mode on or off",
		Description: "In maintenance mode neither node takes over on its own: use it while one node is upgraded."},
		func(ctx context.Context, in *maintIn) (*struct{ Body HAStatusView }, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			if s.d.HA == nil {
				return nil, s.haUnavailable()
			}
			if _, err := s.d.HA.Control.Maintenance(ctx, in.Body.On); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "ha.maintenance", TargetType: "ha", Result: audit.ResultFailure, Error: err.Error()})
				return nil, problem(http.StatusBadGateway, "ha.controller", "the HA controller: "+err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "ha.maintenance", TargetType: "ha", Result: audit.ResultSuccess, Details: map[string]any{"on": in.Body.On, "by": p.Username}})
			return &struct{ Body HAStatusView }{Body: s.d.HA.view()}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "reseedHA", Method: http.MethodPost, Path: "/ha/reseed", Tags: tags,
		Summary: "Re-seed the standby's data from the active node",
		Description: "Asks this node's controller to rebuild the standby's database from the active node: the standby archives what it has first, " +
			"then the active node seeds it again (the same as easymanagerctl ha reseed). The standby cannot take over until it is seeded again. " +
			"Refused with 409 ha.reseed_refused when the controller does not accept it (no standby, not paired). Audited as ha.reseed. Needs system.write."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HASwitchover }, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			if s.d.HA == nil {
				return nil, s.haUnavailable()
			}
			if n, _ := s.d.HA.node(); n == nil {
				return nil, problem(http.StatusConflict, "ha.single", "this node is not part of a pair")
			}
			r, err := s.d.HA.Control.Reseed(ctx)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "ha.reseed", TargetType: "ha", Result: audit.ResultFailure, Error: err.Error()})
				return nil, problem(http.StatusBadGateway, "ha.controller", "the HA controller: "+err.Error())
			}
			res := audit.ResultSuccess
			if !r.Accepted {
				res = audit.ResultFailure
			}
			s.auditWrite(ctx, audit.Entry{Action: "ha.reseed", TargetType: "ha", Result: res, Details: map[string]any{"accepted": r.Accepted, "reason": r.Reason, "by": p.Username}})
			if !r.Accepted {
				return nil, problem(http.StatusConflict, "ha.reseed_refused", r.Reason)
			}
			return &struct{ Body HASwitchover }{Body: HASwitchover{Accepted: true, Reason: r.Reason}}, nil
		})
	type leaveIn struct{ Body HALeaveRequest }
	huma.Register(s.api, huma.Operation{OperationID: "leaveHA", Method: http.MethodPost, Path: "/ha/leave", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Turn this node back into a single node (dissolve the pair from here)",
		Description: "The other node must be off (or have left too): two single nodes would both announce the service /32. The data stays; the HA " +
			"controller stops, the identity and keys are removed and the network is rendered for a single node."},
		func(ctx context.Context, in *leaveIn) (*struct{ Body HAPairResult }, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			if s.d.HA == nil {
				return nil, s.haUnavailable()
			}
			if in.Body.Confirm != "LEAVE" {
				return nil, problem(http.StatusUnprocessableEntity, "ha.confirm", "type LEAVE to confirm")
			}
			if n, _ := s.d.HA.node(); n == nil {
				return nil, problem(http.StatusConflict, "ha.single", "this node is not part of a pair")
			}
			return s.haSubmit(ctx, p, hapair.Request{Action: hapair.ActionLeave, Force: in.Body.Force}, "ha.leave", map[string]any{"force": in.Body.Force, "by": p.Username})
		})
}

// registerHAJoin: the joining node's three public operations. The code
// authenticates them (nothing else does): no session is needed, and every
// answer is a proof that only a holder of the code can check.
func (s *Server) registerHAJoin(tags []string) {
	type helloIn struct{ Body hajoin.HelloRequest }
	huma.Register(s.api, huma.Operation{OperationID: "haJoinHello", Method: http.MethodPost, Path: "/ha/join/hello", Tags: tags,
		Summary:     "The node that is added proves it knows the join code (public: the code authenticates it)",
		Description: "Answers with a proof of the code over the caller's nonce, this node's certificate fingerprint and pair-link public key. The code is never sent."},
		func(_ context.Context, in *helloIn) (*struct{ Body hajoin.HelloResponse }, error) {
			if s.d.HA == nil || s.d.HA.Offer == nil {
				return nil, s.haUnavailable()
			}
			r, err := s.d.HA.Offer.Hello(in.Body, s.d.HA.hostname(), version.Version)
			if err != nil {
				return nil, joinProblem(err)
			}
			return &struct{ Body hajoin.HelloResponse }{Body: r}, nil
		})
	type acceptIn struct{ Body hajoin.Seal }
	huma.Register(s.api, huma.Operation{OperationID: "haJoinAccept", Method: http.MethodPost, Path: "/ha/join/accept", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary:     "Receive the pair's secrets, sealed with the join code (public: the code authenticates it)",
		Description: "The sealed bundle holds the pair key, the key-encryption key, the database passwords and this node's identity and network. The code works once."},
		func(ctx context.Context, in *acceptIn) (*struct{ Body HAPairResult }, error) {
			if s.d.HA == nil || s.d.HA.Offer == nil {
				return nil, s.haUnavailable()
			}
			if n, _ := s.d.HA.node(); n != nil {
				return nil, problem(http.StatusConflict, "ha.paired", "this node is part of a pair already")
			}
			rec, err := s.d.HA.Offer.Load()
			if err != nil {
				return nil, joinProblem(err)
			}
			var b hajoin.Bundle
			if err := s.d.HA.Offer.Open("accept", in.Body, &b); err != nil {
				return nil, joinProblem(err)
			}
			if err := b.Validate(); err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "ha.invalid", err.Error())
			}
			s.d.HA.Offer.Used()
			rq := hapair.Request{Action: hapair.ActionJoin, Join: &hapair.JoinRequest{Bundle: b, WireGuardPrivate: rec.WireGuardPrivate}}
			out, err := s.d.HA.Exchange.Submit(rq, s.netNow())
			if err != nil {
				return nil, problem(http.StatusConflict, "ha.busy", err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "ha.join", TargetType: "ha", TargetID: out.ID, Result: audit.ResultSuccess,
				Details: map[string]any{"node": b.B.ID, "peer": b.A.Management}, Actor: audit.Actor{Type: "peer", Name: b.A.Management, IP: clientIP(ctx)}})
			return &struct{ Body HAPairResult }{Body: HAPairResult{ID: out.ID}}, nil
		})
	type progIn struct{ Body hajoin.ProgressRequest }
	huma.Register(s.api, huma.Operation{OperationID: "haJoinProgress", Method: http.MethodPost, Path: "/ha/join/progress", Tags: tags,
		Summary:     "How the join goes on this node, signed with the join code (public: the code authenticates it)",
		Description: "Allowed for three hours after the code was used."},
		func(_ context.Context, in *progIn) (*struct{ Body hajoin.SignedProgress }, error) {
			return s.haJoinProgress(in.Body)
		})
}

func (s *Server) haJoinProgress(req hajoin.ProgressRequest) (*struct{ Body hajoin.SignedProgress }, error) {
	if s.d.HA == nil || s.d.HA.Offer == nil {
		return nil, s.haUnavailable()
	}
	payload := json.RawMessage(`{"state":"running","steps":[],"log":[]}`)
	if p, ok, _ := s.d.HA.Exchange.Progress(); ok {
		if b, err := json.Marshal(p); err == nil {
			payload = b
		}
	}
	sp, err := s.d.HA.Offer.SignProgress(req, payload)
	if err != nil {
		return nil, joinProblem(err)
	}
	return &struct{ Body hajoin.SignedProgress }{Body: sp}, nil
}

// joinProblem maps the join code's errors.
func joinProblem(err error) error {
	switch {
	case errors.Is(err, hajoin.ErrNoCode):
		return problem(http.StatusNotFound, "ha.no_code", err.Error())
	case errors.Is(err, hajoin.ErrExpired), errors.Is(err, hajoin.ErrBurnt):
		return problem(http.StatusGone, "ha.code_expired", err.Error())
	case errors.Is(err, hajoin.ErrProof):
		return problem(http.StatusForbidden, "ha.code_wrong", err.Error())
	}
	return problem(http.StatusBadRequest, "ha.join", err.Error())
}

// wireHA gives the pair the parts that need the server's configuration.
func (s *Server) wireHA() {
	h := s.d.HA
	if h == nil {
		return
	}
	if h.Defaults == nil {
		h.Defaults = s.haDefaults
	}
	if h.Preflight == nil {
		h.Preflight = func(ctx context.Context, in hapair.PairInput) []hapair.Check {
			env := hapair.NewEnv(nil, nil, haNetwork{s}, nil, version.Version)
			return env.Preflight(ctx, in)
		}
	}
}

// haNetwork lets the pre-flight read the network settings (it never applies).
type haNetwork struct{ s *Server }

func (n haNetwork) Effective() (appconfig.Network, error) {
	if n.s.d.Network == nil {
		return appconfig.Network{}, errors.New("the network store is not configured")
	}
	return n.s.d.Network.Effective(n.s.d.Config)
}

func (haNetwork) Apply(context.Context, appconfig.Network) error {
	return errors.New("the API never applies the network: the helper does")
}
