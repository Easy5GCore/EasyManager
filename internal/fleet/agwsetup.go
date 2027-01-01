package fleet

// Add Product: Wi-Fi Gateway. Once EasyManager holds the gateway node(s) (claimed at install with a preseed, or with
// an owner code), one job sets the gateway up entirely through the nodes' management API:
//
//	check the nodes; bring the kit to the chosen commit (POST /api/v1/upgrade, ref and expected_commit); write the
//	site settings (PUT /api/v1/settings); apply them (POST /api/v1/settings/apply, then confirm the network); wait for
//	the gateway daemon; pair the two nodes (the canonical join-code pairing, AgwPair); and give the packet core
//	the gateway's S2a sources (twag.nodes in the core plan, through the core's own plan path).
//
// Every step is idempotent: the job can run again after a failure and picks up where the nodes are.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// AgwSetupRequest asks for the setup.
type AgwSetupRequest struct {
	// Common are the site keys every node gets (TWAG_IP, AAA_IP, PGW_GTPC_IP, MCC, MNC, ACCESS_MODE, ...).
	Common map[string]string
	// Nodes are each node's own keys (NODE_NAME, MGMT_IP, TRANSIT_IF, TRANSIT_IP, NODE_LOOPBACK, ...), by letter.
	Nodes map[string]map[string]string
	// Ref and Commit: the kit the nodes are brought to first (empty: they keep theirs).
	Ref, Commit string
	// Pair: pair the two nodes at the end (nil: leave them single, pair later on High Availability).
	Pair *EpdgBootstrapRequest
	// Core: add the nodes' S2a sources to the packet core's twag.nodes and switch the core's TWAG side on.
	Core bool
	// AcknowledgeCoreRisks accepts the network risks the core's preview lists for that change.
	AcknowledgeCoreRisks bool
	By                   uint64
}

