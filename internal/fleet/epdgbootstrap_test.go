package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

const (
	bsKey     = "11112222333344445555666677778888aaaabbbbccccddddeeeeffff00001111"
	bsKeyID   = "0123456789abcdef"
	bsBundle  = "-----BEGIN AGE ENCRYPTED FILE-----\nc2VjcmV0LWNpcGhlcnRleHQ=\n-----END AGE ENCRYPTED FILE-----"
	bsRecip   = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
	bsPairKey = "pairkeyplaintext0123456789abcdef0123456789abcdef0123456789abcdef01"
)

// fakeEpdgKit is one ePDG node's management API with its kit behind it: just enough state to follow the bootstrap.
type fakeEpdgKit struct {
	letter   string
	site     map[string]string
	hash     int
	single   bool // the single-node unit runs and is enabled
	pairKey  bool
	wg       string
	ctrl     bool // easycore-ha built
	inited   bool
	started  bool
	pending  bool // a network change waits for a confirm
	jobs     map[string]string
	jobPolls map[string]int
	failJob  string // a path whose job fails
	sbReads  int
	eligible int // ha reads of the standby before it can take over
	keyID    string
	key      string
}

type fakeBootstrap struct {
	mu         sync.Mutex
	clk        *fakeClock
	n          map[string]*fakeEpdgKit
	calls      []string
	owned      []string
	coreIn     []string // keys the core received
	coreErr    error
	seq        int
	bundleSeen string
}

func newBootstrapFake() *fakeBootstrap {
	stack := func() map[string]string {
		return map[string]string{"EPDG_IP": "203.0.113.10", "AAA_IP": "203.0.113.11", "PGW_GTPC_IP": "198.51.100.37", "MCC": "001", "MNC": "01", "XDP_IF": "ens19", "XDP_MODE": "native",
			"TRANSIT_IF": "ens19", "TRANSIT_GW": "192.0.2.1", "OSPF_IMPORT_NETS": "203.0.113.0/24", "OSPF_AREA": "0.0.0.0"}
	}
	a, b := stack(), stack()
	a["NODE_NAME"], a["MGMT_IP"], a["TRANSIT_IP"] = "epdg-a", "192.0.2.101", "192.0.2.11"
	b["NODE_NAME"], b["MGMT_IP"], b["TRANSIT_IP"] = "epdg-b", "192.0.2.102", "192.0.2.12"
	mk := func(l string, site map[string]string) *fakeEpdgKit {
		return &fakeEpdgKit{letter: l, site: site, single: true, jobs: map[string]string{}, jobPolls: map[string]int{}, eligible: 2, keyID: bsKeyID, key: bsKey}
	}
	return &fakeBootstrap{clk: &fakeClock{t: time.Unix(1000, 0)}, owned: []string{"a", "b"}, n: map[string]*fakeEpdgKit{"a": mk("a", a), "b": mk("b", b)}}
}

func (f *fakeBootstrap) EpdgOwnedNodes() []string { return f.owned }

func (f *fakeBootstrap) PutEpdgSwitchoverKey(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "core PUT switchover-key")
	if f.coreErr != nil {
		return f.coreErr
	}
	f.coreIn = append(f.coreIn, key)
	return nil
}

func (f *fakeBootstrap) log(s string) { f.calls = append(f.calls, s) }

func (f *fakeBootstrap) newJob(nd *fakeEpdgKit, tag string) map[string]any {
	f.seq++
	id := fmt.Sprintf("j%d", f.seq)
	nd.jobs[id] = tag
	return map[string]any{"job_id": id}
}

