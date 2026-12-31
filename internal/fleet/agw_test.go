package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/ws"
)

// fakeAgw is a pair of gateway nodes behind their management API.
type fakeAgw struct {
	mu    sync.Mutex
	owned []string
	nodes map[string]*fakeAgwNode
	calls []string
}

type fakeAgwNode struct {
	role, commit, previous string
	paired                 bool
	sta                    bool
	echo                   string
	sessions               int
	site                   map[string]string
	yaml                   string
	metrics                string
	events                 []map[string]any
	jobs                   int
	down                   bool
	reviewed               string
	applied                string
	noSwitch               bool
	typed                  bool
	live                   map[string]any // a typed node's doc
	planned                map[string]any
}

func newFakeAgw() *fakeAgw {
	site := func(l, name, mgmt, lo string) map[string]string {
		return map[string]string{"NODE_NAME": name, "MGMT_IP": mgmt, "TRANSIT_IP": "198.51.100." + map[string]string{"a": "61", "b": "62"}[l], "NODE_LOOPBACK": lo,
			"TWAG_IP": "203.0.113.50", "AAA_IP": "203.0.113.11", "PGW_GTPC_IP": "198.51.100.37", "MCC": "001", "MNC": "01", "ACCESS_MODE": "auth_only", "NODE_ID": l,
			"PEER_NODE_NAME": map[string]string{"a": "EASYAGW-00101-B", "b": "EASYAGW-00101"}[l]}
	}
	return &fakeAgw{owned: []string{"a", "b"}, nodes: map[string]*fakeAgwNode{
		"a": {role: "active", commit: strings.Repeat("a", 40), previous: strings.Repeat("9", 40), paired: true, sta: true, echo: "healthy", sessions: 3,
			site: site("a", "EASYAGW-00101", "192.0.2.61", "203.0.113.52"), yaml: agwSampleYAML, metrics: agwSampleMetrics},
		"b": {role: "standby", commit: strings.Repeat("a", 40), previous: strings.Repeat("9", 40), paired: true, echo: "unknown",
			site: site("b", "EASYAGW-00101-B", "192.0.2.62", "203.0.113.53"), yaml: agwSampleYAML, metrics: agwSampleMetrics},
	}}
}

const agwSampleYAML = `# EasyAGW daemon configuration
twag:
  name: EASYAGW-00101
logging:
  level: info
  file: /var/log/easyagw/easyagw.log

radius:
  enabled: true
  secret: "default-secret"
  clients:
    - {name: lobby, source: 10.10.1.0/24, secret: "lobby-secret", access_mode: auth_only}

access:
  default_mode: auth_only
  dhcp:
    enabled: false
    pcscf_option_120: false

ssids:
  - {ssid: "*", apn: wifi, wifi_mode: internet_via_epdg}

aaa:
  sta:
    peer_addr: 203.0.113.11:3868
`

const agwSampleMetrics = `# HELP easyagw_eap_total EAP
easyagw_eap_total{result="success",cause=""} 8
easyagw_eap_total{result="failure",cause="aaa_rejected"} 2
easyagw_eap_total{result="challenge",cause=""} 16
easyagw_sta_up 1
easyagw_sta_der_seconds_bucket{le="0.01"} 4
easyagw_sta_der_seconds_bucket{le="0.05"} 9
easyagw_sta_der_seconds_bucket{le="+Inf"} 10
easyagw_sta_der_seconds_sum 0.25
easyagw_sta_der_seconds_count 10
easyagw_radius_ap_requests_total{ap="ap-lobby",kind="access_request"} 24
easyagw_radius_ap_requests_total{ap="ap-lobby",kind="accounting_request"} 6
easyagw_radius_ap_responses_total{ap="ap-lobby",code="accept"} 8
easyagw_gtp_echo_up 1
easyagw_s2a_create_total{result="ok",cause=""} 7
easyagw_s2a_create_total{result="error",cause="context_not_found"} 1
node_network_receive_bytes_total{device="gtp0"} 1000
node_network_receive_bytes_total{device="eth0"} 5
`

func (f *fakeAgw) AgwOwnedNodes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.owned...)
}

func (f *fakeAgw) AgwActive() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.owned {
		if f.nodes[l].role == "active" {
			return l
		}
	}
	return ""
}

func (f *fakeAgw) AgwPairView() *cluster.Pair { return nil }

