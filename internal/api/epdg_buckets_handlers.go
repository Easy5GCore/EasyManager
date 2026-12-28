package api

// The ePDG pair in dual-active mode: its SWu address buckets and the mode switch. The state is the kit's
// GET /api/v1/buckets read through EasyManager (the same JSON the websocket topic status:epdg-buckets carries); every
// action is one call to the kit's bucket API on the pair, audited as epdg.bucket.<action> (the generic ePDG proxy
// audits only the path). Reads need cluster.read, every action cluster.control, like the other ePDG actions. A pair that
// is not in dual-active mode refuses the bucket actions (409), so an active-standby ePDG behaves exactly as before.

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// ForceWord is what the operator types to confirm a forced action (a forced move drops the calls on the bucket).
const ForceWord = "FORCE"

// EpdgBucketBody is a bucket action's body (the fields an action does not use are ignored).
type EpdgBucketBody struct {
	Address     string `json:"address,omitempty" required:"false" example:"192.0.2.40" doc:"Move: the bucket's SWu address"`
	To          string `json:"to,omitempty" required:"false" enum:",a,b" doc:"Move: the node that takes the bucket"`
	Node        string `json:"node,omitempty" required:"false" enum:",a,b,both" doc:"Drain and Undrain: the node (a or b); Restart: a, b or both"`
	Force       bool   `json:"force,omitempty" required:"false" doc:"Move or drain although calls are active: they are dropped. Needs confirm_text"`
	ConfirmText string `json:"confirm_text,omitempty" required:"false" example:"FORCE" doc:"Must be FORCE when force is true"`
}

// EpdgBucketAnswer is the kit's answer to an action.
type EpdgBucketAnswer struct {
	Accepted     bool     `json:"accepted" doc:"The kit accepted the action"`
	Reason       string   `json:"reason,omitempty" required:"false" doc:"Why not, when it did not"`
	Moved        []string `json:"moved" doc:"The bucket addresses that moved"`
	SkippedCalls []string `json:"skipped_calls" doc:"Bucket addresses left where they are because calls are active on them (use Force to move them)"`
	Node         string   `json:"node,omitempty" required:"false" doc:"The node that took the command"`
	KitJob       string   `json:"kit_job,omitempty" required:"false" doc:"Restart only: the kit's job on that node (a drained restart takes minutes); follow it at /epdg/<node>/jobs/<id>"`
}

// EpdgModeBody asks for a mode switch.
type EpdgModeBody struct {
	Mode                 string `json:"mode" enum:"dual-active,active-standby" doc:"The mode to switch the pair to"`
	Confirm              bool   `json:"confirm" doc:"Must be true: the control switchover drops the Wi-Fi Calling tunnels once, which reconnect"`
	NoCore               bool   `json:"no_core,omitempty" required:"false" doc:"Leave the packet core's plan (ims.epdg_swu) alone: DNS is changed by hand"`
	AcknowledgeCoreRisks bool   `json:"acknowledge_core_risks,omitempty" required:"false" doc:"Accept the network risks the core lists for the plan change (normally none)"`
	DNSWaitSeconds       int    `json:"dns_wait_seconds,omitempty" required:"false" minimum:"0" maximum:"3600" doc:"Back to active-standby: how long to wait for DNS caches after DNS stops answering the extra addresses (default 300)"`
}

// EpdgModeStarted is the job.
type EpdgModeStarted struct {
	JobID uint64 `json:"job_id" doc:"The job to follow: GET /jobs/{id}, or the websocket topic job:<id>"`
}

func (s *Server) epdgBucketErr(err error) error {
	var ee *fleet.EpdgError
	switch {
	case errors.Is(err, fleet.ErrNotDualActive):
		return problem(http.StatusConflict, "cluster.epdg_not_dual_active", err.Error())
	case errors.Is(err, fleet.ErrModeRunning):
		return problem(http.StatusConflict, "cluster.epdg_mode_running", err.Error())
	case errors.Is(err, fleet.ErrUpgradeRunning):
		return problem(http.StatusConflict, "cluster.epdg_upgrade_running", err.Error())
	case errors.Is(err, fleet.ErrBootstrapRunning):
		return problem(http.StatusConflict, "cluster.epdg_bootstrap_running", err.Error())
	case errors.As(err, &ee):
		if ee.Status >= 500 {
			return problem(http.StatusBadGateway, "cluster.epdg", ee.Error())
		}
		return problem(http.StatusConflict, "cluster.epdg_node_refused", ee.Error())
	}
	return s.ownErr(err)
}

