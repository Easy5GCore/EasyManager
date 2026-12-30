package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// A fake of the kit's management API for two ePDG nodes with buckets (contract sections 4 and 6), stateful enough to
// run the mode switch and the dual-active upgrade. Addresses are RFC 5737.

var bucketAddrs = []string{"192.0.2.30", "192.0.2.40", "192.0.2.31", "192.0.2.41"}

type kitNode struct {
	role       string // control role: active or standby
	mode       string // "" or active-standby, dual-active
	commit     string
	noBuckets  bool // the kit has no bucket API (404)
	ready      bool // serving in dual-active
	draining   bool
	refuseMode bool // POST /ha/mode answers 409
	modeFail   bool // the node's mode job fails
	unhealthy  bool
	swu        string
	epdgIP     string
	jobPolls   int
	// kitUndrainFails: the kit job fails after the new kit went in (its own undrain was refused as busy)
	kitUndrainFails bool
	extra           map[string]string // other site keys (the load-balancing ones)
	applied         []string          // the restart list of each apply
	ctlVer          string            // the HA controller's installed version ("": v0.6.0-aa.2)
	ctlStale        bool              // the controller process runs an older binary than the installed one
	noCtl           bool              // the kit reports no controller block (an old kit)
	staleImage      bool              // the ePDG daemon still runs the old image after the upgrade (a kit before 8de64cc)
	restarts        int               // drained restarts asked of this node
}

type kitBucket struct {
	addr, pref, holder, state string
	calls, sessions           int
}

type fakeKit struct {
	mu              sync.Mutex
	clk             *fakeClock
	n               map[string]*kitNode
	b               []*kitBucket
	calls           []string
	refuseSw        bool
	undrainBusy     int // undrain requests refused as busy (the controller restarts the serving daemon)
	handbackIgnored int // Hand Back Now requests that move nothing (the preferred node is not taking yet)
	modeJobs        int
	swFailsTo       string // a switchover to this node is accepted but the role never moves
	// the packet core's plan
	coreSite   map[string]any
	coreRisks  bool
	coreFail   bool
	coreNoRead bool
	deployed   []map[string]any
	coreJobs   int
	// the bucket commands are refused (409 buckets.refused)
	refuseBuckets string
	// mode switch v2: the HA identity differs between the nodes (the handover is refused), and the number of times the
	// control active reads its peer as not caught up yet
	identityBad bool
	peerLag     int
	// every POST /ha/mode as the kit saw it: node, mode, restart_controller, force, and whether the node was control active
	renders []render
}

type render struct {
	node, mode       string
	restart, force   bool
	wasControlActive bool
}

// follows: bucket 0 follows the control role of node n (its peer is not dual-active).
func (k *fakeKit) follows(n string) bool { return !k.dual(peerOf(n)) }

// bucket0Owner puts bucket 0 where the rules say after a role or mode change: a dual-active node that follows the control
// role holds it when it is control active and not otherwise; with both dual-active it stays where it is.
func (k *fakeKit) bucket0Owner() {
	b0 := k.b[0]
	for _, n := range []string{"a", "b"} {
		nd := k.n[n]
		if !k.dual(n) || !nd.ready || !k.follows(n) {
			continue
		}
		if nd.role == "active" {
			if !nd.draining {
				b0.holder, b0.state = n, "held"
			}
		} else if b0.holder == n {
			b0.holder, b0.state = "", ""
		}
	}
}

func (k *fakeKit) ctlOf(n string) string {
	if v := k.n[n].ctlVer; v != "" {
		return v
	}
	return "v0.6.0-aa.2"
}

func newKit() *fakeKit {
	k := &fakeKit{clk: &fakeClock{t: time.Unix(1000, 0)}, n: map[string]*kitNode{
		"a": {role: "active", commit: oldCommit, swu: strings.Join(bucketAddrs, " "), epdgIP: bucketAddrs[0]},
		"b": {role: "standby", commit: oldCommit, swu: strings.Join(bucketAddrs, " "), epdgIP: bucketAddrs[0]},
	}, coreSite: map[string]any{"ims": map[string]any{"epdg": bucketAddrs[0]}}}
	for i, a := range bucketAddrs {
		k.b = append(k.b, &kitBucket{addr: a, pref: []string{"a", "b"}[i%2]})
	}
	return k
}

