package fleet

// The Passpoint (Hotspot 2.0) profile of the Wi-Fi gateway: what the access points advertise and what phones install.
// EasyManager keeps the profile (the operator's choices: SSID, domains, realms, roaming consortium, venue) and adds the
// gateway's own facts it reads from the nodes (the RADIUS address and ports, the PLMN, RadSec, the access modes, the
// access point groups and SSID policies). The Passpoint page turns both into the UniFi fields, the Cisco 9800 and
// hostapd snippets, the iOS profile and the Android file. The RADIUS secret is never in the view: it is revealed on
// request (audited), and phones never need it.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-yaml"
)

// PasspointPLMN is an extra home PLMN.
type PasspointPLMN struct {
	MCC string `json:"mcc" pattern:"^[0-9]{3}$"`
	MNC string `json:"mnc" pattern:"^[0-9]{2,3}$"`
}

// PasspointProfile is what the operator chooses.
type PasspointProfile struct {
	SSID              string          `json:"ssid" maxLength:"32" doc:"The SSID the access points broadcast for Passpoint"`
	OperatorName      string          `json:"operator_name" maxLength:"64" doc:"The operator's friendly name (ANQP)"`
	Domains           []string        `json:"domains" nullable:"false" maxItems:"16" doc:"Home domains (ANQP domain name list); the phone treats them as home"`
	ExtraRealms       []string        `json:"extra_realms" nullable:"false" maxItems:"16" doc:"NAI realms besides the 3GPP realm of the PLMN"`
	EAPAKA            bool            `json:"eap_aka" doc:"Advertise EAP-AKA (type 23)"`
	EAPAKAPrime       bool            `json:"eap_aka_prime" doc:"Advertise EAP-AKA' (type 50)"`
	RoamingOIs        []string        `json:"roaming_ois" nullable:"false" maxItems:"8" doc:"Roaming consortium OIs (3 or 5 bytes in hex)"`
	ExtraPLMNs        []PasspointPLMN `json:"extra_plmns" nullable:"false" maxItems:"8" doc:"Other home PLMNs (ANQP 3GPP cellular network)"`
	VenueGroup        int             `json:"venue_group" minimum:"0" maximum:"15"`
	VenueType         int             `json:"venue_type" minimum:"0" maximum:"255"`
	VenueName         string          `json:"venue_name" maxLength:"252"`
	VenueLang         string          `json:"venue_lang" maxLength:"3"`
	AccessNetworkType int             `json:"access_network_type" minimum:"0" maximum:"15"`
	Internet          bool            `json:"internet"`
	IPv4Type          int             `json:"ipv4_type" minimum:"0" maximum:"7"`
	IPv6Type          int             `json:"ipv6_type" minimum:"0" maximum:"2"`
	HESSID            string          `json:"hessid" maxLength:"17"`
	ANQPDomainID      int             `json:"anqp_domain_id" minimum:"0" maximum:"65535"`
	WANDownKbps       int             `json:"wan_dl_kbps" minimum:"0"`
	WANUpKbps         int             `json:"wan_ul_kbps" minimum:"0"`
	IOSMCCMNCPadding  string          `json:"ios_mccmnc_padding" enum:"mnc3,mnc2_trailing0"`
	IOSEAPTypes       []int           `json:"ios_eap_types" nullable:"false" maxItems:"4"`
	AndroidEAPType    int             `json:"android_eap_type" enum:"23,50"`
}

// PasspointTunnel is the tunnel side the snippets need.
type PasspointTunnel struct {
	Enabled   bool   `json:"enabled"`
	LocalIP   string `json:"local_ip"`
	GREKey    int    `json:"gre_key"`
	MTU       int    `json:"mtu"`
	InnerVLAN int    `json:"inner_vlan"`
}

// PasspointRadSec is RadSec as the snippets need it.
type PasspointRadSec struct {
	Enabled bool   `json:"enabled"`
	Address string `json:"address"`
	Port    int    `json:"port"`
}

