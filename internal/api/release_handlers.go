package api

// The release store and the release-push upgrade (Batch 3 of the API coverage plan).
//
//	GET    /releases                 the stored releases (every product)
//	POST   /releases                 upload one: verified with release.Stage against EasyManager's keyring, or a pinned sha256
//	DELETE /releases/{id}            delete one
//	GET    /cluster/upgrade          every product's nodes, versions and the live load, and the running job
//	POST   /cluster/upgrade          upgrade one product to a stored release, as a job
//	POST   /cluster/upgrade/rollback roll one product back, as a job
//	GET    /system/upgrade           EasyManager's own last install or rollback (read from its job files)
//	POST   /system/upgrade           upgrade this EasyManager node (a pair: the other node first, through /cluster/upgrade)
//	POST   /system/upgrade/rollback  put this node's previous release back
//
// The upload streams to disk; the nodes verify the release again themselves.

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/release"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
	"github.com/Easy5GCore/EasyManager/internal/selfupgrade"
)

func (s *Server) releasesOrErr() (*relstore.Store, error) {
	if s.d.Releases == nil {
		return nil, huma.Error503ServiceUnavailable("the release store is not running")
	}
	return s.d.Releases, nil
}

func (s *Server) releaseErr(err error) error {
	switch {
	case errors.Is(err, relstore.ErrNotFound):
		return huma.Error404NotFound("no such release in the store")
	case errors.Is(err, release.ErrExists):
		return problem(http.StatusConflict, "release.exists", "this version is in the store already: delete it first to upload it again")
	case errors.Is(err, release.ErrTooLarge):
		return problem(http.StatusRequestEntityTooLarge, "release.too_large", err.Error())
	case errors.Is(err, release.ErrUnsigned), errors.Is(err, release.ErrBadSignature), errors.Is(err, release.ErrSHAMismatch),
		errors.Is(err, release.ErrBadArchive), errors.Is(err, relstore.ErrUnknownProd), errors.Is(err, relstore.ErrWrongProduct):
		return problem(http.StatusUnprocessableEntity, "release.refused", err.Error())
	}
	return err
}

type releaseUpload struct {
	SHA256    string `header:"X-Release-SHA256" required:"false" pattern:"^[0-9A-Fa-f]{64}$" doc:"The tarball's SHA-256 the uploader vouches for: an unsigned release is accepted only on it (a build you made yourself). Without it the release must be signed by a trusted key"`
	Signature string `header:"X-Release-Signature" required:"false" maxLength:"512" doc:"A detached ed25519 signature of release.json (hex or base64), when the tarball carries none"`
	Product   string `query:"product" required:"false" enum:"core,ims,dns,epdg,manager" doc:"The product the release must be for (refused when it is for another)"`
	body      io.Reader
}

func (u *releaseUpload) Resolve(ctx huma.Context) []error {
	u.body = ctx.BodyReader()
	return nil
}

var releaseBinaryBody = &huma.RequestBody{Required: true, Description: "The release tarball (gzip), as make dist builds it", Content: map[string]*huma.MediaType{
	"application/gzip":         {Schema: &huma.Schema{Type: "string", Format: "binary"}},
	"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
}}

// ReleaseList is the store.
type ReleaseList struct {
	Releases []relstore.Release `json:"releases" doc:"Every stored release, per product newest first"`
}

// UpgradeJob is a started upgrade.
type UpgradeJob struct {
	JobID uint64 `json:"job_id" doc:"The job to follow: GET /jobs/{id}, or the websocket topic job:<id>"`
}

// ClusterUpgradeBody asks for the upgrade (or rollback) of one product.
type ClusterUpgradeBody struct {
	Product     string `json:"product" enum:"core,ims,dns,epdg,manager" doc:"The product: core (EasyOpen5GS), ims (EasyIMS), dns (EasyDNS), epdg (the ePDG bundle) or manager (EasyManager's own pair)"`
	Release     string `json:"release" minLength:"1" maxLength:"100" example:"ims-1.4.0" doc:"The release's id in the store (GET /releases). For a rollback: the release being rolled back from"`
	Confirm     bool   `json:"confirm" doc:"Must be true: the upgrade interrupts the live service (the switchover re-attaches devices and ends calls in progress; a single node is down while it is upgraded). GET /cluster/upgrade shows the live load and the warning"`
	MaxSessions int64  `json:"max_sessions,omitempty" required:"false" minimum:"0" doc:"Refuse (before anything changes, and again just before the switch) while the live sessions or registrations are above this"`
	MaxCalls    int64  `json:"max_calls,omitempty" required:"false" minimum:"0" doc:"The same for calls in progress, where the product reports them"`
	PeerToken   string `json:"peer_token,omitempty" required:"false" maxLength:"256" doc:"Only for product manager in a pair: an API token with system.write (a service account). It is valid on the standby node too (the database is replicated); it is used for this job only and never stored or logged. Not needed when this call itself carries a bearer token"`
}