func (f *fakeBootstrap) EpdgCall(_ context.Context, letter, method, path string, in, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	nd := f.n[letter]
	put := func(v any) error {
		if out == nil {
			return nil
		}
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, out)
	}
	body, _ := in.(map[string]any)
	switch method + " " + path {
	case "GET /api/v1/ha":
		role := ""
		if nd.started {
			role = map[string]string{"a": "active", "b": "standby"}[letter]
			if letter == "b" {
				nd.sbReads++
			}
		}
		return put(map[string]any{"paired": nd.started, "wg_public_key": nd.wg, "pair_key_present": nd.pairKey,
			"status": map[string]any{"role": role, "eligible": letter == "b" && nd.sbReads > nd.eligible},
			"check":  map[string]any{"ok": nd.inited, "output": "node.yaml missing"}})
	case "GET /api/v1/settings":
		vals := map[string]string{}
		for k, v := range nd.site {
			vals[k] = v
		}
		var pend any
		if nd.pending {
			pend = map[string]any{"seconds_left": 100}
		}
		return put(map[string]any{"values": vals, "hash": fmt.Sprint(nd.hash), "pending_confirm": pend})
	case "PUT /api/v1/settings":
		f.log("site " + letter)
		if body["hash"] != fmt.Sprint(nd.hash) {
			return &EpdgError{Status: 409, Detail: "the site file changed since you read it"}
		}
		for k, v := range body["values"].(map[string]string) {
			nd.site[k] = v
		}
		nd.hash++
		return put(map[string]any{"changed": []string{}})
	case "GET /api/v1/services":
		act := "inactive"
		if nd.single {
			act = "active"
		}
		return put(map[string]any{"units": []map[string]any{{"name": "easycore-epdg.service", "active": act, "enabled": map[bool]string{true: "enabled", false: "disabled"}[nd.single]}}})
	case "POST /api/v1/services/easycore-epdg.service/disable":
		f.log("stop-single " + letter)
		nd.single = false
		return put(f.newJob(nd, "stop"))
	case "POST /api/v1/services/easycore-ha.service/enable":
		f.log("start-ha " + letter)
		if !nd.inited {
			return &EpdgError{Status: 409, Detail: "not initialised"}
		}
		nd.started = true
		return put(f.newJob(nd, "start"))
	case "POST /api/v1/ha/controller":
		f.log("controller " + letter)
		nd.ctrl = true
		return put(f.newJob(nd, "controller"))
	case "POST /api/v1/ha/init":
		f.log(fmt.Sprintf("init %s force=%v", letter, body["force"]))
		if !nd.ctrl || nd.site["NODE_ID"] == "" || nd.site["PEER_WG_PUBLIC_KEY"] == "" {
			return &EpdgError{Status: 409, Detail: "init needs the controller and the pair settings"}
		}
		nd.inited = true
		return put(f.newJob(nd, "init"))
	case "POST /api/v1/settings/apply":
		f.log("apply " + letter)
		nd.pending = true
		return put(f.newJob(nd, "apply"))
	case "POST /api/v1/settings/confirm":
		f.log("confirm " + letter)
		if !nd.pending {
			return &EpdgError{Status: 404, Detail: "nothing pending"}
		}
		nd.pending = false
		return put(map[string]any{"confirmed": true})
	case "GET /api/v1/ha/pair/recipient":
		f.log("recipient " + letter)
		return put(map[string]any{"recipient": bsRecip})
	case "POST /api/v1/ha/pair/keys":
		f.log("keys " + letter)
		if body["recipient"] != bsRecip {
			return &EpdgError{Status: 422, Detail: "recipient"}
		}
		nd.pairKey, nd.wg = true, "wgpub-"+letter
		return put(map[string]any{"bundle": bsBundle, "wg_public_key": nd.wg})
	case "POST /api/v1/ha/pair/key":
		f.log("key " + letter)
		f.bundleSeen, _ = body["bundle"].(string)
		nd.pairKey, nd.wg = true, "wgpub-"+letter
		return put(map[string]any{"ok": true, "wg_public_key": nd.wg})
	case "GET /api/v1/ha/switchover-key":
		f.log("switchover-key " + letter)
		return put(map[string]any{"key": nd.key, "key_id": nd.keyID})
	}
	if strings.HasPrefix(path, "/api/v1/jobs/") && method == "GET" {
		id := strings.TrimPrefix(path, "/api/v1/jobs/")
		tag, ok := nd.jobs[id]
		if !ok {
			return &EpdgError{Status: 404, Detail: "no such job"}
		}
		nd.jobPolls[id]++
		if nd.jobPolls[id] == 1 {
			return put(map[string]any{"state": "running"})
		}
		if nd.failJob == tag {
			return put(map[string]any{"state": "failed", "error": tag + " failed on the node", "log": []string{"boom"}})
		}
		return put(map[string]any{"state": "done"})
	}
	return fmt.Errorf("fake: unexpected %s %s", method, path)
}

