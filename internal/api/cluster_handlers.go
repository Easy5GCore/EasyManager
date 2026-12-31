package api

// The cluster EasyManager holds (internal/fleet): the stored model and its
// live view, the read-only adoption of an existing cluster through its
// packet core, and forgetting it. Only GET calls ever reach the core.

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// AdoptRequest is the adoption form: the core's address and API token, and
// in the second step the certificate fingerprint the user confirmed.
type AdoptRequest struct {
	CoreURL string `json:"core_url" minLength:"8" maxLength:"255" example:"https://192.0.2.10:8443" doc:"The packet core's web UI and API address: https://ADDRESS:8443 (a core node's management address)"`
	Token   string `json:"token" minLength:"1" maxLength:"512" writeOnly:"true" doc:"An API token of the core that may read its cluster view (ha.read; a service account with the automation-readonly role is enough). Stored encrypted, never shown again, never sent before the certificate is confirmed"`
	// Fingerprint is empty in the first step.
	Fingerprint string `json:"fingerprint,omitempty" required:"false" maxLength:"110" example:"3F:9A:...:C2" doc:"The core certificate's SHA-256 fingerprint the user confirmed (the first step's certificate.fingerprint). Without it nothing is sent to the core: EasyManager only makes a TLS handshake and answers status confirm with the certificate"`
	Name        string `json:"name,omitempty" required:"false" maxLength:"128" doc:"The cluster's name in EasyManager (default: the core pair's name)"`
}

// AdoptResult is either step's answer.
type AdoptResult struct {
	Status      string             `json:"status" enum:"confirm,adopted" doc:"confirm: compare certificate.fingerprint with the core's own (its System > Certificate page), then send the request again with it; adopted: the cluster is stored and read every few seconds"`
	CoreURL     string             `json:"core_url" doc:"The core's address as EasyManager uses it (https://host:port)"`
	Certificate *fleet.Certificate `json:"certificate,omitempty" required:"false" doc:"The certificate the core presented (status confirm)"`
	JobID       uint64             `json:"job_id,omitempty" required:"false" doc:"The adoption's job (status adopted)"`
	Pairs       int                `json:"pairs,omitempty" required:"false" doc:"Pairs set up in the cluster (status adopted)"`
	Nodes       int                `json:"nodes,omitempty" required:"false" doc:"Nodes listed (status adopted)"`
	Cluster     *fleet.View        `json:"cluster,omitempty" required:"false" doc:"The cluster as stored (status adopted)"`
}

// SwitchoverRequest asks a pair to make a node active.
type SwitchoverRequest struct {
	Pair string `json:"pair" enum:"core,ims,epdg,dns,agw" doc:"The pair to switch over: core (the packet core), ims (EasyIMS), epdg (the ePDG), dns (EasyDNS) or agw (the Wi-Fi gateway)"`
	Node string `json:"node" enum:"a,b" doc:"The node to make active: it must be the pair's standby, heard, eligible and caught up (the pair checks, and says why when it refuses)"`
}

// SwitchoverResult is the core's answer to a switchover.
type SwitchoverResult struct {
	Accepted bool   `json:"accepted" doc:"True when the pair started the switchover: the standby takes over within seconds, follow it on GET /cluster. False: the pair refused (reason says why: not caught up, not eligible, already active...); nothing changed"`
	Reason   string `json:"reason" doc:"The pair's reason when it refused, or its note when it accepted"`
	Via      string `json:"via" example:"https://192.0.2.10:8443" doc:"The core node the request went through (the active one; the other when the first was the standby or did not answer)"`
}

// CoreNodeRequest confirms the certificate of the core's other node.
type CoreNodeRequest struct {
	Node        string `json:"node" enum:"a,b" doc:"The core node to confirm: the one the cluster was not adopted from"`
	Fingerprint string `json:"fingerprint,omitempty" required:"false" maxLength:"110" example:"3F:9A:...:C2" doc:"The certificate's SHA-256 fingerprint the user confirmed. Without it nothing is sent to the node: EasyManager only makes a TLS handshake and answers status confirm with the certificate"`
}

