package fleet

// The ePDG pair in dual-active mode: its SWu address "buckets" as EasyManager reads and drives them through the nodes'
// management API (EasyCore-ePDG kit, epdg-aa-phaseB-contract section 6):
//
//	GET  /api/v1/buckets                      the pair's bucket state (the same from either node)
//	POST /api/v1/buckets/{move,drain,undrain,handback,rebalance}
//	POST /api/v1/epdg/restart                 drained restart
//
// The state is read on the poll (into the cluster model, additively: pair.epdg) and as the live topic
// status:epdg-buckets (2 s while subscribed). A kit without buckets answers 404: the ePDG is then a plain
// active/standby pair and nothing here shows or does anything.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// TopicEpdgBuckets is the live topic of the bucket state (read by EpdgReader.Produce("buckets")).
const TopicEpdgBuckets = "status:epdg-buckets"

// Kit paths of the bucket API.
const (
	PathBuckets        = "/api/v1/buckets"
	PathEpdgRestart    = "/api/v1/epdg/restart"
	PathHAMode         = "/api/v1/ha/mode"
	bucketsNoneTTL     = 60 * time.Second
	bucketsReadTimeout = 3 * time.Second
)

// KitServing is one node's serving state as the kit reports it.
type KitServing struct {
	Ready    bool   `json:"ready"`
	Since    string `json:"since,omitempty"`
	Sessions int    `json:"sessions"`
	Calls    int    `json:"calls"`
	Held     int    `json:"held"`
	Draining bool   `json:"draining"`
	// load balancing (contract section 10); the shares are percent or a fraction of 1 (see percent)
	Weight      *int     `json:"weight,omitempty"`
	TargetShare *float64 `json:"target_share,omitempty"`
	ActualShare *float64 `json:"actual_share,omitempty"`
}

// KitBalance is the pair's balance as the kit reports it.
type KitBalance struct {
	Target       map[string]float64 `json:"target"`
	Actual       map[string]float64 `json:"actual"`
	DeviationPct *float64           `json:"deviation_pct"`
}

// KitBucket is one bucket as the kit reports it.
type KitBucket struct {
	Index     int    `json:"index"`
	Address   string `json:"address"`
	Preferred string `json:"preferred"`
	Holder    string `json:"holder"`
	State     string `json:"state"`
	Cost      int    `json:"cost,omitempty"`
	Since     string `json:"since,omitempty"`
	Sessions  int    `json:"sessions"`
	Calls     int    `json:"calls"`
	Accepting bool   `json:"accepting"`
	LastMove  *struct {
		At     string `json:"at"`
		From   string `json:"from"`
		To     string `json:"to"`
		Reason string `json:"reason"`
	} `json:"last_move,omitempty"`
}

// KitBuckets is GET /api/v1/buckets (contract section 4: easycore-ha buckets -json).
type KitBuckets struct {
	Mode          string                `json:"mode"`
	Node          string                `json:"node"`
	Peer          string                `json:"peer"`
	Term          int                   `json:"term"`
	Serving       map[string]KitServing `json:"serving"`
	Buckets       []KitBucket           `json:"buckets"`
	HoldDownUntil map[string]string     `json:"hold_down_until,omitempty"`
	Alerts        []string              `json:"alerts,omitempty"`
	Balance       *KitBalance           `json:"balance,omitempty"`
	// Mode switch v2 (EasyCore-HA v0.6.0-aa.2): the peer's mode, and whether bucket 0 follows the control role while the
	// peer is not dual-active. Retired is the kit's own word for a node that stopped serving.
	PeerMode              string          `json:"peer_mode,omitempty"`
	ControlActive         json.RawMessage `json:"control_active,omitempty"`
	Bucket0FollowsControl bool            `json:"bucket0_follows_control,omitempty"`
	Retired               json.RawMessage `json:"retired,omitempty"`
}

// bucket0 is the bucket of the ePDG address (index 0).
func (k *KitBuckets) bucket0() *KitBucket {
	for i := range k.Buckets {
		if k.Buckets[i].Index == 0 {
			return &k.Buckets[i]
		}
	}
	return nil
}

// DualActive says the pair runs in dual-active mode.
func (k *KitBuckets) DualActive() bool { return k != nil && k.Mode == cluster.EpdgDualActive }

// held counts the buckets a node holds.
func (k *KitBuckets) held(node string) int {
	n := 0
	for _, b := range k.Buckets {
		if b.Holder == node {
			n++
		}
	}
	return n
}

// allHeld: every bucket has a holder and is in the state held.
func (k *KitBuckets) allHeld() bool {
	for _, b := range k.Buckets {
		// pinned: the flap guard keeps it at its holder for a while; it is held and serves
		if b.Holder == "" || (b.State != "held" && b.State != "pinned") {
			return false
		}
	}
	return len(k.Buckets) > 0
}

