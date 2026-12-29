package fleet

// Switching the ePDG pair between active-standby and dual-active mode as one EasyManager job (epdg-aa-phaseB-contract
// section 7). EasyManager runs the cross-node order; each node's own part (render the mode, restart its controller) is
// the kit's POST /api/v1/ha/mode, which the kit refuses unless the node is owned by EasyManager.
//
// To dual-active (a quiet moment: the control switchover drops the tunnels, which reconnect):
//
//  1. check both nodes (a kit with buckets, SWU_BUCKETS set the same on both, a healthy pair, EasyManager owns both);
//  2. render dual-active on the control standby: it serves and adopts its preferred buckets;
//  3. Make Active to that node: it takes the control role and every bucket that has no holder;
//  4. render dual-active on the old control node, which serves too;
//  5. Hand Back Now: each bucket goes back to its preferred node (call-free only);
//  6. the core plan: ims.epdg_swu = the buckets, so DNS answers every one;
//  7. final checks.
//
// Mode switch v2 (contract section 12, EasyCore-HA v0.6.0-aa.2 or newer on both nodes): a mode is rendered on the control
// standby only, always with a controller restart; every render waits for its own conditions on both nodes (the peer's
// mode, bucket 0 following the control role, eligible, same identity); Make Active is asked only once the node that holds
// the role sees its peer standby, eligible, caught up and with the same identity, and afterwards bucket 0 is confirmed
// on the new control node.
//
// A failed step stops the job and the steps already done are rolled back in reverse (the job runner's Undo).
//
// Back to active-standby: the core plan loses ims.epdg_swu, the job waits for the DNS TTL and the phones' caches, drains
// the node that is not the control node (every bucket onto the control node), renders active-standby on it, makes it
// active, then renders active-standby on the other node.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// ErrModeRunning: one mode switch runs at a time.
var ErrModeRunning = errors.New("an ePDG mode switch is running already: wait for it to finish")

// EpdgModeAPI is what the mode switch needs: the nodes' management APIs and the packet core's API (the core plan).
type EpdgModeAPI interface {
	EpdgCaller
	CoreCall(ctx context.Context, method, path string, in, out any) error
}

// EpdgModeRequest asks for a mode switch.
type EpdgModeRequest struct {
	// Mode is the target: dual-active or active-standby.
	Mode string
	// NoCore leaves the core plan (ims.epdg_swu) alone: DNS is changed by hand.
	NoCore bool
	// AcknowledgeCoreRisks accepts the network risks the core's preview lists for the plan change (normally none).
	AcknowledgeCoreRisks bool
	// DNSWaitSeconds is how long the way back waits after DNS stops answering the extra addresses (the DNS TTL and the
	// phones' caches); 0 takes DefaultDNSWait.
	DNSWaitSeconds int
	By             uint64
}

// DefaultDNSWait is the way back's wait for DNS caches.
const DefaultDNSWait = 5 * time.Minute

// EpdgModeSwitch is one mode switch.
type EpdgModeSwitch struct {
	API   EpdgModeAPI
	Clock Clock
	Req   EpdgModeRequest

	Poll           time.Duration
	JobTimeout     time.Duration // a node's ha/mode job
	ReadyTimeout   time.Duration // a node serves after its mode changed
	MoveTimeout    time.Duration // buckets move to a node
	BalanceTimeout time.Duration // buckets return to their preferred node
	SwitchTimeout  time.Duration // the control role moves
	CheckTimeout   time.Duration
	CoreTimeout    time.Duration // the core plan deployment

	u       *EpdgUpgrade
	control string // the node that holds the control role when the job started
	other   string
	buckets []string // SWU_BUCKETS
	epdgIP  string
	prevSWU any // ims.epdg_swu before the job (nil: none); prevKnown says it was read
	prevSet bool
}

// NewEpdgModeSwitch has the production timings.
func NewEpdgModeSwitch(api EpdgModeAPI, req EpdgModeRequest) *EpdgModeSwitch {
	return &EpdgModeSwitch{API: api, Clock: realClock{}, Req: req, Poll: 3 * time.Second, JobTimeout: 10 * time.Minute, ReadyTimeout: 5 * time.Minute,
		MoveTimeout: 3 * time.Minute, BalanceTimeout: 5 * time.Minute, SwitchTimeout: 3 * time.Minute, CheckTimeout: 2 * time.Minute, CoreTimeout: 10 * time.Minute}
}

func (m *EpdgModeSwitch) helper() *EpdgUpgrade {
	if m.u == nil {
		m.u = &EpdgUpgrade{API: m.API, Clock: m.Clock, Poll: m.Poll}
	}
	return m.u
}

func (m *EpdgModeSwitch) toDual() bool { return m.Req.Mode == cluster.EpdgDualActive }

// safeStep runs do; when it fails, it runs undo at once (a failed step is not in the runner's rollback list) and
// says so in the error.
func safeStep(do, undo func(context.Context, func(string)) error) func(context.Context, func(string)) error {
	return func(ctx context.Context, d func(string)) error {
		err := do(ctx, d)
		if err == nil || undo == nil {
			return err
		}
		if uerr := undo(ctx, d); uerr != nil {
			return fmt.Errorf("%w (undoing this step failed too: %v)", err, uerr)
		}
		return fmt.Errorf("%w (this step was undone)", err)
	}
}

