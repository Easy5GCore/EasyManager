package fleet

// The gateway daemon's live settings (the keys its own config API owns: logging.level, radius.clients (the access
// point groups), ssids, access.dhcp.pcscf_option_120 and the S2a echo timers) as a typed model. The pages edit the
// model. A node with the typed live API (GET/POST plan/PUT /api/v1/twag/live) plans and applies it itself; on an older
// node EasyManager writes the model into the node's config file (its comments and every other key kept), has the node
// review the result (POST /api/v1/twag/config/review) and applies the reviewed text (PUT /api/v1/twag/config). Either
// way each node answers the validation, a diff with the secrets masked and what needs a restart, and the change goes
// with the node's plan id, the standby first. A secret never reaches the browser: the model says whether one is set,
// an empty secret in an edit keeps the one the node has.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// AgwClient is one access point group (radius.clients[]).
type AgwClient struct {
	Name       string `json:"name" doc:"A label for the access points this entry covers"`
	Source     string `json:"source" doc:"The access point's address, or a subnet of them (CIDR)"`
	Secret     string `json:"secret,omitempty" doc:"Write only. The RADIUS shared secret of these access points; empty in an edit keeps the one set"`
	SecretSet  bool   `json:"secret_set" doc:"Read only: a secret is set"`
	AccessMode string `json:"access_mode" enum:",auth_only,tunnel,vlan" doc:"The access mode of the SSIDs seen from these access points (an SSID's own mode wins); empty: the gateway's default"`
}

// AgwSSID is one SSID policy (ssids[]).
type AgwSSID struct {
	SSID       string `json:"ssid" doc:"The SSID, matched exactly; * matches every SSID no other entry names"`
	APN        string `json:"apn" doc:"The APN (data network) the sessions on this SSID get"`
	WifiMode   string `json:"wifi_mode" enum:"internet_via_epdg,native_ims" doc:"internet_via_epdg: internet on the Wi-Fi pool, VoWiFi through the ePDG; native_ims: the IMS APN over S2a"`
	VLANID     int    `json:"vlan_id" minimum:"0" maximum:"4094" doc:"VLAN mode: the VLAN of this SSID (0: the gateway's)"`
	AccessMode string `json:"access_mode" enum:",auth_only,tunnel,vlan" doc:"The access mode of this SSID; empty: the access point group's, else the gateway's default"`
	AMBRUp     int    `json:"ambr_uplink_kbps" minimum:"0" doc:"APN-AMBR uplink of these sessions in kbps (0: the gateway's)"`
	AMBRDown   int    `json:"ambr_downlink_kbps" minimum:"0" doc:"APN-AMBR downlink in kbps (0: the gateway's)"`
}

// AgwLive is the editable live model.
type AgwLive struct {
	Level    string      `json:"level" enum:"debug,info,warn,error" doc:"The daemon's log level"`
	PCSCF120 bool        `json:"pcscf_option_120" doc:"Send the P-CSCF in DHCP option 120 on the access side (VLAN and tunnel modes)"`
	Clients  []AgwClient `json:"clients" nullable:"false"`
	SSIDs    []AgwSSID   `json:"ssids" nullable:"false"`
	Timers   *AgwTimers  `json:"timers,omitempty" required:"false" doc:"The S2a GTP echo timers (nodes with the typed live API only); a change restarts the daemon"`
}

// AgwTimers are the daemon's S2a echo timers (timers.s2a of the typed live API).
type AgwTimers struct {
	S2a struct {
		ControlEcho AgwEcho `json:"control_echo" doc:"GTPv2-C Echo to the PGW (S2a control)"`
		UserEcho    AgwEcho `json:"user_echo" doc:"GTP-U Echo to the PGW's user plane"`
	} `json:"s2a"`
}

// AgwEcho is one echo timer.
type AgwEcho struct {
	Enabled         bool `json:"enabled" doc:"Send the echo"`
	IntervalSeconds int  `json:"interval_seconds" minimum:"0" doc:"Seconds between echoes"`
	TimeoutSeconds  int  `json:"timeout_seconds" minimum:"0" doc:"Seconds to wait for the answer"`
	MaxFailures     int  `json:"max_failures" minimum:"0" doc:"Unanswered echoes before the peer counts as down"`
}

