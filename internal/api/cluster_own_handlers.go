package api

// Ownership of the cluster's products (internal/fleet/owner.go): claim the
// packet core and EasyIMS with the owner codes they show, rotate or forget
// the owner token, and open a product's web UI through a one-time SSO URL.

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// OwnRequest takes ownership of a product with its owner code.
type OwnRequest struct {
	Product string `json:"product" enum:"core,ims,dns,epdg,agw" doc:"The product to own: core (EasyOpen5GS, covers the core pair), ims (EasyIMS, covers the IMS pair), dns (EasyDNS, covers the EasyDNS pair), epdg (EasyCore-ePDG) or agw (EasyAGW, the Wi-Fi gateway); each node of the ePDG and of the Wi-Fi gateway is claimed with its own code, so send the node"`
	Node    string `json:"node,omitempty" required:"false" enum:",a,b" doc:"The ePDG or Wi-Fi gateway node the code belongs to (a or b); only for products epdg and agw"`
	Code    string `json:"code,omitempty" required:"false" maxLength:"512" writeOnly:"true" doc:"The product's owner code (eo5gs-owner1:..., eims-owner1:..., edns-owner1:..., for an ePDG node eepdg-owner1:... from easycore-epdg-api owner-code, for a Wi-Fi gateway node eagw-owner1:... from easyagw-api owner-code, both as root on the node), shown on its Administration > Owner page. It names the node's address and certificate fingerprint, so EasyManager connects pinned to it; it works once and expires. Required for core, ims and epdg. EasyDNS only: leave it out to claim with the transfer code the core made (POST /cluster/own/dns/transfer), and give fingerprint"`
	// Via selects how the node is claimed.
	Via string `json:"via,omitempty" required:"false" enum:",code,preseed" doc:"code (the default): claim with the owner code. preseed: claim a node EasyManager prepared (POST /cluster/preseeds) with the one-time secret it kept: no code, no certificate fingerprint to confirm, the node's fingerprint comes back authenticated and becomes the pin. For core, ims, dns, epdg and agw (the last two with node). Works before the cluster is adopted"`
	// Fingerprint confirms the certificate of the EasyDNS node a transfer names.
	Fingerprint string `json:"fingerprint,omitempty" required:"false" maxLength:"128" doc:"EasyDNS without a code: the certificate fingerprint POST /cluster/own/dns/transfer showed, as the operator confirmed it (SHA-256, 64 hex digits, colons allowed). EasyManager claims only if it is the one the node presents"`
}

// OwnResult is the answer to a claim.
type OwnResult struct {
	Status      string          `json:"status" enum:"owned" doc:"owned: the product is claimed and the owner token is stored encrypted"`
	JobID       uint64          `json:"job_id" doc:"The claim's job (cluster.own)"`
	Ownership   fleet.Ownership `json:"ownership" doc:"The product's ownership now"`
	TokenInUse  bool            `json:"token_in_use" doc:"The core only: EasyManager reads and switches with the owner token now and the adoption token is deleted"`
	RecordError string          `json:"record_error,omitempty" required:"false" doc:"The product did not accept EasyManager's owner record yet (the claim stands; EasyManager sends it again at every poll)"`
}

// OwnProduct names the product in a path.
type OwnProduct struct {
	Product string `path:"product" enum:"core,ims,dns,epdg-a,epdg-b,agw-a,agw-b" doc:"core, ims, dns, an ePDG node (epdg-a, epdg-b) or a Wi-Fi gateway node (agw-a, agw-b): each of their nodes holds its own owner token"`
}

// ReleaseResult is the answer to Release.
type ReleaseResult struct {
	Product string `json:"product" enum:"core,ims,dns,epdg-a,epdg-b,agw-a,agw-b"`
	OnNode  bool   `json:"on_node" doc:"The product also accepted an owner-initiated release and is standalone again. False: release is a local-admin action, press Release on the product's Administration > Owner page"`
	Note    string `json:"note" doc:"What to do next, in words"`
}