func (s *Server) registerEpdgBuckets() {
	tags := []string{"cluster"}
	unavailable := func() error { return huma.Error503ServiceUnavailable("the cluster service is not running") }

	huma.Register(s.api, huma.Operation{OperationID: "getEpdgBuckets", Method: http.MethodGet, Path: "/epdg/buckets",
		Summary: "The ePDG pair's mode and SWu address buckets",
		Description: "Read from the nodes' kit (either node answers). supported is false for a kit without buckets; epdg.mode is then active-standby " +
			"and nothing else is set. In dual-active mode epdg carries both nodes' serving state and every bucket (address, preferred node, holder, " +
			"state, sessions, calls, last move). The same JSON is pushed on the websocket topic status:epdg-buckets (2 s while subscribed).",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.EpdgBucketsLive }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			v, err := s.epdgReader().Produce(ctx, "buckets")
			if err != nil {
				return nil, s.epdgBucketErr(err)
			}
			return &struct{ Body fleet.EpdgBucketsLive }{Body: v.(fleet.EpdgBucketsLive)}, nil
		})

	type bucketIn = struct{ Body EpdgBucketBody }
	type bucketOut = struct{ Body EpdgBucketAnswer }
	// Each operation names its OperationID and checks its permission itself (the permission scan reads the source).
	huma.Register(s.api, huma.Operation{OperationID: "moveEpdgBucket", Method: http.MethodPost, Path: "/epdg/buckets/move", Tags: tags,
		Summary: "Move one SWu address bucket to the other node",
		Description: "Call-free by default: a bucket with an active call (or one that shares a subscriber with a call) stays where it is and is listed in skipped_calls. " +
			"force moves it anyway and drops the calls: confirm_text must be FORCE. Needs dual-active mode (409 otherwise). Audited as epdg.bucket.move."},
		func(ctx context.Context, in *bucketIn) (*bucketOut, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			return s.runBucketAction(ctx, p, fleet.BucketMove, in.Body)
		})
	huma.Register(s.api, huma.Operation{OperationID: "drainEpdgNode", Method: http.MethodPost, Path: "/epdg/buckets/drain", Tags: tags,
		Summary:     "Drain a node: every bucket moves to the other node",
		Description: "The node stays serving but takes no bucket until it is undrained. Call-free unless force (with confirm_text FORCE). Audited as epdg.bucket.drain."},
		func(ctx context.Context, in *bucketIn) (*bucketOut, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			return s.runBucketAction(ctx, p, fleet.BucketDrain, in.Body)
		})
	huma.Register(s.api, huma.Operation{OperationID: "undrainEpdgNode", Method: http.MethodPost, Path: "/epdg/buckets/undrain", Tags: tags,
		Summary:     "Undrain a node: it may take buckets again",
		Description: "The pair hands its preferred buckets back after the hold-down time (or at once with Hand Back Now). Audited as epdg.bucket.undrain."},
		func(ctx context.Context, in *bucketIn) (*bucketOut, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			return s.runBucketAction(ctx, p, fleet.BucketUndrain, in.Body)
		})
	huma.Register(s.api, huma.Operation{OperationID: "handbackEpdgBuckets", Method: http.MethodPost, Path: "/epdg/buckets/handback", Tags: tags,
		Summary:     "Hand back now: every bucket goes to its preferred node",
		Description: "Call-free, ignoring the hold-down time. Audited as epdg.bucket.handback."},
		func(ctx context.Context, in *bucketIn) (*bucketOut, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			return s.runBucketAction(ctx, p, fleet.BucketHandback, in.Body)
		})
	huma.Register(s.api, huma.Operation{OperationID: "rebalanceEpdgBuckets", Method: http.MethodPost, Path: "/epdg/buckets/rebalance", Tags: tags,
		Summary:     "Rebalance now",
		Description: "Until the kit has load-aware balancing this is Hand Back Now. Audited as epdg.bucket.rebalance."},
		func(ctx context.Context, in *bucketIn) (*bucketOut, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			return s.runBucketAction(ctx, p, fleet.BucketRebalance, in.Body)
		})
	huma.Register(s.api, huma.Operation{OperationID: "restartEpdg", Method: http.MethodPost, Path: "/epdg/restart", Tags: tags,
		Summary: "Restart the ePDG (drained in dual-active mode)",
		Description: "In dual-active mode each node's buckets move to the other node first (call-free), the ePDG restarts, and the buckets come back; node is a, b or both (one after the other). " +
			"In active-standby mode the kit restarts it as it always did. Audited as epdg.bucket.restart."},
		func(ctx context.Context, in *bucketIn) (*bucketOut, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			return s.runBucketAction(ctx, p, fleet.BucketRestart, in.Body)
		})

	huma.Register(s.api, huma.Operation{OperationID: "getEpdgMode", Method: http.MethodGet, Path: "/epdg/mode",
		Summary: "The ePDG pair's mode and whether it can be switched now",
		Description: "Each node as the preflight reads it (a kit with buckets, its mode and control role, SWU_BUCKETS and EPDG_IP of its site settings, health) and, " +
			"for each direction, whether the switch can run now and why not.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.EpdgModeView }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			return &struct{ Body fleet.EpdgModeView }{Body: *s.d.Fleet.EpdgModeView(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "switchEpdgMode", Method: http.MethodPost, Path: "/epdg/mode", DefaultStatus: http.StatusAccepted,
		Summary: "Switch the ePDG pair between active-standby and dual-active mode, as one job",
		Description: "Needs both nodes owned, both on a kit with buckets, SWU_BUCKETS set the same on both, and a healthy pair. To dual-active: the control standby " +
			"renders dual-active; Make Active moves the control role to it (the tunnels reconnect once); the old control node renders dual-active; Hand Back Now; " +
			"the core plan gets ims.epdg_swu (through the core's preview and deploy with expect); final checks. Back to active-standby: the core plan loses " +
			"ims.epdg_swu, the job waits for DNS caches, drains the node that is not the control node, renders active-standby on it, makes it active and renders " +
			"active-standby on the other node. A failed step stops the job and the steps done are rolled back in reverse. One switch, upgrade or pairing runs at " +
			"a time (409). confirm must be true. Audited as epdg.mode.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body EpdgModeBody }) (*struct{ Body EpdgModeStarted }, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			b := in.Body
			details := map[string]any{"mode": b.Mode, "no_core": b.NoCore}
			if !b.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "cluster.epdg_mode_confirm", "confirm must be true: the control switchover drops the Wi-Fi Calling tunnels once, which reconnect")
			}
			id, err := s.d.Fleet.StartEpdgModeSwitch(ctx, fleet.EpdgModeRequest{Mode: b.Mode, NoCore: b.NoCore, AcknowledgeCoreRisks: b.AcknowledgeCoreRisks, DNSWaitSeconds: b.DNSWaitSeconds, By: p.UserID})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "epdg.mode", TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultFailure, Error: err.Error(), Details: details})
				return nil, s.epdgBucketErr(err)
			}
			details["job_id"] = id
			s.auditWrite(ctx, audit.Entry{Action: "epdg.mode", TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultSuccess, Details: details})
			return &struct{ Body EpdgModeStarted }{Body: EpdgModeStarted{JobID: id}}, nil
		})
}

