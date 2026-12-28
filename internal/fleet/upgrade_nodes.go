package fleet

// The nodes of the packet core, EasyIMS and EasyDNS as the release-push upgrade reaches them: the node API with
// EasyManager's owner token over the node's pinned certificate (the same path as the API forwarder, so it works on a
// standby through the standby node scope). The contract is each product's docs/guides/upgrade.md:
//
//	GET    /system/releases                 what is staged, installed and previous
//	POST   /system/releases                 the tarball, X-Release-SHA256, optional X-Release-Signature
//	POST   /system/upgrade {version, ...}   202 {job_id}; the active node of a pair refuses without force
//	GET    /system/upgrade                  the last install or rollback job (read from its job file)
//	POST   /system/upgrade/rollback         the previous release again
//
// Everything that depends on those shapes is in this file, read tolerantly.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
)

// NodeError is an error answer of a product node.
type NodeError struct {
	Status int
	Code   string
	Detail string
}

func (e *NodeError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("the node answered %d", e.Status)
	}
	return fmt.Sprintf("the node answered %d: %s", e.Status, e.Detail)
}

// productNodes are the nodes of one product kind (core, ims or dns).
type productNodes struct {
	s     *Service
	kind  string
	store *relstore.Store
}

// ProductNodes returns the upgrade view of a product's nodes.
func (s *Service) ProductNodes(kind string, store *relstore.Store) UpgradeNodes {
	return &productNodes{s: s, kind: kind, store: store}
}

func (p *productNodes) Letters() []string {
	_, pairs, err := loadModel(context.Background(), p.s.o.DB)
	if err != nil {
		return nil
	}
	pair := findPair(pairs, p.kind)
	if pair == nil || pair.State == "absent" || len(pair.Nodes) == 0 {
		return nil
	}
	if !pair.Paired && len(pair.Nodes) == 1 {
		return []string{pair.Nodes[0].Letter}
	}
	return []string{"a", "b"}
}

// do calls a node with a JSON body and decodes a JSON answer.
func (p *productNodes) do(ctx context.Context, node, method, path string, in, out any) error {
	return p.doSeg(ctx, p.kind+"-"+node, method, path, in, out)
}

// doSeg is do for a console segment (core, core-a, ...).
func (p *productNodes) doSeg(ctx context.Context, seg, method, path string, in, out any) error {
	var body io.Reader
	var length int64 = -1
	hdr := http.Header{}
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, length = strings.NewReader(string(b)), int64(len(b))
		hdr.Set("Content-Type", "application/json")
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, _, err := p.s.productStream(cctx, seg, method, path, "", "", length, body, hdr, 0, false)
	if err != nil {
		return err
	}
	return readNode(resp, out)
}