// OpenRequest opens a product's web UI.
type OpenRequest struct {
	Product  string `json:"product" enum:"core,ims,epdg,dns,agw" doc:"The pair to open"`
	Node     string `json:"node,omitempty" required:"false" enum:",a,b" doc:"The node to open (default: the pair's active node)"`
	ReturnTo string `json:"return_to,omitempty" required:"false" maxLength:"512" example:"/system" doc:"A path on the product to land on (default /)"`
}

// OpenResult is the URL to open in a new tab.
type OpenResult struct {
	URL     string `json:"url" doc:"Open this in a new tab"`
	SSO     bool   `json:"sso" doc:"True: a one-time sign-in URL as the signed-in EasyManager user, valid once for about a minute. False: the product's plain address (EasyManager does not own it): its own sign-in page opens"`
	Product string `json:"product" enum:"core,ims,epdg,dns,agw"`
	Node    string `json:"node" doc:"The node the URL is on"`
	Note    string `json:"note" doc:"One line for the UI"`
}

func (s *Server) ownErr(err error) error {
	var or *fleet.OwnerRefused
	switch {
	case errors.As(err, &or):
		// A claim the node refused (wrong, used, expired or burnt code) is the
		// user's to fix; a node without the owner endpoints, or a token it
		// refuses, is not.
		st := http.StatusBadGateway
		if or.Claim && or.Status >= 400 && or.Status < 500 && or.Status != http.StatusNotFound {
			st = http.StatusUnprocessableEntity
		}
		return problem(st, "cluster.owner_refused", or.Error())
	case errors.Is(err, fleet.ErrNoPreseed):
		return problem(http.StatusNotFound, "cluster.no_preseed", err.Error())
	case errors.Is(err, fleet.ErrOwned):
		return problem(http.StatusConflict, "cluster.owned", err.Error())
	case errors.Is(err, fleet.ErrNotOwned):
		return problem(http.StatusNotFound, "cluster.not_owned", err.Error())
	case errors.Is(err, fleet.ErrEpdgNodeNotOwned):
		return problem(http.StatusConflict, "cluster.epdg_not_owned", err.Error())
	case errors.Is(err, fleet.ErrAgwNodeNotOwned):
		return problem(http.StatusConflict, "cluster.agw_not_owned", err.Error())
	}
	return s.clusterErr(err)
}