// dualKit is a pair already running dual-active, balanced, node a holding the control role.
func dualKit() *fakeKit {
	k := newKit()
	for _, nd := range k.n {
		nd.mode, nd.ready = "dual-active", true
	}
	for _, b := range k.b {
		b.holder, b.state = b.pref, "held"
	}
	return k
}

func (k *fakeKit) EpdgOwnedNodes() []string { return []string{"a", "b"} }
func (k *fakeKit) log(s string)             { k.calls = append(k.calls, s) }
func (k *fakeKit) order() string            { return strings.Join(k.calls, "\n") }

func (k *fakeKit) dual(n string) bool { return k.n[n].mode == "dual-active" }

// adopt: a node that serves takes the free buckets (all of them, or only its preferred ones).
func (k *fakeKit) adopt(n string, all bool) {
	nd := k.n[n]
	if !k.dual(n) || !nd.ready || nd.draining {
		return
	}
	for i, b := range k.b {
		if i == 0 && k.follows(n) && nd.role != "active" {
			continue // bucket 0 follows the control role: a standby does not take it
		}
		if b.holder == "" && (all || b.pref == n || (i == 0 && k.follows(n))) {
			b.holder, b.state = n, "held"
		}
	}
}

func (k *fakeKit) kitView(asked string) map[string]any {
	serving := map[string]any{}
	for _, n := range []string{"a", "b"} {
		if !k.dual(n) {
			continue
		}
		held, sess, calls := 0, 0, 0
		for _, b := range k.b {
			if b.holder == n {
				held++
				sess += b.sessions
				calls += b.calls
			}
		}
		serving[n] = map[string]any{"ready": k.n[n].ready, "sessions": sess, "calls": calls, "held": held, "draining": k.n[n].draining}
	}
	bs := []map[string]any{}
	for i, b := range k.b {
		st := b.state
		if b.holder == "" {
			st = "free"
		}
		bs = append(bs, map[string]any{"index": i, "address": b.addr, "preferred": b.pref, "holder": b.holder, "state": st, "sessions": b.sessions, "calls": b.calls, "accepting": true})
	}
	peerMode := "active-standby"
	if k.dual(peerOf(asked)) {
		peerMode = "dual-active"
	}
	ctl := ""
	for _, n := range []string{"a", "b"} {
		if k.n[n].role == "active" {
			ctl = n
		}
	}
	return map[string]any{"mode": "dual-active", "node": asked, "peer": peerOf(asked), "term": 3, "serving": serving, "buckets": bs,
		"peer_mode": peerMode, "control_active": ctl, "bucket0_follows_control": k.follows(asked), "retired": false}
}