func (f *fakeBootstrap) req() EpdgBootstrapRequest {
	return EpdgBootstrapRequest{
		A: EpdgBootstrapNode{Loopback: "203.0.113.12", LinkIP: "203.0.113.1", UpstreamRID: "192.0.2.1"},
		B: EpdgBootstrapNode{Loopback: "203.0.113.13", LinkIP: "203.0.113.2", UpstreamRID: "192.0.2.1", WGPort: 51821},
	}
}

func (f *fakeBootstrap) run(t *testing.T, req EpdgBootstrapRequest) ([]string, error) {
	t.Helper()
	b := NewEpdgBootstrap(f, req)
	b.Clock = f.clk
	var details []string
	for _, st := range b.Steps() {
		name := st.Name
		err := st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(s string) { details = append(details, name+": "+s) }})
		f.log("step " + name)
		if err != nil {
			f.log("FAILED " + name)
			return details, err
		}
	}
	return details, nil
}

func TestBootstrapPairsTwoSingleNodesInTheKitsOrder(t *testing.T) {
	f := newBootstrapFake()
	details, err := f.run(t, f.req())
	if err != nil {
		t.Fatalf("bootstrap failed: %v\n%s", err, f.order())
	}
	// the kit's order: controller, pair key (recipient on B, keys on A, key on B), site files, stop the single stack,
	// apply and confirm, init, check, start A then B, the key to the core
	order := []string{"controller a", "controller b", "recipient b", "keys a", "key b", "site a", "site b", "stop-single a", "stop-single b",
		"apply a", "apply b", "confirm a", "confirm b", "init a force=true", "init b force=true", "start-ha a", "start-ha b", "switchover-key a", "core PUT switchover-key"}
	at := -1
	for _, want := range order {
		i := idx(f.calls[at+1:], want)
		if i < 0 {
			t.Fatalf("%q is missing or out of order after position %d:\n%s", want, at, f.order())
		}
		at += 1 + i
	}
	// the site files: node letters, the peer's values and WireGuard key, the port only where given
	a, b := f.n["a"].site, f.n["b"].site
	if a["NODE_ID"] != "a" || b["NODE_ID"] != "b" || a["PEER_WG_PUBLIC_KEY"] != "wgpub-b" || b["PEER_WG_PUBLIC_KEY"] != "wgpub-a" ||
		a["PEER_MGMT_IP"] != "192.0.2.102" || b["PEER_NODE_NAME"] != "epdg-a" || a["PEER_LINK_IP"] != "203.0.113.2" || b["PEER_LOOPBACK"] != "203.0.113.12" ||
		a["NODE_LOOPBACK"] != "203.0.113.12" || b["LINK_IP"] != "203.0.113.2" || b["WG_PORT"] != "51821" || a["WG_PORT"] != "" {
		t.Fatalf("site files: %v\n%v", a, b)
	}
	if f.n["a"].single || f.n["b"].single {
		t.Fatal("the single-node stack still runs")
	}
	if len(f.coreIn) != 1 || f.coreIn[0] != bsKey {
		t.Fatalf("the core got %v", f.coreIn)
	}
	// the pair key moved as the bundle (ciphertext), and EasyManager never held it in the clear
	if f.bundleSeen != bsBundle {
		t.Fatalf("node B got %q", f.bundleSeen)
	}
	// no secret in the job's details: not the switchover key, not the bundle
	all := strings.Join(details, "\n")
	if strings.Contains(all, bsKey) || strings.Contains(all, "c2VjcmV0") || !strings.Contains(all, bsKeyID) {
		t.Fatalf("details: %s", all)
	}
	if f.clk.t.Equal(time.Unix(1000, 0)) {
		t.Fatal("the waits ran on the fake clock")
	}
}