// balanced: every bucket is held by its preferred node.
func (k *KitBuckets) balanced() bool {
	if !k.allHeld() {
		return false
	}
	for _, b := range k.Buckets {
		if b.Preferred != "" && b.Holder != b.Preferred {
			return false
		}
	}
	return true
}

// EpdgBucketsLive is what the page and the topic carry: the state in the model's shape, plus what the model leaves out.
type EpdgBucketsLive struct {
	Node          string            `json:"node" doc:"The node that answered"`
	Supported     bool              `json:"supported" doc:"The nodes' kit has buckets (false: a plain active/standby kit)"`
	Epdg          cluster.EpdgState `json:"epdg"`
	Term          int               `json:"term,omitempty"`
	HoldDownUntil map[string]string `json:"hold_down_until,omitempty"`
	Alerts        []string          `json:"alerts"`
}

// EpdgState turns the kit's answer into the cluster model's ePDG state.
func (k *KitBuckets) EpdgState(controlActive string) cluster.EpdgState {
	mode := k.Mode
	if mode == "" {
		mode = cluster.EpdgActiveStandby
	}
	st := cluster.EpdgState{Mode: mode, ControlActive: controlActive}
	if mode != cluster.EpdgDualActive {
		return st
	}
	st.Serving = map[string]cluster.EpdgServing{}
	for n, sv := range k.Serving {
		es := cluster.EpdgServing{Ready: sv.Ready, Sessions: sv.Sessions, Calls: sv.Calls, Held: sv.Held, Draining: sv.Draining}
		if sv.Weight != nil {
			es.Weight = *sv.Weight
		}
		if sv.TargetShare != nil {
			es.TargetShare = *sv.TargetShare
		}
		if sv.ActualShare != nil {
			es.ActualShare = *sv.ActualShare
		}
		st.Serving[n] = es
	}
	fillShares(&st, k)
	st.Buckets = []cluster.EpdgBucket{}
	for _, b := range k.Buckets {
		eb := cluster.EpdgBucket{Index: b.Index, Address: b.Address, Preferred: b.Preferred, Holder: b.Holder, State: b.State, Sessions: b.Sessions, Calls: b.Calls}
		if b.LastMove != nil && (b.LastMove.At != "" || b.LastMove.To != "") {
			eb.LastMove = &cluster.EpdgBucketMove{At: b.LastMove.At, From: b.LastMove.From, To: b.LastMove.To, Reason: b.LastMove.Reason}
		}
		st.Buckets = append(st.Buckets, eb)
	}
	sort.Slice(st.Buckets, func(i, j int) bool { return st.Buckets[i].Index < st.Buckets[j].Index })
	return st
}

// IsNoBuckets: the node's kit has no bucket API (404, or the path is not an API call it knows).
func IsNoBuckets(err error) bool {
	var ee *EpdgError
	return errors.As(err, &ee) && (ee.Status == http.StatusNotFound || ee.Status == http.StatusMethodNotAllowed || ee.Status == http.StatusNotImplemented)
}

// ReadBuckets reads the bucket state from the first node that answers. supported is false when every answering node's
// kit has no bucket API (an active/standby kit); err is set when no node answered at all.
func (r *EpdgReader) ReadBuckets(ctx context.Context) (node string, kb *KitBuckets, supported bool, err error) {
	nodes := r.order()
	if len(nodes) == 0 {
		return "", nil, false, ErrEpdgNodeNotOwned
	}
	var last error
	none := 0
	for _, n := range nodes {
		var v KitBuckets
		e := r.C.EpdgCall(ctx, n, http.MethodGet, PathBuckets, nil, &v)
		if e == nil {
			r.mu.Lock()
			r.last = n
			r.mu.Unlock()
			return n, &v, true, nil
		}
		if IsNoBuckets(e) {
			none++
			continue
		}
		last = e
		if !fallbackWorthy(e) {
			return "", nil, false, e
		}
	}
	if none == len(nodes) {
		return "", nil, false, nil
	}
	return "", nil, false, last
}

// producesBuckets is the live view "buckets".
func (r *EpdgReader) producesBuckets(ctx context.Context) (any, error) {
	node, kb, supported, err := r.ReadBuckets(ctx)
	if err != nil {
		return nil, err
	}
	out := EpdgBucketsLive{Node: node, Supported: supported, Alerts: []string{}}
	if !supported {
		out.Epdg = cluster.EpdgState{Mode: cluster.EpdgActiveStandby}
		return out, nil
	}
	ctl := ""
	if r.Control != nil {
		ctl = r.Control()
	}
	out.Epdg = kb.EpdgState(ctl)
	if r.Calls24 != nil {
		n, a := r.Calls24(ctx)
		ApplyCalls24(&out.Epdg, n, a)
	}
	out.Term, out.HoldDownUntil = kb.Term, kb.HoldDownUntil
	if kb.Alerts != nil {
		out.Alerts = kb.Alerts
	}
	return out, nil
}