// CoreNodeResult is either step's answer.
type CoreNodeResult struct {
	Status      string             `json:"status" enum:"confirm,pinned" doc:"confirm: compare certificate.fingerprint with the node's own (its System > Certificate page), then send the request again with it; pinned: it is pinned, EasyManager may now read and switch through this node"`
	URL         string             `json:"url" doc:"The node's API URL"`
	Certificate *fleet.Certificate `json:"certificate,omitempty" required:"false" doc:"The certificate the node presented (status confirm)"`
}

func (s *Server) clusterErr(err error) error {
	var ie *fleet.InputError
	var re *fleet.ReachError
	switch {
	case errors.As(err, &ie):
		return problem(http.StatusUnprocessableEntity, "cluster.invalid", ie.Msg)
	case errors.Is(err, fleet.ErrAdopted):
		return problem(http.StatusConflict, "cluster.adopted", err.Error())
	case errors.Is(err, fleet.ErrNotAdopted):
		return problem(http.StatusNotFound, "cluster.not_adopted", err.Error())
	case errors.Is(err, fleet.ErrPinChanged):
		return problem(http.StatusConflict, "cluster.fingerprint_changed", err.Error())
	case errors.As(err, &re):
		return problem(http.StatusBadGateway, "cluster.core_unreachable", re.Error())
	}
	var pe *fleet.ProductError
	if errors.As(err, &pe) {
		code := "cluster.node_refused"
		if pe.Code != "" {
			code = pe.Code
		}
		return problem(http.StatusConflict, code, pe.Error())
	}
	return s.internal(err)
}

