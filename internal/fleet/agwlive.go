package fleet

// The Wi-Fi gateway as live status (one live-status design for every app: nothing status-like slower than 5 s).
// EasyManager reads the gateway's management API and pushes the answers over the websocket hub as the topics
//
//	status:agw            both nodes: status, HA, health, and the pair entry
//	status:agw-sessions   the serving node's Wi-Fi sessions
//	status:agw-aps        the access points it has heard
//	status:agw-tunnels    its SoftGRE / EoGRE tunnels
//	status:agw-auth       EAP and STa counters and latency (from its metrics) and the latest authentication events
//	status:agw-dataplane  gtp0, the S2a echo and GTP counters, the access interfaces' counters (with the sample time)
//
// at 2 s while somebody is subscribed, only when the answer changed. GET /api/v1/agw/live/{what} answers the same JSON
// (the page's first read, and its fallback poll while the socket is down).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/ws"
)

// Topic names of the gateway's live status.
const (
	TopicAgwPrefix    = "status:agw"
	TopicAgw          = "status:agw"
	TopicAgwSessions  = "status:agw-sessions"
	TopicAgwAPs       = "status:agw-aps"
	TopicAgwTunnels   = "status:agw-tunnels"
	TopicAgwAuth      = "status:agw-auth"
	TopicAgwDataPlane = "status:agw-dataplane"
	// AgwLivePeriod is how often a subscribed topic is read.
	AgwLivePeriod = 2 * time.Second
)

// AgwLiveTopics are the topics and what each reads.
var AgwLiveTopics = map[string]string{
	TopicAgw: "status", TopicAgwSessions: "sessions", TopicAgwAPs: "aps", TopicAgwTunnels: "tunnels",
	TopicAgwAuth: "auth", TopicAgwDataPlane: "dataplane",
}

// AgwLiveWhat says whether what is a live view's name.
func AgwLiveWhat(what string) bool {
	for _, w := range AgwLiveTopics {
		if w == what {
			return true
		}
	}
	return false
}

// AgwCaller is what the live reader needs from the cluster service (the Service; a fake in tests).
type AgwCaller interface {
	AgwCall(ctx context.Context, letter, method, path string, in, out any) error
	AgwText(ctx context.Context, letter, path string) ([]byte, error)
	AgwOwnedNodes() []string
	AgwActive() string
	AgwPairView() *cluster.Pair
}

// AgwText reads a text answer of a gateway node (metrics).
func (s *Service) AgwText(ctx context.Context, letter, path string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, agwReadTimeout)
	defer cancel()
	resp, err := s.AgwStream(cctx, letter, http.MethodGet, path, "", "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		var pd struct {
			Detail string `json:"detail"`
			Code   string `json:"code"`
		}
		_ = json.Unmarshal(b, &pd)
		return nil, &AgwError{Status: resp.StatusCode, Code: pd.Code, Detail: pd.Detail}
	}
	return b, nil
}

// AgwReader produces the gateway's live views.
type AgwReader struct {
	C   AgwCaller
	Now func() time.Time
}