// ClusterUpgradeView is what the Upgrades page shows.
type ClusterUpgradeView struct {
	Products   []fleet.UpgradeProduct `json:"products" doc:"Per product: its nodes with role and installed release, the live load, the warning to confirm and the stored releases"`
	RunningJob uint64                 `json:"running_job,omitempty" required:"false" doc:"The upgrade job that has not ended (one runs at a time)"`
}

func (s *Server) registerReleases() {
	tags := []string{"releases"}
	huma.Register(s.api, huma.Operation{OperationID: "listReleases", Method: http.MethodGet, Path: "/releases", Tags: tags,
		Summary:     "The release store",
		Description: "Every verified release EasyManager holds (the packet core, EasyIMS, EasyDNS, the ePDG bundle and EasyManager itself): version, SHA-256, who signed it (or that it was pinned), its manifest. Needs cluster.read."},
		func(ctx context.Context, in *struct {
			Product string `query:"product" required:"false" enum:"core,ims,dns,epdg,manager"`
		}) (*struct{ Body ReleaseList }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			st, err := s.releasesOrErr()
			if err != nil {
				return nil, err
			}
			l, err := st.List(in.Product)
			if err != nil {
				return nil, err
			}
			return &struct{ Body ReleaseList }{Body: ReleaseList{Releases: l}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "uploadRelease", Method: http.MethodPost, Path: "/releases", Tags: tags, DefaultStatus: http.StatusCreated,
		RequestBody: releaseBinaryBody, Summary: "Upload a release",
		Description: "The body is the release tarball (make dist), streamed to disk (up to 2 GiB). It is verified with EasyCore-HA's release.Stage: " +
			"release.json must list every file with its sha256 (a tampered or extra file is refused), and the release must be signed by a key in /etc/easymanager/release-keys.d " +
			"(the signature is inside the tarball as release.sig, or sent in X-Release-Signature) or, unsigned, carry X-Release-SHA256 equal to the tarball's own sha256. " +
			"The product comes from the manifest; give ?product= to refuse a release for another one. A version that is stored already: 409. Needs cluster.control."},
		func(ctx context.Context, in *releaseUpload) (*struct{ Body relstore.Release }, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			st, err := s.releasesOrErr()
			if err != nil {
				return nil, err
			}
			var sig []byte
			if in.Signature != "" {
				if sig, err = release.ParseSignature([]byte(in.Signature)); err != nil {
					return nil, problem(http.StatusUnprocessableEntity, "release.refused", err.Error())
				}
			}
			e, err := st.Add(in.body, -1, in.SHA256, sig, in.Product, p.Username)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "release.upload", TargetType: "release", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.releaseErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "release.upload", TargetType: "release", TargetID: e.ID,
				Details: map[string]any{"sha256": e.SHA256, "size": e.Size, "signed_by": e.SignedBy, "pinned": e.Pinned}})
			return &struct{ Body relstore.Release }{Body: *e}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteRelease", Method: http.MethodDelete, Path: "/releases/{id}", Tags: tags, DefaultStatus: http.StatusNoContent,
		Summary:     "Delete a stored release",
		Description: "Refused (409) while an upgrade runs, which may be pushing it. Needs cluster.control."},
		func(ctx context.Context, in *struct {
			ID string `path:"id" maxLength:"100" pattern:"^[A-Za-z0-9][A-Za-z0-9._+-]*$" example:"ims-1.4.0"`
		}) (*struct{}, error) {
			if _, err := require(ctx, auth.PermClusterControl); err != nil {
				return nil, err
			}
			st, err := s.releasesOrErr()
			if err != nil {
				return nil, err
			}
			if s.d.Fleet != nil && s.d.Fleet.UpgradeRunning(ctx) != 0 {
				return nil, problem(http.StatusConflict, "release.in_use", relstore.ErrInUse.Error())
			}
			if err := st.Delete(in.ID); err != nil {
				return nil, s.releaseErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "release.delete", TargetType: "release", TargetID: in.ID})
			return nil, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getClusterUpgrade", Method: http.MethodGet, Path: "/cluster/upgrade", Tags: []string{"cluster", "releases"},
		Summary: "Every product's nodes, installed releases and live load",
		Description: "Per product (core, ims, dns, epdg and EasyManager itself): whether EasyManager owns it, each node's role and installed release, the live sessions and registrations " +
			"from the Overview (the quiet-moment check), the warning to confirm and the stored releases. Nodes of an owned pair are read live; a node that does not answer shows why. Needs cluster.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ClusterUpgradeView }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			st, err := s.releasesOrErr()
			if err != nil {
				return nil, err
			}
			if s.d.Fleet == nil {
				return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
			}
			ps, err := s.d.Fleet.UpgradeView(ctx, st)
			if err != nil {
				return nil, s.clusterErr(err)
			}
			if m := s.managerUpgradeProduct(ctx, st); m != nil {
				ps = append(ps, *m)
			}
			return &struct{ Body ClusterUpgradeView }{Body: ClusterUpgradeView{Products: ps, RunningJob: s.d.Fleet.UpgradeRunning(ctx)}}, nil
		})

	type upIn = struct {
		Authorization string `header:"Authorization" required:"false" hidden:"true"`
		Body          ClusterUpgradeBody
	}
	upgradeH := func(ctx context.Context, in *upIn) (*struct{ Body UpgradeJob }, error) {
		p, err := require(ctx, auth.PermClusterControl)
		if err != nil {
			return nil, err
		}
		return s.startUpgrade(ctx, p, false, in.Authorization, in.Body)
	}
	rollbackH := func(ctx context.Context, in *upIn) (*struct{ Body UpgradeJob }, error) {
		p, err := require(ctx, auth.PermClusterControl)
		if err != nil {
			return nil, err
		}
		return s.startUpgrade(ctx, p, true, in.Authorization, in.Body)
	}
	huma.Register(s.api, huma.Operation{OperationID: "upgradeProduct", Method: http.MethodPost, Path: "/cluster/upgrade", Tags: []string{"cluster", "releases"}, DefaultStatus: http.StatusAccepted,
		Summary: "Upgrade one product to a stored release, as a job",
		Description: "A pair: preflight (both nodes read and healthy, roles, versions, the release installable: min_upgrade_from, not a downgrade), the quiet-moment check (the live sessions or registrations " +
			"against max_sessions and max_calls), the release pushed to and staged on every node that needs it (both or none), pair maintenance on, the STANDBY upgraded (the node installs detached and its API restarts; " +
			"the job waits and reconciles from the installed version), health checks, Make Active on the upgraded node, the traffic back, the other node upgraded, final checks and maintenance off. " +
			"A release whose manifest says pair_order active-first upgrades the active node first and declares a short outage. A single node is upgraded in place and is down meanwhile. " +
			"The first failure stops the job and leaves the pair in maintenance with the reason: nothing is switched back by itself. The ePDG takes a release bundle through the kit's own order. " +
			"EasyManager's own pair (product manager) upgrades the standby, then switches; run it again on the new active node to upgrade the other. One upgrade runs at a time (409). confirm must be true. " +
			"The job's progress is the websocket topic job:<id>. Audited as cluster.upgrade. Needs cluster.control."},
		upgradeH)
	huma.Register(s.api, huma.Operation{OperationID: "rollbackProduct", Method: http.MethodPost, Path: "/cluster/upgrade/rollback", Tags: []string{"cluster", "releases"}, DefaultStatus: http.StatusAccepted,
		Summary: "Roll one product back from a release, as a job",
		Description: "The same order as the upgrade, with each node's own POST /system/upgrade/rollback instead of the install: the nodes that run the release go back to their previous release, the standby first. " +
			"Pair maintenance, health checks and the switchover are the same; a node that has no previous release stops the job. The ePDG rolls back by upgrading to the older bundle or a ref. Audited as cluster.upgrade.rollback. Needs cluster.control."},
		rollbackH)
}

