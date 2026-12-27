package fleet

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/alerts"
	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// fakeMetricsCore is a core node's observability API: it answers queries from a table keyed by a fragment of the
// expression and keeps the hosts pushed to it.
type fakeMetricsCore struct {
	mu      sync.Mutex
	answers map[string]string // expression fragment -> JSON body
	pushes  []string          // "PUT /host?query: body"
	deletes []string
}

func (f *fakeMetricsCore) server(t *testing.T) (string, string) {
	srv := otherServer(t)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer ecore_tok" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == MetricQueryPath:
			expr := r.URL.Query().Get("query")
			for frag, body := range f.answers {
				if strings.Contains(expr, frag) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, body)
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[]`)
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, HostPushPath):
			f.pushes = append(f.pushes, strings.TrimPrefix(r.URL.Path, HostPushPath)+"?"+r.URL.RawQuery+": "+string(b))
			w.WriteHeader(204)
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, HostPushPath):
			f.deletes = append(f.deletes, strings.TrimPrefix(r.URL.Path, HostPushPath))
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	})
	return srv.URL, Fingerprint(srv.Certificate().Raw)
}

func metricService(t *testing.T, f *fakeMetricsCore) *Service {
	s, _ := newService(t)
	ua, fa := f.server(t)
	ub, fb := f.server(t)
	adopt(t, s, newFakeCore(t))
	s.mu.Lock()
	s.live = Live{OK: true, Model: &cluster.Model{Pairs: []cluster.Pair{
		{Kind: cluster.KindCore, State: "ok", Active: "a", Nodes: []cluster.Node{{ID: "a", Role: "active"}, {ID: "b", Role: "standby"}}},
		{Kind: cluster.KindEPDG, State: "ok", Active: "a", Nodes: []cluster.Node{{ID: "a", Role: "active"}, {ID: "b", Role: "standby"}}},
	}}}
	s.owners["core"] = &ownState{product: "core", token: "ecore_tok", nodeURL: ua, nodePin: fa}
	s.learned["core-a"] = learnedNode{base: ua, pin: fa}
	s.learned["core-b"] = learnedNode{base: ub, pin: fb}
	s.mu.Unlock()
	return s
}

// Each metric rule turns the series Prometheus returns into conditions of its rule, named by host; a rule whose
// query cannot be answered is not Known, so its alerts stay.
func TestMetricRulesBecomeConditions(t *testing.T) {
	f := &fakeMetricsCore{answers: map[string]string{
		`up{job="open5gs"} == 0`:   `[{"labels":{"nf":"amf","instance":"127.0.9.8:9090","job":"open5gs"},"value":0}]`,
		`node_filesystem_avail`:    `[{"labels":{"instance":"127.0.0.1:9100","mountpoint":"/"},"value":93.4},{"labels":{"host":"epdg-b","product":"EasyCore-ePDG","node":"b","mountpoint":"/var"},"value":97}]`,
		`node_memory_MemAvailable`: `[{"labels":{"host":"manager","product":"EasyManager"},"value":91.2}]`,
		`rm_registeredsubnbr`:      `[{"labels":{},"value":62.5}]`,
		`(gnb == 0)`:               `[{"labels":{"nf":"amf"},"value":0}]`,
		`SERVFAIL`:                 `[{"labels":{"instance":"127.0.0.1:9119"},"value":44}]`,
	}}
	s := metricService(t, f)
	rules := alerts.DefaultRules()
	obs := alerts.Observation{Known: map[string]bool{}}
	s.metricObservation(context.Background(), rules, &obs, coreNodeTitle(s.live.Model))
	got := map[string]alerts.Condition{}
	for _, c := range obs.Conditions {
		got[c.Rule+"|"+c.Key] = c
	}
	for _, want := range []string{
		"metric_nf_down|nf:amf", "metric_ran_lost|gnb", "metric_attach_drop|ues",
		"metric_disk_full|EasyOpen5GS node A:/", "metric_disk_full|EasyCore-ePDG node B:/var",
		"metric_mem_full|EasyManager", "metric_dns_servfail|servfail:EasyOpen5GS node A",
	} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing %s; have %v", want, keysOf(got))
		}
	}
	if c := got["metric_attach_drop|ues"]; !strings.Contains(c.Title, "62%") {
		t.Errorf("title %q", c.Title)
	}
	for _, d := range alerts.MetricDefs() {
		if !obs.Known[d.Rule] {
			t.Errorf("%s is not known although every query answered", d.Rule)
		}
	}

	// A disabled rule is not evaluated; a rule whose query fails keeps its alerts (not Known).
	for i := range rules {
		if rules[i].ID == alerts.RuleMetricMemFull {
			rules[i].Enabled = false
		}
	}
	f.mu.Lock()
	f.answers = nil
	f.mu.Unlock()
	s.mu.Lock()
	s.owners["core"].token = "wrong"
	s.mu.Unlock()
	obs = alerts.Observation{Known: map[string]bool{}}
	s.metricObservation(context.Background(), rules, &obs, "core")
	if len(obs.Conditions) != 0 || len(obs.Known) != 0 {
		t.Errorf("a core that refuses the owner token: %v %v", obs.Conditions, obs.Known)
	}
}

func keysOf(m map[string]alerts.Condition) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// The threshold of a rule is put into the query.
func TestMetricThresholdIsInTheQuery(t *testing.T) {
	for _, d := range alerts.MetricDefs() {
		if d.Rule != alerts.RuleMetricDiskFull {
			continue
		}
		if q := d.Queries[0].Expr(87.5); !strings.HasSuffix(q, "> 87.5") {
			t.Errorf("query %q", q)
		}
	}
	for _, c := range alerts.Catalog {
		if c.Info.ThresholdUnit != "" && (c.Default.Threshold < c.Info.ThresholdMin || c.Default.Threshold > c.Info.ThresholdMax) {
			t.Errorf("%s: default %v outside %v..%v", c.Info.ID, c.Default.Threshold, c.Info.ThresholdMin, c.Info.ThresholdMax)
		}
	}
}

// The ePDG nodes' and EasyManager's exporters are read and pushed to both core nodes; a host that left is deleted.
func TestHostMetricsArePushedToBothCoreNodes(t *testing.T) {
	f := &fakeMetricsCore{}
	s := metricService(t, f)
	exporter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "# TYPE node_load1 gauge\nnode_load1 0.25\n")
	}))
	defer exporter.Close()
	s.o.NodeExporter = exporter.URL

	// The ePDG nodes are not owned in this test: they are skipped (unreadable), EasyManager's own host is pushed.
	pushed := map[string]bool{}
	s.pushHostMetrics(context.Background(), pushed)
	f.mu.Lock()
	n := len(f.pushes)
	first := ""
	if n > 0 {
		first = f.pushes[0]
	}
	f.mu.Unlock()
	if n != 2 || !strings.HasPrefix(first, "manager?node=&pair=&product=EasyManager: # TYPE node_load1") {
		t.Fatalf("pushes %d: %q", n, first)
	}
	if !pushed["manager"] {
		t.Fatal("not remembered")
	}

	// EasyManager's host is no longer fed (adoption gone): it is deleted on both nodes.
	s.mu.Lock()
	s.cur = nil
	s.mu.Unlock()
	s.pushHostMetrics(context.Background(), pushed)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.deletes) != 2 || f.deletes[0] != "manager" || len(pushed) != 0 {
		t.Fatalf("deletes %v pushed %v", f.deletes, pushed)
	}
}