// runBucketAction sends one action to the pair and audits it (the caller checked the permission).
func (s *Server) runBucketAction(ctx context.Context, p *auth.Principal, kind string, b EpdgBucketBody) (*struct{ Body EpdgBucketAnswer }, error) {
	if b.Force && b.ConfirmText != ForceWord {
		return nil, problem(http.StatusUnprocessableEntity, "cluster.epdg_force_confirm", "type "+ForceWord+" in confirm_text to force: the calls on the bucket are dropped")
	}
	if s.d.Fleet == nil {
		return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
	}
	act := fleet.BucketAction{Kind: kind, Address: b.Address, To: b.To, Node: b.Node, Force: b.Force}
	details := map[string]any{"action": kind, "address": b.Address, "to": b.To, "node": b.Node, "force": b.Force, "by": p.UserID}
	res, err := s.d.Fleet.BucketAction(ctx, act)
	if err != nil {
		s.auditWrite(ctx, audit.Entry{Action: "epdg.bucket." + kind, TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultFailure, Error: err.Error(), Details: details})
		var ie *fleet.InputError
		if errors.As(err, &ie) {
			return nil, problem(http.StatusUnprocessableEntity, "cluster.invalid", ie.Msg)
		}
		return nil, s.epdgBucketErr(err)
	}
	details["moved"], details["skipped_calls"], details["reason"] = len(res.Moved), len(res.SkippedCalls), res.Reason
	result := audit.ResultSuccess
	if !res.Accepted {
		result = audit.ResultFailure
	}
	s.auditWrite(ctx, audit.Entry{Action: "epdg.bucket." + kind, TargetType: "epdg-pair", TargetID: "epdg", Result: result, Details: details})
	return &struct{ Body EpdgBucketAnswer }{Body: EpdgBucketAnswer{Accepted: res.Accepted, Reason: res.Reason, Moved: res.Moved, SkippedCalls: res.SkippedCalls, Node: res.Node, KitJob: res.JobID}}, nil
}