// AgwSiteKey is a key of the daemon's file the site file owns: read only here, changed on Site Settings.
type AgwSiteKey struct {
	Key     string `json:"key" doc:"The daemon file's key"`
	Value   any    `json:"value" doc:"Its value"`
	Setting string `json:"setting" doc:"The site setting that owns it"`
	Note    string `json:"note,omitempty" required:"false"`
}

// agwTypedLive is the node's GET /api/v1/twag/live.
type agwTypedLive struct {
	Doc struct {
		SSIDs    []AgwSSID   `json:"ssids"`
		APGroups []AgwClient `json:"ap_groups"`
		DHCP     struct {
			PCSCF120 bool `json:"pcscf_option_120"`
		} `json:"dhcp"`
		Logging struct {
			Level string `json:"level"`
		} `json:"logging"`
		Timers *AgwTimers `json:"timers"`
	} `json:"doc"`
	Site     []AgwSiteKey `json:"site"`
	Editable []string     `json:"editable"`
	Hash     string       `json:"hash"`
	Restart  []string     `json:"restart_required"`
}

func (t *agwTypedLive) live() AgwLive {
	return AgwLive{Level: t.Doc.Logging.Level, PCSCF120: t.Doc.DHCP.PCSCF120, Clients: nonNil(t.Doc.APGroups), SSIDs: nonNil(t.Doc.SSIDs), Timers: t.Doc.Timers}
}

// secrets: the group names with a secret set (a typed node keeps a group's secret by its name).
func (t *agwTypedLive) secrets() map[string]string {
	m := map[string]string{}
	for _, g := range t.Doc.APGroups {
		if g.SecretSet {
			m[g.Name] = "set"
		}
	}
	return m
}

// typedDoc is the plan document of a model: the sections the model holds (timers only when they change).
func typedDoc(in AgwLive, cur *agwTypedLive) map[string]any {
	groups := make([]map[string]any, 0, len(in.Clients))
	for _, c := range in.Clients {
		g := map[string]any{"name": c.Name, "source": c.Source, "access_mode": c.AccessMode}
		if c.Secret != "" {
			g["secret"] = c.Secret
		}
		groups = append(groups, g)
	}
	doc := map[string]any{"ssids": nonNil(in.SSIDs), "ap_groups": groups, "dhcp": map[string]any{"pcscf_option_120": in.PCSCF120}}
	if in.Level != "" {
		doc["logging"] = map[string]any{"level": in.Level}
	}
	if in.Timers != nil && (cur == nil || cur.Doc.Timers == nil || agwJSONOf(in.Timers) != agwJSONOf(cur.Doc.Timers)) {
		doc["timers"] = in.Timers
	}
	return doc
}

// agwConf is the live-settings work over any caller (the Service, a test's fake).
type agwConf struct{ AgwCaller }

// AgwConfig reads the live model from the serving node and compares the other node's.
func (s *Service) AgwConfig(ctx context.Context) (*AgwConfigView, error) {
	return agwConf{s}.config(ctx)
}

// AgwReviewConfig has every held node review a model edit.
func (s *Service) AgwReviewConfig(ctx context.Context, in AgwLive) (*AgwReview, error) {
	return agwConf{s}.review(ctx, in)
}

// AgwApplyConfig applies a review, the standby first.
func (s *Service) AgwApplyConfig(ctx context.Context, reviewID string, restart bool) ([]AgwApplyNode, error) {
	return agwConf{s}.apply(ctx, reviewID, restart)
}

func (s *Service) agwServing() (string, error) { return agwConf{s}.agwServing() }

func (s *Service) agwRawConfig(ctx context.Context, node string) (*agwRawConfig, error) {
	return agwConf{s}.agwRawConfig(ctx, node)
}

