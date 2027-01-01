package api

// The Wi-Fi gateway (EasyAGW) through EasyManager. EasyManager owns the gateway and drives it only through the
// nodes' management API (easyagw-api):
//
//   - /agw/{node}/<path> forwards a page's call to that node with the node's owner token (which never leaves
//     EasyManager). Reads need cluster.read; every write needs cluster.control and is audited as agw.call with the
//     path and the node's status, never the body.
//   - /agw-live/{what} answers the live views the websocket topics status:agw* carry.
//   - The rest are EasyManager's own operations on the gateway: the typed live settings (review, then apply on both
//     nodes), Add Product (setup), the pair bootstrap, upgrade and rollback by ref, the packet core's TWAG side, the
//     Passpoint profile and its phone links, and the history.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyManager/internal/agwhistory"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

func (s *Server) agwProxy(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := principalFrom(ctx)
	if p == nil {
		writeProblem(w, problem(http.StatusUnauthorized, "", "authentication required"))
		return
	}
	perm := auth.PermClusterRead
	if r.Method != http.MethodGet {
		perm = auth.PermClusterControl
	}
	if !p.Can(perm) {
		writeProblem(w, problem(http.StatusForbidden, "", "missing permission "+string(perm)))
		return
	}
	if s.d.Fleet == nil {
		writeProblem(w, problem(http.StatusServiceUnavailable, "", "the cluster service is not running"))
		return
	}
	node := chi.URLParam(r, "node")
	path := epdgNodePath(chi.URLParam(r, "*"))
	if (node != "a" && node != "b") || !fleet.AgwPathAllowed(r.Method, path) {
		writeProblem(w, problem(http.StatusNotFound, "cluster.agw_path", "not a Wi-Fi gateway API call EasyManager forwards"))
		return
	}
	body := io.Reader(nil)
	if r.Method != http.MethodGet {
		r.Body = http.MaxBytesReader(w, r.Body, maxEpdgUpload)
		body = r.Body
	}
	resp, err := s.d.Fleet.AgwStream(ctx, node, r.Method, path, r.URL.RawQuery, r.Header.Get("Content-Type"), body)
	if err != nil {
		if r.Method != http.MethodGet {
			s.auditWrite(ctx, audit.Entry{Action: "agw.call", TargetType: "agw-node", TargetID: node, Result: audit.ResultFailure, Error: err.Error(), Details: map[string]any{"method": r.Method, "path": path}})
		}
		e := s.ownErr(err)
		pd, ok := e.(*ProblemDetails)
		if !ok {
			pd = problem(http.StatusBadGateway, "cluster.agw", e.Error())
		}
		writeProblem(w, pd)
		return
	}
	defer resp.Body.Close()
	if r.Method != http.MethodGet {
		res := audit.ResultSuccess
		if resp.StatusCode >= 400 {
			res = audit.ResultFailure
		}
		s.auditWrite(ctx, audit.Entry{Action: "agw.call", TargetType: "agw-node", TargetID: node, Result: res, Details: map[string]any{"method": r.Method, "path": path, "status": resp.StatusCode}})
		if resp.StatusCode < 400 && (strings.HasPrefix(path, "/api/v1/settings") || strings.HasPrefix(path, "/api/v1/ha")) {
			s.d.Fleet.PollSoon()
		}
	}
	status := resp.StatusCode
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		writeProblem(w, problem(http.StatusBadGateway, "cluster.agw_token", "the Wi-Fi gateway node refused EasyManager's owner token (rotated or released on the node?)"))
		return
	}
	for _, h := range []string{"Content-Type", "Content-Disposition", "Content-Length", "X-Backup-SHA256"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.Copy(w, resp.Body)
}