func (k *fakeKit) EpdgCall(_ context.Context, letter, method, path string, in, out any) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	nd := k.n[letter]
	put := func(v any) error {
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, out)
	}
	body := map[string]any{}
	if in != nil {
		b, _ := json.Marshal(in)
		_ = json.Unmarshal(b, &body)
	}
	other := k.n[peerOf(letter)]
	if method == "POST" && strings.HasPrefix(path, "/api/v1/buckets/") && k.refuseBuckets != "" {
		return &EpdgError{Status: 409, Code: "buckets.refused", Detail: k.refuseBuckets, Result: json.RawMessage(`{"accepted":false,"reason":"` + k.refuseBuckets + `","moved":[],"skipped_calls":["192.0.2.31"]}`)}
	}
	switch method + " " + path {
	case "GET /api/v1/status":
		return put(map[string]any{"role": nd.role, "kit": map[string]any{"commit": nd.commit}, "units": []map[string]any{{"name": "epdg-aaa.service", "active": "active"}}})
	case "GET /api/v1/ha":
		peerMode := ""
		if k.dual(peerOf(letter)) {
			peerMode = "dual-active"
		}
		caught := true
		if nd.role == "active" && k.peerLag > 0 {
			k.peerLag--
			caught = false
		}
		out := map[string]any{"paired": true, "check": map[string]any{"ok": !nd.unhealthy, "output": "check failed"},
			"status": map[string]any{"role": nd.role, "eligible": true, "peer": map[string]any{"role": other.role, "mode": peerMode, "eligible": true, "caught_up": caught, "released": false, "identity_ok": !k.identityBad}}}
		if !nd.noCtl {
			out["controller"] = map[string]any{"stale": nd.ctlStale, "running": true, "installed_version": k.ctlOf(letter)}
		}
		return put(out)
	case "GET /api/v1/settings":
		vals := map[string]string{"SWU_BUCKETS": nd.swu, "EPDG_IP": nd.epdgIP, "EPDG_MODE": nd.mode}
		for kk, v := range nd.extra {
			vals[kk] = v
		}
		return put(map[string]any{"values": vals, "hash": "h1"})
	case "PUT /api/v1/settings":
		if nd.extra == nil {
			nd.extra = map[string]string{}
		}
		if vs, ok := body["values"].(map[string]any); ok {
			for kk, v := range vs {
				nd.extra[kk], _ = v.(string)
			}
		}
		k.log("settings " + letter)
		return nil
	case "POST /api/v1/settings/apply":
		nd.applied = append(nd.applied, fmt.Sprint(body["restart"]))
		k.log("apply " + letter + " " + fmt.Sprint(body["restart"]))
		return put(map[string]any{"job_id": "m-" + letter + "-apply"})
	case "GET /api/v1/epdg/health":
		return put(map[string]any{"status": "ok"})
	case "GET /api/v1/epdg/status":
		return put(map[string]any{"active_clients": 12})
	case "GET /api/v1/buckets":
		if nd.noBuckets {
			return &EpdgError{Status: 404, Detail: "not found"}
		}
		if !k.dual(letter) {
			return put(map[string]any{"mode": "active-standby"})
		}
		return put(k.kitView(letter))
	case "POST /api/v1/ha/mode":
		mode, _ := body["mode"].(string)
		rs, _ := body["restart_controller"].(bool)
		fc, _ := body["force"].(bool)
		k.renders = append(k.renders, render{node: letter, mode: mode, restart: rs, force: fc, wasControlActive: nd.role == "active"})
		k.log(fmt.Sprintf("mode %s %s", letter, mode))
		if nd.role == "active" {
			return &EpdgError{Status: 409, Code: "ha.mode_needs_standby", Detail: "this node holds the control role: Make Active to the peer first"}
		}
		if mode != "dual-active" && !k.holdsNone(letter) && !fc {
			return &EpdgError{Status: 409, Code: "ha.mode_refused", Detail: "the node holds buckets"}
		}
		if nd.refuseMode {
			return &EpdgError{Status: 409, Code: "ha.mode_needs_manager", Detail: "refused"}
		}
		if nd.modeFail {
			nd.modeFail = false
			k.modeJobs++
			return put(map[string]any{"job_id": "mf-" + letter})
		}
		if mode == "dual-active" {
			nd.mode, nd.ready = mode, true
			k.adopt(letter, false)
		} else {
			nd.mode, nd.ready, nd.draining = "active-standby", false, false
			for _, b := range k.b {
				if b.holder == letter {
					b.holder, b.state = "", ""
				}
			}
		}
		// the peer may now serve what the node released, and bucket 0 follows the control role while the peer is not dual
		if k.dual(peerOf(letter)) {
			k.adopt(peerOf(letter), mode != "dual-active")
		}
		k.bucket0Owner()
		k.modeJobs++
		return put(map[string]any{"job_id": fmt.Sprintf("m-%d", k.modeJobs), "mode": mode, "from": "x"})
	case "POST /api/v1/ha/switchover":
		k.log("switchover " + letter)
		if k.refuseSw {
			return put(map[string]any{"accepted": false, "reason": "the standby is not caught up"})
		}
		if k.identityBad {
			return put(map[string]any{"accepted": false, "reason": "same identity false"})
		}
		if k.swFailsTo == peerOf(letter) {
			return put(map[string]any{"accepted": true})
		}
		nd.role, other.role = "standby", "active"
		k.bucket0Owner()
		k.adopt(peerOf(letter), true)
		k.bucket0Owner()
		return put(map[string]any{"accepted": true})
	case "POST /api/v1/buckets/drain":
		n, _ := body["node"].(string)
		k.log("drain " + n)
		k.n[n].draining = true
		var skipped []string
		for _, b := range k.b {
			if b.holder == n {
				if b.calls > 0 {
					skipped = append(skipped, b.addr)
					continue
				}
				if k.n[peerOf(n)].ready && !k.n[peerOf(n)].draining {
					b.holder = peerOf(n)
				}
			}
		}
		return put(map[string]any{"accepted": true, "moved": []string{}, "skipped_calls": skipped})
	case "POST /api/v1/buckets/undrain":
		n, _ := body["node"].(string)
		k.log("undrain " + n)
		if k.undrainBusy > 0 {
			k.undrainBusy--
			return &EpdgError{Status: 409, Code: "buckets.refused", Detail: "busy on " + n + ": restart (files changed) in progress"}
		}
		k.n[n].draining = false
		return put(map[string]any{"accepted": true})
	case "POST /api/v1/ha/restart-controller":
		k.log("restart-controller " + letter)
		return put(map[string]any{"job_id": "m-rc"})
	case "POST /api/v1/buckets/rebalance":
		k.log("rebalance")
		return put(map[string]any{"accepted": true})
	case "POST /api/v1/buckets/handback":
		k.log("handback")
		if k.handbackIgnored > 0 {
			// the preferred node does not count as taking buckets yet: accepted, nothing moves
			k.handbackIgnored--
			return put(map[string]any{"accepted": true, "moved": []string{}})
		}
		var skipped []string
		for _, b := range k.b {
			if b.holder != "" && b.holder != b.pref && k.n[b.pref].ready && !k.n[b.pref].draining {
				if b.calls > 0 {
					skipped = append(skipped, b.addr)
					continue
				}
				b.holder = b.pref
			}
		}
		return put(map[string]any{"accepted": true, "moved": []string{}, "skipped_calls": skipped})
	case "POST /api/v1/buckets/move":
		k.log(fmt.Sprintf("move %v %v force=%v", body["address"], body["to"], body["force"]))
		for _, b := range k.b {
			if b.addr == body["address"] {
				if b.calls > 0 && body["force"] != true {
					return put(map[string]any{"accepted": true, "moved": []string{}, "skipped_calls": []string{b.addr}})
				}
				b.holder = body["to"].(string)
			}
		}
		return put(map[string]any{"accepted": true, "moved": []string{fmt.Sprint(body["address"])}})
	case "POST /api/v1/epdg/restart":
		k.log(fmt.Sprintf("restart %v", body["node"]))
		nd.restarts++
		nd.staleImage = false
		return put(map[string]any{"job_id": "r-1", "mode": "dual-active"})
	case "GET /api/v1/services":
		img := "easycore-epdg:" + nd.commit[:12]
		if nd.staleImage && nd.commit == newCommit {
			img = "easycore-epdg:0ld000000000"
		}
		return put(map[string]any{"containers": []map[string]any{{"name": "epdg-epdg-1", "image": img, "state": "running"}}})
	case "POST /api/v1/upgrade":
		k.log("upgrade " + letter)
		nd.jobPolls = 0
		return put(map[string]any{"job_id": "j-" + letter})
	case "GET /api/v1/jobs/j-" + letter:
		nd.jobPolls++
		if nd.jobPolls == 1 {
			return put(map[string]any{"state": "running"})
		}
		nd.commit = newCommit
		if nd.kitUndrainFails {
			return put(map[string]any{"state": "failed", "error": "the upgrade finished but this node could not be undrained: busy: restart (files changed) in progress"})
		}
		return put(map[string]any{"state": "done"})
	}
	if path == "/api/v1/jobs/r-1" {
		return put(map[string]any{"state": "done"})
	}
	if strings.HasPrefix(path, "/api/v1/jobs/m-") {
		return put(map[string]any{"state": "done"})
	}
	if strings.HasPrefix(path, "/api/v1/jobs/mf-") {
		return put(map[string]any{"state": "failed", "error": "render failed", "log": []string{"boom"}})
	}
	return fmt.Errorf("fake: unexpected %s %s", method, path)
}