// agwTyped reads the node's typed live configuration; ok is false when the node has no typed API (404/405).
func (s agwConf) agwTyped(ctx context.Context, node string) (*agwTypedLive, bool, error) {
	var t agwTypedLive
	err := s.AgwCall(ctx, node, http.MethodGet, "/api/v1/twag/live", nil, &t)
	if err != nil {
		if agwStatusIs(err, http.StatusNotFound) || agwStatusIs(err, http.StatusMethodNotAllowed) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &t, true, nil
}

// AgwConfigView is GET /agw/config.
type AgwConfigView struct {
	AgwLive
	Node            string            `json:"node" doc:"The node the model was read from (the serving one)"`
	Hash            string            `json:"hash"`
	DefaultMode     string            `json:"default_mode" doc:"The site's ACCESS_MODE (a site setting)"`
	RestartRequired []string          `json:"restart_required"`
	LivePrefixes    []string          `json:"live_key_prefixes"`
	Nodes           []AgwConfigNode   `json:"nodes"`
	Site            map[string]string `json:"site" doc:"The serving node's site values the pages show beside the model (no secrets)"`
	Typed           bool              `json:"typed" doc:"The serving node has the typed live API (the S2a echo timers can be edited)"`
	SiteKeys        []AgwSiteKey      `json:"site_keys" nullable:"false" doc:"The daemon file's keys the site file owns, read only here (typed nodes)"`
}

// AgwConfigNode is one node's file as compared with the serving node's.
type AgwConfigNode struct {
	Node    string `json:"node"`
	Hash    string `json:"hash,omitempty"`
	Differs bool   `json:"differs" doc:"Its live keys differ from the serving node's"`
	Error   string `json:"error,omitempty"`
}

// agwRawConfig is the node's GET /api/v1/twag/config.
type agwRawConfig struct {
	Path     string   `json:"path"`
	YAML     string   `json:"yaml"`
	Hash     string   `json:"hash"`
	Live     []string `json:"live_key_prefixes"`
	Restart  []string `json:"restart_required"`
	Redacted bool     `json:"redacted"`
}

// agwFileModel is the subset of the daemon file the model reads.
type agwFileModel struct {
	Logging struct {
		Level string `yaml:"level"`
	} `yaml:"logging"`
	Radius struct {
		Clients []struct {
			Name       string `yaml:"name"`
			Source     string `yaml:"source"`
			Secret     string `yaml:"secret"`
			AccessMode string `yaml:"access_mode"`
		} `yaml:"clients"`
	} `yaml:"radius"`
	Access struct {
		DefaultMode string `yaml:"default_mode"`
		DHCP        struct {
			PCSCF bool `yaml:"pcscf_option_120"`
		} `yaml:"dhcp"`
	} `yaml:"access"`
	SSIDs []struct {
		SSID       string `yaml:"ssid"`
		APN        string `yaml:"apn"`
		WifiMode   string `yaml:"wifi_mode"`
		VLANID     int    `yaml:"vlan_id"`
		AccessMode string `yaml:"access_mode"`
		AMBRUp     int    `yaml:"ambr_uplink_kbps"`
		AMBRDown   int    `yaml:"ambr_downlink_kbps"`
	} `yaml:"ssids"`
}

// parseAgwLive reads the live model out of a daemon file; secrets holds each client's secret by source.
func parseAgwLive(text string) (live AgwLive, secrets map[string]string, defaultMode string, err error) {
	var m agwFileModel
	if err := yaml.Unmarshal([]byte(text), &m); err != nil {
		return live, nil, "", fmt.Errorf("the gateway's config file cannot be read: %w", err)
	}
	live = AgwLive{Level: m.Logging.Level, PCSCF120: m.Access.DHCP.PCSCF, Clients: []AgwClient{}, SSIDs: []AgwSSID{}}
	secrets = map[string]string{}
	for _, c := range m.Radius.Clients {
		live.Clients = append(live.Clients, AgwClient{Name: c.Name, Source: c.Source, SecretSet: c.Secret != "", AccessMode: c.AccessMode})
		secrets[c.Source] = c.Secret
	}
	for _, s := range m.SSIDs {
		live.SSIDs = append(live.SSIDs, AgwSSID{SSID: s.SSID, APN: s.APN, WifiMode: s.WifiMode, VLANID: s.VLANID, AccessMode: s.AccessMode, AMBRUp: s.AMBRUp, AMBRDown: s.AMBRDown})
	}
	return live, secrets, m.Access.DefaultMode, nil
}

// sameLive compares two models (secrets by whether they are set).
func sameLive(a, b AgwLive) bool {
	return agwJSONOf(a) == agwJSONOf(b)
}

func agwJSONOf(v any) string {
	b, _ := yaml.Marshal(v)
	return string(b)
}

func validAccessMode(m string) bool {
	return m == "" || m == cluster.AgwAuthOnly || m == cluster.AgwTunnel || m == cluster.AgwVLAN
}

// checkAgwLive refuses what the daemon would refuse anyway, in the page's words (and what EasyManager needs: a new
// access point group has a secret).
func checkAgwLive(in AgwLive, have map[string]string) error {
	switch in.Level {
	case "", "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("the log level is debug, info, warn or error, not %q", in.Level)
	}
	seen := map[string]bool{}
	for i, c := range in.Clients {
		n := fmt.Sprintf("access point group %d", i+1)
		if c.Name != "" {
			n = "access point group " + c.Name
		}
		if strings.TrimSpace(c.Source) == "" {
			return fmt.Errorf("%s has no source address", n)
		}
		if seen[c.Source] {
			return fmt.Errorf("two access point groups have the source %s", c.Source)
		}
		seen[c.Source] = true
		if c.Secret == "" && have[c.Source] == "" && have["name:"+c.Name] == "" {
			return fmt.Errorf("%s (%s) needs a RADIUS secret", n, c.Source)
		}
		if !validAccessMode(c.AccessMode) {
			return fmt.Errorf("%s: the access mode is auth_only, tunnel or vlan", n)
		}
	}
	seenS := map[string]bool{}
	for i, s := range in.SSIDs {
		n := fmt.Sprintf("SSID %d", i+1)
		if s.SSID == "" {
			return fmt.Errorf("%s has no name (use * for every other SSID)", n)
		}
		if seenS[s.SSID] {
			return fmt.Errorf("the SSID %q is listed twice", s.SSID)
		}
		seenS[s.SSID] = true
		if s.APN == "" {
			return fmt.Errorf("SSID %q has no APN", s.SSID)
		}
		if s.WifiMode != "" && s.WifiMode != "internet_via_epdg" && s.WifiMode != "native_ims" {
			return fmt.Errorf("SSID %q: the Wi-Fi mode is internet_via_epdg or native_ims", s.SSID)
		}
		if s.VLANID < 0 || s.VLANID > 4094 {
			return fmt.Errorf("SSID %q: the VLAN is 0 to 4094", s.SSID)
		}
		if !validAccessMode(s.AccessMode) {
			return fmt.Errorf("SSID %q: the access mode is auth_only, tunnel or vlan", s.SSID)
		}
		if s.AMBRUp < 0 || s.AMBRDown < 0 {
			return fmt.Errorf("SSID %q: the AMBR is 0 or more", s.SSID)
		}
	}
	if t := in.Timers; t != nil {
		for name, e := range map[string]AgwEcho{"S2a control echo": t.S2a.ControlEcho, "S2a user echo": t.S2a.UserEcho} {
			if e.Enabled && (e.IntervalSeconds < 1 || e.TimeoutSeconds < 1 || e.MaxFailures < 1) {
				return fmt.Errorf("the %s needs an interval, a timeout and a failure count of 1 or more", name)
			}
		}
	}
	return nil
}

// typedHave is the secrets map checkAgwLive reads for a typed node: group names with a secret set.
func typedHave(t *agwTypedLive) map[string]string {
	m := map[string]string{}
	for k := range t.secrets() {
		m["name:"+k] = "set"
	}
	return m
}

// patchAgwLive writes the model into the daemon file text: the four live keys are replaced (or added), the rest of the
// file, comments included, stays as it is. A client's empty secret keeps the secret the file has for its source.
func patchAgwLive(text string, in AgwLive, have map[string]string) (string, error) {
	f, err := parser.ParseBytes([]byte(text), parser.ParseComments)
	if err != nil {
		return "", fmt.Errorf("the gateway's config file cannot be parsed: %w", err)
	}
	clients := make([]map[string]any, 0, len(in.Clients))
	for _, c := range in.Clients {
		sec := c.Secret
		if sec == "" {
			sec = have[c.Source]
		}
		m := map[string]any{"name": c.Name, "source": c.Source, "secret": sec}
		if c.AccessMode != "" {
			m["access_mode"] = c.AccessMode
		}
		clients = append(clients, m)
	}
	ssids := make([]map[string]any, 0, len(in.SSIDs))
	for _, s := range in.SSIDs {
		m := map[string]any{"ssid": s.SSID, "apn": s.APN}
		if s.WifiMode != "" {
			m["wifi_mode"] = s.WifiMode
		}
		if s.VLANID != 0 {
			m["vlan_id"] = s.VLANID
		}
		if s.AccessMode != "" {
			m["access_mode"] = s.AccessMode
		}
		if s.AMBRUp != 0 {
			m["ambr_uplink_kbps"] = s.AMBRUp
		}
		if s.AMBRDown != 0 {
			m["ambr_downlink_kbps"] = s.AMBRDown
		}
		ssids = append(ssids, m)
	}
	level := in.Level
	if level == "" {
		level = "info"
	}
	sets := []struct {
		parent, key string
		val         any
	}{
		{"$.logging", "level", level},
		{"$.radius", "clients", clients},
		{"$.access.dhcp", "pcscf_option_120", in.PCSCF120},
		{"$", "ssids", ssids},
	}
	for _, s := range sets {
		if err := yamlSet(f, s.parent, s.key, s.val); err != nil {
			return "", fmt.Errorf("%s.%s: %w", strings.TrimPrefix(s.parent, "$."), s.key, err)
		}
	}
	return f.String(), nil
}

// yamlSet replaces parent.key, or adds it to parent when it is not there.
func yamlSet(af *ast.File, parent, key string, val any) error {
	full := parent + "." + key
	if parent == "$" {
		full = "$." + key
	}
	p, err := yaml.PathString(full)
	if err != nil {
		return err
	}
	vb, err := yaml.MarshalWithOptions(val, yaml.IndentSequence(true))
	if err != nil {
		return err
	}
	if _, err := p.FilterFile(af); err == nil {
		return p.ReplaceWithReader(af, strings.NewReader(string(vb)))
	}
	pp, err := yaml.PathString(parent)
	if err != nil {
		return err
	}
	mb, err := yaml.MarshalWithOptions(map[string]any{key: val}, yaml.IndentSequence(true))
	if err != nil {
		return err
	}
	return pp.MergeFromReader(af, strings.NewReader(string(mb)))
}

// ---- the service

func (s agwConf) agwRawConfig(ctx context.Context, node string) (*agwRawConfig, error) {
	var c agwRawConfig
	if err := s.AgwCall(ctx, node, http.MethodGet, "/api/v1/twag/config?redact=0", nil, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// agwServing is the node the pages read from: the active one, else the first held.
func (s agwConf) agwServing() (string, error) {
	owned := s.AgwOwnedNodes()
	if len(owned) == 0 {
		return "", ErrAgwNodeNotOwned
	}
	if a := s.AgwActive(); a != "" {
		for _, n := range owned {
			if n == a {
				return a, nil
			}
		}
	}
	return owned[0], nil
}

// AgwConfig reads the live model from the serving node and compares the other node's.
func (s agwConf) config(ctx context.Context) (*AgwConfigView, error) {
	node, err := s.agwServing()
	if err != nil {
		return nil, err
	}
	var v *AgwConfigView
	var live AgwLive
	typed, isTyped, err := s.agwTyped(ctx, node)
	if err != nil {
		return nil, err
	}
	var raw *agwRawConfig
	if isTyped {
		live = typed.live()
		v = &AgwConfigView{AgwLive: live, Node: node, Hash: typed.Hash, RestartRequired: orEmpty(typed.Restart), LivePrefixes: orEmpty(typed.Editable), Nodes: []AgwConfigNode{}, Site: map[string]string{}, Typed: true, SiteKeys: nonNil(typed.Site)}
	} else {
		raw, err = s.agwRawConfig(ctx, node)
		if err != nil {
			return nil, err
		}
		var dm string
		live, _, dm, err = parseAgwLive(raw.YAML)
		if err != nil {
			return nil, err
		}
		v = &AgwConfigView{AgwLive: live, Node: node, Hash: raw.Hash, DefaultMode: dm, RestartRequired: orEmpty(raw.Restart), LivePrefixes: orEmpty(raw.Live), Nodes: []AgwConfigNode{}, Site: map[string]string{}, SiteKeys: []AgwSiteKey{}}
	}
	var sv settingsView
	if s.AgwCall(ctx, node, http.MethodGet, "/api/v1/settings", nil, &sv) == nil {
		for _, k := range []string{"ACCESS_MODE", "TWAG_IP", "AP_SUBNETS", "MCC", "MNC", "DEFAULT_APN", "RADSEC_ENABLED", "TUNNEL_ENABLED", "ACCESS_VLAN", "TUNNEL_LOCAL_IP", "AAA_IP"} {
			if x, ok := sv.Values[k]; ok {
				v.Site[k] = x
			}
		}
		if x := sv.Values["ACCESS_MODE"]; x != "" {
			v.DefaultMode = x
		}
	}
	for _, n := range s.AgwOwnedNodes() {
		cn := AgwConfigNode{Node: n}
		if n == node {
			cn.Hash = v.Hash
		} else if t, ok, err := s.agwTyped(ctx, n); err != nil {
			cn.Error = err.Error()
		} else if ok {
			cn.Hash, cn.Differs = t.Hash, !sameLive(liveNoTimers(live), liveNoTimers(t.live()))
		} else if r, err := s.agwRawConfig(ctx, n); err != nil {
			cn.Error = err.Error()
		} else {
			cn.Hash = r.Hash
			if l, _, _, err := parseAgwLive(r.YAML); err != nil {
				cn.Error = err.Error()
			} else {
				cn.Differs = !sameLive(liveNoTimers(live), l)
			}
		}
		v.Nodes = append(v.Nodes, cn)
	}
	return v, nil
}

func liveNoTimers(l AgwLive) AgwLive {
	l.Timers = nil
	return l
}

// AgwReviewNode is one node's review of a model edit.
type AgwReviewNode struct {
	Node            string   `json:"node"`
	Valid           bool     `json:"valid"`
	Errors          []string `json:"errors"`
	Diff            string   `json:"diff" doc:"The change as a unified diff, secrets masked"`
	Changed         bool     `json:"changed"`
	SecretsChanged  bool     `json:"secrets_changed"`
	RestartRequired []string `json:"restart_required"`
	Error           string   `json:"error,omitempty" doc:"The node could not review the change"`
}

// AgwReview is POST /agw/config/review.
type AgwReview struct {
	ReviewID string          `json:"review_id" doc:"Send it to POST /agw/config/apply within 30 minutes"`
	Valid    bool            `json:"valid" doc:"Every node accepts the change"`
	Changed  bool            `json:"changed" doc:"Some node's file changes"`
	Nodes    []AgwReviewNode `json:"nodes"`
}

type agwPlanned struct {
	at    time.Time
	nodes map[string]agwPlannedNode
}

type agwPlannedNode struct {
	yaml, planID string
	doc          map[string]any // a typed node's plan document (yaml is empty then)
	restart      bool
}

// agwReviews holds the reviewed texts until they are applied (memory only: a restart forgets them).
type agwReviews struct {
	mu sync.Mutex
	m  map[string]agwPlanned
}

func (r *agwReviews) put(p agwPlanned) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]agwPlanned{}
	}
	for k, v := range r.m {
		if time.Since(v.at) > 30*time.Minute {
			delete(r.m, k)
		}
	}
	r.m[id] = p
	return id
}