func (f *fakeBootstrap) order() string { return strings.Join(f.calls, "\n") }

func TestBootstrapRefusesBeforeChangingAnything(t *testing.T) {
	cases := []struct {
		name string
		mut  func(f *fakeBootstrap)
		want string
	}{
		{"one node owned", func(f *fakeBootstrap) { f.owned = []string{"a"} }, "must own both"},
		{"stacks differ", func(f *fakeBootstrap) { f.n["b"].site["MNC"] = "02" }, "differ in MNC"},
		{"already paired", func(f *fakeBootstrap) { f.n["b"].started = true }, "part of a pair"},
		{"no management address", func(f *fakeBootstrap) { delete(f.n["a"].site, "MGMT_IP") }, "no MGMT_IP"},
		{"same name", func(f *fakeBootstrap) { f.n["b"].site["NODE_NAME"] = "epdg-a" }, "same NODE_NAME"},
		{"network confirm pending", func(f *fakeBootstrap) { f.n["a"].pending = true }, "waits for a network confirm"},
		{"a wrong letter", func(f *fakeBootstrap) { f.n["a"].site["NODE_ID"] = "b" }, "NODE_ID"},
	}
	for _, c := range cases {
		f := newBootstrapFake()
		c.mut(f)
		_, err := f.run(t, f.req())
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", c.name, err)
		}
		for _, call := range f.calls {
			if strings.HasPrefix(call, "controller") || strings.HasPrefix(call, "stop-single") || strings.HasPrefix(call, "site") {
				t.Fatalf("%s: changed something before refusing: %s", c.name, f.order())
			}
		}
	}
}

func TestBootstrapRequestIsChecked(t *testing.T) {
	f := newBootstrapFake()
	bad := func(m func(r *EpdgBootstrapRequest), want string) {
		r := f.req()
		m(&r)
		if err := checkBootstrapRequest(r); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q: %v", want, err)
		}
	}
	bad(func(r *EpdgBootstrapRequest) { r.A.Loopback = "x" }, "node A")
	bad(func(r *EpdgBootstrapRequest) { r.B.LinkIP = "" }, "node B")
	bad(func(r *EpdgBootstrapRequest) { r.B.Loopback = r.A.Loopback }, "different loopbacks")
	bad(func(r *EpdgBootstrapRequest) { r.B.LinkIP = r.A.LinkIP }, "different loopbacks")
	bad(func(r *EpdgBootstrapRequest) { r.A.LinkIP = r.A.Loopback }, "different addresses")
	bad(func(r *EpdgBootstrapRequest) { r.A.WGPort = 70000 }, "port")
	if err := checkBootstrapRequest(f.req()); err != nil {
		t.Fatal(err)
	}
}

func TestBootstrapFailureAfterTheStopSaysTheStackIsStopped(t *testing.T) {
	f := newBootstrapFake()
	f.n["b"].failJob = "apply"
	_, err := f.run(t, f.req())
	if err == nil || !strings.Contains(err.Error(), "apply failed on the node") || !strings.Contains(err.Error(), "single-node stack is stopped") {
		t.Fatalf("got %v", err)
	}
	if idx(f.calls, "init") >= 0 || idx(f.calls, "start-ha") >= 0 || idx(f.calls, "core PUT") >= 0 {
		t.Fatalf("nothing runs after a failed step:\n%s", f.order())
	}
	// a controller build that fails stops before the stack is touched, so the ePDG keeps serving
	f = newBootstrapFake()
	f.n["a"].failJob = "controller"
	if _, err = f.run(t, f.req()); err == nil || strings.Contains(err.Error(), "single-node stack is stopped") {
		t.Fatalf("got %v", err)
	}
	if !f.n["a"].single || !f.n["b"].single || idx(f.calls, "stop-single") >= 0 {
		t.Fatal("the single nodes were stopped before the controller was ready")
	}
}

