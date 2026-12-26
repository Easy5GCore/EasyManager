package api

// EasyManager's own pair as the upgrade orchestrator's nodes (fleet.UpgradeNodes). The job runs on one node; that node
// is "self", the other one is "peer" and is reached over HTTPS, pinned to its certificate, with a bearer token that
// works on a standby (the database is replicated): the caller's own, or the peer_token it gave. The standby serves
// exactly the operations this needs (ha_standby_upgrade.go). A single EasyManager is one node: self.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/Easy5GCore/EasyManager/internal/fleet"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
	"github.com/Easy5GCore/EasyManager/internal/selfupgrade"
	"github.com/Easy5GCore/EasyManager/internal/version"
)

// bearerOf is the API token in an Authorization header ("" for a session or none): the token is passed on to the other
// node of the pair, which a session cookie cannot be.
func bearerOf(h string) string {
	if t, ok := strings.CutPrefix(h, "Bearer "); ok && strings.HasPrefix(strings.TrimSpace(t), "emgr_") {
		return strings.TrimSpace(t)
	}
	return ""
}

// PeerEndpoint is the other node of the pair: its API base and the pin of its certificate.
type PeerEndpoint func() (base, pin string)

type managerNodes struct {
	s      *Server
	token  string
	self   string
	peer   string
	paired bool
	base   string
	hc     *http.Client
}

func (s *Server) managerNodes(ctx context.Context, bearer, peerToken string) (*managerNodes, error) {
	m := &managerNodes{s: s, self: "a", token: nonEmptyStr(peerToken, bearer)}
	if s.d.SelfUpgrade == nil {
		return nil, huma.Error503ServiceUnavailable("this node's upgrade helper is not set up")
	}
	if s.d.HA == nil {
		return m, nil
	}
	n, err := s.d.HA.node()
	if err != nil {
		return nil, err
	}
	if n == nil {
		return m, nil
	}
	m.paired, m.self, m.peer = true, string(n.ID), string(n.Peer.ID)
	if s.d.HA.Peer == nil {
		return nil, problem(http.StatusConflict, "upgrade.peer", "this node does not know how to reach the other node of the pair")
	}
	base, pin := s.d.HA.Peer()
	if base == "" || pin == "" {
		return nil, problem(http.StatusConflict, "upgrade.peer", "the other node's address or certificate pin is not known yet")
	}
	if m.token == "" {
		return nil, problem(http.StatusUnprocessableEntity, "upgrade.peer_token", "an EasyManager pair needs an API token valid on the other node: call with a bearer token, or give peer_token (a service account with system.write)")
	}
	m.base = base
	m.hc = pinnedHTTP(pin)
	m.hc.Timeout = 30 * time.Minute // a release upload takes as long as it takes
	return m, nil
}

func nonEmptyStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (m *managerNodes) Letters() []string {
	if m.paired {
		return []string{"a", "b"}
	}
	return []string{"a"}
}

// UpgradeCaps: EasyManager's own pair.
func (m *managerNodes) StopAfterSwitch() bool     { return true }
func (m *managerNodes) Detached(node string) bool { return node == m.self }
func (m *managerNodes) NoMaintenance() bool       { return true }

func (m *managerNodes) isSelf(node string) bool { return node == m.self }