func (r *agwReviews) take(id string) (agwPlanned, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.m[id]
	if ok {
		delete(r.m, id)
	}
	if ok && time.Since(p.at) > 30*time.Minute {
		return p, false
	}
	return p, ok
}

var agwPending agwReviews

// AgwReviewConfig writes the model into every held node's file and has each node review it.
func (s agwConf) review(ctx context.Context, in AgwLive) (*AgwReview, error) {
	owned := s.AgwOwnedNodes()
	if len(owned) == 0 {
		return nil, ErrAgwNodeNotOwned
	}
	out := &AgwReview{Valid: true, Nodes: []AgwReviewNode{}}
	plan := agwPlanned{at: time.Now(), nodes: map[string]agwPlannedNode{}}
	for _, n := range owned {
		rn := AgwReviewNode{Node: n, Errors: []string{}, RestartRequired: []string{}}
		typed, isTyped, err := s.agwTyped(ctx, n)
		if err != nil {
			rn.Error, out.Valid = err.Error(), false
			out.Nodes = append(out.Nodes, rn)
			continue
		}
		if isTyped {
			if err := checkAgwLive(in, typedHave(typed)); err != nil {
				return nil, &InputError{err.Error()}
			}
			doc := typedDoc(in, typed)
			var r struct {
				Valid           bool     `json:"valid"`
				Error           string   `json:"error"`
				Diff            string   `json:"diff"`
				Live            []string `json:"live"`
				RestartRequired []string `json:"restart_required"`
				PlanID          string   `json:"plan_id"`
			}
			if err := s.AgwCall(ctx, n, http.MethodPost, "/api/v1/twag/live/plan", map[string]any{"doc": doc}, &r); err != nil {
				rn.Error, out.Valid = err.Error(), false
				out.Nodes = append(out.Nodes, rn)
				continue
			}
			rn.Valid, rn.Diff, rn.Changed = r.Valid, r.Diff, strings.TrimSpace(r.Diff) != ""
			rn.SecretsChanged = strings.Contains(r.Diff, "secret")
			if r.Error != "" {
				rn.Errors = []string{r.Error}
			}
			rn.RestartRequired = orEmpty(r.RestartRequired)
			out.Valid = out.Valid && r.Valid
			out.Changed = out.Changed || rn.Changed
			if r.Valid && r.PlanID != "" {
				plan.nodes[n] = agwPlannedNode{doc: doc, planID: r.PlanID, restart: len(r.RestartRequired) > 0}
			}
			out.Nodes = append(out.Nodes, rn)
			continue
		}
		raw, err := s.agwRawConfig(ctx, n)
		if err != nil {
			rn.Error, out.Valid = err.Error(), false
			out.Nodes = append(out.Nodes, rn)
			continue
		}
		_, have, _, err := parseAgwLive(raw.YAML)
		if err != nil {
			return nil, err
		}
		if err := checkAgwLive(in, have); err != nil {
			return nil, &InputError{err.Error()}
		}
		text, err := patchAgwLive(raw.YAML, in, have)
		if err != nil {
			return nil, err
		}
		var r struct {
			Valid           bool     `json:"valid"`
			Errors          []string `json:"errors"`
			Diff            string   `json:"diff"`
			Changed         bool     `json:"changed"`
			SecretsChanged  bool     `json:"secrets_changed"`
			RestartRequired []string `json:"restart_required"`
			PlanID          string   `json:"plan_id"`
		}
		if err := s.AgwCall(ctx, n, http.MethodPost, "/api/v1/twag/config/review", map[string]any{"yaml": text}, &r); err != nil {
			rn.Error, out.Valid = err.Error(), false
			out.Nodes = append(out.Nodes, rn)
			continue
		}
		rn.Valid, rn.Diff, rn.Changed, rn.SecretsChanged = r.Valid, r.Diff, r.Changed, r.SecretsChanged
		rn.Errors, rn.RestartRequired = orEmpty(r.Errors), orEmpty(r.RestartRequired)
		out.Valid = out.Valid && r.Valid
		out.Changed = out.Changed || r.Changed
		if r.Valid && r.PlanID != "" {
			plan.nodes[n] = agwPlannedNode{yaml: text, planID: r.PlanID, restart: len(r.RestartRequired) > 0}
		}
		out.Nodes = append(out.Nodes, rn)
	}
	if out.Valid {
		out.ReviewID = agwPending.put(plan)
	}
	return out, nil
}

