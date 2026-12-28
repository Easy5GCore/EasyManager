package api

// Load balancing of the ePDG pair (contract section 10): the weights and the hand-back, move and call-detection limits as
// the kit's site keys on both nodes, applied live. Reads need cluster.read, a save cluster.control; a save is audited as
// epdg.balance.save.

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

func (s *Server) registerEpdgBalance() {
	tags := []string{"cluster"}

	huma.Register(s.api, huma.Operation{OperationID: "getEpdgBalance", Method: http.MethodGet, Path: "/epdg/balance",
		Summary: "The ePDG pair's load-balancing settings",
		Description: "Read from both nodes' site settings (weights, hand-back, hold-down, move limit, call detection, per-bucket preferred overrides). " +
			"supported is false unless the pair runs dual-active. in_sync is false when the two nodes' values differ (differs names the keys). " +
			"A call runs on the node that holds the phone's tunnel and the tunnel lands on the node that holds the SWu address the phone connected to: " +
			"the weights act when phones attach, never on a call in progress.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.BalanceView }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
			}
			v, err := s.d.Fleet.ReadBalance(ctx)
			if err != nil {
				return nil, s.epdgBucketErr(err)
			}
			return &struct{ Body fleet.BalanceView }{Body: *v}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putEpdgBalance", Method: http.MethodPut, Path: "/epdg/balance",
		Summary: "Save the ePDG pair's load-balancing settings on both nodes and apply them live",
		Description: "Writes the kit site keys SWU_WEIGHT_A, SWU_WEIGHT_B, BUCKET_AUTO_HANDBACK, BUCKET_HOLD_DOWN, BUCKET_MAX_MOVES, CALL_QUIET_SEC, CALL_RTP_BPS " +
			"and SWU_PREFERRED on node A and then node B, each applied with restart [] (no drain, no restart). Needs the pair in dual-active mode (409) and both " +
			"nodes owned. Audited as epdg.balance.save.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body fleet.BalanceSettings }) (*struct{ Body fleet.BalanceView }, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
			}
			details := map[string]any{"weight_a": in.Body.WeightA, "weight_b": in.Body.WeightB, "auto_handback": in.Body.AutoHandback,
				"hold_down_min": in.Body.HoldDownMin, "max_moves_per_10m": in.Body.MaxMoves, "overrides": len(in.Body.Preferred), "by": p.UserID}
			v, err := s.d.Fleet.SaveBalance(ctx, in.Body)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "epdg.balance.save", TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultFailure, Error: err.Error(), Details: details})
				var ie *fleet.InputError
				switch {
				case errors.As(err, &ie):
					return nil, problem(http.StatusUnprocessableEntity, "cluster.invalid", ie.Msg)
				case errors.Is(err, fleet.ErrBalanceNotDual):
					return nil, problem(http.StatusConflict, "cluster.epdg_not_dual_active", err.Error())
				}
				return nil, s.epdgBucketErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "epdg.balance.save", TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultSuccess, Details: details})
			return &struct{ Body fleet.BalanceView }{Body: *v}, nil
		})
}
