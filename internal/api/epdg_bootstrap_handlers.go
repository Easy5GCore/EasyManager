package api

// The ePDG pair bootstrap: two claimed single ePDG nodes become an HA pair, entirely through their management APIs, as
// one EasyManager job (see fleet/epdgbootstrap.go). The High Availability page reads GET /cluster/pairs/epdg/bootstrap
// and starts POST /cluster/pairs/epdg/bootstrap; the job's progress is the websocket topic job:<id>.

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// EpdgBootstrapNodeBody is what one node needs besides its own single-node settings.
type EpdgBootstrapNodeBody struct {
	Loopback    string `json:"loopback" format:"ipv4" doc:"The node's own /32, announced into OSPF as the source of the routes it learns (NODE_LOOPBACK)"`
	LinkIP      string `json:"link_ip" format:"ipv4" doc:"The node's address on the pair link ha0, a /32 of its own that is never announced (LINK_IP)"`
	UpstreamRID string `json:"upstream_rid" format:"ipv4" doc:"The OSPF router ID of the upstream router the controller's OSPF walk must reach (UPSTREAM_RID)"`
	WGPort      int    `json:"wg_port,omitempty" minimum:"0" maximum:"65535" doc:"The UDP port of the WireGuard pair link (WG_PORT); 0 or left out: the kit's 51820"`
}

// EpdgBootstrapBody asks for the pair.
type EpdgBootstrapBody struct {
	A       EpdgBootstrapNodeBody `json:"a" doc:"Node A: the node that becomes the first active node"`
	B       EpdgBootstrapNodeBody `json:"b" doc:"Node B: the standby"`
	NoCore  bool                  `json:"no_core,omitempty" doc:"Leave the switchover key out of the core (give it later)"`
	Confirm bool                  `json:"confirm" doc:"Must be true: the single-node stacks stop on both nodes, and the ePDG serves nothing until the pair starts"`
}

// EpdgBootstrapStarted is the job.
type EpdgBootstrapStarted struct {
	JobID uint64 `json:"job_id" doc:"The job to follow: GET /jobs/{id}, or the websocket topic job:<id>"`
}

func (s *Server) registerEpdgBootstrap() {
	tags := []string{"cluster"}
	huma.Register(s.api, huma.Operation{OperationID: "getEpdgBootstrap", Method: http.MethodGet, Path: "/cluster/pairs/epdg/bootstrap",
		Summary: "Whether two single ePDG nodes can be paired, and what they are",
		Description: "Each owned ePDG node's name, management and transit address, loopback and whether it is part of a pair already, " +
			"and the running bootstrap job if any. can says whether POST can be sent now; why says what is missing.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.EpdgBootstrapView }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
			}
			return &struct{ Body fleet.EpdgBootstrapView }{Body: *s.d.Fleet.EpdgBootstrapView(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "bootstrapEpdgPair", Method: http.MethodPost, Path: "/cluster/pairs/epdg/bootstrap", DefaultStatus: http.StatusAccepted,
		Summary: "Pair two single ePDG nodes through their management APIs, as one job",
		Description: "Needs both ePDG nodes owned (each claimed as a single node: A and B) with the same stack settings. The job follows the EasyCore-ePDG " +
			"kit's documented pairing order: the HA controller is built on both nodes; node A makes the pair key and gives it to node B age-encrypted to a " +
			"one-use recipient B made (EasyManager carries ciphertext only); each site file gets its pair settings; the single-node stack is stopped; " +
			"network.sh, install.sh --ha and pair.sh render run (apply, then confirm); pair.sh init; the HA check; easycore-ha is enabled and started on A, " +
			"then B; B becomes a standby that can take over. Last, the pair's switchover key goes to the core (PUT /ha/cluster/epdg/switchover-key), so the " +
			"core's diagrams can still Make Active the ePDG (no_core leaves that out). The ePDG serves nothing from the step that stops the single-node " +
			"stack until the pair starts: confirm must be true. The first failed step stops the job and says why; starting again picks up where the nodes are. " +
			"One bootstrap runs at a time (409). Audited as epdg.bootstrap.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body EpdgBootstrapBody }) (*struct{ Body EpdgBootstrapStarted }, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
			}
			if !in.Body.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "cluster.epdg_bootstrap_confirm", "confirm must be true: the single-node stacks stop on both nodes, and the ePDG serves nothing until the pair starts")
			}
			details := map[string]any{"no_core": in.Body.NoCore}
			id, err := s.d.Fleet.StartEpdgBootstrap(ctx, fleet.EpdgBootstrapRequest{
				A:      fleet.EpdgBootstrapNode{Loopback: in.Body.A.Loopback, LinkIP: in.Body.A.LinkIP, UpstreamRID: in.Body.A.UpstreamRID, WGPort: in.Body.A.WGPort},
				B:      fleet.EpdgBootstrapNode{Loopback: in.Body.B.Loopback, LinkIP: in.Body.B.LinkIP, UpstreamRID: in.Body.B.UpstreamRID, WGPort: in.Body.B.WGPort},
				NoCore: in.Body.NoCore, By: p.UserID})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "epdg.bootstrap", TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultFailure, Error: err.Error(), Details: details})
				if errors.Is(err, fleet.ErrBootstrapRunning) {
					return nil, problem(http.StatusConflict, "cluster.epdg_bootstrap_running", err.Error())
				}
				return nil, s.clusterErr(err)
			}
			details["job_id"] = id
			s.auditWrite(ctx, audit.Entry{Action: "epdg.bootstrap", TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultSuccess, Details: details})
			return &struct{ Body EpdgBootstrapStarted }{Body: EpdgBootstrapStarted{JobID: id}}, nil
		})
}