func TestBootstrapNodeJobLostAfterARestart(t *testing.T) {
	f := newBootstrapFake()
	f.n["a"].jobs = map[string]string{}
	b := NewEpdgBootstrap(f, f.req())
	b.Clock = f.clk
	err := b.waitJob(context.Background(), "a", "gone", "pair.sh init", time.Minute)
	if err == nil || !strings.Contains(err.Error(), "gone from the node") {
		t.Fatalf("got %v", err)
	}
}

func TestBootstrapStandbyNeverGetsTheImage(t *testing.T) {
	f := newBootstrapFake()
	f.n["b"].eligible = 1 << 30
	_, err := f.run(t, f.req())
	if err == nil || !strings.Contains(err.Error(), "cannot take over yet") || !strings.Contains(err.Error(), "node A is active and serving") {
		t.Fatalf("got %v", err)
	}
	if idx(f.calls, "core PUT") >= 0 {
		t.Fatal("the key goes to the core only for a working pair")
	}
}

func TestBootstrapKeyHandOver(t *testing.T) {
	// left out on request
	f := newBootstrapFake()
	r := f.req()
	r.NoCore = true
	if _, err := f.run(t, r); err != nil {
		t.Fatal(err)
	}
	if idx(f.calls, "switchover-key") >= 0 || idx(f.calls, "core PUT") >= 0 {
		t.Fatalf("no_core still handed the key over:\n%s", f.order())
	}
	// no core adopted: the pair is built, the step says so
	f = newBootstrapFake()
	f.coreErr = ErrNotAdopted
	details, err := f.run(t, f.req())
	if err != nil || !strings.Contains(strings.Join(details, "\n"), "No core is adopted") {
		t.Fatalf("not adopted: %v %v", err, details)
	}
	// the core refuses: the step fails, names the key by its ID only
	f = newBootstrapFake()
	f.coreErr = &CoreError{Status: 403, Need: "ha.write"}
	_, err = f.run(t, f.req())
	if err == nil || !strings.Contains(err.Error(), "the pair is up") || !strings.Contains(err.Error(), bsKeyID) || strings.Contains(err.Error(), bsKey) {
		t.Fatalf("core refusal: %v", err)
	}
	// the nodes disagree on the key: it is not handed over
	f = newBootstrapFake()
	f.n["b"].keyID, f.n["b"].key = "ffffffffffffffff", strings.Repeat("0", 64)
	_, err = f.run(t, f.req())
	if err == nil || !strings.Contains(err.Error(), "different switchover keys") || len(f.coreIn) != 0 {
		t.Fatalf("keys differ: %v", err)
	}
}

func TestBootstrapCanBeRunAgainAfterAFailure(t *testing.T) {
	f := newBootstrapFake()
	f.n["a"].failJob = "init"
	if _, err := f.run(t, f.req()); err == nil {
		t.Fatal("the first run should fail at init")
	}
	// the cause is fixed; the nodes already have the pair settings, the controller, the pair key
	f.n["a"].failJob = ""
	f.calls = nil
	for _, n := range f.n {
		n.single = false
	}
	if _, err := f.run(t, f.req()); err != nil {
		t.Fatalf("the second run: %v\n%s", err, f.order())
	}
	if !f.n["a"].started || !f.n["b"].started {
		t.Fatal("the pair did not start")
	}
	_ = errors.New
	_ = http.StatusOK
}