func (f *fakeAgw) AgwText(_ context.Context, l, path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, l+" GET "+path)
	n := f.nodes[l]
	if path == "/api/v1/ha/health" {
		return []byte(`{"ok":true}`), nil
	}
	return []byte(n.metrics), nil
}

func roundTrip(v, out any) error {
	if out == nil {
		return nil
	}
	b, _ := json.Marshal(v)
	return json.Unmarshal(b, out)
}

func (f *fakeAgw) AgwCall(_ context.Context, l, method, path string, in, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, l+" "+method+" "+path)
	n := f.nodes[l]
	if n == nil {
		return ErrAgwNodeNotOwned
	}
	if n.down {
		return &ReachError{fmt.Errorf("node %s is down", l)}
	}
	body, _ := json.Marshal(in)
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	switch {
	case method == http.MethodGet && path == "/api/v1/status":
		return roundTrip(map[string]any{"node": map[string]any{"letter": l, "name": n.site["NODE_NAME"], "management": n.site["MGMT_IP"]},
			"kit": map[string]any{"commit": n.commit, "describe": "v0.1.0"}, "paired": n.paired, "role": n.role,
			"floating": map[string]any{"address": "203.0.113.50", "present": n.role == "active"},
			"access":   map[string]any{"default_mode": "auth_only", "radsec": false, "active_by_access_mode": map[string]int{"auth_only": n.sessions}},
			"twag": map[string]any{"build": map[string]any{"version": "v0.1.0"}, "sessions": map[string]any{"total": n.sessions},
				"sta": map[string]any{"state": map[bool]string{true: "open", false: "closed"}[n.sta], "peer_addr": "203.0.113.11:3868"},
				"s2a": map[string]any{"peer_ip": "198.51.100.37", "echo": n.echo}}}, out)
	case method == http.MethodGet && path == "/api/v1/ha":
		return roundTrip(map[string]any{"paired": n.paired, "role": n.role, "status": map[string]any{"role": n.role}}, out)
	case method == http.MethodPost && path == "/api/v1/ha/switchover":
		if n.noSwitch {
			return &AgwError{Status: 404, Detail: "not found"}
		}
		target, _ := m["target"].(string)
		for k, x := range f.nodes {
			if k == target {
				x.role, x.sta = "active", true
			} else {
				x.role, x.sta = "standby", false
			}
		}
		return roundTrip(map[string]any{"accepted": true, "reason": "handed over"}, out)
	case method == http.MethodGet && path == "/api/v1/settings":
		return roundTrip(map[string]any{"values": n.site, "hash": "h-" + l}, out)
	case method == http.MethodPut && path == "/api/v1/settings":
		vals, _ := m["values"].(map[string]any)
		for k, v := range vals {
			n.site[k] = fmt.Sprint(v)
		}
		return roundTrip(map[string]any{"values": n.site, "hash": "h2-" + l}, out)
	case method == http.MethodPost && (path == "/api/v1/settings/apply" || path == "/api/v1/upgrade" || path == "/api/v1/upgrade/rollback"):
		n.jobs++
		if path == "/api/v1/upgrade" {
			n.previous, n.commit = n.commit, fmt.Sprint(m["expected_commit"])
		}
		if path == "/api/v1/upgrade/rollback" {
			n.commit, n.previous = n.previous, n.commit
		}
		return roundTrip(map[string]any{"job_id": fmt.Sprintf("j%d", n.jobs)}, out)
	case method == http.MethodGet && strings.HasPrefix(path, "/api/v1/jobs/"):
		return roundTrip(map[string]any{"state": "done"}, out)
	case method == http.MethodGet && path == "/api/v1/upgrade":
		return roundTrip(map[string]any{"installed": map[string]any{"commit": n.commit}, "previous": map[string]any{"commit": n.previous}, "rollback_possible": n.previous != ""}, out)
	case path == "/api/v1/twag/live" || path == "/api/v1/twag/live/plan":
		if !n.typed {
			return &AgwError{Status: 404, Detail: "not found"}
		}
		switch method {
		case http.MethodGet:
			return roundTrip(map[string]any{"doc": n.live, "site": []map[string]any{{"key": "access.default_mode", "value": "auth_only", "setting": "ACCESS_MODE"}}, "editable": []string{"ssids", "ap_groups"}, "hash": "t-" + l, "restart_required": []string{}}, out)
		case http.MethodPost:
			n.planned = m["doc"].(map[string]any)
			_, timers := n.planned["timers"]
			rr := []string{}
			if timers {
				rr = []string{"timers.s2a"}
			}
			return roundTrip(map[string]any{"valid": true, "diff": "-x\n+y", "restart_required": rr, "plan_id": "tplan-" + l}, out)
		case http.MethodPut:
			if m["plan_id"] != "tplan-"+l {
				return &AgwError{Status: 409, Code: "config.not_reviewed", Detail: "not reviewed"}
			}
			for k, v := range m["doc"].(map[string]any) {
				if k == "ap_groups" { // the node keeps the secrets and answers secret_set
					for _, g := range v.([]any) {
						delete(g.(map[string]any), "secret")
						g.(map[string]any)["secret_set"] = true
					}
				}
				n.live[k] = v
			}
			return roundTrip(map[string]any{"valid": true}, out)
		}
	case method == http.MethodGet && path == "/api/v1/twag/config?redact=0":
		return roundTrip(map[string]any{"yaml": n.yaml, "hash": fmt.Sprintf("y%d", len(n.yaml)), "live_key_prefixes": []string{"ssids", "radius.clients"}, "restart_required": []string{}}, out)
	case method == http.MethodPost && path == "/api/v1/twag/config/review":
		n.reviewed = fmt.Sprint(m["yaml"])
		return roundTrip(map[string]any{"valid": true, "diff": "-a\n+b", "changed": n.reviewed != n.yaml, "plan_id": "plan-" + l}, out)
	case method == http.MethodPut && path == "/api/v1/twag/config":
		if m["plan_id"] != "plan-"+l {
			return &AgwError{Status: 409, Code: "config.not_reviewed", Detail: "not reviewed"}
		}
		n.applied = fmt.Sprint(m["yaml"])
		n.yaml = n.applied
		return roundTrip(map[string]any{"valid": true}, out)
	case method == http.MethodGet && strings.HasPrefix(path, "/api/v1/twag/"):
		what := strings.TrimPrefix(strings.SplitN(path, "?", 2)[0], "/api/v1/twag/")
		if what == "events" {
			return roundTrip(map[string]any{"count": len(n.events), "events": n.events}, out)
		}
		return roundTrip(map[string]any{"count": 0, what: []any{}}, out)
	case method == http.MethodGet && path == "/api/v1/radsec":
		return roundTrip(map[string]any{"enabled": true, "server": map[string]any{"certificate": map[string]any{"days_left": 10, "not_after": time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC), "subject": "CN=agw"}}}, out)
	}
	return &AgwError{Status: 404, Detail: "no route " + method + " " + path}
}

