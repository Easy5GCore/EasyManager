package alerts

import (
	"fmt"
	"strings"
)

// Metric rules: thresholds over Prometheus queries. EasyManager asks the
// core's Prometheus (GET /api/v1/observability/query through its product
// forwarder) once per query every round and turns each series that comes back
// into a condition of the rule. The queries are written so that a series is
// present only while the condition holds; a healthy cluster returns nothing.
//
// The metric names are checked against the exporters in the core's repository
// (internal/observability/testdata/metrics.txt): up (every scrape job),
// gnb and enb (Open5GS AMF and MME), fivegs_amffunction_rm_registeredsubnbr
// and fivegs_smffunction_sm_sessionnbr (TS 28.552), node_filesystem_* and
// node_memory_* (node exporter), bind_response_rcodes_total (BIND exporter).

// Sample is one series of a query result.
type Sample struct {
	Labels map[string]string `json:"labels"`
	Value  float64           `json:"value"`
}

// MetricQuery is one PromQL expression of a metric rule and how a series of
// its result reads as a condition.
type MetricQuery struct {
	// Expr is the expression; th is the rule's threshold.
	Expr func(th float64) string
	// Cond turns a series into the condition's key (unique within the rule), title and detail.
	// host names the node the series is about (see MetricHost).
	Cond func(s Sample, th float64, host string) (key, title, detail string)
}

// MetricDef is a metric rule and its queries.
type MetricDef struct {
	Rule    string
	Queries []MetricQuery
}

// MetricHost says which host a series is about. The core's own scrape targets
// are on loopback ("127.0.0.1:9100"): they are the core node that answered
// (coreNode, "EasyOpen5GS node A"); a pushed host carries product and node
// labels.
func MetricHost(l map[string]string, coreNode string) string {
	if p := l["product"]; p != "" {
		if n := l["node"]; n != "" {
			return p + " node " + strings.ToUpper(n)
		}
		return p
	}
	if in := l["instance"]; in != "" && !strings.HasPrefix(in, "127.") && in != "localhost" {
		return in
	}
	return coreNode
}

const diskFS = `fstype!~"tmpfs|ramfs|squashfs|overlay|nsfs|devtmpfs|fuse.*|proc|sysfs|cgroup.*"`

// diskNoOwnAlert selects the hosts that raise no disk alert of their own. A
// core node, an EasyDNS node and an ePDG node report disk_low in their
// GET /alerts/active, and EasyManager reports its own disk (manager_alert), so
// the metric rule would say the same thing twice. EasyIMS has no disk rule: its
// nodes are the hosts this rule covers. The label is the product name the host
// feed pushes (cluster.Products); the core nodes' own exporters carry none.
const diskNoOwnAlert = `product="EasyIMS"`

func pct(v float64) string { return fmt.Sprintf("%.0f%%", v) }

// MetricDefs are the metric rules' queries.
func MetricDefs() []MetricDef {
	return []MetricDef{
		{RuleMetricNFDown, []MetricQuery{{
			Expr: func(float64) string { return `up{job="open5gs"} == 0` },
			Cond: func(s Sample, _ float64, _ string) (string, string, string) {
				nf := strings.ToUpper(s.Labels["nf"])
				if nf == "" {
					nf = s.Labels["instance"]
				}
				return "nf:" + strings.ToLower(nf), nf + " is down",
					"Prometheus cannot scrape " + nf + "'s metrics endpoint (" + s.Labels["instance"] + "): the function stopped, hangs or does not export metrics."
			},
		}}},
		{RuleMetricRANLost, []MetricQuery{
			{
				Expr: func(float64) string { return `(max_over_time(gnb[1h]) > 0) and (gnb == 0)` },
				Cond: func(s Sample, _ float64, _ string) (string, string, string) {
					return "gnb", "No gNB is connected", "The AMF has no gNB connected, but had one within the last hour."
				},
			},
			{
				Expr: func(float64) string { return `(max_over_time(enb[1h]) > 0) and (enb == 0)` },
				Cond: func(s Sample, _ float64, _ string) (string, string, string) {
					return "enb", "No eNB is connected", "The MME has no eNB connected, but had one within the last hour."
				},
			},
		}},
		{RuleMetricAttachDrop, []MetricQuery{
			{
				Expr: func(th float64) string {
					return fmt.Sprintf(`100 * (1 - sum(fivegs_amffunction_rm_registeredsubnbr) / sum(fivegs_amffunction_rm_registeredsubnbr offset 5m)) > %g and sum(fivegs_amffunction_rm_registeredsubnbr offset 5m) >= 2`, th)
				},
				Cond: func(s Sample, th float64, _ string) (string, string, string) {
					return "ues", "Registered UEs fell by " + pct(s.Value) + " in 5 minutes",
						fmt.Sprintf("The AMF's registered UEs are down %.0f%% against 5 minutes ago (threshold %g%%).", s.Value, th)
				},
			},
			{
				Expr: func(th float64) string {
					return fmt.Sprintf(`100 * (1 - sum(fivegs_smffunction_sm_sessionnbr) / sum(fivegs_smffunction_sm_sessionnbr offset 5m)) > %g and sum(fivegs_smffunction_sm_sessionnbr offset 5m) >= 2`, th)
				},
				Cond: func(s Sample, th float64, _ string) (string, string, string) {
					return "sessions", "PDU sessions fell by " + pct(s.Value) + " in 5 minutes",
						fmt.Sprintf("The SMF's PDU sessions are down %.0f%% against 5 minutes ago (threshold %g%%).", s.Value, th)
				},
			},
		}},
		{RuleMetricDiskFull, []MetricQuery{{
			Expr: func(th float64) string {
				sel := diskFS + "," + diskNoOwnAlert
				return fmt.Sprintf(`100 * (1 - node_filesystem_avail_bytes{%[1]s} / node_filesystem_size_bytes{%[1]s}) > %[2]g`, sel, th)
			},
			Cond: func(s Sample, th float64, host string) (string, string, string) {
				mp := s.Labels["mountpoint"]
				return host + ":" + mp, fmt.Sprintf("%s: disk %s is %s full", host, mp, pct(s.Value)),
					fmt.Sprintf("%s on %s is %.0f%% full (threshold %g%%).", mp, host, s.Value, th)
			},
		}}},
		{RuleMetricMemFull, []MetricQuery{{
			Expr: func(th float64) string {
				return fmt.Sprintf(`100 * (1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes) > %g`, th)
			},
			Cond: func(s Sample, th float64, host string) (string, string, string) {
				return host, fmt.Sprintf("%s: memory is %s used", host, pct(s.Value)),
					fmt.Sprintf("%s has %.0f%% of its memory in use, without caches (threshold %g%%).", host, s.Value, th)
			},
		}}},
		{RuleMetricDNSServfail, []MetricQuery{{
			Expr: func(th float64) string {
				return fmt.Sprintf(`sum by (instance) (rate(bind_response_rcodes_total{rcode="SERVFAIL"}[5m])) * 60 > %g`, th)
			},
			Cond: func(s Sample, th float64, host string) (string, string, string) {
				return "servfail:" + host, fmt.Sprintf("%s: DNS answers %.0f SERVFAIL a minute", host, s.Value),
					fmt.Sprintf("BIND on %s answers SERVFAIL %.1f times a minute, over 5 minutes (threshold %g).", host, s.Value, th)
			},
		}}},
	}
}
