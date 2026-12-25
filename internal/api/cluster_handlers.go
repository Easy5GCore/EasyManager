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