func fakeReads(t *testing.T, f *fakeAgw) []agwNodeRead {
	t.Helper()
	var out []agwNodeRead
	for _, l := range f.AgwOwnedNodes() {
		r := agwNodeRead{letter: l}
		if err := f.AgwCall(context.Background(), l, http.MethodGet, "/api/v1/status", nil, &r.status); err != nil {
			r.err = err.Error()
		} else {
			r.ok = true
			_ = f.AgwCall(context.Background(), l, http.MethodGet, "/api/v1/ha", nil, &r.ha)
			var sv settingsView
			_ = f.AgwCall(context.Background(), l, http.MethodGet, "/api/v1/settings", nil, &sv)
			r.site = sv.Values
		}
		out = append(out, r)
	}
	return out
}

func TestAgwPairModel(t *testing.T) {
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	f := newFakeAgw()
	b := buildAgwPair(fakeReads(t, f), now)
	p := b.Pair
	if p.Kind != cluster.KindAGW || !p.Paired || p.Active != "a" || p.State != "ok" || !p.Switch.Available || b.Active != "a" {
		t.Fatalf("pair %+v", p)
	}
	if len(p.Floating) != 1 || p.Floating[0].Purpose != cluster.PurposeRADIUS || p.Floating[0].Holder != "a" || p.Floating[0].Address != "203.0.113.50" {
		t.Fatalf("floating %+v", p.Floating)
	}
	if p.Agw == nil || p.Agw.Sessions != 3 || !p.Agw.AAA.Connected || p.Agw.AAA.Address != "203.0.113.11" || p.Agw.S2a.Echo != "healthy" || p.Agw.DefaultMode != "auth_only" || p.Agw.ByAccessMode["auth_only"] != 3 {
		t.Fatalf("agw block %+v", p.Agw)
	}
	if n := p.Nodes[1]; n.Role != "standby" || n.Loopback != "203.0.113.53" || n.Hostname != "EASYAGW-00101-B" {
		t.Fatalf("node b %+v", n)
	}
	// STa down on the active node: degraded, and the reason says why.
	f.nodes["a"].sta = false
	p = buildAgwPair(fakeReads(t, f), now).Pair
	if p.State != "degraded" || !strings.Contains(p.Reason, "STa") {
		t.Fatalf("sta down %+v", p)
	}
	f.nodes["a"].sta = true
	// Node B down: degraded, no standby.
	f.nodes["b"].down = true
	p = buildAgwPair(fakeReads(t, f), now).Pair
	if p.State != "degraded" || !strings.Contains(p.Reason, "No Standby") || !strings.Contains(p.Reason, "Node B Does Not Answer") {
		t.Fatalf("b down %+v", p)
	}
	// Only node A held: B comes from A's site file, and the switch is not offered.
	f.nodes["b"].down = false
	f.owned = []string{"a"}
	p = buildAgwPair(fakeReads(t, f), now).Pair
	if len(p.Nodes) != 2 || p.Nodes[1].Hostname != "EASYAGW-00101-B" || p.Switch.Available {
		t.Fatalf("one held %+v", p)
	}
	// A single node by design.
	f.nodes["a"].paired = false
	delete(f.nodes["a"].site, "NODE_ID")
	p = buildAgwPair(fakeReads(t, f), now).Pair
	if p.Paired || len(p.Nodes) != 1 || p.Nodes[0].Role != "single" || p.Active != "a" || p.State != "ok" {
		t.Fatalf("single %+v", p)
	}
	// attachAgw replaces the core's entry and keeps an absent one otherwise.
	m := &cluster.Model{Pairs: []cluster.Pair{{Kind: cluster.KindCore}, cluster.Absent(cluster.KindAGW, "EasyAGW")}}
	attachAgw(m, &AgwBuilt{Pair: p})
	if m.Pairs[1].State != "ok" || len(m.Pairs) != 2 {
		t.Fatalf("attach %+v", m.Pairs)
	}
	m = &cluster.Model{Pairs: []cluster.Pair{{Kind: cluster.KindCore}}}
	attachAgw(m, nil)
	if len(m.Pairs) != 2 || m.Pairs[1].Kind != cluster.KindAGW || m.Pairs[1].State != "absent" {
		t.Fatalf("absent %+v", m.Pairs)
	}
}

