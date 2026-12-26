package api

// The ePDG pair upgrade: one EasyManager job that follows the kit's documented order (see fleet/epdgupgrade.go).
// The Upgrade page reads GET /epdg/upgrade (both nodes' kit commits, the newest commit of the kit's main branch,
// the connected clients) and starts POST /epdg/upgrade; the job's progress is the websocket topic job:<id>.

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// EpdgUpgradeBody asks for the pair upgrade.
type EpdgUpgradeBody struct {
	Ref            string `json:"ref" minLength:"1" maxLength:"128" doc:"The tag, branch or commit of github.com/Easy5GCore/EasyCore-ePDG the nodes fetch (the nodes fetch only from that repository)"`
	ExpectedCommit string `json:"expected_commit" pattern:"^[0-9a-f]{40}$" doc:"The full commit the ref must resolve to; each node refuses when it resolves elsewhere. The version view's latest is the newest commit of main"`
	Confirm        bool   `json:"confirm" doc:"Must be true: the switchover drops the Wi-Fi Calling tunnels, which reconnect (a single node: Wi-Fi Calling is down during the upgrade)"`
}

// EpdgUpgradeStarted is the job.
type EpdgUpgradeStarted struct {
	JobID uint64 `json:"job_id" doc:"The job to follow: GET /jobs/{id}, or the websocket topic job:<id>"`
}

func (s *Server) registerEpdgUpgrade() {
	tags := []string{"cluster"}
	huma.Register(s.api, huma.Operation{OperationID: "getEpdgUpgrade", Method: http.MethodGet, Path: "/epdg/upgrade",
		Summary: "The ePDG pair's kit versions and the newest commit to upgrade to",
		Description: "Each owned node's role and kit commit, the newest commit of main on github.com/Easy5GCore/EasyCore-ePDG (cached for a minute; " +
			"latest_error says when GitHub cannot be reached), the clients connected to the active node, and the running upgrade job if any.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.EpdgUpgradeView }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
			}
			return &struct{ Body fleet.EpdgUpgradeView }{Body: *s.d.Fleet.EpdgUpgradeView(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "upgradeEpdgPair", Method: http.MethodPost, Path: "/epdg/upgrade", DefaultStatus: http.StatusAccepted,
		Summary: "Upgrade the whole ePDG pair in the kit's order, as one job",
		Description: "Needs both nodes owned. Steps: check both nodes and the commit; upgrade the active node (its install builds the image, nothing " +
			"restarts); wait for the standby to receive the files and the image; check the pair; Make Active on the standby; check the new active node; " +
			"wait for the clients to reconnect; upgrade the other node; final checks. The first failed step stops the job and says why; before the " +
			"switchover the old active node keeps serving, and the second node is never touched while the new active node is unhealthy. The switchover " +
			"drops the Wi-Fi Calling tunnels, which reconnect: confirm must be true. A single ePDG node (one node by design) is upgraded in place: " +
			"the node is upgraded, the job waits for the node API's self-restart and the commit, runs the health checks and waits for the clients to reconnect; " +
			"Wi-Fi Calling is down during it (the view's single is true), and confirm must be true all the same. One upgrade runs at a time (409). Audited as epdg.upgrade.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body EpdgUpgradeBody }) (*struct{ Body EpdgUpgradeStarted }, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
			}
			details := map[string]any{"ref": in.Body.Ref, "commit": in.Body.ExpectedCommit}
			if !in.Body.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "cluster.epdg_upgrade_confirm", "confirm must be true: the switchover drops the Wi-Fi Calling tunnels, which reconnect")
			}
			id, err := s.d.Fleet.StartEpdgUpgrade(ctx, fleet.EpdgUpgradeRequest{Ref: in.Body.Ref, Commit: in.Body.ExpectedCommit, By: p.UserID})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "epdg.upgrade", TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultFailure, Error: err.Error(), Details: details})
				if errors.Is(err, fleet.ErrUpgradeRunning) {
					return nil, problem(http.StatusConflict, "cluster.epdg_upgrade_running", err.Error())
				}
				return nil, s.clusterErr(err)
			}
			details["job_id"] = id
			s.auditWrite(ctx, audit.Entry{Action: "epdg.upgrade", TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultSuccess, Details: details})
			return &struct{ Body EpdgUpgradeStarted }{Body: EpdgUpgradeStarted{JobID: id}}, nil
		})
}