// CoreCall is the packet core's plan API.
func (k *fakeKit) CoreCall(_ context.Context, method, path string, in, out any) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	put := func(v any) error {
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, out)
	}
	switch method + " " + path {
	case "GET /api/v1/core/site":
		if k.coreNoRead {
			return &NodeError{Status: 502, Detail: "the core is not owned"}
		}
		return put(map[string]any{"site": k.coreSite, "applied": k.coreSite})
	case "POST /api/v1/core/preview":
		k.log("core preview")
		pv := map[string]any{"expect": "e1", "problems": []any{}, "network": map[string]any{"risks": []any{}}}
		if k.coreRisks {
			pv["network"] = map[string]any{"risks": []map[string]any{{"id": "r1", "message": "the transit changes"}}}
		}
		return put(pv)
	case "POST /api/v1/core/deploy":
		b, _ := json.Marshal(in)
		var d struct {
			Site   map[string]any `json:"site"`
			Expect string         `json:"expect"`
			Ack    []string       `json:"acknowledge_risks"`
		}
		_ = json.Unmarshal(b, &d)
		k.log(fmt.Sprintf("core deploy expect=%s ack=%v", d.Expect, d.Ack))
		k.deployed = append(k.deployed, d.Site)
		if !k.coreFail {
			k.coreSite = d.Site
		}
		k.coreJobs++
		return put(map[string]any{"job_id": k.coreJobs})
	}
	if strings.HasPrefix(path, "/api/v1/jobs/") {
		if k.coreFail {
			return put(map[string]any{"status": "failed", "error": "network apply failed"})
		}
		return put(map[string]any{"status": "succeeded"})
	}
	return fmt.Errorf("fake core: unexpected %s %s", method, path)
}