// AgwApplyNode is one node's apply result.
type AgwApplyNode struct {
	Node         string `json:"node"`
	Applied      bool   `json:"applied"`
	RestartJobID string `json:"restart_job_id,omitempty"`
	Error        string `json:"error,omitempty"`
}

// AgwApplyConfig applies a review: the standby node first, then the serving one. A node whose file changed since the
// review refuses (409 config.not_reviewed): review again.
func (s agwConf) apply(ctx context.Context, reviewID string, restart bool) ([]AgwApplyNode, error) {
	p, ok := agwPending.take(reviewID)
	if !ok {
		return nil, &InputError{"this review is unknown or older than 30 minutes: review the change again"}
	}
	serving, _ := s.agwServing()
	order := make([]string, 0, len(p.nodes))
	for n := range p.nodes {
		order = append(order, n)
	}
	sort.Slice(order, func(i, j int) bool {
		if (order[i] == serving) != (order[j] == serving) {
			return order[j] == serving
		}
		return order[i] < order[j]
	})
	out := []AgwApplyNode{}
	for _, n := range order {
		pn := p.nodes[n]
		an := AgwApplyNode{Node: n}
		var r struct {
			RestartJobID string `json:"restart_job_id"`
		}
		path, body := "/api/v1/twag/config", map[string]any{"yaml": pn.yaml, "plan_id": pn.planID, "restart": restart}
		if pn.doc != nil {
			path, body = "/api/v1/twag/live", map[string]any{"doc": pn.doc, "plan_id": pn.planID, "restart": restart}
		}
		if err := s.AgwCall(ctx, n, http.MethodPut, path, body, &r); err != nil {
			an.Error = err.Error()
			out = append(out, an)
			// stop at the first refusal: the next node keeps its file, the review tells what differs
			return out, nil
		}
		an.Applied, an.RestartJobID = true, r.RestartJobID
		out = append(out, an)
	}
	return out, nil
}

// nonNil is a list never null in JSON.
func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