func TestAgwPathAllowed(t *testing.T) {
	for _, c := range []struct {
		m, p string
		ok   bool
	}{
		{"GET", "/api/v1/status", true}, {"PUT", "/api/v1/settings", true}, {"POST", "/api/v1/twag/sessions/k/release", true},
		{"DELETE", "/api/v1/radsec/stage", true}, {"DELETE", "/api/v1/settings", false}, {"POST", "/api/v1/owner/release", false},
		{"GET", "/api/v1/health", false}, {"GET", "/api/v1/../x", false}, {"GET", "/other", false}, {"PATCH", "/api/v1/status", false},
	} {
		if AgwPathAllowed(c.m, c.p) != c.ok {
			t.Errorf("%s %s: want %v", c.m, c.p, c.ok)
		}
	}
}

func TestAgwLiveModelPatchKeepsTheRest(t *testing.T) {
	live, have, dm, err := parseAgwLive(agwSampleYAML)
	if err != nil {
		t.Fatal(err)
	}
	if dm != "auth_only" || len(live.Clients) != 1 || !live.Clients[0].SecretSet || live.Clients[0].Secret != "" || have["10.10.1.0/24"] != "lobby-secret" {
		t.Fatalf("parsed %+v %v", live, have)
	}
	live.Level = "debug"
	live.PCSCF120 = true
	live.Clients = append(live.Clients, AgwClient{Name: "hall", Source: "10.10.2.0/24", Secret: "hall-secret", AccessMode: "tunnel"})
	live.SSIDs = []AgwSSID{{SSID: "Hotspot", APN: "wifi", WifiMode: "native_ims", AccessMode: "vlan", VLANID: 30}, {SSID: "*", APN: "wifi"}}
	if err := checkAgwLive(live, have); err != nil {
		t.Fatal(err)
	}
	out, err := patchAgwLive(agwSampleYAML, live, have)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "# EasyAGW daemon configuration") || !strings.Contains(out, "peer_addr: 203.0.113.11:3868") || !strings.Contains(out, `secret: "default-secret"`) {
		t.Fatalf("the rest of the file changed:\n%s", out)
	}
	var back struct {
		Logging struct{ Level string } `yaml:"logging"`
		Radius  struct {
			Clients []map[string]any `yaml:"clients"`
		} `yaml:"radius"`
		Access struct {
			DHCP map[string]any `yaml:"dhcp"`
		} `yaml:"access"`
		SSIDs []map[string]any `yaml:"ssids"`
	}
	if err := yaml.Unmarshal([]byte(out), &back); err != nil {
		t.Fatal(err, out)
	}
	if back.Logging.Level != "debug" || len(back.Radius.Clients) != 2 || back.Radius.Clients[0]["secret"] != "lobby-secret" || back.Radius.Clients[1]["access_mode"] != "tunnel" {
		t.Fatalf("patched clients %+v", back)
	}
	if back.Access.DHCP["pcscf_option_120"] != true || len(back.SSIDs) != 2 || back.SSIDs[0]["vlan_id"] != uint64(30) {
		t.Fatalf("patched %+v", back)
	}
	// An empty list replaces the list.
	live.SSIDs = []AgwSSID{}
	out, err = patchAgwLive(agwSampleYAML, live, have)
	if err != nil || strings.Contains(out, "internet_via_epdg") {
		t.Fatalf("empty ssids: %v\n%s", err, out)
	}
	// Refusals in the page's words.
	for _, bad := range []AgwLive{
		{Clients: []AgwClient{{Name: "x", Source: "10.10.9.0/24"}}},
		{SSIDs: []AgwSSID{{SSID: "a", APN: "wifi"}, {SSID: "a", APN: "wifi"}}},
		{SSIDs: []AgwSSID{{SSID: "a", APN: "wifi", AccessMode: "bridge"}}},
		{Level: "trace"},
	} {
		if checkAgwLive(bad, have) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestAgwLiveViews(t *testing.T) {
	f := newFakeAgw()
	r := &AgwReader{C: f, Now: func() time.Time { return time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC) }}
	v, err := r.Produce(context.Background(), "auth")
	if err != nil {
		t.Fatal(err)
	}
	a := v.(AgwAuthView)
	if a.Node != "a" || a.EAP["success"] != 8 || a.Failures["aaa_rejected"] != 2 || !a.STaUp || len(a.APs) != 1 || a.APs[0].Access != 24 || a.APs[0].Accept != 8 {
		t.Fatalf("auth %+v", a)
	}
	if a.DERLat.Count != 10 || a.DERLat.AvgMS != 25 || a.DERLat.P50MS <= 10 || a.DERLat.P50MS > 50 {
		t.Fatalf("latency %+v", a.DERLat)
	}
	v, err = r.Produce(context.Background(), "dataplane")
	if err != nil {
		t.Fatal(err)
	}
	d := v.(AgwDataPlaneView)
	if d.EchoUp != 1 || d.S2aCreate["ok"] != 7 || d.S2aCauses["context_not_found"] != 1 || len(d.Ifaces) != 1 || d.Ifaces[0].Device != "gtp0" {
		t.Fatalf("dataplane %+v", d)
	}
	v, err = r.Produce(context.Background(), "status")
	if err != nil {
		t.Fatal(err)
	}
	if st := v.(map[string]any); len(st["nodes"].([]AgwNodeLive)) != 2 || st["active"] != "a" {
		t.Fatalf("status %+v", st)
	}
	if _, err := r.Produce(context.Background(), "sessions"); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"status", "sessions", "aps", "tunnels", "auth", "dataplane"} {
		if !AgwLiveWhat(w) {
			t.Errorf("%s is a live view", w)
		}
	}
	// The topic starter emits the view and stops.
	got := make(chan ws.Event, 4)
	stop, err := AgwLiveStarter(r, 10*time.Millisecond)(context.Background(), TopicAgwAuth, func(e ws.Event) { got <- e })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-got:
		if e.Topic != TopicAgwAuth {
			t.Fatalf("event %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
	}
	stop()
	if _, err := AgwLiveStarter(r, time.Second)(context.Background(), "status:agw-nope", nil); err == nil {
		t.Fatal("an unknown topic started")
	}
}