// Steps are the job's steps.
func (m *EpdgModeSwitch) Steps() []jobs.Step {
	st := func(name string, do, undo func(context.Context, func(string)) error) jobs.Step {
		s := jobs.Step{Name: name, Do: func(sc *jobs.StepContext) error { return safeStep(do, undo)(sc, sc.Detail) }}
		if undo != nil {
			s.Undo = func(sc *jobs.StepContext) error { return undo(sc, sc.Detail) }
		}
		return s
	}
	if m.toDual() {
		// The rollback of a render is forced: the kit refuses active-standby while the node holds buckets, and a rollback
		// must not stop there (the tunnels of a failed switch reconnect anyway).
		steps := []jobs.Step{
			st("Check both nodes and the bucket addresses", m.preflight, nil),
			st("Render dual-active on the control standby", func(ctx context.Context, d func(string)) error {
				return m.renderMode(ctx, d, m.other, cluster.EpdgDualActive, false, m.settleDualFirst)
			}, set2(m, "other", cluster.EpdgActiveStandby)),
			st("Make Active: the control role moves to the new serving node", ctl2(m, "other"), ctl2(m, "control")),
			st("Wait for the buckets to be held", m.waitAllHeld, nil),
			st("Render dual-active on the old control node", func(ctx context.Context, d func(string)) error {
				return m.renderMode(ctx, d, m.control, cluster.EpdgDualActive, false, m.settleDualSecond)
			}, set2(m, "control", cluster.EpdgActiveStandby)),
			st("Hand back each bucket to its preferred node", m.handBack, nil),
		}
		if !m.Req.NoCore {
			steps = append(steps, st("Core plan: DNS answers every bucket address", m.coreOn, m.coreRestore))
		}
		return append(steps, st("Final checks on both nodes", m.finalDual, nil))
	}
	steps := []jobs.Step{st("Check both nodes", m.preflight, nil)}
	if !m.Req.NoCore {
		steps = append(steps, st("Core plan: DNS answers the ePDG address only", m.coreOff, m.coreRestore), st("Wait for DNS caches", m.waitDNS, nil))
	}
	return append(steps,
		st("Drain the node that is not the control node", m.drainOther, m.undrainOther),
		st("Render active-standby on the drained node", func(ctx context.Context, d func(string)) error {
			return m.renderMode(ctx, d, m.other, cluster.EpdgActiveStandby, false, m.settleASFirst)
		}, set2(m, "other", cluster.EpdgDualActive)),
		st("Make Active: the control role moves to the drained node", ctl2(m, "other"), ctl2(m, "control")),
		// forced: the old control node still holds every bucket (the control move does not take them), and its tunnels were
		// dropped by that move already
		st("Render active-standby on the old control node", func(ctx context.Context, d func(string)) error {
			return m.renderMode(ctx, d, m.control, cluster.EpdgActiveStandby, true, m.settleASSecond)
		}, set2(m, "control", cluster.EpdgDualActive)),
		st("Final checks on both nodes", m.finalAS, nil),
	)
}

// set2 and ctl2 name a node by role when the step runs (the roles are known only after the check).
func set2(m *EpdgModeSwitch, who, mode string) func(context.Context, func(string)) error {
	return func(ctx context.Context, d func(string)) error {
		node := m.control
		if who == "other" {
			node = m.other
		}
		return m.setModeForce(ctx, d, node, mode, mode == cluster.EpdgActiveStandby)
	}
}

func ctl2(m *EpdgModeSwitch, who string) func(context.Context, func(string)) error {
	return func(ctx context.Context, d func(string)) error {
		node := m.control
		if who == "other" {
			node = m.other
		}
		return m.moveControl(ctx, d, node)
	}
}

// ---- reads

// ModeNode is one node as the mode view and the preflight read it.
type ModeNode struct {
	Node        string `json:"node"`
	Supported   bool   `json:"supported" doc:"Its kit has buckets (GET /api/v1/buckets answers)"`
	Mode        string `json:"mode" doc:"The mode the node runs in: active-standby or dual-active"`
	Role        string `json:"role,omitempty" doc:"Its control role: active or standby"`
	Commit      string `json:"commit,omitempty"`
	SwuBuckets  string `json:"swu_buckets,omitempty" doc:"Its site file's SWU_BUCKETS"`
	EpdgIP      string `json:"epdg_ip,omitempty"`
	Healthy     bool   `json:"healthy"`
	Held        int    `json:"held" doc:"Buckets it holds now (dual-active)"`
	Error       string `json:"error,omitempty"`
	Maintenance bool   `json:"maintenance,omitempty"`
	// Controller is the node's HA controller version; PeerMode is the mode its controller last heard from its peer.
	Controller      string `json:"controller,omitempty" doc:"The node's HA controller version"`
	ControllerStale bool   `json:"controller_stale,omitempty" doc:"The controller process runs an older binary than the one installed"`
	PeerMode        string `json:"peer_mode,omitempty" doc:"The mode the node's controller last heard from its peer"`
}

// MinControllerVersion is the oldest HA controller that can switch the mode (the identity hash is the same in both modes).
const MinControllerVersion = "v0.6.0-aa.2"

var versionRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.]+))?`)

// controllerAtLeast says whether version v is min or newer (semantic versions: a release is newer than its pre-releases,
// pre-release identifiers compare field by field, numbers as numbers).
func controllerAtLeast(v, min string) bool {
	a, b := versionRe.FindStringSubmatch(v), versionRe.FindStringSubmatch(min)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	pa, pb := a[4], b[4]
	switch {
	case pa == pb:
		return true
	case pa == "":
		return true
	case pb == "":
		return false
	}
	fa, fb := strings.Split(pa, "."), strings.Split(pb, ".")
	for i := 0; i < len(fa) && i < len(fb); i++ {
		x, ex := strconv.Atoi(fa[i])
		y, ey := strconv.Atoi(fb[i])
		switch {
		case ex == nil && ey == nil && x != y:
			return x > y
		case ex == nil && ey != nil:
			return false // numbers sort below words
		case ex != nil && ey == nil:
			return true
		case ex != nil && ey != nil && fa[i] != fb[i]:
			return fa[i] > fb[i]
		}
	}
	return len(fa) >= len(fb)
}

// controllerBlock says why a node's HA controller cannot take part in a mode switch ("": it can).
func controllerBlock(n ModeNode) string {
	switch {
	case n.Controller == "":
		return fmt.Sprintf("Node %s does not report its HA controller version: upgrade the pair's kit first.", up(n.Node))
	case n.ControllerStale:
		return fmt.Sprintf("Node %s runs an older HA controller than the one installed (%s): restart its controller, or upgrade the pair, first.", up(n.Node), n.Controller)
	case !controllerAtLeast(n.Controller, MinControllerVersion):
		return fmt.Sprintf("Node %s runs HA controller %s: the mode switch needs %s or newer. Upgrade the pair first.", up(n.Node), n.Controller, MinControllerVersion)
	}
	return ""
}

// readNode reads one node: kit support and mode, role, settings, health.
func (m *EpdgModeSwitch) readNode(ctx context.Context, n string) ModeNode {
	return readModeNode(ctx, m.API, m.helper(), n)
}

func readModeNode(ctx context.Context, api EpdgCaller, u *EpdgUpgrade, n string) ModeNode {
	mn := ModeNode{Node: n, Mode: cluster.EpdgActiveStandby}
	var kb KitBuckets
	err := api.EpdgCall(ctx, n, http.MethodGet, PathBuckets, nil, &kb)
	switch {
	case err == nil:
		mn.Supported = true
		if kb.Mode != "" {
			mn.Mode = kb.Mode
		}
		mn.Held = kb.held(n)
	case IsNoBuckets(err):
	default:
		mn.Error = err.Error()
		return mn
	}
	if st, err := u.status(ctx, n); err != nil {
		mn.Error = err.Error()
		return mn
	} else {
		mn.Role, mn.Commit = st.Role, st.Kit.Commit
	}
	var sv settingsView
	if err := api.EpdgCall(ctx, n, http.MethodGet, "/api/v1/settings", nil, &sv); err != nil {
		mn.Error = err.Error()
		return mn
	}
	mn.SwuBuckets, mn.EpdgIP = strings.TrimSpace(sv.Values["SWU_BUCKETS"]), strings.TrimSpace(sv.Values["EPDG_IP"])
	if h, err := u.nodeHealthy(ctx, n); err == nil {
		mn.Healthy, mn.Maintenance = true, h.Status.Maintenance
		if h.Controller != nil {
			mn.Controller, mn.ControllerStale = h.Controller.InstalledVersion, h.Controller.Stale
		}
		mn.PeerMode = h.Status.Peer.Mode
	} else {
		mn.Error = err.Error()
	}
	return mn
}

// CheckBucketAddresses validates SWU_BUCKETS: 2..16 unique IPv4 addresses, an even count, the first EPDG_IP.
func CheckBucketAddresses(list, epdgIP string) ([]string, error) {
	f := strings.Fields(list)
	if len(f) == 0 {
		return nil, errors.New("SWU_BUCKETS is not set in the site settings: list the bucket addresses (the first is EPDG_IP) on both nodes first")
	}
	if len(f) < 2 || len(f) > 16 || len(f)%2 != 0 {
		return nil, fmt.Errorf("SWU_BUCKETS lists %d addresses: the pair needs an even number from 2 to 16", len(f))
	}
	seen := map[string]bool{}
	for _, a := range f {
		if ip := net.ParseIP(a); ip == nil || ip.To4() == nil {
			return nil, fmt.Errorf("SWU_BUCKETS: %q is not an IPv4 address", a)
		}
		if seen[a] {
			return nil, fmt.Errorf("SWU_BUCKETS lists %s twice", a)
		}
		seen[a] = true
	}
	if epdgIP != "" && f[0] != epdgIP {
		return nil, fmt.Errorf("the first SWU_BUCKETS address is %s but EPDG_IP is %s: bucket 0 is the ePDG address", f[0], epdgIP)
	}
	return f, nil
}

// EpdgModeView is what the Switch Mode dialog shows before it asks: both nodes as the preflight reads them and whether
// each direction can run now.
type EpdgModeView struct {
	Mode             string     `json:"mode" doc:"The pair's mode: active-standby, dual-active, or mixed (the nodes differ: finish or undo a switch)"`
	Nodes            []ModeNode `json:"nodes"`
	Buckets          []string   `json:"buckets" doc:"SWU_BUCKETS of the site files (empty: not set)"`
	CanDualActive    bool       `json:"can_dual_active"`
	WhyDualActive    string     `json:"why_dual_active,omitempty"`
	CanActiveStandby bool       `json:"can_active_standby"`
	WhyActiveStandby string     `json:"why_active_standby,omitempty"`
	RunningJob       uint64     `json:"running_job,omitempty"`
}

// EpdgModeView reads both nodes and says what can run.
func (s *Service) EpdgModeView(ctx context.Context) *EpdgModeView {
	v := &EpdgModeView{Nodes: []ModeNode{}, Buckets: []string{}}
	m := &EpdgModeSwitch{API: s, Clock: realClock{}}
	if len(s.EpdgOwnedNodes()) != 2 {
		for _, n := range s.EpdgOwnedNodes() {
			v.Nodes = append(v.Nodes, m.readNode(ctx, n))
		}
		v.Mode = cluster.EpdgActiveStandby
		v.WhyDualActive = "EasyManager must own both ePDG nodes (a pair) to switch its mode."
		v.WhyActiveStandby = v.WhyDualActive
		return v
	}
	for _, n := range []string{"a", "b"} {
		v.Nodes = append(v.Nodes, m.readNode(ctx, n))
	}
	v.RunningJob = s.modeRunning(ctx)
	a, b := v.Nodes[0], v.Nodes[1]
	switch {
	case a.Mode == b.Mode:
		v.Mode = a.Mode
	default:
		v.Mode = "mixed"
	}
	v.WhyDualActive = m.modeBlock(v.Nodes, cluster.EpdgDualActive, &v.Buckets)
	v.WhyActiveStandby = m.modeBlock(v.Nodes, cluster.EpdgActiveStandby, nil)
	if v.RunningJob != 0 {
		v.WhyDualActive, v.WhyActiveStandby = "A mode switch, upgrade or pairing job is running.", "A mode switch, upgrade or pairing job is running."
	}
	v.CanDualActive, v.CanActiveStandby = v.WhyDualActive == "", v.WhyActiveStandby == ""
	return v
}

// modeBlock says why the switch to target cannot run now ("": it can). Pure over the nodes as read.
func (m *EpdgModeSwitch) modeBlock(nodes []ModeNode, target string, buckets *[]string) string {
	if len(nodes) != 2 {
		return "EasyManager must own both ePDG nodes (a pair) to switch its mode."
	}
	roles := map[string]string{}
	for _, n := range nodes {
		if n.Error != "" {
			return fmt.Sprintf("Node %s cannot be read: %s", up(n.Node), n.Error)
		}
		if !n.Supported {
			return fmt.Sprintf("Node %s runs a kit without buckets: upgrade the pair first (a kit with and a kit without buckets never mix).", up(n.Node))
		}
		if !n.Healthy {
			return fmt.Sprintf("Node %s is not healthy.", up(n.Node))
		}
		if n.Maintenance {
			return fmt.Sprintf("Node %s is in maintenance: end it first.", up(n.Node))
		}
		if why := controllerBlock(n); why != "" {
			return why
		}
		roles[n.Node] = n.Role
	}
	if !(roles["a"] == "active" && roles["b"] == "standby") && !(roles["b"] == "active" && roles["a"] == "standby") {
		return fmt.Sprintf("The pair must have one active and one standby node (A is %q, B is %q).", roles["a"], roles["b"])
	}
	want := cluster.EpdgActiveStandby
	if target == cluster.EpdgActiveStandby {
		want = cluster.EpdgDualActive
	}
	for _, n := range nodes {
		if n.Mode != want {
			return fmt.Sprintf("Node %s runs in %s mode: the switch to %s starts from %s on both nodes.", up(n.Node), n.Mode, target, want)
		}
	}
	if target == cluster.EpdgDualActive {
		a, b := nodes[0], nodes[1]
		if a.SwuBuckets != b.SwuBuckets {
			return "SWU_BUCKETS differs between the two nodes' site settings: make them the same."
		}
		list, err := CheckBucketAddresses(a.SwuBuckets, a.EpdgIP)
		if err != nil {
			return err.Error()
		}
		if a.EpdgIP != b.EpdgIP {
			return "EPDG_IP differs between the two nodes' site settings."
		}
		if buckets != nil {
			*buckets = list
		}
	}
	return ""
}

// ---- steps

func (m *EpdgModeSwitch) preflight(ctx context.Context, detail func(string)) error {
	if m.Req.Mode != cluster.EpdgDualActive && m.Req.Mode != cluster.EpdgActiveStandby {
		return errors.New("the target mode is dual-active or active-standby")
	}
	if len(m.API.EpdgOwnedNodes()) != 2 {
		return errors.New("EasyManager must own both ePDG nodes to switch the pair's mode: claim them on Adopt and Own first")
	}
	nodes := []ModeNode{m.readNode(ctx, "a"), m.readNode(ctx, "b")}
	var list []string
	if why := m.modeBlock(nodes, m.Req.Mode, &list); why != "" {
		return errors.New(why)
	}
	m.buckets, m.epdgIP = list, nodes[0].EpdgIP
	if nodes[0].Role == "active" {
		m.control, m.other = "a", "b"
	} else {
		m.control, m.other = "b", "a"
	}
	if !m.Req.NoCore {
		var st struct {
			Site map[string]any `json:"site"`
		}
		if err := m.API.CoreCall(ctx, http.MethodGet, "/api/v1/core/site", nil, &st); err != nil {
			return fmt.Errorf("the packet core's plan cannot be read, so nothing was changed (EasyManager must own the core, or choose to leave the core plan alone): %w", err)
		}
		if mb, _ := dig(st.Site, "ims", "managed_by").(string); strings.HasPrefix(mb, "link:") {
			detail("The core's EasyIMS settings are managed by EasyIMS's link: check that it does not overwrite ims.epdg_swu after the plan change")
		}
	}
	d := fmt.Sprintf("Control: Node %s, Other: Node %s, Target: %s", up(m.control), up(m.other), m.Req.Mode)
	if m.toDual() {
		d += fmt.Sprintf(", Buckets: %d", len(m.buckets))
	}
	detail(d)
	return nil
}

// dig reads a nested key of a decoded JSON object.
func dig(m map[string]any, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

// setMode renders a mode on a node and waits until it runs in it (no extra settle conditions).
func (m *EpdgModeSwitch) setMode(ctx context.Context, detail func(string), node, mode string) error {
	return m.renderMode(ctx, detail, node, mode, false, nil)
}

// setModeForce is setMode with the kit's force flag: the way back to active-standby is refused while the node holds
// buckets unless forced.
func (m *EpdgModeSwitch) setModeForce(ctx context.Context, detail func(string), node, mode string, force bool) error {
	return m.renderMode(ctx, detail, node, mode, force, nil)
}

// renderMode asks a node's kit to render the mode and restart its controller, waits for the node to run in it, then waits
// for settle (the step's own conditions on both nodes). A mode is rendered on the CONTROL STANDBY only: the kit refuses
// the control active ("Make Active to the peer first"), and EasyManager never asks it to.
func (m *EpdgModeSwitch) renderMode(ctx context.Context, detail func(string), node, mode string, force bool, settle func(context.Context) error) error {
	var r struct {
		JobID string `json:"job_id"`
	}
	u := m.helper()
	st, err := u.status(ctx, node)
	if err != nil {
		return fmt.Errorf("node %s: %w", up(node), err)
	}
	if st.Role == "active" {
		return fmt.Errorf("node %s holds the control role: a mode is rendered on the control standby only (Make Active to the peer first)", up(node))
	}
	if err := m.API.EpdgCall(ctx, node, http.MethodPost, PathHAMode, map[string]any{"mode": mode, "confirm": true, "restart_controller": true, "force": force}, &r); err != nil {
		return fmt.Errorf("node %s refused to switch to %s: %w", up(node), mode, err)
	}
	if r.JobID != "" {
		err := u.until(ctx, m.JobTimeout, func() error {
			var j struct {
				State string   `json:"state"`
				Error string   `json:"error"`
				Log   []string `json:"log"`
			}
			if err := u.get(ctx, node, "/api/v1/jobs/"+r.JobID, &j); err != nil {
				var ee *EpdgError
				if errors.As(err, &ee) && ee.Status == http.StatusNotFound {
					return &stopError{fmt.Errorf("node %s: the mode job is gone from the node (its API restarted): check the node", up(node))}
				}
				return err
			}
			switch j.State {
			case "done":
				return nil
			case "failed":
				return &stopError{fmt.Errorf("node %s: the switch to %s failed: %s", up(node), mode, strings.TrimSpace(j.Error+" "+lastLines(j.Log, 3)))}
			}
			return errors.New("the mode job is " + j.State)
		})
		var stop *stopError
		if errors.As(err, &stop) {
			return stop.err
		}
		if err != nil {
			return fmt.Errorf("node %s: %w", up(node), err)
		}
	}
	err = u.until(ctx, m.ReadyTimeout, func() error {
		var kb KitBuckets
		berr := m.API.EpdgCall(ctx, node, http.MethodGet, PathBuckets, nil, &kb)
		if mode == cluster.EpdgDualActive {
			if berr != nil {
				return fmt.Errorf("node %s does not answer its buckets yet: %w", up(node), berr)
			}
			if !kb.DualActive() {
				return fmt.Errorf("node %s still reports mode %q", up(node), kb.Mode)
			}
			if sv, ok := kb.Serving[node]; !ok || !sv.Ready {
				return fmt.Errorf("node %s is not serving yet", up(node))
			}
		} else if berr == nil && kb.DualActive() {
			return fmt.Errorf("node %s still reports dual-active", up(node))
		}
		if _, herr := u.nodeHealthy(ctx, node); herr != nil {
			return herr
		}
		if settle != nil {
			return settle(ctx)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("node %s did not come up in %s mode: %w", up(node), mode, err)
	}
	detail(fmt.Sprintf("Node %s runs in %s mode and is healthy", up(node), mode))
	return nil
}

// ---- what each render waits for (contract section 12). S is the control standby that is rendered first (m.other), X the
// control active (m.control).

// dualAt reads a node's buckets and requires dual-active mode.
func (m *EpdgModeSwitch) dualAt(ctx context.Context, node string) (*KitBuckets, error) {
	kb, err := m.readBuckets(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("node %s: %w", up(node), err)
	}
	if !kb.DualActive() {
		return nil, fmt.Errorf("node %s reports mode %q", up(node), kb.Mode)
	}
	return kb, nil
}

func (m *EpdgModeSwitch) haOf(ctx context.Context, node string) (*epdgNodeHA, error) {
	h, err := m.helper().ha(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("node %s: %w", up(node), err)
	}
	return h, nil
}

// standbyReady: the node is a control standby, eligible to take over, and its identity matches its peer's.
func (m *EpdgModeSwitch) standbyReady(ctx context.Context, node string) (*epdgNodeHA, error) {
	h, err := m.haOf(ctx, node)
	if err != nil {
		return nil, err
	}
	switch {
	case h.Status.Role != "standby":
		return nil, fmt.Errorf("node %s is %q, not standby", up(node), h.Status.Role)
	case !h.Status.Eligible:
		return nil, fmt.Errorf("node %s is not eligible to take over yet%s", up(node), reasonSuffix(h.Status.NotEligible))
	case !h.Status.Peer.IdentityOK:
		return nil, fmt.Errorf("node %s sees a different pair identity than its peer", up(node))
	}
	return h, nil
}

func reasonSuffix(r string) string {
	if r == "" {
		return ""
	}
	return " (" + r + ")"
}

// settleDualFirst: S serves, sees its peer in active-standby, bucket 0 follows the control role and S does not hold it;
// S is a ready standby; X sees S dual-active.
func (m *EpdgModeSwitch) settleDualFirst(ctx context.Context) error {
	s, x := m.other, m.control
	kb, err := m.dualAt(ctx, s)
	if err != nil {
		return err
	}
	if sv, ok := kb.Serving[s]; !ok || !sv.Ready {
		return fmt.Errorf("node %s is not serving yet", up(s))
	}
	if kb.PeerMode != cluster.EpdgActiveStandby {
		return fmt.Errorf("node %s sees its peer in mode %q, not active-standby", up(s), kb.PeerMode)
	}
	if !kb.Bucket0FollowsControl {
		return fmt.Errorf("node %s does not let bucket 0 follow the control role yet", up(s))
	}
	if b0 := kb.bucket0(); b0 != nil && b0.Holder == s {
		return fmt.Errorf("node %s holds bucket 0 while it is the standby", up(s))
	}
	if _, err := m.standbyReady(ctx, s); err != nil {
		return err
	}
	hx, err := m.haOf(ctx, x)
	if err != nil {
		return err
	}
	if hx.Status.Peer.Mode != cluster.EpdgDualActive {
		return fmt.Errorf("node %s has not heard that node %s runs dual-active", up(x), up(s))
	}
	return nil
}

// settleDualSecond: both see each other dual-active, bucket 0 no longer follows the control role, X serves and is a ready standby.
func (m *EpdgModeSwitch) settleDualSecond(ctx context.Context) error {
	for _, n := range []string{m.other, m.control} {
		kb, err := m.dualAt(ctx, n)
		if err != nil {
			return err
		}
		if kb.PeerMode != cluster.EpdgDualActive {
			return fmt.Errorf("node %s sees its peer in mode %q, not dual-active", up(n), kb.PeerMode)
		}
		if kb.Bucket0FollowsControl {
			return fmt.Errorf("node %s still lets bucket 0 follow the control role", up(n))
		}
		if sv, ok := kb.Serving[n]; !ok || !sv.Ready {
			return fmt.Errorf("node %s is not serving yet", up(n))
		}
	}
	_, err := m.standbyReady(ctx, m.control)
	return err
}

// settleASFirst: S (rendered active-standby) is a ready standby that sees X dual-active; X sees S in active-standby and
// bucket 0 follows its control role.
func (m *EpdgModeSwitch) settleASFirst(ctx context.Context) error {
	h, err := m.standbyReady(ctx, m.other)
	if err != nil {
		return err
	}
	if h.Status.Peer.Mode != cluster.EpdgDualActive {
		return fmt.Errorf("node %s sees its peer in mode %q, not dual-active", up(m.other), h.Status.Peer.Mode)
	}
	kb, err := m.dualAt(ctx, m.control)
	if err != nil {
		return err
	}
	if kb.PeerMode != cluster.EpdgActiveStandby {
		return fmt.Errorf("node %s sees its peer in mode %q, not active-standby", up(m.control), kb.PeerMode)
	}
	if !kb.Bucket0FollowsControl {
		return fmt.Errorf("node %s does not let bucket 0 follow the control role yet", up(m.control))
	}
	return nil
}

// settleASSecond: X (rendered active-standby) is a ready standby.
func (m *EpdgModeSwitch) settleASSecond(ctx context.Context) error {
	_, err := m.standbyReady(ctx, m.control)
	return err
}

// moveControl makes node the control node (the kit's own switchover on the node that holds it now). The switchover is
// asked only once the node that holds the role sees its peer standby, eligible, caught up and with the same identity;
// afterwards the node is active, its peer standby, and bucket 0 sits where the control role is (while it follows it).
func (m *EpdgModeSwitch) moveControl(ctx context.Context, detail func(string), to string) error {
	u := m.helper()
	from := peerOf(to)
	if st, err := u.status(ctx, to); err == nil && st.Role == "active" {
		detail(fmt.Sprintf("Node %s holds the control role already", up(to)))
		return nil
	}
	err := u.until(ctx, m.SwitchTimeout, func() error {
		h, err := m.haOf(ctx, from)
		if err != nil {
			return err
		}
		p := h.Status.Peer
		switch {
		case p.Role != "standby":
			return fmt.Errorf("node %s sees node %s as %q, not standby", up(from), up(to), p.Role)
		case !p.Eligible:
			return fmt.Errorf("node %s sees node %s not eligible to take over", up(from), up(to))
		case !p.CaughtUp:
			return fmt.Errorf("node %s sees node %s not caught up yet", up(from), up(to))
		case !p.IdentityOK:
			return fmt.Errorf("node %s sees a different pair identity on node %s", up(from), up(to))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("node %s is not ready to hand over the control role: %w", up(from), err)
	}
	var r struct {
		Accepted bool   `json:"accepted"`
		Reason   string `json:"reason"`
	}
	if err := m.API.EpdgCall(ctx, from, http.MethodPost, "/api/v1/ha/switchover", map[string]any{}, &r); err != nil {
		return fmt.Errorf("node %s refused to hand over the control role: %w", up(from), err)
	}
	if !r.Accepted {
		return fmt.Errorf("node %s refused to hand over the control role: %s", up(from), r.Reason)
	}
	err = u.until(ctx, m.SwitchTimeout, func() error {
		st, err := u.status(ctx, to)
		if err != nil {
			return fmt.Errorf("node %s: %w", up(to), err)
		}
		if st.Role != "active" {
			return fmt.Errorf("node %s is still %q", up(to), st.Role)
		}
		if fs, err := u.status(ctx, from); err != nil {
			return fmt.Errorf("node %s: %w", up(from), err)
		} else if fs.Role != "standby" {
			return fmt.Errorf("node %s is still %q", up(from), fs.Role)
		}
		return nil
	})
	if err != nil {
		return err
	}
	detail(fmt.Sprintf("Node %s holds the control role", up(to)))
	// bucket 0 follows the control role while the peer is not dual-active: it is on the new control node, off the old one
	err = u.until(ctx, m.MoveTimeout, func() error {
		if kb, err := m.readBuckets(ctx, to); err == nil && kb.DualActive() && kb.Bucket0FollowsControl {
			if b0 := kb.bucket0(); b0 == nil || b0.Holder != to {
				return fmt.Errorf("node %s does not hold bucket 0 yet", up(to))
			}
		}
		if kb, err := m.readBuckets(ctx, from); err == nil && kb.DualActive() && kb.Bucket0FollowsControl {
			if b0 := kb.bucket0(); b0 != nil && b0.Holder == from {
				return fmt.Errorf("node %s still holds bucket 0", up(from))
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("bucket 0 did not follow the control role: %w", err)
	}
	return nil
}

func (m *EpdgModeSwitch) readBuckets(ctx context.Context, node string) (*KitBuckets, error) {
	var kb KitBuckets
	if err := m.API.EpdgCall(ctx, node, http.MethodGet, PathBuckets, nil, &kb); err != nil {
		return nil, err
	}
	return &kb, nil
}

// waitAllHeld waits until every bucket has a holder (the new control node adopts those with none).
func (m *EpdgModeSwitch) waitAllHeld(ctx context.Context, detail func(string)) error {
	var kb *KitBuckets
	err := m.helper().until(ctx, m.MoveTimeout, func() error {
		var err error
		if kb, err = m.readBuckets(ctx, m.other); err != nil {
			return err
		}
		if !kb.DualActive() {
			return fmt.Errorf("node %s reports mode %q", up(m.other), kb.Mode)
		}
		if !kb.allHeld() {
			return errors.New("not every bucket is held yet")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w (the buckets are adopted by the serving node; check the Buckets page)", err)
	}
	detail(fmt.Sprintf("All %d buckets are held; Node %s holds %d", len(kb.Buckets), up(m.other), kb.held(m.other)))
	return nil
}

// handBack asks for Hand Back Now and waits for every bucket to be at its preferred node. Calls keep a bucket where it is
// (call-free moves only), so a timeout is a soft failure: the pair hands the rest back by itself.
func (m *EpdgModeSwitch) handBack(ctx context.Context, detail func(string)) error {
	var r BucketResult
	if err := m.API.EpdgCall(ctx, m.other, http.MethodPost, PathBuckets+"/handback", map[string]any{}, &r); err != nil {
		return fmt.Errorf("hand back was refused: %w", err)
	}
	if !r.Accepted {
		return jobs.Soft(jobs.StepFailed, "Hand back was not accepted: "+r.Reason)
	}
	var kb *KitBuckets
	err := m.helper().until(ctx, m.BalanceTimeout, func() error {
		var err error
		if kb, err = m.readBuckets(ctx, m.other); err != nil {
			return err
		}
		if !kb.balanced() {
			return errors.New("the buckets are not at their preferred nodes yet")
		}
		return nil
	})
	if err != nil {
		left := 0
		if kb != nil {
			for _, b := range kb.Buckets {
				if b.Holder != b.Preferred {
					left++
				}
			}
		}
		return jobs.Soft(jobs.StepFailed, fmt.Sprintf("%d bucket(s) are not at their preferred node yet (calls or the hold-down time keep them): the pair hands them back by itself, or use Hand Back Now on the Buckets page", left))
	}
	detail("Every bucket is held by its preferred node")
	return nil
}

func (m *EpdgModeSwitch) finalDual(ctx context.Context, detail func(string)) error {
	err := m.helper().until(ctx, m.CheckTimeout, func() error {
		for _, n := range []string{"a", "b"} {
			kb, err := m.readBuckets(ctx, n)
			if err != nil {
				return fmt.Errorf("node %s: %w", up(n), err)
			}
			if !kb.DualActive() {
				return fmt.Errorf("node %s reports mode %q", up(n), kb.Mode)
			}
			if sv := kb.Serving[n]; !sv.Ready {
				return fmt.Errorf("node %s is not serving", up(n))
			}
			if !kb.allHeld() {
				return errors.New("not every bucket is held")
			}
			if _, err := m.helper().nodeHealthy(ctx, n); err != nil {
				return err
			}
		}
		_, err := m.standbyReady(ctx, m.control)
		return err
	})
	if err != nil {
		return err
	}
	detail(fmt.Sprintf("Both nodes serve, every bucket is held, Node %s holds the control role", up(m.other)))
	return nil
}

func (m *EpdgModeSwitch) finalAS(ctx context.Context, detail func(string)) error {
	err := m.helper().until(ctx, m.CheckTimeout, func() error {
		for _, n := range []string{"a", "b"} {
			mn := m.readNode(ctx, n)
			if mn.Error != "" {
				return fmt.Errorf("node %s: %s", up(n), mn.Error)
			}
			if mn.Mode != cluster.EpdgActiveStandby {
				return fmt.Errorf("node %s still runs in %s mode", up(n), mn.Mode)
			}
		}
		if _, err := m.helper().adminHealth(ctx, m.other); err != nil {
			return err
		}
		_, err := m.standbyReady(ctx, m.control)
		return err
	})
	if err != nil {
		return err
	}
	detail(fmt.Sprintf("Both nodes run active-standby, Node %s is active", up(m.other)))
	return nil
}

// ---- the way back

func (m *EpdgModeSwitch) drainOther(ctx context.Context, detail func(string)) error {
	var r BucketResult
	if err := m.API.EpdgCall(ctx, m.control, http.MethodPost, PathBuckets+"/drain", map[string]any{"node": m.other, "force": false}, &r); err != nil {
		return fmt.Errorf("drain of node %s was refused: %w", up(m.other), err)
	}
	if !r.Accepted {
		return fmt.Errorf("drain of node %s was not accepted: %s", up(m.other), r.Reason)
	}
	var left int
	err := m.helper().until(ctx, m.MoveTimeout, func() error {
		kb, err := m.readBuckets(ctx, m.control)
		if err != nil {
			return err
		}
		left = kb.held(m.other)
		if left > 0 {
			return fmt.Errorf("node %s still holds %d bucket(s) (calls keep a bucket in place until they end)", up(m.other), left)
		}
		if !kb.allHeld() {
			return errors.New("not every bucket is held yet")
		}
		return nil
	})
	if err != nil {
		return err
	}
	detail(fmt.Sprintf("Node %s holds no bucket: node %s holds all of them", up(m.other), up(m.control)))
	return nil
}

func (m *EpdgModeSwitch) undrainOther(ctx context.Context, detail func(string)) error {
	var r BucketResult
	if err := m.API.EpdgCall(ctx, m.control, http.MethodPost, PathBuckets+"/undrain", map[string]any{"node": m.other}, &r); err != nil {
		return fmt.Errorf("undrain of node %s failed: %w", up(m.other), err)
	}
	detail(fmt.Sprintf("Node %s is undrained", up(m.other)))
	return nil
}

func (m *EpdgModeSwitch) waitDNS(ctx context.Context, detail func(string)) error {
	wait := DefaultDNSWait
	if m.Req.DNSWaitSeconds > 0 {
		wait = time.Duration(m.Req.DNSWaitSeconds) * time.Second
	}
	detail(fmt.Sprintf("Waiting %s for DNS caches (the TTL and the phones' caches) before the buckets move", wait))
	for left := wait; left > 0; {
		step := 30 * time.Second
		if step > left {
			step = left
		}
		if err := m.Clock.Sleep(ctx, step); err != nil {
			return err
		}
		left -= step
	}
	return nil
}

// ---- the core plan

type corePreview struct {
	Expect   string `json:"expect"`
	Problems []struct {
		Field    string `json:"field"`
		Message  string `json:"message"`
		Severity string `json:"severity"`
	} `json:"problems"`
	Network struct {
		Risks []struct {
			ID      string `json:"id"`
			Message string `json:"message"`
		} `json:"risks"`
	} `json:"network"`
}

// swuExtras are the addresses ims.epdg_swu holds: the buckets without the ePDG address itself (ims.epdg, which the name
// answers already).
func (m *EpdgModeSwitch) swuExtras(site map[string]any) []string {
	epdg, _ := dig(site, "ims", "epdg").(string)
	var out []string
	for _, a := range m.buckets {
		if a != epdg && a != m.epdgIP {
			out = append(out, a)
		}
	}
	return out
}

func (m *EpdgModeSwitch) coreOn(ctx context.Context, detail func(string)) error {
	return m.coreSetSWU(ctx, detail, func(site map[string]any) any {
		out := []any{}
		for _, a := range m.swuExtras(site) {
			out = append(out, a)
		}
		return out
	}, true)
}

func (m *EpdgModeSwitch) coreOff(ctx context.Context, detail func(string)) error {
	return m.coreSetSWU(ctx, detail, func(map[string]any) any { return nil }, true)
}

// coreRestore puts ims.epdg_swu back as it was before the job.
func (m *EpdgModeSwitch) coreRestore(ctx context.Context, detail func(string)) error {
	if !m.prevSet {
		return nil
	}
	return m.coreSetSWU(ctx, detail, func(map[string]any) any { return m.prevSWU }, false)
}

// coreSetSWU sets ims.epdg_swu in the plan in force through the core's own plan path: the plan in force is read
// (GET /core/site), changed, previewed with that site (POST /core/preview, nothing saved), and deployed with the
// preview's expect and the risks acknowledged (POST /core/deploy); the job is followed to its end.
func (m *EpdgModeSwitch) coreSetSWU(ctx context.Context, detail func(string), val func(map[string]any) any, remember bool) error {
	var st struct {
		Site    map[string]any `json:"site"`
		Applied map[string]any `json:"applied"`
	}
	if err := m.API.CoreCall(ctx, http.MethodGet, "/api/v1/core/site", nil, &st); err != nil {
		return fmt.Errorf("the core plan cannot be read: %w", err)
	}
	site := st.Applied
	if site == nil {
		site = st.Site
	}
	if site == nil {
		return errors.New("the core has no plan yet")
	}
	ims, _ := site["ims"].(map[string]any)
	if ims == nil {
		return errors.New("the core plan has no ims section: EasyIMS is not set up on the core")
	}
	if remember && !m.prevSet {
		m.prevSWU, m.prevSet = ims["epdg_swu"], true
	}
	want := val(site)
	if ws, ok := want.([]any); ok && len(ws) == 0 {
		want = nil
	}
	if fmt.Sprint(ims["epdg_swu"]) == fmt.Sprint(want) || (ims["epdg_swu"] == nil && want == nil) {
		detail("The core plan has ims.epdg_swu as wanted already")
		return nil
	}
	if want == nil {
		delete(ims, "epdg_swu")
	} else {
		ims["epdg_swu"] = want
	}
	var pv corePreview
	if err := m.API.CoreCall(ctx, http.MethodPost, "/api/v1/core/preview", map[string]any{"site": site}, &pv); err != nil {
		return fmt.Errorf("the core's preview of the plan change failed: %w", err)
	}
	for _, p := range pv.Problems {
		if p.Severity == "error" {
			return fmt.Errorf("the core plan has an error with ims.epdg_swu: %s: %s", p.Field, p.Message)
		}
	}
	var ack []string
	for _, r := range pv.Network.Risks {
		ack = append(ack, r.ID)
	}
	if len(ack) > 0 && !m.Req.AcknowledgeCoreRisks {
		msgs := []string{}
		for _, r := range pv.Network.Risks {
			msgs = append(msgs, r.Message)
		}
		return fmt.Errorf("the core's preview lists network risks (%s): start the switch again with the core risks acknowledged, or change the core plan by hand", strings.Join(msgs, "; "))
	}
	if ack == nil {
		ack = []string{}
	}
	var dr struct {
		JobID any `json:"job_id"`
	}
	if err := m.API.CoreCall(ctx, http.MethodPost, "/api/v1/core/deploy", map[string]any{"site": site, "expect": pv.Expect, "acknowledge_risks": ack}, &dr); err != nil {
		return fmt.Errorf("the core refused the plan change: %w", err)
	}
	id := fmt.Sprint(dr.JobID)
	if id == "" || id == "<nil>" {
		return errors.New("the core accepted the plan change without a job")
	}
	err := m.helper().until(ctx, m.CoreTimeout, func() error {
		var j struct {
			Status string `json:"status"`
			State  string `json:"state"`
			Error  string `json:"error"`
		}
		if err := m.API.CoreCall(ctx, http.MethodGet, "/api/v1/jobs/"+id, nil, &j); err != nil {
			return err
		}
		s := j.Status
		if s == "" {
			s = j.State
		}
		switch s {
		case "succeeded", "done":
			return nil
		case "failed", "rolled_back", "partial":
			return &stopError{fmt.Errorf("the core's deployment failed (%s): %s", s, j.Error)}
		}
		return errors.New("the core's deployment is " + s)
	})
	if err != nil {
		return err
	}
	if want == nil {
		detail("Core plan deployed: DNS answers the ePDG address only")
	} else {
		detail(fmt.Sprintf("Core plan deployed: ims.epdg_swu = %v", want))
	}
	return nil
}

// ---- the service: start

func (s *Service) modeRunning(ctx context.Context) uint64 {
	s.upgradeMu.Lock()
	id := s.modeJob
	s.upgradeMu.Unlock()
	if id == 0 || s.o.Jobs == nil {
		return 0
	}
	if j, err := s.o.Jobs.Get(ctx, id); err == nil && j.FinishedAt == nil {
		return id
	}
	return 0
}

// CoreCall calls the packet core's API (its active node) with EasyManager's owner token and decodes a JSON answer.
func (s *Service) CoreCall(ctx context.Context, method, path string, in, out any) error {
	p := &productNodes{s: s, kind: "core"}
	return p.doSeg(ctx, "core", method, path, in, out)
}

// StartEpdgModeSwitch starts the mode switch job and returns its id.
func (s *Service) StartEpdgModeSwitch(ctx context.Context, in EpdgModeRequest) (uint64, error) {
	if in.Mode != cluster.EpdgDualActive && in.Mode != cluster.EpdgActiveStandby {
		return 0, &InputError{"mode is dual-active or active-standby"}
	}
	if in.DNSWaitSeconds < 0 || in.DNSWaitSeconds > 3600 {
		return 0, &InputError{"dns_wait_seconds is 0 to 3600"}
	}
	if len(s.EpdgOwnedNodes()) != 2 {
		return 0, &InputError{"EasyManager must own both ePDG nodes to switch the pair's mode: claim them on Adopt and Own"}
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.modeRunning(ctx) != 0 {
		return 0, ErrModeRunning
	}
	if s.upgradeRunning(ctx) != 0 {
		return 0, ErrUpgradeRunning
	}
	if s.bootstrapRunning(ctx) != 0 {
		return 0, ErrBootstrapRunning
	}
	m := NewEpdgModeSwitch(s, in)
	title := "Switch the ePDG pair to dual-active mode"
	if !m.toDual() {
		title = "Switch the ePDG pair back to active-standby mode"
	}
	id, err := s.o.Jobs.Start(ctx, jobs.Spec{
		Kind: "epdg.mode", Title: title, CreatedBy: in.By, Trigger: "ePDG Buckets page",
		Input: map[string]any{"mode": in.Mode, "no_core": in.NoCore, "acknowledge_core_risks": in.AcknowledgeCoreRisks, "dns_wait_seconds": in.DNSWaitSeconds}, Steps: m.Steps(),
		Result: func(*jobs.StepContext) any { return map[string]any{"mode": in.Mode} },
	})
	if err != nil {
		return 0, err
	}
	s.upgradeMu.Lock()
	s.modeJob = id
	s.upgradeMu.Unlock()
	return id, nil
}

// ImsCall calls EasyIMS's API (its active node) with EasyManager's owner token and decodes a JSON answer.
func (s *Service) ImsCall(ctx context.Context, method, path string, in, out any) error {
	p := &productNodes{s: s, kind: "ims"}
	return p.doSeg(ctx, "ims", method, path, in, out)
}