// agwSiteKey is a site key name: upper case letters, digits and underscores.
func agwSiteKey(k string) bool {
	if k == "" || len(k) > 64 {
		return false
	}
	for _, c := range k {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// agwNodeOnlyKeys are the keys that must differ per node (never in Common).
var agwNodeOnlyKeys = []string{"NODE_NAME", "MGMT_IP", "TRANSIT_IP", "NODE_LOOPBACK", "NODE_ID", "PEER_NODE_NAME", "PEER_MGMT_IP", "PEER_TRANSIT_IP", "PEER_LOOPBACK"}

func checkAgwSetup(in AgwSetupRequest, owned []string) error {
	if len(in.Nodes) == 0 {
		return errors.New("name at least one node (a, or a and b)")
	}
	for l, kv := range in.Nodes {
		if l != "a" && l != "b" {
			return fmt.Errorf("the nodes are a and b, not %q", l)
		}
		if !slices.Contains(owned, l) {
			return fmt.Errorf("EasyManager does not hold node %s yet: install the kit with the preseed (or claim it with its owner code) first", up(l))
		}
		for k := range kv {
			if !agwSiteKey(k) {
				return fmt.Errorf("node %s: %q is not a site key", up(l), k)
			}
		}
	}
	for k := range in.Common {
		if !agwSiteKey(k) {
			return fmt.Errorf("%q is not a site key", k)
		}
		if slices.Contains(agwNodeOnlyKeys, k) {
			return fmt.Errorf("%s is set per node, not for every node", k)
		}
	}
	if in.Commit != "" && !fullCommit.MatchString(in.Commit) {
		return errors.New("commit is the full 40-character commit the ref must resolve to")
	}
	if in.Pair != nil {
		if len(in.Nodes) != 2 {
			return errors.New("pairing needs both nodes, a and b")
		}
		if err := checkAgwPairRequest(*in.Pair); err != nil {
			return err
		}
	}
	if len(in.Nodes) == 2 {
		for _, k := range []string{"NODE_NAME", "MGMT_IP"} {
			if a, b := in.Nodes["a"][k], in.Nodes["b"][k]; a != "" && a == b {
				return fmt.Errorf("both nodes have the same %s (%s): they must differ", k, a)
			}
		}
	}
	return nil
}

// AgwSetup is one setup job.
type AgwSetup struct {
	API agwCalls
	U   *EpdgUpgrade // wait and upgrade helpers
	Req AgwSetupRequest
	// Core changes the core plan (the Service's coreSetTWAG; a fake in tests).
	Core func(ctx context.Context, detail func(string), sources []string, ack bool) error
	// Source gives the gateway the core as its cluster-diagram source (the
	// Service's provisionClusterSource; a fake in tests). Run only with Core.
	Source func(ctx context.Context, letters []string, detail func(string)) error
	// ClusterAGW gives the packet core the gateway pair's management addresses
	// so the core reads it for its own cluster diagram (the Service's
	// coreSetClusterAGW; a fake in tests). Run only with Core.
	ClusterAGW func(ctx context.Context, detail func(string), mgmt []string) error
	// Boot is the pairing when Req.Pair is set.
	Boot *AgwPair
	// Forget drops cached site values after a write.
	Forget func()

	ApplyTimeout, ServeTimeout time.Duration
}

func (a *AgwSetup) letters() []string {
	out := make([]string, 0, len(a.Req.Nodes))
	for l := range a.Req.Nodes {
		out = append(out, l)
	}
	sort.Strings(out)
	return out
}

// Steps are the job's steps.
func (a *AgwSetup) Steps() []jobs.Step {
	st := func(name string, f func(context.Context, func(string)) error) jobs.Step {
		return jobs.Step{Name: name, Do: func(sc *jobs.StepContext) error { return f(sc, sc.Detail) }}
	}
	out := []jobs.Step{st("Check the nodes", a.preflight)}
	if a.Req.Commit != "" {
		out = append(out, st("Bring the kit to "+short(a.Req.Commit), a.kit))
	}
	out = append(out,
		st("Write the site settings", a.write),
		st("Apply the settings and confirm the network", a.apply),
		st("Wait for the gateway daemon", a.serve))
	if a.Req.Pair != nil && a.Boot != nil {
		out = append(out, a.Boot.Steps()...)
	}
	if a.Req.Core && a.Core != nil {
		out = append(out, st("Give the packet core the gateway's S2a sources", a.core))
		if a.ClusterAGW != nil {
			out = append(out, st("Give the packet core the gateway pair for its cluster diagram", a.clusterAGW))
		}
		if a.Source != nil {
			out = append(out, st("Give the gateway the core as its cluster-diagram source", a.source))
		}
	}
	return out
}

func (a *AgwSetup) preflight(ctx context.Context, detail func(string)) error {
	if err := checkAgwSetup(a.Req, a.API.AgwOwnedNodes()); err != nil {
		return err
	}
	names := []string{}
	for _, l := range a.letters() {
		var v settingsView
		if err := a.API.AgwCall(ctx, l, http.MethodGet, "/api/v1/settings", nil, &v); err != nil {
			return fmt.Errorf("node %s cannot be read, so nothing was changed: %w", up(l), err)
		}
		if v.PendingConfirm != nil {
			return fmt.Errorf("node %s waits for a network confirm: confirm or revert it on its Site Settings page first", up(l))
		}
		names = append(names, fmt.Sprintf("node %s (%s)", up(l), firstNonEmpty(a.Req.Nodes[l]["NODE_NAME"], v.Values["NODE_NAME"], "no name yet")))
	}
	detail("EasyManager holds " + strings.Join(names, " and ") + "; both answer")
	return nil
}

func (a *AgwSetup) kit(ctx context.Context, detail func(string)) error {
	for _, l := range a.letters() {
		if err := a.U.upgradeNode(ctx, detail, l); err != nil {
			return err
		}
	}
	detail("The kit is at " + short(a.Req.Commit) + " on every node")
	return nil
}

// values are the keys node l gets: the common ones, then its own.
func (a *AgwSetup) values(l string) map[string]string {
	out := map[string]string{}
	for k, v := range a.Req.Common {
		out[k] = v
	}
	for k, v := range a.Req.Nodes[l] {
		out[k] = v
	}
	return out
}

func (a *AgwSetup) write(ctx context.Context, detail func(string)) error {
	for _, l := range a.letters() {
		var v settingsView
		if err := a.API.AgwCall(ctx, l, http.MethodGet, "/api/v1/settings", nil, &v); err != nil {
			return fmt.Errorf("node %s: %w", up(l), err)
		}
		want := a.values(l)
		changed := map[string]string{}
		for k, x := range want {
			if v.Values[k] != x {
				changed[k] = x
			}
		}
		if len(changed) == 0 {
			detail("Node " + up(l) + " has these settings already")
			continue
		}
		var out settingsView
		if err := a.API.AgwCall(ctx, l, http.MethodPut, "/api/v1/settings", map[string]any{"values": changed, "hash": v.Hash, "accept_hand_edits": true}, &out); err != nil {
			return fmt.Errorf("node %s refused the settings: %w", up(l), err)
		}
		if len(out.Validation) > 0 {
			return fmt.Errorf("node %s: the settings do not validate: %s", up(l), strings.Join(out.Validation, "; "))
		}
		keys := make([]string, 0, len(changed))
		for k := range changed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		detail(fmt.Sprintf("Node %s: %d keys written (%s)", up(l), len(keys), strings.Join(keys, ", ")))
	}
	if a.Forget != nil {
		a.Forget()
	}
	return nil
}

func (a *AgwSetup) apply(ctx context.Context, detail func(string)) error {
	for _, l := range a.letters() {
		var r struct {
			JobID string `json:"job_id"`
		}
		if err := a.API.AgwCall(ctx, l, http.MethodPost, "/api/v1/settings/apply", map[string]any{}, &r); err != nil {
			return fmt.Errorf("node %s refused to apply: %w", up(l), err)
		}
		if r.JobID != "" {
			if err := agwWaitJob(ctx, a.U, l, r.JobID, "applying the settings", a.ApplyTimeout); err != nil {
				return err
			}
		}
		var v settingsView
		if err := a.API.AgwCall(ctx, l, http.MethodGet, "/api/v1/settings", nil, &v); err == nil && v.PendingConfirm != nil {
			if err := a.API.AgwCall(ctx, l, http.MethodPost, "/api/v1/settings/confirm", map[string]any{}, nil); err != nil {
				return fmt.Errorf("node %s: the network change could not be confirmed (it reverts on its own): %w", up(l), err)
			}
			detail("Node " + up(l) + ": applied, the network change is confirmed")
			continue
		}
		detail("Node " + up(l) + ": applied")
	}
	return nil
}

func (a *AgwSetup) serve(ctx context.Context, detail func(string)) error {
	for _, l := range a.letters() {
		var st agwStatus
		err := a.U.until(ctx, a.ServeTimeout, func() error {
			if err := a.API.AgwCall(ctx, l, http.MethodGet, "/api/v1/status", nil, &st); err != nil {
				return err
			}
			if st.Twag == nil {
				return fmt.Errorf("node %s: the gateway daemon does not answer yet: %s", up(l), st.TwagError)
			}
			return nil
		})
		if err != nil {
			return err
		}
		sta := "STa to the AAA is open"
		if !st.Twag.staUp() {
			sta = "STa to the AAA is not open yet (" + firstNonEmpty(st.Twag.STa.LastError, st.Twag.STa.State, "no state") + "): check AAA_IP and that the AAA takes the node as a Diameter peer"
		}
		detail(fmt.Sprintf("Node %s: the gateway daemon runs (%s); %s", up(l), firstNonEmpty(st.Twag.Build.Version, short(st.Kit.Commit)), sta))
	}
	return nil
}

// S2aSources are the addresses the nodes send S2a from: NODE_LOOPBACK (S2A_SOURCE=node, the default) or TWAG_IP
// (S2A_SOURCE=service), from each node's site values.
func S2aSources(sites map[string]map[string]string) []string {
	var out []string
	letters := make([]string, 0, len(sites))
	for l := range sites {
		letters = append(letters, l)
	}
	sort.Strings(letters)
	for _, l := range letters {
		v := sites[l]
		src := v["NODE_LOOPBACK"]
		if v["S2A_SOURCE"] == "service" {
			src = v["TWAG_IP"]
		}
		if ip, err := netip.ParseAddr(src); err == nil && ip.Is4() && !slices.Contains(out, ip.String()) {
			out = append(out, ip.String())
		}
	}
	return out
}

func (a *AgwSetup) core(ctx context.Context, detail func(string)) error {
	sites := map[string]map[string]string{}
	for _, l := range a.letters() {
		var v settingsView
		if err := a.API.AgwCall(ctx, l, http.MethodGet, "/api/v1/settings", nil, &v); err != nil {
			return fmt.Errorf("node %s: %w", up(l), err)
		}
		sites[l] = v.Values
	}
	src := S2aSources(sites)
	if len(src) == 0 {
		return errors.New("no node has an S2a source address (NODE_LOOPBACK, or TWAG_IP with S2A_SOURCE=service)")
	}
	return a.Core(ctx, detail, src, a.Req.AcknowledgeCoreRisks)
}

func (a *AgwSetup) source(ctx context.Context, detail func(string)) error {
	return a.Source(ctx, a.letters(), detail)
}

// agwMgmtAddrs reads each node's management address (MGMT_IP) from its site.
func (a *AgwSetup) agwMgmtAddrs(ctx context.Context) ([]string, error) {
	var mgmt []string
	for _, l := range a.letters() {
		var v settingsView
		if err := a.API.AgwCall(ctx, l, http.MethodGet, "/api/v1/settings", nil, &v); err != nil {
			return nil, fmt.Errorf("node %s: %w", up(l), err)
		}
		if ip := v.Values["MGMT_IP"]; ip != "" && !slices.Contains(mgmt, ip) {
			mgmt = append(mgmt, ip)
		}
	}
	return mgmt, nil
}

func (a *AgwSetup) clusterAGW(ctx context.Context, detail func(string)) error {
	mgmt, err := a.agwMgmtAddrs(ctx)
	if err != nil {
		return err
	}
	return a.ClusterAGW(ctx, detail, mgmt)
}

// StartAgwSetup starts the Add Product job.
func (s *Service) StartAgwSetup(ctx context.Context, in AgwSetupRequest) (uint64, error) {
	if err := checkAgwSetup(in, s.AgwOwnedNodes()); err != nil {
		return 0, &InputError{err.Error()}
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.agwJobRunning(ctx) != 0 {
		return 0, ErrAgwJobRunning
	}
	u := NewEpdgUpgrade(agwKit{s}, in.Ref, in.Commit)
	if in.Ref == "" {
		u.Ref = in.Commit
	}
	a := &AgwSetup{API: s, U: u, Req: in, ApplyTimeout: 15 * time.Minute, ServeTimeout: 3 * time.Minute, Forget: s.agwSites.forget}
	a.Core = func(ctx context.Context, detail func(string), sources []string, ack bool) error {
		return s.coreSetTWAG(ctx, u, detail, sources, ack)
	}
	a.Source = s.provisionClusterSource
	a.ClusterAGW = s.coreSetClusterAGW
	if in.Pair != nil {
		a.Boot = NewAgwPair(s, *in.Pair)
		a.Boot.Log = s.o.Log
	}
	nodes := a.letters()
	title := "Set up the Wi-Fi gateway (node " + strings.ToUpper(strings.Join(nodes, " and ")) + ")"
	id, err := s.o.Jobs.Start(ctx, jobs.Spec{
		Kind: "agw.setup", Title: title, CreatedBy: in.By, Trigger: "Adopt and Own: Add Product",
		Input: map[string]any{"nodes": nodes, "commit": in.Commit, "pair": in.Pair != nil, "core": in.Core}, Steps: a.Steps(),
		Result: func(*jobs.StepContext) any { s.agwSites.forget(); s.PollSoon(); return map[string]any{"nodes": nodes} },
	})
	if err != nil {
		return 0, err
	}
	s.upgradeMu.Lock()
	s.agwSetupJob = id
	s.upgradeMu.Unlock()
	return id, nil
}

// coreSetTWAG adds the gateway's S2a sources to the core plan's twag.nodes and switches its TWAG side on, through the
// core's own plan path: the plan in force is read, changed, previewed (nothing saved) and deployed with the preview's
// expect; the core's job is followed to its end. Nothing is deployed when the plan has them already.
func (s *Service) coreSetTWAG(ctx context.Context, u *EpdgUpgrade, detail func(string), sources []string, ack bool) error {
	var st struct {
		Site    map[string]any `json:"site"`
		Applied map[string]any `json:"applied"`
	}
	if err := s.CoreCall(ctx, http.MethodGet, "/api/v1/core/site", nil, &st); err != nil {
		if errors.Is(err, ErrNotAdopted) {
			detail("No packet core is adopted: add " + strings.Join(sources, ", ") + " to the core's TWAG nodes once it is")
			return nil
		}
		return fmt.Errorf("the core plan cannot be read: %w", err)
	}
	site := st.Applied
	if site == nil {
		site = st.Site
	}
	if site == nil {
		return errors.New("the core has no plan yet: deploy the core first, then run the setup again")
	}
	changed, nodes := mergeTWAG(site, sources)
	if !changed {
		detail("The core plan serves trusted Wi-Fi from " + strings.Join(nodes, ", ") + " already")
		return nil
	}
	var pv corePreview
	if err := s.CoreCall(ctx, http.MethodPost, "/api/v1/core/preview", map[string]any{"site": site}, &pv); err != nil {
		return fmt.Errorf("the core's preview of the plan change failed: %w", err)
	}
	for _, p := range pv.Problems {
		if p.Severity == "error" {
			return fmt.Errorf("the core plan has an error with the TWAG change: %s: %s (fix it on the Packet Core's TWAG and Wi-Fi section, then run the setup again)", p.Field, p.Message)
		}
	}
	ackIDs := []string{}
	msgs := []string{}
	for _, r := range pv.Network.Risks {
		ackIDs = append(ackIDs, r.ID)
		msgs = append(msgs, r.Message)
	}
	if len(ackIDs) > 0 && !ack {
		return fmt.Errorf("the core's preview lists network risks (%s): run the setup again with the core risks acknowledged, or change the core plan by hand", strings.Join(msgs, "; "))
	}
	var dr struct {
		JobID any `json:"job_id"`
	}
	if err := s.CoreCall(ctx, http.MethodPost, "/api/v1/core/deploy", map[string]any{"site": site, "expect": pv.Expect, "acknowledge_risks": ackIDs}, &dr); err != nil {
		return fmt.Errorf("the core refused the plan change: %w", err)
	}
	id := fmt.Sprint(dr.JobID)
	if id == "" || id == "<nil>" {
		return errors.New("the core accepted the plan change without a job")
	}
	err := u.until(ctx, 20*time.Minute, func() error {
		var j struct {
			Status string `json:"status"`
			State  string `json:"state"`
			Error  string `json:"error"`
		}
		if err := s.CoreCall(ctx, http.MethodGet, "/api/v1/jobs/"+id, nil, &j); err != nil {
			return err
		}
		st := firstNonEmpty(j.Status, j.State)
		switch st {
		case "succeeded", "done":
			return nil
		case "failed", "rolled_back", "partial":
			return &stopError{fmt.Errorf("the core's deployment failed (%s): %s", st, j.Error)}
		}
		return errors.New("the core's deployment is " + st)
	})
	if err != nil {
		return err
	}
	detail("Core plan deployed: trusted Wi-Fi on, TWAG nodes " + strings.Join(nodes, ", "))
	return nil
}

// coreSetClusterAGW gives the packet core the gateway pair's management
// addresses (PUT /api/v1/ha/cluster/agw), so the core reads the pair for its
// own cluster diagram by polling each node's public role on :7846. The core
// plan never names the gateway (unlike the ePDG), so without this the core
// shows the gateway pair as unknown. Idempotent: it reads the core's current
// nodes first and writes only on a change; a core that is not adopted is not
// an error (the gateway is set up before its core).
func (s *Service) coreSetClusterAGW(ctx context.Context, detail func(string), mgmt []string) error {
	if len(mgmt) == 0 {
		return errors.New("no node has a management address (MGMT_IP)")
	}
	var cur struct {
		Nodes []string `json:"nodes"`
	}
	if err := s.CoreCall(ctx, http.MethodGet, "/api/v1/ha/cluster/agw", nil, &cur); err != nil {
		if errors.Is(err, ErrNotAdopted) {
			detail("No packet core is adopted: give it the gateway pair (PUT /ha/cluster/agw, " + strings.Join(mgmt, ", ") + ") once it is")
			return nil
		}
		return fmt.Errorf("the core's gateway cluster view cannot be read: %w", err)
	}
	if sameAddrSet(cur.Nodes, mgmt) {
		detail("The core reads the gateway pair at " + strings.Join(mgmt, ", ") + " already")
		return nil
	}
	if err := s.CoreCall(ctx, http.MethodPut, "/api/v1/ha/cluster/agw", map[string]any{"nodes": mgmt}, nil); err != nil {
		return fmt.Errorf("the core refused the gateway pair (PUT /ha/cluster/agw): %w", err)
	}
	detail("The core now reads the gateway pair for its cluster diagram at " + strings.Join(mgmt, ", "))
	return nil
}

// sameAddrSet reports whether a and b hold the same addresses, order aside.
func sameAddrSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	as := append([]string(nil), a...)
	bs := append([]string(nil), b...)
	sort.Strings(as)
	sort.Strings(bs)
	return slices.Equal(as, bs)
}

// mergeTWAG switches twag on in a core plan and adds the sources to twag.nodes (kept in order, deduplicated).
func mergeTWAG(site map[string]any, sources []string) (changed bool, nodes []string) {
	tw, _ := site["twag"].(map[string]any)
	if tw == nil {
		tw = map[string]any{}
		site["twag"] = tw
	}
	if on, _ := tw["enabled"].(bool); !on {
		tw["enabled"], changed = true, true
	}
	if cur, ok := tw["nodes"].([]any); ok {
		for _, v := range cur {
			if s, ok := v.(string); ok && s != "" && !slices.Contains(nodes, s) {
				nodes = append(nodes, s)
			}
		}
	}
	for _, s := range sources {
		if !slices.Contains(nodes, s) {
			nodes, changed = append(nodes, s), true
		}
	}
	list := make([]any, len(nodes))
	for i, n := range nodes {
		list[i] = n
	}
	tw["nodes"] = list
	return changed, nodes
}

// CoreTWAG is the packet core's trusted Wi-Fi side as the gateway pages show it.
type CoreTWAG struct {
	Adopted bool     `json:"adopted"`
	Enabled bool     `json:"enabled"`
	Nodes   []string `json:"nodes"`
	WifiDNN bool     `json:"wifi_dnn" doc:"The plan has a data network with purpose wifi"`
	Missing []string `json:"missing" doc:"The gateway's S2a sources the core's twag.nodes lacks"`
	Error   string   `json:"error,omitempty"`
}

// AgwCoreTWAG reads the core plan's twag block and compares it with the gateway's S2a sources.
func (s *Service) AgwCoreTWAG(ctx context.Context) *CoreTWAG {
	out := &CoreTWAG{Nodes: []string{}, Missing: []string{}}
	var st struct {
		Site    map[string]any `json:"site"`
		Applied map[string]any `json:"applied"`
	}
	if err := s.CoreCall(ctx, http.MethodGet, "/api/v1/core/site", nil, &st); err != nil {
		if !errors.Is(err, ErrNotAdopted) {
			out.Adopted, out.Error = true, err.Error()
		}
		return out
	}
	out.Adopted = true
	site := st.Applied
	if site == nil {
		site = st.Site
	}
	if tw, ok := site["twag"].(map[string]any); ok {
		out.Enabled, _ = tw["enabled"].(bool)
		if l, ok := tw["nodes"].([]any); ok {
			for _, v := range l {
				if s, ok := v.(string); ok {
					out.Nodes = append(out.Nodes, s)
				}
			}
		}
	}
	if dnns, ok := site["dnns"].([]any); ok {
		for _, d := range dnns {
			if m, ok := d.(map[string]any); ok && m["purpose"] == "wifi" {
				out.WifiDNN = true
			}
		}
	}
	sites := map[string]map[string]string{}
	for _, l := range s.AgwOwnedNodes() {
		var v settingsView
		if s.AgwCall(ctx, l, http.MethodGet, "/api/v1/settings", nil, &v) == nil {
			sites[l] = v.Values
		}
	}
	for _, src := range S2aSources(sites) {
		if !slices.Contains(out.Nodes, src) {
			out.Missing = append(out.Missing, src)
		}
	}
	return out
}

// StartAgwCoreHook starts a job that only gives the core the gateway's S2a sources (the Packet Core TWAG card's Fix).
func (s *Service) StartAgwCoreHook(ctx context.Context, ack bool, by uint64) (uint64, error) {
	owned := s.AgwOwnedNodes()
	if len(owned) == 0 {
		return 0, &InputError{"EasyManager holds no Wi-Fi gateway node"}
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.agwJobRunning(ctx) != 0 {
		return 0, ErrAgwJobRunning
	}
	u := NewEpdgUpgrade(agwKit{s}, "", "")
	readSites := func(sc *jobs.StepContext) (map[string]map[string]string, error) {
		sites := map[string]map[string]string{}
		for _, l := range owned {
			var v settingsView
			if err := s.AgwCall(sc, l, http.MethodGet, "/api/v1/settings", nil, &v); err != nil {
				return nil, fmt.Errorf("node %s: %w", up(l), err)
			}
			sites[l] = v.Values
		}
		return sites, nil
	}
	s2aStep := func(sc *jobs.StepContext) error {
		sites, err := readSites(sc)
		if err != nil {
			return err
		}
		src := S2aSources(sites)
		if len(src) == 0 {
			return errors.New("no node has an S2a source address (NODE_LOOPBACK, or TWAG_IP with S2A_SOURCE=service)")
		}
		return s.coreSetTWAG(sc, u, sc.Detail, src, ack)
	}
	diagramStep := func(sc *jobs.StepContext) error {
		sites, err := readSites(sc)
		if err != nil {
			return err
		}
		var mgmt []string
		for _, l := range owned {
			if ip := sites[l]["MGMT_IP"]; ip != "" && !slices.Contains(mgmt, ip) {
				mgmt = append(mgmt, ip)
			}
		}
		return s.coreSetClusterAGW(sc, sc.Detail, mgmt)
	}
	id, err := s.o.Jobs.Start(ctx, jobs.Spec{
		Kind: "agw.core", Title: "Give the packet core the Wi-Fi gateway's S2a sources", CreatedBy: by, Trigger: "Wi-Fi Gateway Overview",
		Steps: []jobs.Step{
			{Name: "Add the gateway nodes to the core's TWAG nodes", Do: s2aStep},
			{Name: "Give the packet core the gateway pair for its cluster diagram", Do: diagramStep},
		},
	})
	if err != nil {
		return 0, err
	}
	s.upgradeMu.Lock()
	s.agwSetupJob = id
	s.upgradeMu.Unlock()
	return id, nil
}