// PasspointContext is what EasyManager reads from the gateway.
type PasspointContext struct {
	RadiusAddress     string              `json:"radius_address"`
	AuthPort          int                 `json:"auth_port"`
	AcctPort          int                 `json:"acct_port"`
	CoAPort           int                 `json:"coa_port"`
	MCC               string              `json:"mcc"`
	MNC               string              `json:"mnc"`
	RadSec            PasspointRadSec     `json:"radsec"`
	DefaultAccessMode string              `json:"default_access_mode"`
	AccessVLAN        int                 `json:"access_vlan"`
	Tunnel            PasspointTunnel     `json:"tunnel"`
	Clients           []PasspointClient   `json:"clients"`
	SSIDs             []PasspointSSIDMode `json:"ssids"`
	Error             string              `json:"error,omitempty" doc:"The gateway could not be read: the generators use what the profile says"`
}

// PasspointClient is an access point group without its secret.
type PasspointClient struct {
	Name       string `json:"name"`
	Source     string `json:"source"`
	AccessMode string `json:"access_mode"`
}

// PasspointSSIDMode is an SSID policy's access side.
type PasspointSSIDMode struct {
	SSID       string `json:"ssid"`
	AccessMode string `json:"access_mode"`
	VLANID     int    `json:"vlan_id"`
}

// PasspointView is GET /agw/passpoint.
type PasspointView struct {
	Profile PasspointProfile `json:"profile"`
	Context PasspointContext `json:"context"`
	SavedAt *time.Time       `json:"saved_at,omitempty"`
	Nodes   []PasspointNode  `json:"nodes,omitempty" required:"false" doc:"After a save: each gateway node's copy of the Passpoint data (the gateway does not enforce it; it serves it to tools that read it from the node)"`
}

// PasspointNode is one node's copy of the profile's Passpoint section (PUT /api/v1/twag/passpoint).
type PasspointNode struct {
	Node   string `json:"node"`
	Synced bool   `json:"synced"`
	Note   string `json:"note,omitempty" required:"false" doc:"Why it was not written (an older node without the Passpoint data API, or its refusal)"`
}

const passpointSetting = "agw.passpoint.profile"

// DefaultPasspoint is a new profile.
func DefaultPasspoint() PasspointProfile {
	return PasspointProfile{SSID: "EasyWiFi", OperatorName: "EasyCore", Domains: []string{}, ExtraRealms: []string{}, EAPAKA: true, EAPAKAPrime: true,
		RoamingOIs: []string{}, ExtraPLMNs: []PasspointPLMN{}, VenueGroup: 2, VenueType: 8, VenueLang: "eng", AccessNetworkType: 2, Internet: true,
		IPv4Type: 3, IPv6Type: 0, IOSMCCMNCPadding: "mnc3", IOSEAPTypes: []int{23}, AndroidEAPType: 23}
}

