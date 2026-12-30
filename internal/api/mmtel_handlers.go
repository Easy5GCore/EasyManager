package api

// The MMTel Server component of the IMS nodes: GET /ims/mmtel reads both nodes' component state and the repository's
// tags, POST /ims/mmtel/upgrade and /ims/mmtel/rollback start one EasyManager job (see fleet/mmtel.go). The job's
// progress is GET /jobs/{id} or the websocket topic job:<id>.

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// MMTelUpgradeBody asks for the upgrade of the MMTel Server on the IMS nodes.
type MMTelUpgradeBody struct {
	Ref            string `json:"ref" minLength:"1" maxLength:"128" example:"v0.1.1" doc:"The tag of github.com/Easy5GCore/EasyCore-MMTel the IMS nodes build. It must be listed as compatible in the view's tags"`
	ExpectedCommit string `json:"expected_commit" pattern:"^[0-9a-f]{40}$" doc:"The full commit the tag must resolve to; the nodes refuse when it resolves elsewhere"`
	Confirm        bool   `json:"confirm" doc:"Must be true: the daemon restarts on each node (about a second; calls in progress are not touched)"`
}

// MMTelRollbackBody asks for the rollback.
type MMTelRollbackBody struct {
	Confirm bool `json:"confirm" doc:"Must be true: each node goes back to the build it had before its last upgrade"`
}

// MMTelStarted is the job.
type MMTelStarted struct {
	JobID uint64 `json:"job_id" doc:"The job to follow: GET /jobs/{id}, or the websocket topic job:<id>"`
}

func (s *Server) registerMMTel() {
	tags := []string{"cluster"}
	huma.Register(s.api, huma.Operation{OperationID: "getImsMMTel", Method: http.MethodGet, Path: "/ims/mmtel",
		Summary: "The MMTel Server on both IMS nodes and the tags that can be installed",
		Description: "Each IMS node's installed, previous, pinned and running build and the service state (the node's GET /system/mmtel), its role, and the tags of " +
			"github.com/Easy5GCore/EasyCore-MMTel as the active node lists them (cached for a minute; tags_error says when they cannot be listed). " +
			"running_job is the EasyManager job that is running, if any.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.MMTelView }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
			}
			return &struct{ Body fleet.MMTelView }{Body: *s.d.Fleet.MMTelView(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "upgradeImsMMTel", Method: http.MethodPost, Path: "/ims/mmtel/upgrade", DefaultStatus: http.StatusAccepted,
		Summary: "Upgrade the MMTel Server on the IMS nodes, standby first, as one job",
		Description: "Steps: check every node and that the tag is compatible and resolves to expected_commit; upgrade the standby node and check that its daemon runs the commit; " +
			"the same on the active node, in place (no Make Active: an MMTel restart takes about a second and does not touch calls in progress); final checks. " +
			"A failed standby step stops the job and the active node is not touched. A single IMS node is just that node. One job runs at a time (409). Audited as ims.mmtel.upgrade.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body MMTelUpgradeBody }) (*struct{ Body MMTelStarted }, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
			}
			details := map[string]any{"ref": in.Body.Ref, "commit": in.Body.ExpectedCommit}
			if !in.Body.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "cluster.mmtel_confirm", "confirm must be true: the MMTel daemon restarts on each IMS node")
			}
			return s.startMMTel(ctx, "ims.mmtel.upgrade", details, fleet.MMTelRequest{Ref: in.Body.Ref, Commit: in.Body.ExpectedCommit, By: p.UserID})
		})

	huma.Register(s.api, huma.Operation{OperationID: "rollbackImsMMTel", Method: http.MethodPost, Path: "/ims/mmtel/rollback", DefaultStatus: http.StatusAccepted,
		Summary: "Put the previous MMTel Server build back on the IMS nodes, standby first, as one job",
		Description: "The same order as the upgrade with each node's own rollback; afterwards each daemon must run the commit its node listed as previous. " +
			"A node without a previous build refuses the job before anything changes. One job runs at a time (409). Audited as ims.mmtel.rollback.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body MMTelRollbackBody }) (*struct{ Body MMTelStarted }, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
			}
			if !in.Body.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "cluster.mmtel_confirm", "confirm must be true: the MMTel daemon restarts on each IMS node")
			}
			return s.startMMTel(ctx, "ims.mmtel.rollback", map[string]any{}, fleet.MMTelRequest{Rollback: true, By: p.UserID})
		})
}

func (s *Server) startMMTel(ctx context.Context, action string, details map[string]any, req fleet.MMTelRequest) (*struct{ Body MMTelStarted }, error) {
	id, err := s.d.Fleet.StartMMTel(ctx, req)
	if err != nil {
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "ims-pair", TargetID: "ims", Result: audit.ResultFailure, Error: err.Error(), Details: details})
		if errors.Is(err, fleet.ErrMMTelRunning) {
			return nil, problem(http.StatusConflict, "cluster.mmtel_running", err.Error())
		}
		return nil, s.clusterErr(err)
	}
	details["job_id"] = id
	s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "ims-pair", TargetID: "ims", Result: audit.ResultSuccess, Details: details})
	return &struct{ Body MMTelStarted }{Body: MMTelStarted{JobID: id}}, nil
}
