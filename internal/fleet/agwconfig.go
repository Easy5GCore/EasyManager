package fleet

// The gateway daemon's live settings (the keys its own config API owns: logging.level, radius.clients, ssids,
// access.dhcp.pcscf_option_120) as a typed model. The pages edit the model; EasyManager writes it into each node's
// own config file (its comments and every other key kept), has each node review the result (POST
// /api/v1/twag/config/review: validation, a diff with the secrets masked, what needs a restart), and applies the
// reviewed text with the node's plan id (PUT /api/v1/twag/config), the standby first. A secret never reaches the
// browser: the model says whether one is set, an empty secret in an edit keeps the one the node has.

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
		if c.Secret == "" && have[c.Source] == "" {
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
	return nil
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

func (s *Service) agwRawConfig(ctx context.Context, node string) (*agwRawConfig, error) {
	var c agwRawConfig
	if err := s.AgwCall(ctx, node, http.MethodGet, "/api/v1/twag/config?redact=0", nil, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// agwServing is the node the pages read from: the active one, else the first held.
func (s *Service) agwServing() (string, error) {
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
func (s *Service) AgwConfig(ctx context.Context) (*AgwConfigView, error) {
	node, err := s.agwServing()
	if err != nil {
		return nil, err
	}
	raw, err := s.agwRawConfig(ctx, node)
	if err != nil {
		return nil, err
	}
	live, _, dm, err := parseAgwLive(raw.YAML)
	if err != nil {
		return nil, err
	}
	v := &AgwConfigView{AgwLive: live, Node: node, Hash: raw.Hash, DefaultMode: dm, RestartRequired: orEmpty(raw.Restart), LivePrefixes: orEmpty(raw.Live), Nodes: []AgwConfigNode{}, Site: map[string]string{}}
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
			cn.Hash = raw.Hash
		} else if r, err := s.agwRawConfig(ctx, n); err != nil {
			cn.Error = err.Error()
		} else {
			cn.Hash = r.Hash
			if l, _, _, err := parseAgwLive(r.YAML); err != nil {
				cn.Error = err.Error()
			} else {
				cn.Differs = !sameLive(live, l)
			}
		}
		v.Nodes = append(v.Nodes, cn)
	}
	return v, nil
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
func (s *Service) AgwReviewConfig(ctx context.Context, in AgwLive) (*AgwReview, error) {
	owned := s.AgwOwnedNodes()
	if len(owned) == 0 {
		return nil, ErrAgwNodeNotOwned
	}
	out := &AgwReview{Valid: true, Nodes: []AgwReviewNode{}}
	plan := agwPlanned{at: time.Now(), nodes: map[string]agwPlannedNode{}}
	for _, n := range owned {
		rn := AgwReviewNode{Node: n, Errors: []string{}, RestartRequired: []string{}}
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
func (s *Service) AgwApplyConfig(ctx context.Context, reviewID string, restart bool) ([]AgwApplyNode, error) {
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
		if err := s.AgwCall(ctx, n, http.MethodPut, "/api/v1/twag/config", map[string]any{"yaml": pn.yaml, "plan_id": pn.planID, "restart": restart}, &r); err != nil {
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