// peerDo calls the other node's standby-scope API with the token.
func (m *managerNodes) peerDo(ctx context.Context, method, path string, hdr http.Header, length int64, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(m.base, "/")+path, body)
	if err != nil {
		return err
	}
	if body != nil && length >= 0 {
		req.ContentLength = length
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+m.token)
	req.Header.Set("Accept", "application/json")
	resp, err := m.hc.Do(req)
	if err != nil {
		return fmt.Errorf("the other node does not answer: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		var pd struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(raw, &pd)
		return fmt.Errorf("the other node answered %d: %s", resp.StatusCode, pd.Detail)
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (m *managerNodes) State(ctx context.Context, node, ver string) (fleet.NodeState, error) {
	if m.isSelf(node) {
		st := fleet.NodeState{Role: "single", Version: m.s.d.SelfUpgrade.Version}
		if _, err := os.Stat(filepath.Join(m.s.d.SelfUpgrade.Env.StagedDir(ver), "install.sh")); err == nil {
			st.Staged = true
		}
		if m.paired && m.s.d.HA != nil {
			v := m.s.d.HA.view()
			st.Role, st.Eligible = v.Role, v.Eligible
		}
		return st, nil
	}
	var role HARole
	if err := m.peerDo(ctx, http.MethodGet, "/api/v1/ha/role", nil, -1, nil, &role); err != nil {
		return fleet.NodeState{}, err
	}
	st := fleet.NodeState{Role: role.Role, Version: role.Version, Eligible: role.Role == "standby" && !role.PeerLost}
	var rel StandbyReleaseList
	if err := m.peerDo(ctx, http.MethodGet, "/api/v1/system/releases", nil, -1, nil, &rel); err != nil {
		return fleet.NodeState{}, err
	}
	for _, r := range rel.Releases {
		if r.Product == relstore.KindManager && r.Version == ver {
			st.Staged = true
		}
	}
	return st, nil
}

func (m *managerNodes) Push(ctx context.Context, node string, rel *relstore.Release) error {
	if m.isSelf(node) {
		return nil // the store is this node's own
	}
	f, _, err := m.s.d.Releases.Open(rel.ID)
	if err != nil {
		return err
	}
	defer f.Close()
	hdr := http.Header{}
	hdr.Set("X-Release-SHA256", rel.SHA256)
	hdr.Set("Content-Type", "application/gzip")
	err = m.peerDo(ctx, http.MethodPost, "/api/v1/system/releases", hdr, rel.Size, f, nil)
	if err != nil && strings.Contains(err.Error(), "409") {
		return nil // staged by an earlier run
	}
	return err
}

func (m *managerNodes) Install(ctx context.Context, node string, o fleet.InstallOpts) (string, error) {
	actor := hostjob.Actor{Type: "manager", ID: "easymanager", Via: "cluster.upgrade"}
	if m.isSelf(node) {
		var j *hostjob.Job
		var err error
		if o.Rollback {
			j, err = m.s.d.SelfUpgrade.StartRollback(false, actor, "")
		} else {
			j, err = m.s.d.SelfUpgrade.Start(o.Version, true, actor, "")
		}
		if err != nil {
			return "", err
		}
		return j.Request.ID, nil
	}
	var r struct {
		JobID string `json:"job_id"`
	}
	hdr := http.Header{}
	hdr.Set("Content-Type", "application/json")
	if o.Rollback {
		b, _ := json.Marshal(map[string]any{"confirm": true})
		err := m.peerDo(ctx, http.MethodPost, "/api/v1/system/upgrade/rollback", hdr, int64(len(b)), bytes.NewReader(b), &r)
		return r.JobID, err
	}
	b, _ := json.Marshal(map[string]any{"version": o.Version, "safety_backup": true, "expect_current": ""})
	err := m.peerDo(ctx, http.MethodPost, "/api/v1/system/upgrade", hdr, int64(len(b)), bytes.NewReader(b), &r)
	return r.JobID, err
}

func (m *managerNodes) Progress(ctx context.Context, node, jobID string) (fleet.NodeJob, error) {
	var u *selfupgrade.Upgrade
	if m.isSelf(node) {
		var err error
		if u, err = m.s.d.SelfUpgrade.Last(); err != nil {
			return fleet.NodeJob{}, err
		}
	} else {
		var st SystemUpgradeStatus
		if err := m.peerDo(ctx, http.MethodGet, "/api/v1/system/upgrade", nil, -1, nil, &st); err != nil {
			return fleet.NodeJob{}, err
		}
		u = st.Last
	}
	if u == nil || (jobID != "" && u.JobID != jobID) {
		return fleet.NodeJob{State: "unknown"}, nil
	}
	j := fleet.NodeJob{Error: u.Error, Step: u.Step}
	switch u.State {
	case "succeeded":
		j.State = "succeeded"
	case "failed", "canceled":
		j.State = "failed"
		j.RolledBack = strings.Contains(u.Error, "is back on")
	case "queued", "running", "awaiting_confirm":
		j.State = "running"
	default:
		j.State = "unknown"
	}
	return j, nil
}

func (m *managerNodes) Health(ctx context.Context, node string) error {
	if m.isSelf(node) {
		if m.s.d.DB != nil {
			return m.s.d.DB.PingContext(ctx)
		}
		return nil
	}
	return m.peerDo(ctx, http.MethodGet, "/healthz", nil, -1, nil, nil)
}

func (m *managerNodes) Maintenance(context.Context, bool, string) error { return nil }

func (m *managerNodes) MakeActive(ctx context.Context, node string) error {
	if m.s.d.HA == nil {
		return errors.New("not a pair")
	}
	if m.isSelf(node) {
		return errors.New("only the standby node is made active from the active one")
	}
	res, err := m.s.d.HA.Control.Switchover(ctx)
	if err != nil {
		return err
	}
	if !res.Accepted {
		return errors.New(nonEmptyStr(res.Reason, "refused"))
	}
	return nil
}

func (m *managerNodes) Load(context.Context) (fleet.Load, error) {
	return fleet.Load{Known: true, Note: "EasyManager is never in the cluster's data path"}, nil
}

// managerUpgradeProduct is EasyManager's own entry in the Upgrades view.
func (s *Server) managerUpgradeProduct(ctx context.Context, st *relstore.Store) *fleet.UpgradeProduct {
	if s.d.SelfUpgrade == nil {
		return nil
	}
	ents, _ := st.List(relstore.KindManager)
	ids := []string{}
	for _, e := range ents {
		ids = append(ids, e.ID)
	}
	p := &fleet.UpgradeProduct{Product: relstore.KindManager, Name: "EasyManager", Owned: true, Releases: ids, Nodes: []fleet.UpgradeNode{},
		Load:    fleet.Load{Known: true, Note: "EasyManager is never in the cluster's data path"},
		Warning: "The API restarts and the web UI is unavailable for about a minute; the cluster keeps running"}
	self := fleet.UpgradeNode{Node: "a", Role: "single", Version: version.Version}
	if s.d.HA != nil {
		if n, _ := s.d.HA.node(); n != nil {
			p.Single = false
			self.Node, self.Role = string(n.ID), s.d.HA.role().Role
			p.Nodes = append(p.Nodes, self)
			peer := fleet.UpgradeNode{Node: string(n.Peer.ID)}
			if s.d.HA.Peer != nil {
				if base, pin := s.d.HA.Peer(); base != "" && pin != "" {
					m := &managerNodes{s: s, base: base, hc: pinnedHTTP(pin)}
					var role HARole
					if err := m.peerDo(ctx, http.MethodGet, "/api/v1/ha/role", nil, -1, nil, &role); err != nil {
						peer.Error = err.Error()
					} else {
						peer.Role, peer.Version = role.Role, role.Version
					}
				}
			}
			p.Nodes = append(p.Nodes, peer)
			if self.Node == "b" {
				p.Nodes[0], p.Nodes[1] = p.Nodes[1], p.Nodes[0]
			}
			return p
		}
	}
	p.Single = true
	p.Nodes = append(p.Nodes, self)
	return p
}
