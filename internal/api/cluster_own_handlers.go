package api

// Ownership of the cluster's products (internal/fleet/owner.go): claim the
// packet core and EasyIMS with the owner codes they show, rotate or forget
// the owner token, and open a product's web UI through a one-time SSO URL.

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// OwnRequest takes ownership of a product with its owner code.
type OwnRequest struct {
	Product string `json:"product" enum:"core,ims,epdg" doc:"The product to own: core (EasyOpen5GS, covers the core pair; EasyDNS stays owned by the core), ims (EasyIMS, covers the IMS pair) or epdg (EasyCore-ePDG: each node of the pair is claimed with its own code, so send the node)"`
	Node    string `json:"node,omitempty" required:"false" enum:",a,b" doc:"The ePDG node the code belongs to (a or b); only for product epdg"`
	Code    string `json:"code" minLength:"16" maxLength:"512" writeOnly:"true" doc:"The product's owner code (eo5gs-owner1:... or eims-owner1:...), shown on its Administration > Owner page (the ePDG: run easycore-epdg-api owner-code as root on the node; eepdg-owner1:...). It names the node's address and certificate fingerprint, so EasyManager connects pinned to it; it works once and expires"`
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
	Product string `path:"product" enum:"core,ims,epdg-a,epdg-b" doc:"core, ims, or an ePDG node (epdg-a, epdg-b): each ePDG node holds its own owner token"`
}

// ReleaseResult is the answer to Release.
type ReleaseResult struct {
	Product string `json:"product" enum:"core,ims,epdg-a,epdg-b"`
	OnNode  bool   `json:"on_node" doc:"The product also accepted an owner-initiated release and is standalone again. False: release is a local-admin action, press Release on the product's Administration > Owner page"`
	Note    string `json:"note" doc:"What to do next, in words"`
}

// OpenRequest opens a product's web UI.
type OpenRequest struct {
	Product  string `json:"product" enum:"core,ims,epdg,dns" doc:"The pair to open"`
	Node     string `json:"node,omitempty" required:"false" enum:",a,b" doc:"The node to open (default: the pair's active node)"`
	ReturnTo string `json:"return_to,omitempty" required:"false" maxLength:"512" example:"/system" doc:"A path on the product to land on (default /)"`
}

// OpenResult is the URL to open in a new tab.
type OpenResult struct {
	URL     string `json:"url" doc:"Open this in a new tab"`
	SSO     bool   `json:"sso" doc:"True: a one-time sign-in URL as the signed-in EasyManager user, valid once for about a minute. False: the product's plain address (EasyManager does not own it): its own sign-in page opens"`
	Product string `json:"product" enum:"core,ims,epdg,dns"`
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
	case errors.Is(err, fleet.ErrOwned):
		return problem(http.StatusConflict, "cluster.owned", err.Error())
	case errors.Is(err, fleet.ErrNotOwned):
		return problem(http.StatusNotFound, "cluster.not_owned", err.Error())
	case errors.Is(err, fleet.ErrEpdgNodeNotOwned):
		return problem(http.StatusConflict, "cluster.epdg_not_owned", err.Error())
	}
	return s.clusterErr(err)
}

func (s *Server) registerClusterOwn() {
	tags := []string{"cluster"}
	unavailable := func() error { return huma.Error503ServiceUnavailable("the cluster service is not running") }

	huma.Register(s.api, huma.Operation{OperationID: "ownProduct", Method: http.MethodPost, Path: "/cluster/own",
		Summary: "Take ownership of the packet core or EasyIMS with its owner code",
		Description: "Needs the cluster adopted first. The owner code (from the product's Administration > Owner page) carries the node's address and " +
			"certificate fingerprint: EasyManager connects pinned to it and runs the claim (ownerclaim: two round trips, the token comes back sealed). " +
			"It stores the owner token encrypted and never logs it, sends its record to the product (PUT /api/v1/owner: name, version, web URL, " +
			"its API URL with its certificate pin, caller addresses), and from then on uses the owner token for that product. For the core it " +
			"also deletes the adoption token once the owner token reads the cluster. A claim is not undone when a later step fails: " +
			"the response then carries record_error and the poller sends the record again. Runs as the job cluster.own.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body OwnRequest }) (*struct{ Body OwnResult }, error) {
			p, err := require(ctx, auth.PermClusterWrite)
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			res, err := s.d.Fleet.Own(ctx, fleet.OwnRequest{Product: in.Body.Product, Node: in.Body.Node, Code: in.Body.Code, CreatedBy: p.UserID})
			details := map[string]any{"product": in.Body.Product, "node": in.Body.Node}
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