// runSteps runs a job's steps as the runner does: the first failure stops it, and the steps done so far are undone in reverse.
func runSteps(steps []jobs.Step) (details []string, failed string, err error) {
	var done []int
	for i, st := range steps {
		name := st.Name
		sc := &jobs.StepContext{Context: context.Background(), Detail: func(s string) { details = append(details, name+": "+s) }}
		e := st.Do(sc)
		if e != nil {
			if _, soft := e.(*jobs.SoftError); soft {
				details = append(details, name+" (soft): "+e.Error())
				done = append(done, i)
				continue
			}
			failed, err = name, e
			break
		}
		done = append(done, i)
	}
	if err != nil {
		for k := len(done) - 1; k >= 0; k-- {
			st := steps[done[k]]
			if st.Undo == nil {
				continue
			}
			sc := &jobs.StepContext{Context: context.Background(), Detail: func(s string) { details = append(details, "undo "+st.Name+": "+s) }}
			if uerr := st.Undo(sc); uerr != nil {
				details = append(details, "UNDO FAILED "+st.Name+": "+uerr.Error())
			}
		}
	}
	return details, failed, err
}

func (k *fakeKit) modeSwitch(mode string) *EpdgModeSwitch {
	m := NewEpdgModeSwitch(k, EpdgModeRequest{Mode: mode})
	m.Clock, m.Poll = k.clk, time.Second
	return m
}

func (k *fakeKit) roles() string {
	return fmt.Sprintf("a=%s/%s b=%s/%s", k.n["a"].role, orAS(k.n["a"].mode), k.n["b"].role, orAS(k.n["b"].mode))
}

func orAS(m string) string {
	if m == "" {
		return "active-standby"
	}
	return m
}

func bgCtx() context.Context { return context.Background() }

func testStepCtx() *jobs.StepContext {
	return &jobs.StepContext{Context: context.Background(), Detail: func(string) {}}
}

func (k *fakeKit) holdsNone(n string) bool {
	for _, b := range k.b {
		if b.holder == n {
			return false
		}
	}
	return true
}