// ApplyCalls24 puts the calls of the last 24 hours on the nodes' serving state and on the buckets (by SWu address).
func ApplyCalls24(st *cluster.EpdgState, byNode, byAddress map[string]int) {
	for n, sv := range st.Serving {
		sv.Calls24h = byNode[n]
		st.Serving[n] = sv
	}
	for i := range st.Buckets {
		st.Buckets[i].Calls24h = byAddress[st.Buckets[i].Address]
	}
}

// CallsWindow is the window of the "Calls (Last 24 h)" count.
const CallsWindow = 24 * time.Hour

const calls24TTL = 3 * time.Second

// SetCalls24 sets where the calls of the last 24 hours come from (the ePDG history store); one query per few seconds
// however many pages are subscribed.
func (s *Service) SetCalls24(f func(ctx context.Context, since time.Time) (byNode, byAddress map[string]int, err error)) {
	s.calls24Mu.Lock()
	s.calls24Fn = f
	s.calls24At = time.Time{}
	s.calls24Mu.Unlock()
}

// Calls24 returns the cached counts (refreshed when older than calls24TTL); empty maps when no history is kept.
func (s *Service) Calls24(ctx context.Context) (map[string]int, map[string]int) {
	s.calls24Mu.Lock()
	defer s.calls24Mu.Unlock()
	if s.calls24Fn == nil {
		return nil, nil
	}
	now := s.o.Now()
	if s.calls24At.IsZero() || now.Sub(s.calls24At) >= calls24TTL {
		n, a, err := s.calls24Fn(ctx, now.Add(-CallsWindow))
		if err == nil {
			s.calls24Node, s.calls24Addr, s.calls24At = n, a, now
		}
	}
	return s.calls24Node, s.calls24Addr
}

// ControlActive is the node that holds the ePDG's control role, from the last cluster read ("": not known).
func (s *Service) ControlActive() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live.Model != nil {
		for _, p := range s.live.Model.Pairs {
			if p.Kind == cluster.KindEPDG && (p.Active == "a" || p.Active == "b") {
				return p.Active
			}
		}
	}
	return ""
}

// attachEpdg puts the ePDG's bucket state on the model's ePDG pair (additive: nothing else of the model changes).
func attachEpdg(m *cluster.Model, st *cluster.EpdgState) {
	if m == nil || st == nil {
		return
	}
	for i := range m.Pairs {
		if m.Pairs[i].Kind != cluster.KindEPDG {
			continue
		}
		cp := *st
		if cp.ControlActive == "" {
			cp.ControlActive = m.Pairs[i].Active
		}
		m.Pairs[i].Epdg = &cp
	}
}

// readEpdgState reads the ePDG's mode and buckets for the model: nil when EasyManager owns no ePDG node, the kit has no
// buckets (remembered for a minute), or the nodes cannot be read (the model then simply has no epdg state).
func (s *Service) readEpdgState(ctx context.Context) *cluster.EpdgState {
	if len(s.EpdgOwnedNodes()) == 0 {
		return nil
	}
	s.mu.Lock()
	skip := s.o.Now().Before(s.epdgNoBuckets)
	s.mu.Unlock()
	if skip {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, bucketsReadTimeout)
	defer cancel()
	_, kb, supported, err := s.epdgBucketReader().ReadBuckets(cctx)
	if err != nil {
		return nil
	}
	if !supported {
		s.mu.Lock()
		s.epdgNoBuckets = s.o.Now().Add(bucketsNoneTTL)
		s.mu.Unlock()
		return nil
	}
	st := kb.EpdgState("")
	return &st
}

func (s *Service) epdgBucketReader() *EpdgReader {
	s.epdgRdMu.Lock()
	defer s.epdgRdMu.Unlock()
	if s.epdgRd == nil {
		s.epdgRd = &EpdgReader{C: s, Control: s.ControlActive, Calls24: s.Calls24}
	}
	return s.epdgRd
}

// ---- actions

// Bucket action kinds.
const (
	BucketMove      = "move"
	BucketDrain     = "drain"
	BucketUndrain   = "undrain"
	BucketHandback  = "handback"
	BucketRebalance = "rebalance"
	BucketRestart   = "restart"
)

// BucketAction is one operator action on the buckets.
type BucketAction struct {
	Kind    string `json:"kind"`
	Address string `json:"address,omitempty"` // move
	To      string `json:"to,omitempty"`      // move: a or b
	Node    string `json:"node,omitempty"`    // drain, undrain: a or b; restart: a, b or both
	Force   bool   `json:"force,omitempty"`
}