// ---- EasyManager's own node

// SystemUpgradeStatus is GET /system/upgrade: the shape the products answer.
type SystemUpgradeStatus struct {
	Running string               `json:"running_version" doc:"The version of the running API (after the install it is the new one)"`
	Last    *selfupgrade.Upgrade `json:"last,omitempty" required:"false" doc:"The newest install or rollback job, read from its file; absent when there has been none"`
}

// StandbyReleaseList is GET /system/releases on a standby node.
type StandbyReleaseList struct {
	Releases []relstore.Release `json:"releases" doc:"The stored EasyManager releases"`
	Running  string             `json:"running_version" doc:"The version of the running API"`
}

// SystemJob is a queued install or rollback of this node.
type SystemJob struct {
	JobID  string `json:"job_id" doc:"The helper job's id: GET /system/upgrade follows it"`
	Kind   string `json:"kind" doc:"release.install or release.rollback"`
	Status string `json:"status" doc:"queued"`
}

// SystemRollbackBody asks for the rollback.
type SystemRollbackBody struct {
	Confirm       bool `json:"confirm" doc:"Must be true"`
	RestoreBackup bool `json:"restore_backup" doc:"Restore the database dump the install made (loses what changed since)"`
}

// SystemUpgradeBody asks this EasyManager node to upgrade itself.
type SystemUpgradeBody struct {
	Release      string `json:"release" minLength:"1" maxLength:"100" example:"manager-0.4.0" doc:"The release's id in the store (an EasyManager release)"`
	Confirm      bool   `json:"confirm" doc:"Must be true: the API restarts, its sessions end and the web UI is unavailable for a minute (the cluster keeps running: EasyManager is never in its data path)"`
	SafetyBackup bool   `json:"safety_backup,omitempty" required:"false" doc:"Dump the database first, so a rollback can restore it"`
	Force        bool   `json:"force,omitempty" required:"false" doc:"This node is the active one of a pair: upgrade it anyway (the standby is upgraded first through /cluster/upgrade, product manager)"`
}

