package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/alerts"
	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// Metric alert rules (alerts.MetricDefs): EasyManager asks the core's
// Prometheus through the product forwarder, with its owner token, and turns the
// series that come back into conditions. The core serves the query as
// GET /api/v1/observability/query (the active node answers: EasyManager
// forwards to the pair, not to a node).

// MetricQueryPath is the core API path of an instant query.
const MetricQueryPath = "/api/v1/observability/query"

const (
	metricQueryTimeout = 6 * time.Second
	maxMetricReply     = 4 << 20
)

// queryMetrics runs one PromQL expression on the core's Prometheus (an older core
// without the endpoint answers 404, which counts as an error).
func (s *Service) queryMetrics(ctx context.Context, expr string) (out []alerts.Sample, err error) {
	ctx, cancel := context.WithTimeout(ctx, metricQueryTimeout)
	defer cancel()
	resp, _, err := s.ProductStream(ctx, "core", http.MethodGet, MetricQueryPath, "query="+url.QueryEscape(expr), "", -1, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("the core answered %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if e := json.NewDecoder(io.LimitReader(resp.Body, maxMetricReply)).Decode(&out); e != nil {
		return nil, fmt.Errorf("the core's query answer is not readable: %w", e)
	}
	return out, nil
}

// metricObservation adds the metric rules' conditions to obs. A rule whose
// queries all answered is Known (no series: the condition is over); one that
// failed to answer keeps its alerts as they are.
func (s *Service) metricObservation(ctx context.Context, rules []alerts.Rule, obs *alerts.Observation, coreNode string) {
	byID := map[string]alerts.Rule{}
	for _, r := range rules {
		byID[r.ID] = r
	}
	type result struct {
		conds []alerts.Condition
		ok    bool
	}
	defs := alerts.MetricDefs()
	res := make([]result, len(defs))
	var wg sync.WaitGroup
	for i, d := range defs {
		r, ok := byID[d.Rule]
		if !ok || !r.Enabled {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			all := true
			for _, q := range d.Queries {
				samples, err := s.queryMetrics(ctx, q.Expr(r.Threshold))
				if err != nil {
					all = false
					continue
				}
				for _, sm := range samples {
					host := alerts.MetricHost(sm.Labels, coreNode)
					key, title, detail := q.Cond(sm, r.Threshold, host)
					res[i].conds = append(res[i].conds, alerts.Condition{Rule: d.Rule, Key: key, Title: title, Detail: detail, Source: host})
				}
			}
			res[i].ok = all
		}()
	}
	wg.Wait()
	reported := nodeReportedNFs(obs.Conditions)
	for i, d := range defs {
		if res[i].ok {
			obs.Known[d.Rule] = true
		}
		for _, c := range res[i].conds {
			// A function a core node already reports (nf_metrics) is not reported a second time from its scrape.
			if d.Rule == alerts.RuleMetricNFDown && reported[strings.TrimPrefix(c.Key, "nf:")] {
				continue
			}
			obs.Conditions = append(obs.Conditions, c)
		}
	}
}

// nodeReportedNFs are the network functions (lower case) that a core node's own
// alerts name: node alerts are keyed "<node>/<rule>/<function>:<kind>", rule
// nf_metrics. Only an NF the core does not report (it hangs while its unit is
// active and its sockets are bound, so only the scrape fails) is left to the
// metric rule metric_nf_down.
func nodeReportedNFs(conds []alerts.Condition) map[string]bool {
	out := map[string]bool{}
	for _, c := range conds {
		if c.Rule != alerts.RuleNodeAlert {
			continue
		}
		parts := strings.SplitN(c.Key, "/", 3)
		if len(parts) != 3 || parts[1] != "nf_metrics" {
			continue
		}
		if nf, _, ok := strings.Cut(parts[2], ":"); ok && nf != "" {
			out[strings.ToLower(nf)] = true
		}
	}
	return out
}

// coreNodeTitle is "EasyOpen5GS node A" for the active core node of the live view.
func coreNodeTitle(m *cluster.Model) string {
	if m != nil {
		for _, p := range m.Pairs {
			if p.Kind == cluster.KindCore && p.Active != "" {
				return cluster.Products[cluster.KindCore] + " node " + strings.ToUpper(p.Active)
			}
		}
	}
	return cluster.Products[cluster.KindCore]
}