func TestAgwUpgradeStandbyFirstThenSwitch(t *testing.T) {
	f := newFakeAgw()
	want := strings.Repeat("c", 40)
	a := NewAgwUpgrade(f, "v0.2.0", want)
	a.U.Clock, a.U.Poll = &fakeClock{t: time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)}, time.Millisecond
	switched := ""
	a.Switch = func(ctx context.Context, node string) (*SwitchOutcome, error) {
		switched = node
		return &SwitchOutcome{Accepted: true}, f.AgwCall(ctx, "a", http.MethodPost, "/api/v1/ha/switchover", map[string]any{"target": node}, nil)
	}
	details, failed, err := runSteps(a.Steps())
	if err != nil {
		t.Fatalf("failed at %s: %v\n%s", failed, err, strings.Join(details, "\n"))
	}
	if switched != "b" || f.nodes["a"].commit != want || f.nodes["b"].commit != want || f.nodes["b"].role != "active" {
		t.Fatalf("after upgrade: switched %q, nodes %+v %+v", switched, f.nodes["a"], f.nodes["b"])
	}
	// The standby (b) was upgraded before the active one.
	first := -1
	for i, c := range f.calls {
		if strings.HasSuffix(c, "POST /api/v1/upgrade") {
			if first < 0 && !strings.HasPrefix(c, "b ") {
				t.Fatalf("the first upgrade went to %s", c)
			}
			first = i
		}
	}
	// A rollback returns both nodes.
	r := NewAgwUpgrade(f, "", "")
	r.Rollback = true
	r.U.Clock, r.U.Poll = &fakeClock{t: time.Date(2026, 12, 31, 11, 0, 0, 0, time.UTC)}, time.Millisecond
	r.Switch = a.Switch
	if _, failed, err := runSteps(r.Steps()); err != nil {
		t.Fatalf("rollback failed at %s: %v", failed, err)
	}
	if f.nodes["a"].commit != strings.Repeat("a", 40) || f.nodes["b"].commit != strings.Repeat("a", 40) {
		t.Fatalf("after rollback %+v %+v", f.nodes["a"], f.nodes["b"])
	}
}