func readNode(resp *http.Response, out any) error {
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var pd struct {
			Detail string `json:"detail"`
			Code   string `json:"code"`
		}
		_ = json.Unmarshal(raw, &pd)
		return &NodeError{Status: resp.StatusCode, Code: pd.Code, Detail: truncate(pd.Detail, 300)}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

type haStatusRead struct {
	Paired bool `json:"paired"`
	Status struct {
		Role        string `json:"role"`
		Maintenance bool   `json:"maintenance"`
		Eligible    bool   `json:"eligible"`
		NotEligible string `json:"not_eligible"`
		Health      struct {
			OK     bool   `json:"ok"`
			Detail string `json:"detail"`
		} `json:"health"`
	} `json:"status"`
	Stale bool `json:"stale"`
}

type releaseRow struct {
	Version string `json:"version"`
	Status  string `json:"status"`
}

// decodeReleases reads GET /system/releases: {releases, running_version, trusted_keys} (the products' shape), or a bare list.
func decodeReleases(raw []byte) (rows []releaseRow, running string, err error) {
	if json.Unmarshal(raw, &rows) == nil {
		return rows, "", nil
	}
	var obj struct {
		Releases []releaseRow `json:"releases"`
		Items    []releaseRow `json:"items"`
		Running  string       `json:"running_version"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, "", fmt.Errorf("the release list is not readable: %w", err)
	}
	return append(obj.Releases, obj.Items...), obj.Running, nil
}

// decodeUpgrade reads GET /system/upgrade: {running_version, last} (the products' shape), or the job itself.
func decodeUpgrade(raw []byte) (u nodeUpgradeRead, running string, found bool) {
	var w struct {
		Running string           `json:"running_version"`
		Last    *nodeUpgradeRead `json:"last"`
	}
	if json.Unmarshal(raw, &w) == nil && (w.Running != "" || w.Last != nil) {
		if w.Last == nil {
			return nodeUpgradeRead{}, w.Running, false
		}
		return *w.Last, w.Running, true
	}
	if json.Unmarshal(raw, &u) == nil && u.JobID != "" {
		return u, "", true
	}
	return nodeUpgradeRead{}, "", false
}

// releases reads GET /system/releases: the rows and the running version.
func (p *productNodes) releases(ctx context.Context, node string) ([]releaseRow, string, error) {
	var raw json.RawMessage
	if err := p.do(ctx, node, http.MethodGet, "/api/v1/system/releases", nil, &raw); err != nil {
		return nil, "", err
	}
	return decodeReleases(raw)
}

func (p *productNodes) State(ctx context.Context, node, version string) (NodeState, error) {
	var h haStatusRead
	if err := p.do(ctx, node, http.MethodGet, "/api/v1/ha/status", nil, &h); err != nil {
		return NodeState{}, err
	}
	st := NodeState{Role: "single"}
	if h.Paired {
		st.Role, st.Eligible, st.NotEligible, st.Maintenance = h.Status.Role, h.Status.Eligible, h.Status.NotEligible, h.Status.Maintenance
	}
	rows, running, err := p.releases(ctx, node)
	if err != nil {
		return NodeState{}, err
	}
	st.Version = running
	for _, r := range rows {
		if r.Status == "installed" && st.Version == "" {
			st.Version = r.Version
		}
		if r.Version == version {
			st.Staged = true
		}
	}
	if st.Version == "" {
		// a node that was installed before release bookkeeping: the version the product reports
		var sys struct {
			Version string `json:"version"`
		}
		if err := p.do(ctx, node, http.MethodGet, "/api/v1/system", nil, &sys); err == nil {
			st.Version = sys.Version
		}
	}
	for _, r := range rows {
		if r.Version == version && r.Status == "installed" {
			st.Staged = true
		}
	}
	return st, nil
}

func (p *productNodes) Health(ctx context.Context, node string) error {
	var h haStatusRead
	if err := p.do(ctx, node, http.MethodGet, "/api/v1/ha/status", nil, &h); err != nil {
		return err
	}
	if !h.Paired {
		return nil
	}
	if h.Stale {
		return errors.New("the HA controller's status is stale")
	}
	switch h.Status.Role {
	case "fault":
		return errors.New("the node is in fault")
	}
	if !h.Status.Health.OK {
		return fmt.Errorf("the HA check fails: %s", orStr(h.Status.Health.Detail, "a critical check does not pass"))
	}
	return nil
}

func (p *productNodes) Push(ctx context.Context, node string, rel *relstore.Release) error {
	f, _, err := p.store.Open(rel.ID)
	if err != nil {
		return err
	}
	defer f.Close()
	hdr := http.Header{}
	hdr.Set("X-Release-SHA256", rel.SHA256)
	resp, _, err := p.s.productStream(ctx, p.kind+"-"+node, http.MethodPost, "/api/v1/system/releases", "", "application/gzip", rel.Size, f, hdr, 0, false)
	if err != nil {
		return err
	}
	if err := readNode(resp, nil); err != nil {
		var ne *NodeError
		if errors.As(err, &ne) && ne.Status == http.StatusConflict && (ne.Code == "release.exists" || strings.Contains(strings.ToLower(ne.Detail), "already")) {
			return nil // staged by an earlier run
		}
		return err
	}
	return nil
}

func (p *productNodes) Install(ctx context.Context, node string, o InstallOpts) (string, error) {
	var r struct {
		JobID string `json:"job_id"`
	}
	if o.Rollback {
		if err := p.do(ctx, node, http.MethodPost, "/api/v1/system/upgrade/rollback", map[string]any{"restore_backup": false}, &r); err != nil {
			return "", err
		}
		return r.JobID, nil
	}
	cur, _ := p.State(ctx, node, o.Version)
	body := map[string]any{"version": o.Version, "safety_backup": true}
	if cur.Version != "" {
		body["expect_current"] = cur.Version
	}
	if o.Force {
		body["force"] = true
	}
	if err := p.do(ctx, node, http.MethodPost, "/api/v1/system/upgrade", body, &r); err != nil {
		return "", err
	}
	return r.JobID, nil
}

type nodeUpgradeRead struct {
	JobID  string `json:"job_id"`
	State  string `json:"state"`
	Step   string `json:"step"`
	Error  string `json:"error"`
	Result *struct {
		RolledBack bool `json:"rolled_back"`
	} `json:"result"`
}

func (p *productNodes) Progress(ctx context.Context, node, jobID string) (NodeJob, error) {
	var raw json.RawMessage
	if err := p.do(ctx, node, http.MethodGet, "/api/v1/system/upgrade", nil, &raw); err != nil {
		var ne *NodeError
		if errors.As(err, &ne) && ne.Status == http.StatusNotFound {
			return NodeJob{State: "unknown"}, nil
		}
		return NodeJob{}, err
	}
	u, _, found := decodeUpgrade(raw)
	if !found {
		return NodeJob{State: "unknown"}, nil
	}
	return mapNodeJob(u, jobID), nil
}

// mapNodeJob turns a node's upgrade state into the orchestrator's; a record of another job reads as unknown (the
// installed version then decides).
func mapNodeJob(u nodeUpgradeRead, jobID string) NodeJob {
	if jobID != "" && u.JobID != "" && u.JobID != jobID {
		return NodeJob{State: "unknown"}
	}
	j := NodeJob{Error: u.Error, Step: u.Step}
	switch u.State {
	case "succeeded":
		j.State = "succeeded"
		if u.Result != nil && u.Result.RolledBack {
			// the install ran, its health gate failed and the node put the previous binaries back
			j.State, j.RolledBack, j.Error = "failed", true, orStr(u.Error, "the health gates failed after the install")
		}
	case "failed", "reverted", "canceled":
		j.State = "failed"
		j.RolledBack = (u.Result != nil && u.Result.RolledBack) || strings.Contains(u.Error, "rolled back to")
		if u.State == "reverted" {
			j.State = "reverted"
		}
	case "queued", "running", "awaiting_confirm":
		j.State = "running"
	default:
		j.State = "unknown"
	}
	return j
}

// activeNode is the letter of the pair's active node, read from the nodes themselves.
func (p *productNodes) activeNode(ctx context.Context) (string, error) {
	for _, n := range p.Letters() {
		var h haStatusRead
		if err := p.do(ctx, n, http.MethodGet, "/api/v1/ha/status", nil, &h); err != nil {
			continue
		}
		if !h.Paired || h.Status.Role == "active" {
			return n, nil
		}
	}
	return "", errors.New("no node of the pair answers as the active node")
}

func (p *productNodes) Maintenance(ctx context.Context, on bool, reason string) error {
	n, err := p.activeNode(ctx)
	if err != nil {
		return err
	}
	return p.do(ctx, n, http.MethodPost, "/api/v1/ha/maintenance", map[string]any{"on": on, "reason": reason}, nil)
}

func (p *productNodes) MakeActive(ctx context.Context, node string) error {
	out, err := p.s.Switchover(ctx, p.kind, node)
	if err != nil {
		return err
	}
	if !out.Accepted {
		return errors.New(orStr(out.Reason, "refused"))
	}
	return nil
}

// Load reads the Overview's Radio and Voice card: UEs and data sessions for the packet core, registrations for EasyIMS.
// EasyDNS carries no sessions. The products do not report calls in progress, so Calls stays 0 and Note says so.
func (p *productNodes) Load(ctx context.Context) (Load, error) {
	return loadFromOverview(p.kind, p.s.ServiceOverview(ctx)), nil
}

func loadFromOverview(kind string, o ServiceOverview) Load {
	l := Load{Note: "calls in progress are not reported by the product: registrations and sessions stand in"}
	if kind == cluster.KindDNS {
		return Load{Known: true, Note: "EasyDNS carries no sessions"}
	}
	for _, f := range o.Features {
		if f.Value == nil {
			continue
		}
		switch {
		case kind == cluster.KindCore && f.Key == Feat4G, kind == cluster.KindCore && f.Key == Feat5G:
			// UEs are sessions too, but the data feature counts the user-plane sessions: do not count a UE twice
		case kind == cluster.KindCore && f.Key == FeatData:
			l.Sessions += *f.Value
			l.Known = true
		case kind == cluster.KindIMS && (f.Key == FeatVoLTE || f.Key == FeatVoNR || f.Key == FeatVoWiFi):
			l.Sessions += *f.Value
			l.Known = true
		}
	}
	return l
}