// agwLive answers the JSON the websocket topics status:agw* carry (the page's first read, and its fallback poll).
func (s *Server) agwLive(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p == nil {
		writeProblem(w, problem(http.StatusUnauthorized, "", "authentication required"))
		return
	}
	if !p.Can(auth.PermClusterRead) {
		writeProblem(w, problem(http.StatusForbidden, "", "missing permission "+string(auth.PermClusterRead)))
		return
	}
	what := chi.URLParam(r, "what")
	if s.d.Fleet == nil || !fleet.AgwLiveWhat(what) {
		writeProblem(w, problem(http.StatusNotFound, "cluster.agw_live", "not a Wi-Fi gateway live view (status, sessions, aps, tunnels, auth, dataplane)"))
		return
	}
	v, err := s.agwReader().Produce(r.Context(), what)
	if err != nil {
		e := s.ownErr(err)
		pd, ok := e.(*ProblemDetails)
		if !ok {
			pd = problem(http.StatusBadGateway, "cluster.agw", e.Error())
		}
		writeProblem(w, pd)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) agwReader() *fleet.AgwReader {
	s.agwOnce.Do(func() { s.agwRd = &fleet.AgwReader{C: s.d.Fleet} })
	return s.agwRd
}

// StartAgwLive installs the gateway's live topics on the hub: polled at 2 s while subscribed.
func (s *Server) StartAgwLive() {
	if s.d.Hub == nil || s.d.Fleet == nil {
		return
	}
	s.d.Hub.HandleTopics(fleet.TopicAgwPrefix, fleet.AgwLiveStarter(s.agwReader(), fleet.AgwLivePeriod))
}

// passpointShared serves a phone's Passpoint file from its short-lived link (no session: the phone has none; the link
// is a 144-bit random token that expires after 15 minutes).
func (s *Server) passpointShared(w http.ResponseWriter, r *http.Request) {
	ct, name, body, ok := fleet.PasspointShared(chi.URLParam(r, "token"), time.Now())
	if !ok {
		http.Error(w, "This link is unknown or has expired: share the profile again from EasyManager.", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// agwErr maps the gateway's errors (then the cluster's).
func (s *Server) agwErr(err error) error {
	var ae *fleet.AgwError
	switch {
	case errors.Is(err, fleet.ErrAgwNodeNotOwned):
		return problem(http.StatusConflict, "cluster.agw_not_owned", err.Error())
	case errors.Is(err, fleet.ErrAgwJobRunning):
		return problem(http.StatusConflict, "cluster.agw_job_running", err.Error())
	case errors.As(err, &ae):
		st := http.StatusBadGateway
		switch ae.Status {
		case http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusBadRequest:
			st = ae.Status
		}
		code := ae.Code
		if code == "" {
			code = "cluster.agw_refused"
		}
		return problem(st, code, ae.Error())
	}
	return s.clusterErr(err)
}

// ---- bodies

// AgwConfigApplyBody applies a review.
type AgwConfigApplyBody struct {
	ReviewID string `json:"review_id" minLength:"1" doc:"The review_id POST /agw/config/review answered"`
	Restart  bool   `json:"restart" doc:"Restart the gateway daemon on a node when its change needs it (the review's restart_required). Off: the change waits for the next restart"`
}

// AgwConfigApplied is the apply's result per node.
type AgwConfigApplied struct {
	Nodes []fleet.AgwApplyNode `json:"nodes" doc:"The standby node first; the first refusal stops the apply"`
}

// AgwBootstrapBody asks for the gateway pair.
type AgwBootstrapBody struct {
	A       EpdgBootstrapNodeBody `json:"a" doc:"Node A: the node that becomes the first active node"`
	B       EpdgBootstrapNodeBody `json:"b" doc:"Node B: the standby"`
	Confirm bool                  `json:"confirm" doc:"Must be true: the single-node gateways stop on both nodes, and Wi-Fi access stops until the pair starts"`
}

// AgwSetupNodeBody is one node of Add Product.
type AgwSetupNodeBody struct {
	Node     string            `json:"node" enum:"a,b" doc:"The node letter EasyManager holds it as"`
	Settings map[string]string `json:"settings" doc:"This node's own site keys: NODE_NAME, MGMT_IP, TRANSIT_IF, TRANSIT_IP, TRANSIT_PREFIX, TRANSIT_GW, NODE_LOOPBACK..."`
}

// AgwSetupBody is Add Product: Wi-Fi Gateway.
type AgwSetupBody struct {
	Common               map[string]string  `json:"common" doc:"The site keys every node gets: TWAG_IP, AAA_IP, PGW_GTPC_IP, PGW_GTPU_IP, MCC, MNC, ACCESS_MODE, RADIUS_SECRET, AP_SUBNETS..."`
	Nodes                []AgwSetupNodeBody `json:"nodes" minItems:"1" maxItems:"2"`
	Ref                  string             `json:"ref,omitempty" required:"false" doc:"The kit ref the nodes are brought to first (a tag or a branch); empty with commit: the commit itself"`
	Commit               string             `json:"commit,omitempty" required:"false" pattern:"^([0-9a-f]{40})?$" doc:"The full commit the ref must resolve to; empty: the nodes keep their kit"`
	Pair                 *AgwSetupPairBody  `json:"pair,omitempty" required:"false" doc:"Pair the two nodes at the end (both nodes needed)"`
	Core                 bool               `json:"core" doc:"Give the packet core the nodes' S2a sources (twag.nodes) and switch its TWAG side on, through the core's plan (preview, then deploy)"`
	AcknowledgeCoreRisks bool               `json:"acknowledge_core_risks,omitempty" required:"false" doc:"Accept the network risks the core's preview lists for that change"`
}

// AgwSetupPairBody is the pairing part of Add Product.
type AgwSetupPairBody struct {
	A EpdgBootstrapNodeBody `json:"a"`
	B EpdgBootstrapNodeBody `json:"b"`
}

// AgwUpgradeBody asks for the upgrade.
type AgwUpgradeBody struct {
	Ref    string `json:"ref,omitempty" required:"false" maxLength:"200" doc:"The kit ref the nodes fetch (a tag or a branch); empty: the commit itself"`
	Commit string `json:"commit" pattern:"^[0-9a-f]{40}$" doc:"The full commit the ref must resolve to: a node refuses to install anything else"`
}

// AgwConfirmBody confirms an action that interrupts service.
type AgwConfirmBody struct {
	Confirm bool `json:"confirm" doc:"Must be true"`
}

// AgwCoreHookBody asks for the core's TWAG side.
type AgwCoreHookBody struct {
	AcknowledgeRisks bool `json:"acknowledge_risks" doc:"Accept the network risks the core's preview lists"`
}

// PasspointBody saves the profile.
type PasspointBody struct {
	Profile fleet.PasspointProfile `json:"profile"`
}

// PasspointSecretBody reveals a secret.
type PasspointSecretBody struct {
	Client string `json:"client,omitempty" required:"false" maxLength:"128" doc:"An access point group's name or source; empty: the gateway's default secret"`
}

// PasspointShareBody shares a generated profile.
type PasspointShareBody struct {
	Kind    string `json:"kind" enum:"ios,android"`
	Content string `json:"content" minLength:"1" maxLength:"262144" doc:"The generated file (iOS .mobileconfig XML, or the Android x-wifi-config text)"`
}

// PasspointShareResult is the link to open on the phone.
type PasspointShareResult struct {
	URL       string    `json:"url" doc:"Open this on the phone (or scan its QR code); it works for 15 minutes"`
	Path      string    `json:"path"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AgwHistoryList is a page of events.
type AgwHistoryList struct {
	Items []agwhistory.AgwEvent `json:"items"`
	Total int                   `json:"total"`
}

// AgwJob is a started job.
type AgwJob struct {
	JobID uint64 `json:"job_id" doc:"The job to follow: GET /jobs/{id}, or the websocket topic job:<id>"`
}

func bootNode(b EpdgBootstrapNodeBody) fleet.EpdgBootstrapNode {
	return fleet.EpdgBootstrapNode{Loopback: b.Loopback, LinkIP: b.LinkIP, UpstreamRID: b.UpstreamRID, WGPort: b.WGPort}
}

func (s *Server) registerAgw() {
	tags := []string{"wi-fi gateway"}
	unavailable := func() error { return huma.Error503ServiceUnavailable("the cluster service is not running") }
	read := func(ctx context.Context) (*auth.Principal, error) {
		p, err := require(ctx, auth.PermClusterRead)
		if err == nil && s.d.Fleet == nil {
			err = unavailable()
		}
		return p, err
	}
	control := func(ctx context.Context) (*auth.Principal, error) {
		p, err := require(ctx, auth.PermClusterControl)
		if err == nil && s.d.Fleet == nil {
			err = unavailable()
		}
		return p, err
	}
	aud := func(ctx context.Context, action string, err error, details map[string]any) {
		e := audit.Entry{Action: action, TargetType: "agw-pair", TargetID: "agw", Result: audit.ResultSuccess, Details: details}
		if err != nil {
			e.Result, e.Error = audit.ResultFailure, err.Error()
		}
		s.auditWrite(ctx, e)
	}

	// ---- the live settings

	huma.Register(s.api, huma.Operation{OperationID: "getAgwConfig", Method: http.MethodGet, Path: "/agw/config", Tags: tags,
		Summary: "The gateway daemon's live settings: access point groups, SSID policies, log level, DHCP option 120",
		Description: "Read from the serving node's own config file (GET /api/v1/twag/config on the node). Secrets are never answered: " +
			"secret_set says whether an access point group has one. nodes compares the other node's file (differs: its live keys are not the same)."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.AgwConfigView }, error) {
			if _, err := read(ctx); err != nil {
				return nil, err
			}
			v, err := s.d.Fleet.AgwConfig(ctx)
			if err != nil {
				return nil, s.agwErr(err)
			}
			return &struct{ Body fleet.AgwConfigView }{Body: *v}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "reviewAgwConfig", Method: http.MethodPost, Path: "/agw/config/review", Tags: tags,
		Summary: "Review a change of the live settings on every gateway node (nothing is applied)",
		Description: "EasyManager writes the settings into each node's own file (every other key and comment kept; an empty secret keeps the " +
			"group's secret) and has the node review it: validation, a diff with the secrets masked, and what needs a restart. Answers a review_id for " +
			"POST /agw/config/apply when every node accepts the change."},
		func(ctx context.Context, in *struct{ Body fleet.AgwLive }) (*struct{ Body fleet.AgwReview }, error) {
			if _, err := control(ctx); err != nil {
				return nil, err
			}
			r, err := s.d.Fleet.AgwReviewConfig(ctx, in.Body)
			if err != nil {
				return nil, s.agwErr(err)
			}
			return &struct{ Body fleet.AgwReview }{Body: *r}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "applyAgwConfig", Method: http.MethodPost, Path: "/agw/config/apply", Tags: tags,
		Summary: "Apply a reviewed change of the live settings: the standby node first, then the serving one",
		Description: "Each node applies exactly the text it reviewed (its plan id); a node whose file changed since refuses, and the apply stops there: " +
			"review again. Live keys take effect at once; restart restarts the daemon where the change needs it. Audited as agw.config.apply."},
		func(ctx context.Context, in *struct{ Body AgwConfigApplyBody }) (*struct{ Body AgwConfigApplied }, error) {
			if _, err := control(ctx); err != nil {
				return nil, err
			}
			out, err := s.d.Fleet.AgwApplyConfig(ctx, in.Body.ReviewID, in.Body.Restart)
			aud(ctx, "agw.config.apply", err, map[string]any{"nodes": out, "restart": in.Body.Restart})
			if err != nil {
				return nil, s.agwErr(err)
			}
			s.d.Fleet.PollSoon()
			return &struct{ Body AgwConfigApplied }{Body: AgwConfigApplied{Nodes: out}}, nil
		})

	// ---- Add Product, the pair, upgrade

	huma.Register(s.api, huma.Operation{OperationID: "setupAgw", Method: http.MethodPost, Path: "/cluster/pairs/agw/setup", DefaultStatus: http.StatusAccepted, Tags: tags,
		Summary: "Add Product: set up the Wi-Fi gateway on the node(s) EasyManager holds, as one job",
		Description: "The nodes must be claimed first (installed with the preseed, or claimed with their owner code). The job brings the kit to the " +
			"given commit (POST /api/v1/upgrade, ref and expected_commit), writes the site settings (common, then each node's own), applies them and " +
			"confirms the network, waits for the gateway daemon, pairs the two nodes when pair is given (the bootstrap's steps), and with core gives " +
			"the packet core the nodes' S2a sources (twag.nodes) through the core's plan. Every step can run again. One gateway job at a time (409). " +
			"Audited as agw.setup."},
		func(ctx context.Context, in *struct{ Body AgwSetupBody }) (*struct{ Body AgwJob }, error) {
			p, err := control(ctx)
			if err != nil {
				return nil, err
			}
			req := fleet.AgwSetupRequest{Common: in.Body.Common, Nodes: map[string]map[string]string{}, Ref: in.Body.Ref, Commit: in.Body.Commit,
				Core: in.Body.Core, AcknowledgeCoreRisks: in.Body.AcknowledgeCoreRisks, By: p.UserID}
			for _, n := range in.Body.Nodes {
				if _, dup := req.Nodes[n.Node]; dup {
					return nil, problem(http.StatusUnprocessableEntity, "cluster.invalid", "node "+n.Node+" is listed twice")
				}
				req.Nodes[n.Node] = n.Settings
				if req.Nodes[n.Node] == nil {
					req.Nodes[n.Node] = map[string]string{}
				}
			}
			if in.Body.Pair != nil {
				req.Pair = &fleet.EpdgBootstrapRequest{A: bootNode(in.Body.Pair.A), B: bootNode(in.Body.Pair.B), NoCore: true, By: p.UserID}
			}
			id, err := s.d.Fleet.StartAgwSetup(ctx, req)
			aud(ctx, "agw.setup", err, map[string]any{"nodes": len(req.Nodes), "commit": req.Commit, "pair": req.Pair != nil, "core": req.Core, "job_id": id})
			if err != nil {
				return nil, s.agwErr(err)
			}
			return &struct{ Body AgwJob }{Body: AgwJob{JobID: id}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getAgwBootstrap", Method: http.MethodGet, Path: "/cluster/pairs/agw/bootstrap", Tags: tags,
		Summary: "Whether two single gateway nodes can be paired, and what they are"},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.EpdgBootstrapView }, error) {
			if _, err := read(ctx); err != nil {
				return nil, err
			}
			return &struct{ Body fleet.EpdgBootstrapView }{Body: *s.d.Fleet.AgwBootstrapView(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "bootstrapAgwPair", Method: http.MethodPost, Path: "/cluster/pairs/agw/bootstrap", DefaultStatus: http.StatusAccepted, Tags: tags,
		Summary: "Pair two single gateway nodes through their management APIs, as one job",
		Description: "The kit's HA order (the ePDG kit's): the controller on both nodes, the pair key from A to B encrypted, the pair settings, the " +
			"single-node gateway stopped, the files rendered (apply, then confirm), init, the HA check, the controller started on A then B, B a standby " +
			"that can take over. EasyManager switches the pair itself, so no key goes to the core. Wi-Fi access stops from the stop step until the pair " +
			"starts: confirm must be true. Audited as agw.bootstrap."},
		func(ctx context.Context, in *struct{ Body AgwBootstrapBody }) (*struct{ Body AgwJob }, error) {
			p, err := control(ctx)
			if err != nil {
				return nil, err
			}
			if !in.Body.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "cluster.agw_bootstrap_confirm", "confirm must be true: the single-node gateways stop on both nodes until the pair starts")
			}
			id, err := s.d.Fleet.StartAgwBootstrap(ctx, fleet.EpdgBootstrapRequest{A: bootNode(in.Body.A), B: bootNode(in.Body.B), NoCore: true, By: p.UserID})
			aud(ctx, "agw.bootstrap", err, map[string]any{"job_id": id})
			if err != nil {
				return nil, s.agwErr(err)
			}
			return &struct{ Body AgwJob }{Body: AgwJob{JobID: id}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "refreshAgwClusterSource", Method: http.MethodPost, Path: "/cluster/pairs/agw/source", Tags: tags,
		Summary: "Give the gateway the packet core as its cluster-diagram source",
		Description: "Makes (or reuses) a read-only service account on the core, issues a fresh ha.read token, and gives every owned gateway node the " +
			"core's node addresses, certificate pins and that token (PUT /api/v1/cluster/source on each), so the gateway's own web UI draws the whole " +
			"stack. EasyManager does this during Add Product with the core; call this to set it afterwards or after the core's token or certificates " +
			"change. Audited as agw.cluster_source."},
		func(ctx context.Context, _ *struct{}) (*struct {
			Body struct {
				OK bool `json:"ok"`
			}
		}, error) {
			if _, err := control(ctx); err != nil {
				return nil, err
			}
			err := s.d.Fleet.RefreshAgwClusterSource(ctx)
			aud(ctx, "agw.cluster_source", err, nil)
			if err != nil {
				return nil, s.agwErr(err)
			}
			return &struct {
				Body struct {
					OK bool `json:"ok"`
				}
			}{Body: struct {
				OK bool `json:"ok"`
			}{OK: true}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getAgwUpgrade", Method: http.MethodGet, Path: "/agw/upgrade", Tags: tags,
		Summary: "The gateway nodes' kits, the newest commit of the kit's main branch, and what a rollback returns to"},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.AgwUpgradeView }, error) {
			if _, err := read(ctx); err != nil {
				return nil, err
			}
			return &struct{ Body fleet.AgwUpgradeView }{Body: *s.d.Fleet.AgwUpgradeView(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "upgradeAgw", Method: http.MethodPost, Path: "/agw/upgrade", DefaultStatus: http.StatusAccepted, Tags: tags,
		Summary: "Upgrade the gateway kit by ref: the standby node first, then Make Active, then the other node",
		Description: "Each node fetches the ref and installs it only when it resolves to commit (POST /api/v1/upgrade on the node, ref and " +
			"expected_commit). A single node is upgraded in place (Wi-Fi access stops while its daemon restarts). Audited as agw.upgrade."},
		func(ctx context.Context, in *struct{ Body AgwUpgradeBody }) (*struct{ Body AgwJob }, error) {
			p, err := control(ctx)
			if err != nil {
				return nil, err
			}
			id, err := s.d.Fleet.StartAgwUpgrade(ctx, fleet.AgwUpgradeRequest{Ref: in.Body.Ref, Commit: in.Body.Commit, By: p.UserID})
			aud(ctx, "agw.upgrade", err, map[string]any{"ref": in.Body.Ref, "commit": in.Body.Commit, "job_id": id})
			if err != nil {
				return nil, s.agwErr(err)
			}
			return &struct{ Body AgwJob }{Body: AgwJob{JobID: id}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "rollbackAgw", Method: http.MethodPost, Path: "/agw/upgrade/rollback", DefaultStatus: http.StatusAccepted, Tags: tags,
		Summary:     "Return every gateway node to its previous kit: the standby node first",
		Description: "POST /api/v1/upgrade/rollback on each node in turn. Every node must have a previous kit. confirm must be true. Audited as agw.rollback."},
		func(ctx context.Context, in *struct{ Body AgwConfirmBody }) (*struct{ Body AgwJob }, error) {
			p, err := control(ctx)
			if err != nil {
				return nil, err
			}
			if !in.Body.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "cluster.agw_rollback_confirm", "confirm must be true")
			}
			id, err := s.d.Fleet.StartAgwUpgrade(ctx, fleet.AgwUpgradeRequest{Rollback: true, By: p.UserID})
			aud(ctx, "agw.rollback", err, map[string]any{"job_id": id})
			if err != nil {
				return nil, s.agwErr(err)
			}
			return &struct{ Body AgwJob }{Body: AgwJob{JobID: id}}, nil
		})

	// ---- the packet core's side

	huma.Register(s.api, huma.Operation{OperationID: "getAgwCoreTwag", Method: http.MethodGet, Path: "/agw/core-twag", Tags: tags,
		Summary: "The packet core's trusted Wi-Fi side (twag) compared with the gateway's S2a sources"},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.CoreTWAG }, error) {
			if _, err := read(ctx); err != nil {
				return nil, err
			}
			return &struct{ Body fleet.CoreTWAG }{Body: *s.d.Fleet.AgwCoreTWAG(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "fixAgwCoreTwag", Method: http.MethodPost, Path: "/agw/core-twag", DefaultStatus: http.StatusAccepted, Tags: tags,
		Summary:     "Give the packet core the gateway's S2a sources (twag.nodes) and switch its TWAG side on, as one job",
		Description: "Through the core's plan path: the plan in force is read, changed, previewed and deployed with the preview's expect. Audited as agw.core."},
		func(ctx context.Context, in *struct{ Body AgwCoreHookBody }) (*struct{ Body AgwJob }, error) {
			p, err := control(ctx)
			if err != nil {
				return nil, err
			}
			id, err := s.d.Fleet.StartAgwCoreHook(ctx, in.Body.AcknowledgeRisks, p.UserID)
			aud(ctx, "agw.core", err, map[string]any{"job_id": id})
			if err != nil {
				return nil, s.agwErr(err)
			}
			return &struct{ Body AgwJob }{Body: AgwJob{JobID: id}}, nil
		})

	// ---- Passpoint

	huma.Register(s.api, huma.Operation{OperationID: "getPasspoint", Method: http.MethodGet, Path: "/agw/passpoint", Tags: tags,
		Summary: "The Passpoint profile and the gateway facts the access point and phone files are made from (no secret)"},
		func(ctx context.Context, _ *struct{}) (*struct{ Body fleet.PasspointView }, error) {
			if _, err := read(ctx); err != nil {
				return nil, err
			}
			v, err := s.d.Fleet.Passpoint(ctx)
			if err != nil {
				return nil, s.agwErr(err)
			}
			return &struct{ Body fleet.PasspointView }{Body: *v}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putPasspoint", Method: http.MethodPut, Path: "/agw/passpoint", Tags: tags,
		Summary: "Save the Passpoint profile", Description: "Audited as agw.passpoint.save."},
		func(ctx context.Context, in *struct{ Body PasspointBody }) (*struct{ Body fleet.PasspointView }, error) {
			if _, err := control(ctx); err != nil {
				return nil, err
			}
			v, err := s.d.Fleet.SavePasspoint(ctx, in.Body.Profile)
			aud(ctx, "agw.passpoint.save", err, map[string]any{"ssid": in.Body.Profile.SSID})
			if err != nil {
				return nil, s.agwErr(err)
			}
			return &struct{ Body fleet.PasspointView }{Body: *v}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "revealPasspointSecret", Method: http.MethodPost, Path: "/agw/passpoint/secret", Tags: tags,
		Summary:     "Reveal a RADIUS shared secret for an access point's configuration",
		Description: "The gateway's default secret, or an access point group's. Needs cluster.control; audited as agw.secret.reveal (never the secret)."},
		func(ctx context.Context, in *struct{ Body PasspointSecretBody }) (*struct {
			Body struct {
				Secret string `json:"secret"`
			}
		}, error) {
			if _, err := control(ctx); err != nil {
				return nil, err
			}
			sec, err := s.d.Fleet.PasspointSecret(ctx, in.Body.Client)
			aud(ctx, "agw.secret.reveal", err, map[string]any{"client": in.Body.Client})
			if err != nil {
				return nil, s.agwErr(err)
			}
			out := &struct {
				Body struct {
					Secret string `json:"secret"`
				}
			}{}
			out.Body.Secret = sec
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "sharePasspoint", Method: http.MethodPost, Path: "/agw/passpoint/share", Tags: tags,
		Summary: "Make a 15-minute link a phone opens to install the Passpoint profile",
		Description: "The phone fetches the file without signing in (the link is a random token): iOS gets application/x-apple-aspen-config, Android " +
			"application/x-wifi-config. Audited as agw.passpoint.share."},
		func(ctx context.Context, in *struct{ Body PasspointShareBody }) (*struct{ Body PasspointShareResult }, error) {
			if _, err := control(ctx); err != nil {
				return nil, err
			}
			sh, err := fleet.SharePasspoint(in.Body.Kind, in.Body.Content, time.Now())
			aud(ctx, "agw.passpoint.share", err, map[string]any{"kind": in.Body.Kind})
			if err != nil {
				return nil, s.agwErr(err)
			}
			path := "/passpoint/" + sh.Token
			return &struct{ Body PasspointShareResult }{Body: PasspointShareResult{URL: s.publicBase(ctx) + path, Path: path, ExpiresAt: sh.ExpiresAt}}, nil
		})

	// ---- history

	type historyIn struct {
		Subscriber string `query:"subscriber" doc:"An IMSI, MSISDN or MAC address"`
		Node       string `query:"node" enum:",a,b"`
		Type       string `query:"type" enum:",auth,attach,detach,recovery,admin,ha,config"`
		Result     string `query:"result"`
		AP         string `query:"ap"`
		SSID       string `query:"ssid"`
		From       string `query:"from" doc:"RFC 3339"`
		To         string `query:"to" doc:"RFC 3339"`
		Offset     int    `query:"offset" minimum:"0"`
		Limit      int    `query:"limit" minimum:"0" maximum:"1000"`
	}
	parseT := func(v string) (time.Time, error) {
		if v == "" {
			return time.Time{}, nil
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return t, problem(http.StatusUnprocessableEntity, "cluster.invalid", "from and to are RFC 3339 times")
		}
		return t, nil
	}
	hist := func() (*agwhistory.Service, error) {
		if s.d.AgwHistory == nil {
			return nil, huma.Error503ServiceUnavailable("the Wi-Fi gateway history is not running (its store could not be opened)")
		}
		return s.d.AgwHistory, nil
	}

	huma.Register(s.api, huma.Operation{OperationID: "listAgwHistory", Method: http.MethodGet, Path: "/agw/history/events", Tags: tags,
		Summary: "The gateway's stored events (authentications, sessions, recoveries, admin, HA, config), newest first"},
		func(ctx context.Context, in *historyIn) (*struct{ Body AgwHistoryList }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			h, err := hist()
			if err != nil {
				return nil, err
			}
			from, err := parseT(in.From)
			if err != nil {
				return nil, err
			}
			to, err := parseT(in.To)
			if err != nil {
				return nil, err
			}
			items, n, err := h.Store().List(ctx, agwhistory.Filter{Subscriber: in.Subscriber, Node: in.Node, Type: in.Type, Result: in.Result, AP: in.AP, SSID: in.SSID, From: from, To: to, Offset: in.Offset, Limit: in.Limit})
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body AgwHistoryList }{Body: AgwHistoryList{Items: items, Total: n}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getAgwTimeline", Method: http.MethodGet, Path: "/agw/history/timeline", Tags: tags,
		Summary: "One subscriber's timeline: its events oldest first, with the access points, SSIDs and MAC addresses it used"},
		func(ctx context.Context, in *struct {
			Subscriber string `query:"subscriber" required:"true" minLength:"1" doc:"An IMSI, MSISDN or MAC address"`
			From       string `query:"from"`
			To         string `query:"to"`
		}) (*struct{ Body agwhistory.AgwTimeline }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			h, err := hist()
			if err != nil {
				return nil, err
			}
			from, err := parseT(in.From)
			if err != nil {
				return nil, err
			}
			to, err := parseT(in.To)
			if err != nil {
				return nil, err
			}
			t, err := h.Store().Timeline(ctx, in.Subscriber, from, to)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body agwhistory.AgwTimeline }{Body: *t}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getAgwHistoryStatus", Method: http.MethodGet, Path: "/agw/history/status", Tags: tags,
		Summary: "The gateway history's size, retention and last read"},
		func(ctx context.Context, _ *struct{}) (*struct{ Body agwhistory.AgwHistoryStatus }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			h, err := hist()
			if err != nil {
				return nil, err
			}
			st, err := h.Status(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body agwhistory.AgwHistoryStatus }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putAgwHistoryRetention", Method: http.MethodPut, Path: "/agw/history/retention", Tags: tags,
		Summary: "Change how long and how much the gateway history keeps", Description: "Audited as agw.history.retention."},
		func(ctx context.Context, in *struct{ Body agwhistory.AgwRetention }) (*struct{ Body agwhistory.AgwHistoryStatus }, error) {
			if _, err := require(ctx, auth.PermClusterControl); err != nil {
				return nil, err
			}
			h, err := hist()
			if err != nil {
				return nil, err
			}
			st, err := h.SetRetention(ctx, in.Body)
			aud(ctx, "agw.history.retention", err, map[string]any{"days": in.Body.Days, "size_mb": in.Body.SizeMB})
			if err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "cluster.invalid", err.Error())
			}
			return &struct{ Body agwhistory.AgwHistoryStatus }{Body: *st}, nil
		})
}

// publicBase is EasyManager's address as the browser reached it (a phone on the same network reaches it there too),
// else the configured web URL.
func (s *Server) publicBase(ctx context.Context) string {
	if s.d.Config.Owner.WebURL != "" {
		return strings.TrimSuffix(s.d.Config.Owner.WebURL, "/")
	}
	ri, _ := ctx.Value(requestInfoKey).(requestInfo)
	if ri.host == "" {
		return ""
	}
	return "https://" + ri.host
}