func TestAgwSetupWritesAppliesAndHooksTheCore(t *testing.T) {
	f := newFakeAgw()
	u := NewEpdgUpgrade(agwKit{f}, "", "")
	u.Clock, u.Poll = &fakeClock{t: time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)}, time.Millisecond
	var coreGot []string
	s := &AgwSetup{API: f, U: u, ApplyTimeout: time.Minute, ServeTimeout: time.Minute,
		Req: AgwSetupRequest{Common: map[string]string{"ACCESS_MODE": "tunnel", "TWAG_IP": "203.0.113.50"},
			Nodes: map[string]map[string]string{"a": {"NODE_NAME": "EASYAGW-00101"}, "b": {"NODE_NAME": "EASYAGW-00101-B", "S2A_SOURCE": "service"}}, Core: true},
		Core: func(_ context.Context, _ func(string), src []string, _ bool) error { coreGot = src; return nil }}
	if _, failed, err := runSteps(s.Steps()); err != nil {
		t.Fatalf("failed at %s: %v", failed, err)
	}
	if f.nodes["a"].site["ACCESS_MODE"] != "tunnel" || f.nodes["b"].jobs != 1 {
		t.Fatalf("site %+v jobs %d", f.nodes["a"].site, f.nodes["b"].jobs)
	}
	if strings.Join(coreGot, ",") != "203.0.113.52,203.0.113.50" {
		t.Fatalf("core sources %v", coreGot)
	}
	if err := checkAgwSetup(AgwSetupRequest{Nodes: map[string]map[string]string{"c": {}}}, []string{"a"}); err == nil {
		t.Fatal("node c was accepted")
	}
	if err := checkAgwSetup(AgwSetupRequest{Nodes: map[string]map[string]string{"a": {}}, Common: map[string]string{"NODE_NAME": "x"}}, []string{"a"}); err == nil {
		t.Fatal("a per-node key in common was accepted")
	}
	if err := checkAgwSetup(AgwSetupRequest{Nodes: map[string]map[string]string{"b": {}}}, []string{"a"}); err == nil {
		t.Fatal("a node not held was accepted")
	}
}