func (r *AgwReader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// serving is the node to read the serving views from: the active one, else the first held.
func (r *AgwReader) serving() (string, error) {
	owned := r.C.AgwOwnedNodes()
	if len(owned) == 0 {
		return "", ErrAgwNodeNotOwned
	}
	if a := r.C.AgwActive(); a != "" {
		for _, n := range owned {
			if n == a {
				return a, nil
			}
		}
	}
	return owned[0], nil
}

// AgwNodeLive is one node in the status view.
type AgwNodeLive struct {
	Node   string          `json:"node"`
	OK     bool            `json:"ok"`
	Error  string          `json:"error,omitempty"`
	Status json.RawMessage `json:"status,omitempty"`
	HA     json.RawMessage `json:"ha,omitempty"`
	Health json.RawMessage `json:"health,omitempty"`
}

// Produce reads one live view.
func (r *AgwReader) Produce(ctx context.Context, what string) (any, error) {
	switch what {
	case "status":
		return r.status(ctx)
	case "sessions", "aps", "tunnels":
		node, err := r.serving()
		if err != nil {
			return nil, err
		}
		var v json.RawMessage
		if err := r.C.AgwCall(ctx, node, http.MethodGet, "/api/v1/twag/"+what, nil, &v); err != nil {
			return nil, err
		}
		return map[string]any{"node": node, what: v}, nil
	case "auth":
		return r.auth(ctx)
	case "dataplane":
		return r.dataplane(ctx)
	}
	return nil, fmt.Errorf("no live view %q", what)
}

func (r *AgwReader) status(ctx context.Context) (any, error) {
	owned := r.C.AgwOwnedNodes()
	if len(owned) == 0 {
		return nil, ErrAgwNodeNotOwned
	}
	out := make([]AgwNodeLive, len(owned))
	var wg sync.WaitGroup
	for i, n := range owned {
		wg.Add(1)
		go func(i int, n string) {
			defer wg.Done()
			nl := AgwNodeLive{Node: n}
			if err := r.C.AgwCall(ctx, n, http.MethodGet, "/api/v1/status", nil, &nl.Status); err != nil {
				nl.Error = err.Error()
				out[i] = nl
				return
			}
			nl.OK = true
			_ = r.C.AgwCall(ctx, n, http.MethodGet, "/api/v1/ha", nil, &nl.HA)
			// the health answers 503 with its checks when one fails: keep the checks either way
			if b, err := r.C.AgwText(ctx, n, "/api/v1/ha/health"); err == nil {
				nl.Health = b
			} else {
				var ae *AgwError
				if errors.As(err, &ae) && ae.Status == http.StatusServiceUnavailable {
					nl.Health = json.RawMessage(`{"ok":false}`)
				}
			}
			out[i] = nl
		}(i, n)
	}
	wg.Wait()
	return map[string]any{"nodes": out, "pair": r.C.AgwPairView(), "active": r.C.AgwActive()}, nil
}

// ---- metrics

// promSample is one line of Prometheus text.
type promSample struct {
	Name   string
	Labels map[string]string
	Value  float64
}

// parseProm reads the Prometheus text format 0.0.4 (comments and timestamps ignored; a line it cannot read is skipped).
func parseProm(text []byte) []promSample {
	var out []promSample
	for _, line := range strings.Split(string(text), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		s := promSample{Labels: map[string]string{}}
		rest := line
		if i := strings.IndexByte(line, '{'); i >= 0 {
			j := strings.LastIndexByte(line, '}')
			if j < i {
				continue
			}
			s.Name = line[:i]
			parseLabels(line[i+1:j], s.Labels)
			rest = strings.TrimSpace(line[j+1:])
		} else {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			s.Name, rest = f[0], strings.Join(f[1:], " ")
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			continue
		}
		s.Value = v
		out = append(out, s)
	}
	return out
}

func parseLabels(s string, into map[string]string) {
	for len(s) > 0 {
		eq := strings.IndexByte(s, '=')
		if eq <= 0 || eq+1 >= len(s) || s[eq+1] != '"' {
			return
		}
		key := strings.TrimSpace(strings.TrimLeft(s[:eq], ", "))
		var b strings.Builder
		i := eq + 2
		for ; i < len(s); i++ {
			c := s[i]
			if c == '\\' && i+1 < len(s) {
				i++
				switch s[i] {
				case 'n':
					b.WriteByte('\n')
				default:
					b.WriteByte(s[i])
				}
				continue
			}
			if c == '"' {
				break
			}
			b.WriteByte(c)
		}
		into[key] = b.String()
		if i+1 >= len(s) {
			return
		}
		s = s[i+1:]
	}
}

// promSum adds the samples of name whose labels match want (all given labels equal).
func promSum(ss []promSample, name string, want map[string]string) float64 {
	t := 0.0
	for _, s := range ss {
		if s.Name != name {
			continue
		}
		ok := true
		for k, v := range want {
			if s.Labels[k] != v {
				ok = false
			}
		}
		if ok {
			t += s.Value
		}
	}
	return t
}

// promBy groups the samples of name by one label.
func promBy(ss []promSample, name, label string) map[string]float64 {
	out := map[string]float64{}
	for _, s := range ss {
		if s.Name == name {
			out[s.Labels[label]] += s.Value
		}
	}
	return out
}

// Histo is a histogram's count, sum and estimated quantiles (milliseconds).
type Histo struct {
	Count float64 `json:"count"`
	SumMS float64 `json:"sum_ms"`
	AvgMS float64 `json:"avg_ms"`
	P50MS float64 `json:"p50_ms"`
	P95MS float64 `json:"p95_ms"`
}

// promHisto reads a seconds histogram (name_bucket, name_sum, name_count) as milliseconds.
func promHisto(ss []promSample, name string) Histo {
	type b struct{ le, n float64 }
	var bs []b
	h := Histo{}
	for _, s := range ss {
		switch s.Name {
		case name + "_bucket":
			le := math.Inf(1)
			if s.Labels["le"] != "+Inf" {
				if v, err := strconv.ParseFloat(s.Labels["le"], 64); err == nil {
					le = v
				}
			}
			bs = append(bs, b{le, s.Value})
		case name + "_sum":
			h.SumMS += s.Value * 1000
		case name + "_count":
			h.Count += s.Value
		}
	}
	if h.Count > 0 {
		h.AvgMS = round1(h.SumMS / h.Count)
	}
	sort.Slice(bs, func(i, j int) bool { return bs[i].le < bs[j].le })
	q := func(p float64) float64 {
		if h.Count == 0 || len(bs) == 0 {
			return 0
		}
		target := p * h.Count
		prevLe, prevN := 0.0, 0.0
		for _, x := range bs {
			if x.n >= target {
				if math.IsInf(x.le, 1) {
					return round1(prevLe * 1000)
				}
				if x.n == prevN {
					return round1(x.le * 1000)
				}
				return round1((prevLe + (x.le-prevLe)*(target-prevN)/(x.n-prevN)) * 1000)
			}
			prevLe, prevN = x.le, x.n
		}
		return round1(prevLe * 1000)
	}
	h.P50MS, h.P95MS = q(0.5), q(0.95)
	h.SumMS = round1(h.SumMS)
	return h
}


// AgwAuthView is the Authentication page's live view.
type AgwAuthView struct {
	Node      string             `json:"node"`
	SampledAt string             `json:"sampled_at"`
	EAP       map[string]float64 `json:"eap" doc:"EAP exchanges by result: challenge, success, failure"`
	Failures  map[string]float64 `json:"failures" doc:"EAP failures by cause: aaa_rejected, timeout, s2a_failure, sta_error, other"`
	Attach    map[string]float64 `json:"attach" doc:"Attaches by result"`
	ByWifi    map[string]float64 `json:"attach_by_wifi_mode"`
	STaUp     bool               `json:"sta_up"`
	DER       map[string]float64 `json:"der" doc:"STa Diameter-EAP requests by result: ok, error"`
	DERLat    Histo              `json:"der_latency"`
	Methods   map[string]float64 `json:"methods" doc:"EAP methods seen in the latest authentication events (AKA, AKA'), when the events say"`
	APs       []AgwAPAuth        `json:"aps"`
	Dropped   map[string]float64 `json:"radius_dropped"`
	DM        map[string]float64 `json:"dm" doc:"Disconnect and CoA requests by kind/result"`
	Events    json.RawMessage    `json:"events"`
	MetricErr string             `json:"metrics_error,omitempty"`
}

// AgwAPAuth is one access point's RADIUS counters.
type AgwAPAuth struct {
	AP        string  `json:"ap"`
	Access    float64 `json:"access_requests"`
	Account   float64 `json:"accounting_requests"`
	Accept    float64 `json:"accept"`
	Reject    float64 `json:"reject"`
	Challenge float64 `json:"challenge"`
}

func (r *AgwReader) auth(ctx context.Context) (any, error) {
	node, err := r.serving()
	if err != nil {
		return nil, err
	}
	v := AgwAuthView{Node: node, SampledAt: r.now().UTC().Format(time.RFC3339Nano), EAP: map[string]float64{}, Failures: map[string]float64{}, Attach: map[string]float64{},
		ByWifi: map[string]float64{}, DER: map[string]float64{}, Methods: map[string]float64{}, APs: []AgwAPAuth{}, Dropped: map[string]float64{}, DM: map[string]float64{}}
	if err := r.C.AgwCall(ctx, node, http.MethodGet, "/api/v1/twag/events?type=auth&limit=100", nil, &v.Events); err != nil {
		if !agwStatusIs(err, http.StatusNotFound) {
			return nil, err
		}
	}
	v.Methods = eventMethods(v.Events)
	text, err := r.C.AgwText(ctx, node, "/api/v1/metrics")
	if err != nil {
		v.MetricErr = err.Error()
		return v, nil
	}
	ss := parseProm(text)
	for _, s := range ss {
		switch s.Name {
		case "easyagw_eap_total":
			v.EAP[s.Labels["result"]] += s.Value
			if s.Labels["result"] == "failure" {
				c := s.Labels["cause"]
				if c == "" {
					c = "other"
				}
				v.Failures[c] += s.Value
			}
		case "easyagw_attach_total":
			v.Attach[s.Labels["result"]] += s.Value
			v.ByWifi[s.Labels["wifi_mode"]] += s.Value
		case "easyagw_sta_der_total":
			v.DER[s.Labels["result"]] += s.Value
		case "easyagw_sta_up":
			v.STaUp = s.Value > 0
		case "easyagw_radius_dropped_total":
			v.Dropped[s.Labels["reason"]] += s.Value
		case "easyagw_dm_total":
			v.DM[s.Labels["kind"]+"/"+s.Labels["result"]] += s.Value
		}
	}
	v.DERLat = promHisto(ss, "easyagw_sta_der_seconds")
	aps := map[string]*AgwAPAuth{}
	ap := func(n string) *AgwAPAuth {
		if aps[n] == nil {
			aps[n] = &AgwAPAuth{AP: n}
		}
		return aps[n]
	}
	for _, s := range ss {
		switch s.Name {
		case "easyagw_radius_ap_requests_total":
			if s.Labels["kind"] == "accounting_request" {
				ap(s.Labels["ap"]).Account += s.Value
			} else {
				ap(s.Labels["ap"]).Access += s.Value
			}
		case "easyagw_radius_ap_responses_total":
			switch s.Labels["code"] {
			case "accept":
				ap(s.Labels["ap"]).Accept += s.Value
			case "reject":
				ap(s.Labels["ap"]).Reject += s.Value
			case "challenge":
				ap(s.Labels["ap"]).Challenge += s.Value
			}
		}
	}
	for _, a := range aps {
		v.APs = append(v.APs, *a)
	}
	sort.Slice(v.APs, func(i, j int) bool { return v.APs[i].AP < v.APs[j].AP })
	return v, nil
}

// eventMethods counts the EAP methods the events name (a method field, or AKA' / AKA in the detail).
func eventMethods(raw json.RawMessage) map[string]float64 {
	out := map[string]float64{}
	var ev struct {
		Events []map[string]any `json:"events"`
	}
	decodeLoose(raw, &ev)
	for _, e := range ev.Events {
		m, _ := e["method"].(string)
		if m == "" {
			d, _ := e["detail"].(string)
			dl := strings.ToLower(d)
			switch {
			case strings.Contains(dl, "aka'") || strings.Contains(dl, "aka-prime") || strings.Contains(dl, "aka_prime"):
				m = "EAP-AKA'"
			case strings.Contains(dl, "eap-aka") || strings.Contains(dl, "aka "):
				m = "EAP-AKA"
			}
		}
		if m != "" {
			out[m]++
		}
	}
	return out
}

// AgwIface is one interface's counters from the node exporter.
type AgwIface struct {
	Device    string  `json:"device"`
	RxBytes   float64 `json:"rx_bytes"`
	TxBytes   float64 `json:"tx_bytes"`
	RxPackets float64 `json:"rx_packets"`
	TxPackets float64 `json:"tx_packets"`
	RxErrs    float64 `json:"rx_errs"`
	TxErrs    float64 `json:"tx_errs"`
	RxDrop    float64 `json:"rx_drop"`
	TxDrop    float64 `json:"tx_drop"`
}

// AgwDataPlaneView is the Data Plane page's live view.
type AgwDataPlaneView struct {
	Node       string             `json:"node"`
	SampledAt  string             `json:"sampled_at"`
	Daemon     json.RawMessage    `json:"daemon" doc:"The daemon's status: gtp0, s2a, listeners, tunnels"`
	EchoUp     float64            `json:"echo_up" doc:"1 healthy, 0 unhealthy, -1 unknown"`
	Echo       map[string]float64 `json:"echo" doc:"GTP-C echoes by result"`
	ErrorInd   float64            `json:"gtpu_error_indications"`
	S2aCreate  map[string]float64 `json:"s2a_create" doc:"S2a Create Session by result"`
	S2aCauses  map[string]float64 `json:"s2a_create_causes" doc:"Failed S2a Create Session by cause"`
	S2aLat     Histo              `json:"s2a_create_latency"`
	S2aDelete  map[string]float64 `json:"s2a_delete"`
	DHCP       map[string]float64 `json:"dhcp"`
	Tunnel     map[string]float64 `json:"tunnel_events"`
	Ifaces     []AgwIface         `json:"interfaces"`
	MetricErr  string             `json:"metrics_error,omitempty"`
	NodeMetErr string             `json:"node_metrics_error,omitempty"`
}

// agwIfaceWanted are the gateway's own data plane interfaces.
func agwIfaceWanted(dev string) bool {
	return dev == "gtp0" || dev == "twag0" || strings.HasPrefix(dev, "br-agw") || strings.HasPrefix(dev, "gretap") || strings.HasPrefix(dev, "agw") || strings.HasPrefix(dev, "gt-")
}

func (r *AgwReader) dataplane(ctx context.Context) (any, error) {
	node, err := r.serving()
	if err != nil {
		return nil, err
	}
	v := AgwDataPlaneView{Node: node, SampledAt: r.now().UTC().Format(time.RFC3339Nano), Echo: map[string]float64{}, S2aCreate: map[string]float64{},
		S2aCauses: map[string]float64{}, S2aDelete: map[string]float64{}, DHCP: map[string]float64{}, Tunnel: map[string]float64{}, Ifaces: []AgwIface{}, EchoUp: -1}
	var st struct {
		Twag json.RawMessage `json:"twag"`
	}
	if err := r.C.AgwCall(ctx, node, http.MethodGet, "/api/v1/status", nil, &st); err != nil {
		return nil, err
	}
	v.Daemon = st.Twag
	if text, err := r.C.AgwText(ctx, node, "/api/v1/metrics"); err != nil {
		v.MetricErr = err.Error()
	} else {
		ss := parseProm(text)
		for _, s := range ss {
			switch s.Name {
			case "easyagw_gtp_echo_up":
				v.EchoUp = s.Value
			case "easyagw_gtp_echo_total":
				v.Echo[s.Labels["result"]] += s.Value
			case "easyagw_gtpu_error_indications_total":
				v.ErrorInd += s.Value
			case "easyagw_s2a_create_total":
				v.S2aCreate[s.Labels["result"]] += s.Value
				if s.Labels["result"] != "ok" && s.Labels["cause"] != "" {
					v.S2aCauses[s.Labels["cause"]] += s.Value
				}
			case "easyagw_s2a_delete_total":
				v.S2aDelete[s.Labels["result"]] += s.Value
			case "easyagw_dhcp_total":
				v.DHCP[s.Labels["type"]] += s.Value
			case "easyagw_tunnel_events_total":
				v.Tunnel[s.Labels["event"]] += s.Value
			}
		}
		v.S2aLat = promHisto(ss, "easyagw_s2a_create_seconds")
	}
	if text, err := r.C.AgwText(ctx, node, NodeMetricsPath); err != nil {
		v.NodeMetErr = err.Error()
	} else {
		v.Ifaces = nodeIfaces(parseProm(text))
	}
	return v, nil
}

// nodeIfaces picks the gateway's interfaces out of the node exporter's network counters.
func nodeIfaces(ss []promSample) []AgwIface {
	by := map[string]*AgwIface{}
	get := func(d string) *AgwIface {
		if by[d] == nil {
			by[d] = &AgwIface{Device: d}
		}
		return by[d]
	}
	for _, s := range ss {
		d := s.Labels["device"]
		if d == "" || !agwIfaceWanted(d) {
			continue
		}
		switch s.Name {
		case "node_network_receive_bytes_total":
			get(d).RxBytes = s.Value
		case "node_network_transmit_bytes_total":
			get(d).TxBytes = s.Value
		case "node_network_receive_packets_total":
			get(d).RxPackets = s.Value
		case "node_network_transmit_packets_total":
			get(d).TxPackets = s.Value
		case "node_network_receive_errs_total":
			get(d).RxErrs = s.Value
		case "node_network_transmit_errs_total":
			get(d).TxErrs = s.Value
		case "node_network_receive_drop_total":
			get(d).RxDrop = s.Value
		case "node_network_transmit_drop_total":
			get(d).TxDrop = s.Value
		}
	}
	out := make([]AgwIface, 0, len(by))
	for _, x := range by {
		out = append(out, *x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Device < out[j].Device })
	return out
}

// AgwLiveStarter is a ws.StreamStarter for the gateway's topics: one shared poller per topic, running only while the hub
// has a subscriber.
func AgwLiveStarter(r *AgwReader, period time.Duration) ws.StreamStarter {
	return func(_ context.Context, topic string, emit func(ws.Event)) (func(), error) {
		what, ok := AgwLiveTopics[topic]
		if !ok {
			return nil, fmt.Errorf("no such live topic %q", topic)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunPoller(ctx, period, func(c context.Context) (any, error) { return r.Produce(c, what) },
				func(typ string, data any) { emit(ws.Event{Topic: topic, Type: typ, TS: time.Now().UTC(), Data: data}) })
		}()
		return func() { cancel(); <-done }, nil
	}
}