func (s *Server) selfOrErr() (*selfupgrade.Service, error) {
	if s.d.SelfUpgrade == nil {
		return nil, huma.Error503ServiceUnavailable("this node's upgrade helper is not set up")
	}
	return s.d.SelfUpgrade, nil
}

func (s *Server) selfErr(err error) error {
	switch {
	case errors.Is(err, selfupgrade.ErrBusy):
		return problem(http.StatusConflict, "upgrade.busy", err.Error())
	case errors.Is(err, selfupgrade.ErrNoRelease):
		return problem(http.StatusNotFound, "upgrade.no_release", err.Error())
	case errors.Is(err, selfupgrade.ErrNoPrevious):
		return problem(http.StatusConflict, "upgrade.no_previous", err.Error())
	}
	return err
}

func (s *Server) registerSystemUpgrade() {
	tags := []string{"system", "releases"}
	huma.Register(s.api, huma.Operation{OperationID: "getSystemUpgrade", Method: http.MethodGet, Path: "/system/upgrade", Tags: tags,
		Summary: "This node's last upgrade or rollback",
		Description: "The newest install or rollback job of this EasyManager node, read from its job files, so it answers the same before, during and after the API's restart: job_id, state (queued, running, succeeded, failed), " +
			"step, progress, the log tail, the result (from, to, rolled_back) and the error. Null: none yet. Needs system.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body SystemUpgradeStatus }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.selfOrErr()
			if err != nil {
				return nil, err
			}
			u, err := svc.Last()
			if err != nil {
				return nil, err
			}
			return &struct{ Body SystemUpgradeStatus }{Body: SystemUpgradeStatus{Running: svc.Version, Last: u}}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "startSystemUpgrade", Method: http.MethodPost, Path: "/system/upgrade", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Upgrade this EasyManager node to a stored release",
		Description: "Queues the install through the root helper (easymanager-upgrade.path): the staged release's install.sh --yes --upgrade --offline runs in its own unit, the API restarts, and if it does not come back on the new version " +
			"the old binaries are put back by themselves. The active node of an EasyManager pair refuses unless force is true (use POST /cluster/upgrade with product manager, which upgrades the standby first). " +
			"GET /system/upgrade follows it. Audited as system.upgrade. Needs system.write."},
		func(ctx context.Context, in *struct{ Body SystemUpgradeBody }) (*struct {
			Body struct {
				JobID string `json:"job_id"`
			}
		}, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			svc, err := s.selfOrErr()
			if err != nil {
				return nil, err
			}
			st, err := s.releasesOrErr()
			if err != nil {
				return nil, err
			}
			if !in.Body.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "upgrade.confirm", "confirm must be true: the API restarts and the web UI is unavailable for a minute")
			}
			rel, err := st.Get(in.Body.Release)
			if err != nil {
				return nil, s.releaseErr(err)
			}
			if rel.Product != relstore.KindManager {
				return nil, problem(http.StatusUnprocessableEntity, "upgrade.product", "release "+rel.ID+" is for "+rel.Product+", not EasyManager")
			}
			if err := rel.Manifest.CheckInstallable(rel.Manifest.Product, svc.Version, false); err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "upgrade.not_installable", err.Error())
			}
			if s.d.HA != nil && s.d.HA.role().Role == "active" && !in.Body.Force {
				return nil, problem(http.StatusConflict, "upgrade.active", "this node is the active one of a pair: upgrade the standby first (POST /cluster/upgrade, product manager) or give force")
			}
			j, err := svc.Start(rel.Version, in.Body.SafetyBackup, hostActor(p, "api"), "")
			if err != nil {
				return nil, s.selfErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "system.upgrade", TargetType: "system", TargetID: j.Request.ID, Details: map[string]any{"release": rel.ID, "safety_backup": in.Body.SafetyBackup, "force": in.Body.Force}})
			return &struct {
				Body struct {
					JobID string `json:"job_id"`
				}
			}{Body: struct {
				JobID string `json:"job_id"`
			}{JobID: j.Request.ID}}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "rollbackSystemUpgrade", Method: http.MethodPost, Path: "/system/upgrade/rollback", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Put this node's previous EasyManager release back",
		Description: "The previous release's binaries are put back and the API restarts; with restore_backup the safety backup's database dump is restored first (migrations the new release ran are undone only that way). " +
			"No previous release: 409. Audited as system.upgrade.rollback. Needs system.write."},
		func(ctx context.Context, in *struct {
			Body struct {
				Confirm       bool `json:"confirm" doc:"Must be true"`
				RestoreBackup bool `json:"restore_backup" doc:"Restore the database dump the install made (loses what changed since)"`
			}
		}) (*struct {
			Body struct {
				JobID string `json:"job_id"`
			}
		}, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			svc, err := s.selfOrErr()
			if err != nil {
				return nil, err
			}
			if !in.Body.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "upgrade.confirm", "confirm must be true")
			}
			j, err := svc.StartRollback(in.Body.RestoreBackup, hostActor(p, "api"), "")
			if err != nil {
				return nil, s.selfErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "system.upgrade.rollback", TargetType: "system", TargetID: j.Request.ID, Details: map[string]any{"restore_backup": in.Body.RestoreBackup}})
			return &struct {
				Body struct {
					JobID string `json:"job_id"`
				}
			}{Body: struct {
				JobID string `json:"job_id"`
			}{JobID: j.Request.ID}}, nil
		})
}