func TestMergeTWAG(t *testing.T) {
	site := map[string]any{"twag": map[string]any{"enabled": false, "nodes": []any{"203.0.113.60"}}}
	changed, nodes := mergeTWAG(site, []string{"203.0.113.52", "203.0.113.60"})
	if !changed || strings.Join(nodes, ",") != "203.0.113.60,203.0.113.52" || site["twag"].(map[string]any)["enabled"] != true {
		t.Fatalf("%v %v %+v", changed, nodes, site)
	}
	if changed, _ := mergeTWAG(site, []string{"203.0.113.52"}); changed {
		t.Fatal("no change expected")
	}
	empty := map[string]any{}
	if changed, n := mergeTWAG(empty, []string{"203.0.113.52"}); !changed || len(n) != 1 {
		t.Fatal("a plan without twag gets one")
	}
}

func TestAgwAPWatch(t *testing.T) {
	var w agwAPWatch
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	if still, ever := w.note(0, t0); still != 0 || ever {
		t.Fatal("first reading at 0")
	}
	w.note(10, t0.Add(time.Minute))
	if still, ever := w.note(10, t0.Add(31*time.Minute)); still != 30*time.Minute || !ever {
		t.Fatalf("still %v ever %v", still, ever)
	}
	if still, _ := w.note(12, t0.Add(32*time.Minute)); still != 0 {
		t.Fatal("traffic resets")
	}
}

func TestPasspointChecks(t *testing.T) {
	p := DefaultPasspoint()
	if err := CheckPasspoint(&p); err != nil {
		t.Fatal(err)
	}
	for _, mut := range []func(*PasspointProfile){
		func(p *PasspointProfile) { p.SSID = "" },
		func(p *PasspointProfile) { p.EAPAKA, p.EAPAKAPrime = false, false },
		func(p *PasspointProfile) { p.RoamingOIs = []string{"12345"} },
		func(p *PasspointProfile) { p.HESSID = "zz" },
		func(p *PasspointProfile) { p.IOSEAPTypes = []int{50} },
		func(p *PasspointProfile) { p.ExtraPLMNs = []PasspointPLMN{{MCC: "1", MNC: "01"}} },
	} {
		q := DefaultPasspoint()
		mut(&q)
		if CheckPasspoint(&q) == nil {
			t.Errorf("accepted %+v", q)
		}
	}
	c := PasspointContext{}
	fillPasspointContext(&c, map[string]string{"TWAG_IP": "203.0.113.50", "RADSEC_ENABLED": "yes", "RADSEC_LISTEN": "0.0.0.0:2083", "TUNNEL_ENABLED": "yes", "TUNNEL_GRE_KEY": "7", "ACCESS_MODE": "tunnel"})
	if c.RadSec.Address != "203.0.113.50" || c.RadSec.Port != 2083 || !c.Tunnel.Enabled || c.Tunnel.LocalIP != "203.0.113.50" || c.Tunnel.GREKey != 7 || c.DefaultAccessMode != "tunnel" {
		t.Fatalf("context %+v", c)
	}
	sh, err := SharePasspoint("ios", "<plist/>", t0())
	if err != nil {
		t.Fatal(err)
	}
	if ct, _, b, ok := PasspointShared(sh.Token, t0().Add(time.Minute)); !ok || ct != "application/x-apple-aspen-config" || string(b) != "<plist/>" {
		t.Fatal("share not served")
	}
	if _, _, _, ok := PasspointShared(sh.Token, t0().Add(PasspointShareTTL+time.Second)); ok {
		t.Fatal("an expired share was served")
	}
	if _, err := SharePasspoint("windows", "x", t0()); err == nil {
		t.Fatal("kind windows accepted")
	}
}

func TestPasspointSection(t *testing.T) {
	p := DefaultPasspoint()
	p.OperatorName, p.VenueName, p.ExtraRealms, p.EAPAKA, p.EAPAKAPrime = "Example", "Lobby", []string{"example.net"}, true, true
	sec := passpointSection(p, "001", "01")
	realms := sec["nai_realms"].([]map[string]any)
	if len(realms) != 2 || realms[0]["realm"] != "wlan.mnc001.mcc001.3gppnetwork.org" || fmt.Sprint(realms[1]["eap_methods"]) != "[23 50]" {
		t.Fatalf("realms %+v", realms)
	}
	if n := sec["operator_friendly_names"].([]map[string]string); len(n) != 1 || n[0]["text"] != "Example" {
		t.Fatalf("names %+v", n)
	}
	p.ExtraRealms = nil
	if r := passpointSection(p, "001", "01")["nai_realms"].([]map[string]any); len(r) != 0 {
		t.Fatal("without extra realms the node derives them")
	}
}