// BucketResult is the kit's answer to an action (contract section 4).
type BucketResult struct {
	Accepted     bool     `json:"accepted"`
	Reason       string   `json:"reason,omitempty"`
	Moved        []string `json:"moved"`
	SkippedCalls []string `json:"skipped_calls"`
	// JobID and Mode: the restart is a kit job (202 {job_id, mode}); Node is the node that took it.
	JobID string `json:"job_id,omitempty"`
	Mode  string `json:"mode,omitempty"`
	Node  string `json:"-"`
}

// CodeBucketsRefused is the kit's problem code for a bucket command the controller refused (409; the controller's own
// JSON is the problem's result member, a 200 is an accepted command).
const CodeBucketsRefused = "buckets.refused"

// Validate checks an action before it is sent.
func (a BucketAction) Validate() error {
	node := func(v string, both bool) error {
		if v == "a" || v == "b" || (both && v == "both") {
			return nil
		}
		if both {
			return &InputError{"node is a, b or both"}
		}
		return &InputError{"node is a or b"}
	}
	switch a.Kind {
	case BucketMove:
		if ip := net.ParseIP(a.Address); ip == nil || ip.To4() == nil {
			return &InputError{"address is the bucket's IPv4 address"}
		}
		return node(a.To, false)
	case BucketDrain, BucketUndrain:
		return node(a.Node, false)
	case BucketRestart:
		return node(a.Node, true)
	case BucketHandback, BucketRebalance:
		return nil
	}
	return &InputError{"unknown bucket action " + a.Kind}
}

// path and body of the kit call.
func (a BucketAction) call() (string, any) {
	switch a.Kind {
	case BucketMove:
		return PathBuckets + "/move", map[string]any{"address": a.Address, "to": a.To, "force": a.Force}
	case BucketDrain:
		return PathBuckets + "/drain", map[string]any{"node": a.Node, "force": a.Force}
	case BucketUndrain:
		return PathBuckets + "/undrain", map[string]any{"node": a.Node}
	case BucketHandback:
		return PathBuckets + "/handback", map[string]any{}
	case BucketRebalance:
		return PathBuckets + "/rebalance", map[string]any{}
	}
	return PathEpdgRestart, map[string]any{"node": a.Node, "force": a.Force}
}

// ErrNotDualActive: a bucket action needs the pair in dual-active mode.
var ErrNotDualActive = errors.New("the ePDG pair is not in dual-active mode: buckets exist only in dual-active mode (Switch Mode first)")

// BucketAction runs one action through the pair: it is sent to the node that answered last (either node accepts every
// command and forwards it to the right one). Restart is also valid in active/standby mode (the kit then restarts as it
// always did), so only the bucket moves need dual-active.
func (s *Service) BucketAction(ctx context.Context, a BucketAction) (*BucketResult, error) {
	return RunBucketAction(ctx, s.epdgBucketReader(), a)
}

// RunBucketAction is BucketAction over a reader (the Service's; a fake in tests).
func RunBucketAction(ctx context.Context, rd *EpdgReader, a BucketAction) (*BucketResult, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	node, kb, supported, err := rd.ReadBuckets(ctx)
	if err != nil {
		return nil, err
	}
	if a.Kind != BucketRestart && (!supported || !kb.DualActive()) {
		return nil, ErrNotDualActive
	}
	if node == "" {
		node = rd.order()[0]
	}
	path, body := a.call()
	var res BucketResult
	if err := rd.C.EpdgCall(ctx, node, http.MethodPost, path, body, &res); err != nil {
		var ee *EpdgError
		if errors.As(err, &ee) && ee.Code == CodeBucketsRefused {
			// a refusal is an answer: the controller's JSON is in result, its reason in detail
			ref := BucketResult{Moved: []string{}, SkippedCalls: []string{}}
			if len(ee.Result) > 0 {
				_ = json.Unmarshal(ee.Result, &ref)
			}
			ref.Accepted = false
			if ref.Reason == "" {
				ref.Reason = ee.Detail
			}
			ref.Node = node
			return &ref, nil
		}
		return nil, err
	}
	res.Node = node
	res.Accepted = true // 200 (or 202 for the restart job) is an accepted command
	if res.Moved == nil {
		res.Moved = []string{}
	}
	if res.SkippedCalls == nil {
		res.SkippedCalls = []string{}
	}
	return &res, nil
}

// describe is the action in words, for the audit and the job log.
func (a BucketAction) Describe() string {
	switch a.Kind {
	case BucketMove:
		return fmt.Sprintf("Move bucket %s to node %s", a.Address, strings.ToUpper(a.To))
	case BucketDrain:
		return "Drain node " + strings.ToUpper(a.Node)
	case BucketUndrain:
		return "Undrain node " + strings.ToUpper(a.Node)
	case BucketHandback:
		return "Hand back now"
	case BucketRebalance:
		return "Rebalance now"
	}
	return "Restart the ePDG (" + a.Node + ")"
}