var (
	reHexOI   = regexp.MustCompile(`^([0-9A-Fa-f]{6}|[0-9A-Fa-f]{10})$`)
	reHESSID  = regexp.MustCompile(`^([0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}$`)
	reDomain  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,62}\.)*[A-Za-z0-9-]{1,63}$`)
	reDigits3 = regexp.MustCompile(`^[0-9]{3}$`)
	reDigits2 = regexp.MustCompile(`^[0-9]{2,3}$`)
)

// CheckPasspoint refuses a profile the generators cannot use.
func CheckPasspoint(p *PasspointProfile) error {
	if strings.TrimSpace(p.SSID) == "" || len(p.SSID) > 32 {
		return errors.New("the SSID is 1 to 32 characters")
	}
	if !p.EAPAKA && !p.EAPAKAPrime {
		return errors.New("advertise EAP-AKA, EAP-AKA' or both")
	}
	for _, d := range append(append([]string{}, p.Domains...), p.ExtraRealms...) {
		if !reDomain.MatchString(d) {
			return fmt.Errorf("%q is not a domain name", d)
		}
	}
	for _, o := range p.RoamingOIs {
		if !reHexOI.MatchString(o) {
			return fmt.Errorf("the roaming consortium OI %q is 6 or 10 hex digits", o)
		}
	}
	for _, x := range p.ExtraPLMNs {
		if !reDigits3.MatchString(x.MCC) || !reDigits2.MatchString(x.MNC) {
			return fmt.Errorf("the PLMN %s-%s is a 3-digit MCC and a 2 or 3-digit MNC", x.MCC, x.MNC)
		}
	}
	if p.HESSID != "" && !reHESSID.MatchString(p.HESSID) {
		return errors.New("the HESSID is a MAC address (aa:bb:cc:dd:ee:ff)")
	}
	if p.IOSMCCMNCPadding == "" {
		p.IOSMCCMNCPadding = "mnc3"
	}
	if p.AndroidEAPType != 23 && p.AndroidEAPType != 50 {
		p.AndroidEAPType = 23
	}
	for _, t := range p.IOSEAPTypes {
		if t != 18 && t != 23 {
			return errors.New("iOS takes EAP types 18 (SIM) and 23 (AKA) only")
		}
	}
	for _, l := range []*[]string{&p.Domains, &p.ExtraRealms, &p.RoamingOIs} {
		if *l == nil {
			*l = []string{}
		}
	}
	if p.ExtraPLMNs == nil {
		p.ExtraPLMNs = []PasspointPLMN{}
	}
	if p.IOSEAPTypes == nil {
		p.IOSEAPTypes = []int{}
	}
	return nil
}

func (s *Service) loadPasspoint(ctx context.Context) (PasspointProfile, *time.Time, error) {
	p := DefaultPasspoint()
	if s.o.DB == nil {
		return p, nil, nil
	}
	var raw string
	err := s.o.DB.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, passpointSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil, nil
	}
	if err != nil {
		return p, nil, err
	}
	var st struct {
		Profile PasspointProfile `json:"profile"`
		SavedAt time.Time        `json:"saved_at"`
	}
	st.Profile = p
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return p, nil, err
	}
	_ = CheckPasspoint(&st.Profile)
	t := st.SavedAt.UTC()
	return st.Profile, &t, nil
}

// SavePasspoint stores the profile.
func (s *Service) SavePasspoint(ctx context.Context, p PasspointProfile) (*PasspointView, error) {
	if err := CheckPasspoint(&p); err != nil {
		return nil, &InputError{err.Error()}
	}
	if s.o.DB == nil {
		return nil, errors.New("no database")
	}
	b, _ := json.Marshal(map[string]any{"profile": p, "saved_at": s.o.Now().UTC()})
	if _, err := s.o.DB.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, passpointSetting, string(b)); err != nil {
		return nil, err
	}
	v, err := s.Passpoint(ctx)
	if err != nil {
		return nil, err
	}
	// The nodes keep a copy (their Passpoint data API): best effort, EasyManager's copy is the one the generators use.
	sec := passpointSection(p, v.Context.MCC, v.Context.MNC)
	for _, n := range s.AgwOwnedNodes() {
		pn := PasspointNode{Node: n}
		if err := s.AgwCall(ctx, n, http.MethodPut, "/api/v1/twag/passpoint", sec, nil); err != nil {
			if agwStatusIs(err, http.StatusNotFound) || agwStatusIs(err, http.StatusMethodNotAllowed) {
				pn.Note = "This node's kit has no Passpoint data API yet: upgrade it to keep a copy there."
			} else {
				pn.Note = err.Error()
			}
		} else {
			pn.Synced = true
		}
		v.Nodes = append(v.Nodes, pn)
	}
	return v, nil
}

// passpointSection is the profile in the gateway's passpoint section: operator name, domains, HESSID, roaming
// consortium, venue, and the NAI realms when the profile adds realms (the node derives the 3GPP realm otherwise).
func passpointSection(p PasspointProfile, mcc, mnc string) map[string]any {
	lang := p.VenueLang
	if lang == "" {
		lang = "eng"
	}
	names := []map[string]string{}
	if p.OperatorName != "" {
		names = append(names, map[string]string{"lang": lang, "text": p.OperatorName})
	}
	venueNames := []map[string]string{}
	if p.VenueName != "" {
		venueNames = append(venueNames, map[string]string{"lang": lang, "text": p.VenueName})
	}
	methods := []int{}
	if p.EAPAKA {
		methods = append(methods, 23)
	}
	if p.EAPAKAPrime {
		methods = append(methods, 50)
	}
	realms := []map[string]any{}
	if len(p.ExtraRealms) > 0 && mcc != "" && mnc != "" {
		m3 := mnc
		if len(m3) == 2 {
			m3 = "0" + m3
		}
		realms = append(realms, map[string]any{"realm": "wlan.mnc" + m3 + ".mcc" + mcc + ".3gppnetwork.org", "eap_methods": methods})
		for _, r := range p.ExtraRealms {
			realms = append(realms, map[string]any{"realm": r, "eap_methods": methods})
		}
	}
	return map[string]any{
		"operator_friendly_names": names,
		"domains":                 nonNil(p.Domains),
		"hessid":                  p.HESSID,
		"roaming_consortium":      nonNil(p.RoamingOIs),
		"venue":                   map[string]any{"group": p.VenueGroup, "type": p.VenueType, "names": venueNames},
		"nai_realms":              realms,
	}
}

// Passpoint reads the profile and the gateway's facts.
func (s *Service) Passpoint(ctx context.Context) (*PasspointView, error) {
	p, at, err := s.loadPasspoint(ctx)
	if err != nil {
		return nil, err
	}
	v := &PasspointView{Profile: p, SavedAt: at, Context: PasspointContext{AuthPort: 1812, AcctPort: 1813, CoAPort: 3799, DefaultAccessMode: "auth_only",
		Clients: []PasspointClient{}, SSIDs: []PasspointSSIDMode{}, RadSec: PasspointRadSec{Port: 2083}}}
	node, err := s.agwServing()
	if err != nil {
		v.Context.Error = err.Error()
		return v, nil
	}
	var sv settingsView
	if err := s.AgwCall(ctx, node, http.MethodGet, "/api/v1/settings", nil, &sv); err != nil {
		v.Context.Error = err.Error()
		return v, nil
	}
	fillPasspointContext(&v.Context, sv.Values)
	if t, ok, err := (agwConf{s}).agwTyped(ctx, node); err == nil && ok {
		for _, c := range t.Doc.APGroups {
			v.Context.Clients = append(v.Context.Clients, PasspointClient{Name: c.Name, Source: c.Source, AccessMode: c.AccessMode})
		}
		for _, x := range t.Doc.SSIDs {
			v.Context.SSIDs = append(v.Context.SSIDs, PasspointSSIDMode{SSID: x.SSID, AccessMode: x.AccessMode, VLANID: x.VLANID})
		}
	} else if raw, err := s.agwRawConfig(ctx, node); err == nil {
		if live, _, _, err := parseAgwLive(raw.YAML); err == nil {
			for _, c := range live.Clients {
				v.Context.Clients = append(v.Context.Clients, PasspointClient{Name: c.Name, Source: c.Source, AccessMode: c.AccessMode})
			}
			for _, x := range live.SSIDs {
				v.Context.SSIDs = append(v.Context.SSIDs, PasspointSSIDMode{SSID: x.SSID, AccessMode: x.AccessMode, VLANID: x.VLANID})
			}
		}
	}
	return v, nil
}

// fillPasspointContext reads the site values the generators need.
func fillPasspointContext(c *PasspointContext, v map[string]string) {
	atoi := func(k string) int { n, _ := strconv.Atoi(v[k]); return n }
	c.RadiusAddress, c.MCC, c.MNC = v["TWAG_IP"], v["MCC"], v["MNC"]
	if m := v["ACCESS_MODE"]; m != "" {
		c.DefaultAccessMode = m
	}
	c.AccessVLAN = atoi("ACCESS_VLAN")
	c.RadSec.Enabled = v["RADSEC_ENABLED"] == "yes"
	c.RadSec.Address = c.RadiusAddress
	if l := v["RADSEC_LISTEN"]; l != "" {
		if h, p, err := net.SplitHostPort(l); err == nil {
			if h != "" && h != "0.0.0.0" {
				c.RadSec.Address = h
			}
			if n, err := strconv.Atoi(p); err == nil {
				c.RadSec.Port = n
			}
		}
	}
	c.Tunnel = PasspointTunnel{Enabled: v["TUNNEL_ENABLED"] == "yes", LocalIP: firstNonEmpty(v["TUNNEL_LOCAL_IP"], c.RadiusAddress), GREKey: atoi("TUNNEL_GRE_KEY"), MTU: atoi("TUNNEL_MTU"), InnerVLAN: atoi("TUNNEL_INNER_VLAN")}
}

// agwSecrets are the RADIUS secrets in the serving node's daemon file: the default one and each group's.
type agwSecrets struct {
	Radius struct {
		Secret  string `yaml:"secret"`
		Clients []struct {
			Name   string `yaml:"name"`
			Source string `yaml:"source"`
			Secret string `yaml:"secret"`
		} `yaml:"clients"`
	} `yaml:"radius"`
}

// PasspointSecret reveals a RADIUS secret: an access point group's (by name or source), else the gateway's default.
func (s *Service) PasspointSecret(ctx context.Context, client string) (string, error) {
	node, err := s.agwServing()
	if err != nil {
		return "", err
	}
	raw, err := s.agwRawConfig(ctx, node)
	if err != nil {
		return "", err
	}
	var sec agwSecrets
	if err := yaml.Unmarshal([]byte(raw.YAML), &sec); err != nil {
		return "", fmt.Errorf("the gateway's config file cannot be read: %w", err)
	}
	if client != "" {
		for _, c := range sec.Radius.Clients {
			if c.Name == client || c.Source == client {
				return c.Secret, nil
			}
		}
		return "", &InputError{"no access point group " + client}
	}
	return sec.Radius.Secret, nil
}

// ---- phone shares

// PasspointShare is a file a phone fetches once from a short-lived link.
type PasspointShare struct {
	Token     string    `json:"-"`
	Kind      string    `json:"kind"`
	ExpiresAt time.Time `json:"expires_at"`
	content   []byte
}

type passpointShares struct {
	mu sync.Mutex
	m  map[string]*PasspointShare
}

var shares passpointShares

// PasspointShareTTL is how long a share link works.
const PasspointShareTTL = 15 * time.Minute

// SharePasspoint keeps a generated profile for a phone to fetch (kind ios or android); it answers the token.
func SharePasspoint(kind, content string, now time.Time) (*PasspointShare, error) {
	if kind != "ios" && kind != "android" {
		return nil, &InputError{"kind is ios or android"}
	}
	if len(content) == 0 || len(content) > 256<<10 {
		return nil, &InputError{"the profile is 1 byte to 256 KiB"}
	}
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	sh := &PasspointShare{Token: hex.EncodeToString(b), Kind: kind, ExpiresAt: now.Add(PasspointShareTTL).UTC(), content: []byte(content)}
	shares.mu.Lock()
	defer shares.mu.Unlock()
	if shares.m == nil {
		shares.m = map[string]*PasspointShare{}
	}
	for k, v := range shares.m {
		if now.After(v.ExpiresAt) {
			delete(shares.m, k)
		}
	}
	if len(shares.m) >= 64 {
		return nil, &InputError{"too many share links are open: wait for them to expire"}
	}
	shares.m[sh.Token] = sh
	return sh, nil
}

// PasspointShared answers a shared file (content type and body); false when the token is unknown or expired.
func PasspointShared(token string, now time.Time) (contentType, filename string, body []byte, ok bool) {
	shares.mu.Lock()
	defer shares.mu.Unlock()
	sh := shares.m[token]
	if sh == nil || now.After(sh.ExpiresAt) {
		return "", "", nil, false
	}
	if sh.Kind == "ios" {
		return "application/x-apple-aspen-config", "passpoint.mobileconfig", sh.content, true
	}
	return "application/x-wifi-config", "passpoint.config", sh.content, true
}