func hostActor(p *auth.Principal, via string) hostjob.Actor {
	return hostjob.Actor{Type: "user", ID: p.Username, Via: via}
}

func (s *Server) startUpgrade(ctx context.Context, p *auth.Principal, rollback bool, authz string, in ClusterUpgradeBody) (*struct{ Body UpgradeJob }, error) {
	st, err := s.releasesOrErr()
	if err != nil {
		return nil, err
	}
	action := "cluster.upgrade"
	if rollback {
		action = "cluster.upgrade.rollback"
	}
	details := map[string]any{"product": in.Product, "release": in.Release, "max_sessions": in.MaxSessions, "max_calls": in.MaxCalls}
	if !in.Confirm {
		return nil, problem(http.StatusUnprocessableEntity, "cluster.upgrade_confirm", "confirm must be true: "+fleet.UpgradeWarning(in.Product, false)+" (a single node is down while it is upgraded)")
	}
	if s.d.Fleet == nil {
		return nil, huma.Error503ServiceUnavailable("the cluster service is not running")
	}
	rel, err := st.Get(in.Release)
	if err != nil {
		return nil, s.releaseErr(err)
	}
	req := fleet.UpgradeRequest{Product: in.Product, Release: rel, Store: st, Rollback: rollback,
		MaxSessions: in.MaxSessions, MaxCalls: in.MaxCalls, By: p.UserID}
	if in.Product == relstore.KindManager {
		mn, err := s.managerNodes(ctx, bearerOf(authz), in.PeerToken)
		if err != nil {
			return nil, err
		}
		req.Nodes = mn
	}
	id, err := s.d.Fleet.StartUpgrade(ctx, req)
	if err != nil {
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "cluster", TargetID: in.Product, Result: audit.ResultFailure, Error: err.Error(), Details: details})
		if errors.Is(err, fleet.ErrUpgradeRunning) {
			return nil, problem(http.StatusConflict, "cluster.upgrade_running", err.Error())
		}
		return nil, s.clusterErr(err)
	}
	details["job_id"] = id
	s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "cluster", TargetID: in.Product, Details: details})
	return &struct{ Body UpgradeJob }{Body: UpgradeJob{JobID: id}}, nil
}