func t0() time.Time { return time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC) }

func TestAgwConfigTypedAndFileNodes(t *testing.T) {
	f := newFakeAgw()
	// Node A has the typed live API, node B only the file API.
	f.nodes["a"].typed = true
	f.nodes["a"].live = map[string]any{
		"ssids":     []any{map[string]any{"ssid": "*", "apn": "wifi", "wifi_mode": "internet_via_epdg"}},
		"ap_groups": []any{map[string]any{"name": "lobby", "source": "10.10.1.0/24", "secret_set": true, "access_mode": "auth_only"}},
		"dhcp":      map[string]any{"pcscf_option_120": false},
		"logging":   map[string]any{"level": "info"},
		"timers":    map[string]any{"s2a": map[string]any{"control_echo": map[string]any{"enabled": true, "interval_seconds": 60, "timeout_seconds": 5, "max_failures": 3}, "user_echo": map[string]any{}}},
	}
	c := agwConf{f}
	v, err := c.config(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !v.Typed || v.Node != "a" || len(v.Clients) != 1 || !v.Clients[0].SecretSet || v.Timers == nil || v.Timers.S2a.ControlEcho.IntervalSeconds != 60 || len(v.SiteKeys) != 1 {
		t.Fatalf("typed view %+v", v)
	}
	if len(v.Nodes) != 2 || v.Nodes[1].Error != "" || v.Nodes[1].Differs {
		t.Fatalf("nodes %+v", v.Nodes)
	}
	in := v.AgwLive
	in.Level = "debug"
	in.Clients = append(in.Clients, AgwClient{Name: "hall", Source: "10.10.2.0/24", Secret: "hall-secret"})
	// A new group without a secret is refused before any node is asked.
	bad := in
	bad.Clients = append(append([]AgwClient{}, in.Clients...), AgwClient{Name: "x", Source: "10.10.3.0/24"})
	if _, err := c.review(context.Background(), bad); err == nil {
		t.Fatal("a group without a secret was accepted")
	}
	r, err := c.review(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Valid || r.ReviewID == "" || len(r.Nodes) != 2 || !r.Nodes[0].Changed {
		t.Fatalf("review %+v", r)
	}
	if _, ok := f.nodes["a"].planned["timers"]; ok {
		t.Fatal("unchanged timers were sent")
	}
	if g := f.nodes["a"].planned["ap_groups"].([]any); len(g) != 2 || g[0].(map[string]any)["secret"] != nil || g[1].(map[string]any)["secret"] != "hall-secret" {
		t.Fatalf("groups planned %+v", g)
	}
	res, err := c.apply(context.Background(), r.ReviewID, false)
	if err != nil {
		t.Fatal(err)
	}
	// The standby (b, a file node) first, then the serving one.
	if len(res) != 2 || res[0].Node != "b" || !res[0].Applied || res[1].Node != "a" || !res[1].Applied {
		t.Fatalf("apply %+v", res)
	}
	if !strings.Contains(f.nodes["b"].yaml, "level: debug") || !strings.Contains(f.nodes["b"].yaml, "hall-secret") || !strings.Contains(f.nodes["b"].yaml, "secret: lobby-secret") {
		t.Fatalf("file node: %q", f.nodes["b"].yaml)
	}
	if f.nodes["a"].live["logging"].(map[string]any)["level"] != "debug" {
		t.Fatalf("typed node %+v", f.nodes["a"].live)
	}
	if _, err := c.apply(context.Background(), r.ReviewID, false); err == nil {
		t.Fatal("a review applied twice")
	}
	// A timer change is sent, and the node says it needs a restart.
	in2 := in
	tm := *v.Timers
	tm.S2a.ControlEcho.IntervalSeconds = 30
	in2.Timers = &tm
	in2.Clients = in.Clients[:1]
	if r, err = c.review(context.Background(), in2); err != nil || len(r.Nodes[0].RestartRequired) != 1 {
		t.Fatalf("timer review %+v %v", r, err)
	}
	tm.S2a.UserEcho = AgwEcho{Enabled: true}
	if _, err := c.review(context.Background(), in2); err == nil {
		t.Fatal("an echo without an interval was accepted")
	}
}