func (s *Server) registerClusterOwn() {
	tags := []string{"cluster"}
	unavailable := func() error { return huma.Error503ServiceUnavailable("the cluster service is not running") }

	huma.Register(s.api, huma.Operation{OperationID: "ownProduct", Method: http.MethodPost, Path: "/cluster/own",
		Summary: "Take ownership of the packet core, EasyIMS or EasyDNS with its owner code",
		Description: "Needs the cluster adopted first. The owner code (from the product's Administration > Owner page) carries the node's address and " +
			"certificate fingerprint: EasyManager connects pinned to it and runs the claim (ownerclaim: two round trips, the token comes back sealed). " +
			"It stores the owner token encrypted and never logs it, sends its record to the product (PUT /api/v1/owner: name, version, web URL, " +
			"its API URL with its certificate pin, caller addresses), and from then on uses the owner token for that product. For the core it " +
			"also deletes the adoption token once the owner token reads the cluster. A claim is not undone when a later step fails: " +
			"the response then carries record_error and the poller sends the record again. Runs as the job cluster.own. EasyDNS: with a local owner code like the others, " +
			"or without a code after POST /cluster/own/dns/transfer, naming the fingerprint the operator confirmed; EasyDNS then makes EasyManager its owner and " +
			"the core a delegate (the DNS plan only).",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body OwnRequest }) (*struct{ Body OwnResult }, error) {
			p, err := require(ctx, auth.PermClusterWrite)
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			if in.Body.Via == fleet.ViaPreseed && in.Body.Code != "" {
				return nil, huma.Error422UnprocessableEntity("code: a claim with via preseed takes no owner code")
			}
			if in.Body.Via != fleet.ViaPreseed && in.Body.Product != "dns" && len(in.Body.Code) < 16 {
				return nil, huma.Error422UnprocessableEntity("code: paste the product's owner code")
			}
			res, err := s.d.Fleet.Own(ctx, fleet.OwnRequest{Product: in.Body.Product, Node: in.Body.Node, Code: in.Body.Code, Fingerprint: in.Body.Fingerprint, Via: in.Body.Via, CreatedBy: p.UserID})
			details := map[string]any{"product": in.Body.Product, "node": in.Body.Node, "via": in.Body.Via}
			if res != nil {
				details["job_id"] = res.JobID
			}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.own", TargetType: "product", TargetID: in.Body.Product, Result: audit.ResultFailure, Error: err.Error(), Details: details})
				return nil, s.ownErr(err)
			}
			details["token_prefix"] = res.Ownership.TokenPrefix
			s.auditWrite(ctx, audit.Entry{Action: "cluster.own", TargetType: "product", TargetID: in.Body.Product, Result: audit.ResultSuccess, Details: details})
			return &struct{ Body OwnResult }{Body: OwnResult{Status: "owned", JobID: res.JobID, Ownership: res.Ownership, TokenInUse: res.TokenInUse, RecordError: res.RecordError}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getNetworkReconcile", Method: http.MethodGet, Path: "/cluster/network-reconcile",
		Summary: "How EasyManager is tracking the core's UE pools into the pool-routing products",
		Description: "EasyManager treats the packet core's data networks (DNNs) as the single source of truth for the UE address pools and keeps every " +
			"owned pool-routing product (EasyDNS, EasyIMS) accepting and routing to all of them. This reports, per product, the pools EasyManager " +
			"expects, how that product tracks them (routes: ue_pool routes, EasyIMS; accept: a custom import accept list, EasyDNS), what the last " +
			"reconcile added, and any error. The reconcile is additive and runs every poll (it acts when the pools change or a product drifts); it " +
			"never removes an operator's own entries.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct {
			Body struct {
				Products []fleet.NetReconcileState `json:"products"`
			}
		}, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			out := &struct {
				Body struct {
					Products []fleet.NetReconcileState `json:"products"`
				}
			}{}
			out.Body.Products = s.d.Fleet.NetReconcileStates()
			if out.Body.Products == nil {
				out.Body.Products = []fleet.NetReconcileState{}
			}
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "transferDNS", Method: http.MethodPost, Path: "/cluster/own/dns/transfer",
		Summary: "Ask the core for EasyDNS's transfer code, so EasyManager can own EasyDNS itself",
		Description: "EasyManager owns every subsystem directly; the core owns EasyDNS until this is done. Needs the core owned. EasyManager calls the core's " +
			"POST /api/v1/owner/dns/transfer with the core's owner token; the core asks EasyDNS (with the owner token it holds) for a one-use code valid one hour. " +
			"The code stays in EasyManager's memory and is never returned: this returns the certificate fingerprint the EasyDNS node presents, its address and " +
			"when the code expires. Check the fingerprint against the node, then claim with POST /cluster/own (product dns, no code, that fingerprint): EasyManager " +
			"pins it, claims EasyDNS directly, and EasyDNS makes EasyManager the owner and the core a delegate (the DNS plan, the appliances and telecom DNS). " +
			"If EasyDNS has no owner, make a local owner code on it instead and skip this. 409 cluster.owned when EasyManager owns EasyDNS already. Audited as cluster.own_dns_transfer.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.DNSTransfer }, error) {
			if _, err := require(ctx, auth.PermClusterWrite); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			t, err := s.d.Fleet.TransferDNS(ctx)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.own_dns_transfer", TargetType: "product", TargetID: "dns", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.ownErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "cluster.own_dns_transfer", TargetType: "product", TargetID: "dns", Result: audit.ResultSuccess,
				Details: map[string]any{"node": t.Node, "fingerprint": t.Fingerprint, "expires_at": t.ExpiresAt}})
			return &struct{ Body fleet.DNSTransfer }{Body: *t}, nil
		})

	s.registerPreseeds(tags, unavailable)

	huma.Register(s.api, huma.Operation{OperationID: "rotateOwnerToken", Method: http.MethodPost, Path: "/cluster/own/{product}/rotate",
		Summary: "Rotate the owner token: the product issues a new one and EasyManager stores and uses it",
		Description: "Calls the product's POST /api/v1/owner/rotate with the current owner token. The old token stops working on the product's side " +
			"(the product may keep it for a short grace period). Audited as cluster.own_rotate.",
		Tags: tags},
		func(ctx context.Context, in *OwnProduct) (*struct{ Body fleet.Ownership }, error) {
			if _, err := require(ctx, auth.PermClusterWrite); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			o, err := s.d.Fleet.Rotate(ctx, in.Product)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.own_rotate", TargetType: "product", TargetID: in.Product, Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.ownErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "cluster.own_rotate", TargetType: "product", TargetID: in.Product, Result: audit.ResultSuccess, Details: map[string]any{"token_prefix": o.TokenPrefix}})
			return &struct{ Body fleet.Ownership }{Body: *o}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "releaseProduct", Method: http.MethodDelete, Path: "/cluster/own/{product}",
		Summary: "Release: EasyManager forgets the owner token (the product is released on the product)",
		Description: "EasyManager deletes the owner token. Release is a local-admin action on the product (Administration > Owner > Release); " +
			"EasyManager also asks the product to release itself, in case it allows the owner to, and the answer says which it was. The product's " +
			"configuration is not touched. After releasing the core, forget the cluster and adopt it again with a read-only token to read it. " +
			"Audited as cluster.own_release.",
		Tags: tags},
		func(ctx context.Context, in *OwnProduct) (*struct{ Body ReleaseResult }, error) {
			if _, err := require(ctx, auth.PermClusterWrite); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			r, err := s.d.Fleet.Release(ctx, in.Product)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.own_release", TargetType: "product", TargetID: in.Product, Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.ownErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "cluster.own_release", TargetType: "product", TargetID: in.Product, Result: audit.ResultSuccess, Details: map[string]any{"on_node": r.OnNode}})
			return &struct{ Body ReleaseResult }{Body: ReleaseResult{Product: r.Product, OnNode: r.OnNode, Note: r.Note}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "openProduct", Method: http.MethodPost, Path: "/cluster/open",
		Summary: "The URL that opens a product's web UI as the signed-in user (one-time SSO), or its plain address",
		Description: "Any signed-in user. For a product EasyManager owns it calls the product's POST /api/v1/owner/sso with the signed-in user's name " +
			"and role (admin, operator or viewer map to the same role there; anything else is viewer) and the path to land on, and returns the " +
			"one-time URL: it signs the user in once, for about a minute, and the product audits the session as '<user> via EasyManager'. " +
			"Without ownership (and for the ePDG and EasyDNS) it returns the product's plain address with sso false. Audited as cluster.open.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body OpenRequest }) (*struct{ Body OpenResult }, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			name := p.DisplayName
			if name == "" {
				name = p.Username
			}
			r, err := s.d.Fleet.Open(ctx, fleet.OpenRequest{Product: in.Body.Product, Node: in.Body.Node, ReturnTo: in.Body.ReturnTo,
				User: p.Username, DisplayName: name, Roles: p.Roles})
			details := map[string]any{"product": in.Body.Product, "node": in.Body.Node}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.open", TargetType: "product", TargetID: in.Body.Product, Result: audit.ResultFailure, Error: err.Error(), Details: details})
				return nil, s.ownErr(err)
			}
			details["sso"] = r.SSO
			s.auditWrite(ctx, audit.Entry{Action: "cluster.open", TargetType: "product", TargetID: in.Body.Product, Result: audit.ResultSuccess, Details: details})
			return &struct{ Body OpenResult }{Body: OpenResult{URL: r.URL, SSO: r.SSO, Product: r.Product, Node: r.Node, Note: r.Note}}, nil
		})
}