func (s *Server) registerCluster() {
	tags := []string{"cluster"}
	unavailable := func() error {
		return huma.Error503ServiceUnavailable("the cluster service is not running")
	}

	huma.Register(s.api, huma.Operation{OperationID: "getCluster", Method: http.MethodGet, Path: "/cluster",
		Summary: "The cluster EasyManager holds: its pairs and nodes, and the live view read from the core",
		Description: "pairs and nodes are the stored model (kept current from each read of the core); live.model is the core's own " +
			"cluster view (easycore.cluster/v1) as last read, which the cluster diagram draws. adopted is false until a cluster is adopted.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.View }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			v, err := s.d.Fleet.View(ctx)
			if err != nil {
				return nil, s.clusterErr(err)
			}
			return &struct{ Body fleet.View }{Body: *v}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "adoptCluster", Method: http.MethodPost, Path: "/cluster/adopt",
		Summary: "Adopt an existing cluster, read-only, through its packet core (two steps: confirm the certificate, then adopt)",
		Description: "First send core_url and token without fingerprint: EasyManager makes a TLS handshake with the core (no request, " +
			"the token is not sent) and answers status confirm with the certificate. Compare its fingerprint with the core's own, then send " +
			"the same request with fingerprint: EasyManager pins it, reads GET /api/v1/ha/cluster with the token (the only call it makes), " +
			"stores the cluster, its pairs and nodes and the token (encrypted), and reads the core every 10 s from then on. Nothing in the " +
			"cluster changes. One cluster at a time: forget it first to adopt another.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body AdoptRequest }) (*struct{ Body AdoptResult }, error) {
			p, err := require(ctx, auth.PermClusterWrite)
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			if v, err := s.d.Fleet.View(ctx); err != nil {
				return nil, s.clusterErr(err)
			} else if v.Adopted {
				return nil, s.clusterErr(fleet.ErrAdopted)
			}
			if in.Body.Fingerprint == "" {
				u, cert, err := s.d.Fleet.Probe(ctx, in.Body.CoreURL)
				if err != nil {
					return nil, s.clusterErr(err)
				}
				return &struct{ Body AdoptResult }{Body: AdoptResult{Status: "confirm", CoreURL: u, Certificate: cert}}, nil
			}
			// The confirmed certificate must still be the one the core
			// presents: checked here for a clear answer, and pinned in
			// every call from now on.
			u, cert, err := s.d.Fleet.Probe(ctx, in.Body.CoreURL)
			if err != nil {
				return nil, s.clusterErr(err)
			}
			if fp, err := fleet.NormFingerprint(in.Body.Fingerprint); err != nil {
				return nil, s.clusterErr(&fleet.InputError{Msg: "the confirmed fingerprint: " + err.Error()})
			} else if fp != cert.Fingerprint {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.adopt", TargetType: "cluster", TargetID: u, Result: audit.ResultFailure,
					Error: fleet.ErrPinChanged.Error(), Details: map[string]any{"core_url": u, "confirmed": fp, "presented": cert.Fingerprint}})
				return nil, s.clusterErr(fleet.ErrPinChanged)
			}
			res, err := s.d.Fleet.Adopt(ctx, fleet.AdoptRequest{CoreURL: u, Token: in.Body.Token, Fingerprint: cert.Fingerprint,
				Name: in.Body.Name, CreatedBy: p.UserID})
			details := map[string]any{"core_url": u, "fingerprint": cert.Fingerprint}
			if res != nil {
				details["job_id"], details["pairs"], details["nodes"] = res.JobID, res.Pairs, res.Nodes
			}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.adopt", TargetType: "cluster", TargetID: u, Result: audit.ResultFailure,
					Error: err.Error(), Details: details})
				return nil, s.clusterErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "cluster.adopt", TargetType: "cluster", TargetID: u, Result: audit.ResultSuccess, Details: details})
			v, err := s.d.Fleet.View(ctx)
			if err != nil {
				return nil, s.clusterErr(err)
			}
			return &struct{ Body AdoptResult }{Body: AdoptResult{Status: "adopted", CoreURL: u, JobID: res.JobID, Pairs: res.Pairs,
				Nodes: res.Nodes, Cluster: v}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "switchoverCluster", Method: http.MethodPost, Path: "/cluster/switchover",
		Summary: "Make a node of any pair active (switchover), through the packet core",
		Description: "Calls the core's POST /api/v1/ha/cluster/switchover with the same body, with the stored token and the pinned certificate " +
			"(the token needs ha.write there: the admin role). The core's active node takes it; the standby answers 503 and EasyManager asks " +
			"the other core node (once its certificate is confirmed), never the same request twice. The pair checks the target (its standby, heard, " +
			"eligible, caught up): a refusal is a 200 with accepted false and the pair's reason. Audited as cluster.switchover. After an accepted " +
			"call EasyManager reads the core every 2 seconds for 100 seconds: watch GET /cluster until the node's role is active.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body SwitchoverRequest }) (*struct{ Body SwitchoverResult }, error) {
			if _, err := require(ctx, auth.PermClusterControl); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			details := map[string]any{"pair": in.Body.Pair, "node": in.Body.Node}
			target := in.Body.Pair + "/" + in.Body.Node
			out, err := s.d.Fleet.Switchover(ctx, in.Body.Pair, in.Body.Node)
			if out != nil {
				details["via"] = out.Via
			}
			var ce *fleet.CoreError
			switch {
			case errors.As(err, &ce) && refusal(ce):
				// The pair refused: an answer, not a failure of EasyManager.
				details["accepted"], details["reason"] = false, ce.Detail
				s.auditWrite(ctx, audit.Entry{Action: "cluster.switchover", TargetType: "pair", TargetID: target, Result: audit.ResultFailure,
					Error: "refused: " + ce.Detail, Details: details})
				return &struct{ Body SwitchoverResult }{Body: SwitchoverResult{Reason: ce.Detail, Via: out.Via}}, nil
			case err != nil:
				s.auditWrite(ctx, audit.Entry{Action: "cluster.switchover", TargetType: "pair", TargetID: target, Result: audit.ResultFailure,
					Error: err.Error(), Details: details})
				if errors.As(err, &ce) && ce.Status == http.StatusServiceUnavailable {
					return nil, problem(http.StatusBadGateway, "cluster.core_standby", ce.Error()+". EasyManager reached only a standby core node: confirm the other core node's certificate (Core Access on the Cluster page) so it can use the active one")
				}
				if errors.As(err, &ce) {
					return nil, problem(http.StatusBadGateway, "cluster.core_refused", ce.Error())
				}
				return nil, s.clusterErr(err)
			}
			details["accepted"], details["reason"] = out.Accepted, out.Reason
			res := audit.ResultSuccess
			if !out.Accepted {
				res = audit.ResultFailure
			}
			s.auditWrite(ctx, audit.Entry{Action: "cluster.switchover", TargetType: "pair", TargetID: target, Result: res, Details: details})
			return &struct{ Body SwitchoverResult }{Body: SwitchoverResult{Accepted: out.Accepted, Reason: out.Reason, Via: out.Via}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "confirmCoreNode", Method: http.MethodPost, Path: "/cluster/core-node",
		Summary: "Confirm the certificate of the packet core's other node (two steps, like adoption)",
		Description: "EasyManager adopts a cluster through one core node; the other node's address comes from the cluster view. Until its " +
			"certificate is confirmed EasyManager sends nothing to it, so it cannot move to it when the first node is the standby or fails. " +
			"First send node without fingerprint: a TLS handshake only, answered with status confirm and the certificate. Compare its fingerprint " +
			"with the node's own, then send the same request with fingerprint: it is pinned and stored.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body CoreNodeRequest }) (*struct{ Body CoreNodeResult }, error) {
			if _, err := require(ctx, auth.PermClusterWrite); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			if in.Body.Fingerprint == "" {
				u, cert, err := s.d.Fleet.ProbeOther(ctx, in.Body.Node)
				if err != nil {
					return nil, s.clusterErr(err)
				}
				return &struct{ Body CoreNodeResult }{Body: CoreNodeResult{Status: "confirm", URL: u, Certificate: cert}}, nil
			}
			u, err := s.d.Fleet.PinOther(ctx, in.Body.Node, in.Body.Fingerprint)
			details := map[string]any{"node": in.Body.Node, "url": u, "fingerprint": in.Body.Fingerprint}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.core_node_pin", TargetType: "cluster", TargetID: u, Result: audit.ResultFailure, Error: err.Error(), Details: details})
				return nil, s.clusterErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "cluster.core_node_pin", TargetType: "cluster", TargetID: u, Result: audit.ResultSuccess, Details: details})
			return &struct{ Body CoreNodeResult }{Body: CoreNodeResult{Status: "pinned", URL: u}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listClusterPins", Method: http.MethodGet, Path: "/cluster/pins",
		Summary: "What EasyManager pins of each node: the key, and a staged next key",
		Description: "A node is pinned by its certificate fingerprint first (the owner code, or the fingerprint you confirmed). The first good connection teaches " +
			"EasyManager the node's public key (SPKI), which the nodes' automatic renewals keep: migrated is then true and the pin survives every renewal. " +
			"next_spki is a key a node staged (POST /system/tls/stage on it) and EasyManager accepts next to the current one until the node serves it.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct {
			Body struct {
				Pins []fleet.PinState `json:"pins"`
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
					Pins []fleet.PinState `json:"pins"`
				}
			}{}
			out.Body.Pins = s.d.Fleet.Pins()
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "rollClusterPin", Method: http.MethodPost, Path: "/cluster/pins/roll",
		Summary: "Change a node's TLS key deliberately: stage, acknowledge, activate",
		Description: "Asks the node to make a next key and certificate (POST /system/tls/stage; the old, trusted connection carries the answer), records the " +
			"next key as the node's next pin and acknowledges it (POST /owner/pins/ack). With activate it then switches the node (POST /system/tls/activate); " +
			"EasyManager accepts the old or the new key meanwhile and refuses the old one once it has seen the new one served. Without the acknowledgement the " +
			"node refuses to activate unless force is sent, and EasyManager says who is left behind. The automatic renewal never changes the key: this is the " +
			"only way a key changes.",
		Tags: tags},
		func(ctx context.Context, in *struct{ Body fleet.PinRollRequest }) (*struct{ Body fleet.PinRollResult }, error) {
			if _, err := require(ctx, auth.PermClusterControl); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			res, err := s.d.Fleet.RollPin(ctx, in.Body)
			details := map[string]any{"node": in.Body.Node, "activate": in.Body.Activate, "force": in.Body.Force}
			if res != nil {
				details["next_spki"], details["acknowledged"], details["activated"] = res.NextSPKI, res.Acknowledged, res.Activated
			}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "cluster.pin_roll", TargetType: "node", TargetID: in.Body.Node, Result: audit.ResultFailure, Error: err.Error(), Details: details})
				return nil, s.clusterErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "cluster.pin_roll", TargetType: "node", TargetID: in.Body.Node, Result: audit.ResultSuccess, Details: details})
			return &struct{ Body fleet.PinRollResult }{Body: *res}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listClusterAlerts", Method: http.MethodGet, Path: "/cluster/alerts",
		Summary: "The cluster's active alerts: what the core's nodes raise and what the cluster view shows",
		Description: "Read-only, worked out at every poll (10 s). Alerts a core node raises (its HA alerts, GET /api/v1/ha/status on each pinned core node) " +
			"and alerts read from the cluster view: a pair degraded, down or unknown, a node in fault or not answering, mixed versions, a BGP session " +
			"not Established; plus EasyManager's own (the core cannot be read). Each carries severity, product, node, since and the product's own page. " +
			"Notifications, rules, acknowledge and silence are the cluster alert engine: GET /alerts/active.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.Alerts }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			return &struct{ Body fleet.Alerts }{Body: s.d.Fleet.Alerts()}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getServiceOverview", Method: http.MethodGet, Path: "/overview/service",
		Summary: "The Radio and Voice card: 4G, 5G, data, VoLTE, VoNR, VoWiFi and SMS status at a glance",
		Description: "Read-only, worked out from what the products report: the packet core's GET /api/v1/core/status and /api/v1/core/ran " +
			"(NF units, eNodeBs and gNodeBs, UEs, sessions) and EasyIMS's GET /api/v1/ims/overview and /api/v1/ims/health (registrations per " +
			"access, CSCF and SMSC state), each from the pair's active node, plus the ePDG pair's state from the cluster view. Cached for a few " +
			"seconds. Each feature has a state (ok, degraded, down, unknown) and a number only when the product reported one: a product " +
			"EasyManager cannot reach, does not own (EasyIMS) or whose token lacks the read permission gives unknown with the reason in the note and in sources.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.ServiceOverview }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			return &struct{ Body fleet.ServiceOverview }{Body: s.d.Fleet.ServiceOverview(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "forgetCluster", Method: http.MethodDelete, Path: "/cluster",
		Summary: "Forget the adopted cluster: its model and the core's token are deleted; nothing changes on the cluster",
		Tags:    tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			if _, err := require(ctx, auth.PermClusterWrite); err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, unavailable()
			}
			c, err := s.d.Fleet.Forget(ctx)
			if err != nil {
				return nil, s.clusterErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "cluster.forget", TargetType: "cluster", TargetID: c.AdoptedFrom, Result: audit.ResultSuccess,
				Details: map[string]any{"name": c.Name, "core_url": c.AdoptedFrom}})
			return nil, nil
		})
}

// refusal is the core's own "no" to a switchover: the pair would not take
// it (a 4xx other than a bad or unauthorised token).
func refusal(ce *fleet.CoreError) bool {
	switch ce.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusRequestEntityTooLarge:
		return false
	}
	return ce.Status >= 400 && ce.Status < 500
}