// PreseedRequest asks for the owner preseed of a node about to be created.
type PreseedRequest struct {
	Product string `json:"product" enum:"core,ims,dns,epdg,agw" doc:"The product of the node to be created (agw: a Wi-Fi gateway node, EasyAGW; its kit takes the preseed with install.sh --owner-preseed FILE)"`
	Node    string `json:"node,omitempty" required:"false" enum:",a,b" doc:"The ePDG or Wi-Fi gateway node (a or b); only for products epdg and agw"`
	Address string `json:"address" minLength:"1" maxLength:"255" example:"192.0.2.30" doc:"Where the node will serve its API: an IP address or host name, with a port (default 8443), or an https URL. EasyManager claims the node there"`
}

// PreseedMade is the owner preseed and what goes into the node's answer file.
type PreseedMade struct {
	Preseed fleet.Preseed     `json:"preseed" doc:"The pending claim"`
	Answers fleet.SeedAnswers `json:"answers" doc:"Put these two keys into the node's installer answer file (install.sh --answers FILE, written by cloud-init): the setup token hash and the owner preseed. They hold no secret: the secret and the setup token stay sealed in EasyManager"`
}

// PreseedList lists the pending claims at birth.
type PreseedList struct {
	Preseeds []fleet.Preseed `json:"preseeds"`
}

func (s *Server) registerPreseeds(tags []string, unavailable func() error) {
	huma.Register(s.api, huma.Operation{OperationID: "makePreseed", Method: http.MethodPost, Path: "/cluster/preseeds",
		Summary: "Make the owner preseed of a node about to be created (claim at birth)",
		Description: "EasyManager makes the one-time secret S for the node and keeps it sealed under its key; the answer carries only a verifier of S, " +
			"the addresses the claim must come from (EasyManager's own), the manager's name and an expiry of two hours, plus the hash of a setup token " +
			"EasyManager keeps. The node installs with them (answer file keys setup_token_sha256 and owner_preseed), turns the preseed into its owner offer " +
			"on its first start and shreds it. EasyManager then claims it (POST /cluster/own with via preseed, or by itself within seconds once the node answers). " +
			"A pending preseed of the same node is replaced. 409 cluster.owned when EasyManager owns the product already. Audited as cluster.preseed_make.",
		DefaultStatus: http.StatusCreated, Tags: tags},
		func(ctx context.Context, in *struct{ Body PreseedRequest }) (*struct{ Body PreseedMade }, error) {
			p, err := require(ctx, auth.PermClusterWrite)
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			seed, err := s.d.Fleet.MakePreseed(ctx, fleet.PreseedRequest{Product: in.Body.Product, Node: in.Body.Node, Address: in.Body.Address, CreatedBy: p.UserID})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.preseed_make", TargetType: "product", TargetID: in.Body.Product, Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.ownErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "cluster.preseed_make", TargetType: "product", TargetID: seed.Preseed.Product, Result: audit.ResultSuccess,
				Details: map[string]any{"url": seed.Preseed.URL, "not_after": seed.Preseed.NotAfter}})
			return &struct{ Body PreseedMade }{Body: PreseedMade{Preseed: seed.Preseed, Answers: seed.Answers}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listPreseeds", Method: http.MethodGet, Path: "/cluster/preseeds",
		Summary:     "The pending owner preseeds (claims at birth)",
		Description: "Never a secret. last_error says why the last claim attempt failed; a node that has not come up yet is not an error.",
		Tags:        tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body PreseedList }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			l, err := s.d.Fleet.Preseeds(ctx)
			if err != nil {
				return nil, s.ownErr(err)
			}
			return &struct{ Body PreseedList }{Body: PreseedList{Preseeds: l}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "dropPreseed", Method: http.MethodDelete, Path: "/cluster/preseeds/{product}",
		Summary:       "Forget a pending owner preseed and its setup token",
		Description:   "EasyManager deletes the secret and the setup token it kept; a node still carrying the preseed can no longer be claimed with it. 404 cluster.no_preseed when none is pending. Audited as cluster.preseed_drop.",
		DefaultStatus: http.StatusNoContent, Tags: tags},
		func(ctx context.Context, in *OwnProduct) (*struct{}, error) {
			if _, err := require(ctx, auth.PermClusterWrite); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			product, node := in.Product, ""
			if fleet.IsEpdgKey(product) {
				product, node = "epdg", strings.TrimPrefix(in.Product, "epdg-")
			}
			if fleet.IsAgwKey(product) {
				product, node = "agw", strings.TrimPrefix(in.Product, "agw-")
			}
			if err := s.d.Fleet.DropPreseed(ctx, product, node); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.preseed_drop", TargetType: "product", TargetID: in.Product, Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.ownErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "cluster.preseed_drop", TargetType: "product", TargetID: in.Product, Result: audit.ResultSuccess})
			return nil, nil
		})
}
