package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/hajoin"
	"github.com/Easy5GCore/EasyManager/internal/hapair"
)

type fakeCtl struct {
	role      hactl.Role
	status    ha.Status
	fresh     bool
	accepted  bool
	reason    string
	switched  int
	maintOn   *bool
	switchErr error
	reseeded  int
}

func (f *fakeCtl) Reseed(context.Context) (hactl.SwitchoverResult, error) {
	f.reseeded++
	return hactl.SwitchoverResult{Accepted: f.accepted, Reason: f.reason}, f.switchErr
}

func (f *fakeCtl) Role() hactl.Role                     { return f.role }
func (f *fakeCtl) ReadStatus() (ha.Status, bool, error) { return f.status, f.fresh, nil }
func (f *fakeCtl) Switchover(context.Context) (hactl.SwitchoverResult, error) {
	f.switched++
	return hactl.SwitchoverResult{Accepted: f.accepted, Reason: f.reason}, f.switchErr
}
func (f *fakeCtl) Maintenance(_ context.Context, on bool) (ha.Status, error) {
	f.maintOn = &on
	return f.status, nil
}

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

// pairedNode writes a node.yaml (node a of a pair) under dir.
func pairedNode(t *testing.T, dir string) string {
	t.Helper()
	_, pubA, _ := hapair.NewWireGuardKey()
	_, pubB, _ := hapair.NewWireGuardKey()
	a := hapair.Identity{ID: "a", Hostname: "manager-a", Management: addr("192.0.2.20"), Transit: addr("198.51.100.2"), Loopback: addr("203.0.113.31"), Link: addr("169.254.59.1"), WireGuardKey: pubA}
	b := hapair.Identity{ID: "b", Hostname: "manager-b", Management: addr("192.0.2.21"), Transit: addr("198.51.100.3"), Loopback: addr("203.0.113.32"), Link: addr("169.254.59.2"), WireGuardKey: pubB}
	n := hapair.Node(a, b)
	n.UpstreamRID = addr("198.51.100.1")
	raw, err := yaml.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "node.yaml")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func haServer(t *testing.T, ctl *fakeCtl, nodePath string) (*Server, *HA) {
	t.Helper()
	dir := t.TempDir()
	h := &HA{Control: ctl, Exchange: hapair.Exchange{Dir: filepath.Join(dir, "ha")}, NodePath: nodePath, Hostname: "manager-a",
		Offer: &hajoin.Offer{Dir: filepath.Join(dir, "ha"), Fingerprint: func() (string, error) { return "AA:BB", nil }, NewKey: hapair.NewWireGuardKey}}
	cfg := appconfig.Defaults()
	cfg.StateDir = dir
	s := NewServer(Deps{Config: cfg, HA: h, Log: slog.New(slog.DiscardHandler)})
	return s, h
}

// as serves a request signed in with the given permissions (an API token).
func as(h http.Handler, perms []auth.Permission, method, path string, body any) *httptest.ResponseRecorder {
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	if perms != nil {
		p := &auth.Principal{Username: "alice", Via: "token", Permissions: map[auth.Permission]bool{}}
		for _, x := range perms {
			p.Permissions[x] = true
		}
		req = req.WithContext(context.WithValue(req.Context(), principalKey, p))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// A single node answers role single and the suggestions for adding a node.
func TestHAStatusSingleNode(t *testing.T) {
	s, _ := haServer(t, &fakeCtl{}, filepath.Join(t.TempDir(), "node.yaml"))
	h := s.Handler()
	if rec := as(h, nil, "GET", "/api/v1/ha/status", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	rec := as(h, []auth.Permission{auth.PermSystemRead}, "GET", "/api/v1/ha/status", nil)
	var v HAStatusView
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if v.Paired || v.Role != "single" || v.Defaults == nil || v.Defaults.Link != "169.254.59.1" || v.Defaults.PeerLink != "169.254.59.2" || len(v.Nodes) != 0 {
		t.Fatalf("%+v", v)
	}
	var role HARole
	rec = as(h, nil, "GET", "/api/v1/ha/role", nil)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &role) != nil || role.Role != "single" || role.Paired {
		t.Fatalf("role %d %s", rec.Code, rec.Body)
	}
}

// A pair shows both nodes, the floating address and the routing view.
func TestHAStatusPair(t *testing.T) {
	ctl := &fakeCtl{fresh: true, status: ha.Status{Node: "a", Role: ha.RoleActive, Term: 4, Eligible: false,
		Peer:    ha.PeerView{Role: ha.RoleStandby},
		Routing: ha.RoutingStatus{Attached: true, Upstream: "198.51.100.1", Floating: []string{"203.0.113.30"}}},
		role: hactl.Role{Paired: true, Node: "a", Role: "active", Term: 4, PeerManagement: "192.0.2.21"}}
	s, _ := haServer(t, ctl, pairedNode(t, t.TempDir()))
	rec := as(s.Handler(), []auth.Permission{auth.PermSystemRead}, "GET", "/api/v1/ha/status", nil)
	var v HAStatusView
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !v.Paired || v.Role != "active" || v.Term != 4 || v.Service != "203.0.113.30" || !v.Attached || len(v.Nodes) != 2 ||
		v.Nodes[0].ID != "a" || !v.Nodes[0].Self || v.Nodes[0].Role != "active" || v.Nodes[1].Role != "standby" ||
		v.Nodes[0].Transit != "198.51.100.2" || v.Nodes[1].Loopback != "203.0.113.32" || v.Defaults != nil {
		t.Fatalf("%+v", v)
	}
}

// A switchover needs cluster.control, asks the controller, is audited and a
// refusal is a 409 with the controller's reason.
func TestHASwitchover(t *testing.T) {
	ctl := &fakeCtl{accepted: true, reason: "handing over to node b"}
	s, _ := haServer(t, ctl, pairedNode(t, t.TempDir()))
	var audited []string
	s.onAudit = func(e audit.Entry) { audited = append(audited, e.Action+":"+string(e.Result)) }
	h := s.Handler()
	if rec := as(h, []auth.Permission{auth.PermSystemRead}, "POST", "/api/v1/ha/switchover", nil); rec.Code != http.StatusForbidden || ctl.switched != 0 {
		t.Fatalf("without cluster.control: %d", rec.Code)
	}
	rec := as(h, []auth.Permission{auth.PermClusterControl}, "POST", "/api/v1/ha/switchover", nil)
	if rec.Code != 200 || ctl.switched != 1 || !strings.Contains(rec.Body.String(), "handing over") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	ctl.accepted, ctl.reason = false, "the standby is not caught up"
	rec = as(h, []auth.Permission{auth.PermClusterControl}, "POST", "/api/v1/ha/switchover", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "not caught up") {
		t.Fatalf("refused: %d %s", rec.Code, rec.Body)
	}
	if len(audited) != 2 || audited[0] != "ha.switchover:success" || audited[1] != "ha.switchover:failure" {
		t.Fatalf("audit %v", audited)
	}
	// A single node has nothing to switch.
	s2, _ := haServer(t, &fakeCtl{accepted: true}, filepath.Join(t.TempDir(), "none.yaml"))
	if rec := as(s2.Handler(), []auth.Permission{auth.PermClusterControl}, "POST", "/api/v1/ha/switchover", nil); rec.Code != http.StatusConflict {
		t.Fatalf("single node: %d", rec.Code)
	}
}

// Adding a node queues one request for the helper, validates the form, refuses
// a second while one waits and a node that is paired already.
func TestHAPairRequest(t *testing.T) {
	s, h := haServer(t, &fakeCtl{}, filepath.Join(t.TempDir(), "none.yaml"))
	hh := s.Handler()
	form := hapair.PairRequest{PeerAddress: "192.0.2.21", Code: "AAAAA-BBBBB-CCCCC-DDDDD", OwnManagement: "192.0.2.20", OwnTransit: "198.51.100.2", OwnLoopback: "203.0.113.31",
		PeerTransit: "198.51.100.3", PeerLoopback: "203.0.113.32", Upstream: "198.51.100.1"}
	if rec := as(hh, []auth.Permission{auth.PermSystemRead}, "POST", "/api/v1/ha/pair", form); rec.Code != http.StatusForbidden {
		t.Fatalf("read only: %d", rec.Code)
	}
	bad := form
	bad.PeerTransit = "not-an-address"
	if rec := as(hh, []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/pair", bad); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad form: %d %s", rec.Code, rec.Body)
	}
	rec := as(hh, []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/pair", form)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rq, err := h.Exchange.Take()
	if err != nil || rq == nil || rq.Action != hapair.ActionPair || rq.By != "alice" || rq.Pair.OwnLink != "169.254.59.1" || rq.Pair.PeerLink != "169.254.59.2" {
		t.Fatalf("request %+v %v", rq, err)
	}
	// The code is in the request for the helper (0600), never in the audit details.
	if rec := as(hh, []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/pair", form); rec.Code != http.StatusAccepted {
		t.Fatalf("second after take: %d", rec.Code)
	}
	if rec := as(hh, []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/pair", form); rec.Code != http.StatusConflict {
		t.Fatalf("while one waits: %d", rec.Code)
	}
	s2, _ := haServer(t, &fakeCtl{}, pairedNode(t, t.TempDir()))
	if rec := as(s2.Handler(), []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/pair", form); rec.Code != http.StatusConflict {
		t.Fatalf("paired: %d", rec.Code)
	}
}

// The join code works end to end through the public operations: hello proves
// the code, accept opens the sealed bundle into a join request for the helper
// (with the node's own pair-link key), progress is signed.
func TestHAJoinEndToEnd(t *testing.T) {
	s, h := haServer(t, &fakeCtl{}, filepath.Join(t.TempDir(), "none.yaml"))
	srv := httptest.NewTLSServer(s.Handler())
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	var fp []string
	for _, b := range sum {
		fp = append(fp, strings.ToUpper(hex.EncodeToString([]byte{b})))
	}
	h.Offer.Fingerprint = func() (string, error) { return strings.Join(fp, ":"), nil }
	rec := as(s.Handler(), []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/join/code", nil)
	var code HAJoinCode
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &code) != nil || code.Code == "" || code.Fingerprint != strings.Join(fp, ":") || code.PublicKey == "" {
		t.Fatalf("code %d %s", rec.Code, rec.Body)
	}
	if info := h.Offer.Info(); !info.Active {
		t.Fatalf("info %+v", info)
	}
	// The record never holds the code.
	if b, _ := os.ReadFile(filepath.Join(h.Exchange.Dir, hajoin.RecordFile)); bytes.Contains(b, []byte(code.Code)) {
		t.Fatal("the join code is stored")
	}

	wrong := &hajoin.Client{Base: srv.URL, Code: "AAAAA-BBBBB-CCCCC-DDDDD"}
	if _, err := wrong.Hello(t.Context()); err == nil {
		t.Fatal("a wrong code must not verify")
	}
	_, pubA, _ := hapair.NewWireGuardKey()
	bundle := hajoin.Bundle{Created: time.Now(), PairKey: strings.Repeat("ab", 32), KEK: strings.Repeat("cd", 32), ReplPassword: "r", AdminPassword: "p",
		A:           hajoin.Identity{ID: "a", Hostname: "manager-a", Management: "192.0.2.20", Transit: "198.51.100.2", Loopback: "203.0.113.31", Link: "169.254.59.1", WireGuardKey: pubA},
		B:           hajoin.Identity{ID: "b", Hostname: "manager-b", Management: "192.0.2.21", Transit: "198.51.100.3", Loopback: "203.0.113.32", Link: "169.254.59.2", WireGuardKey: code.PublicKey},
		UpstreamRID: "198.51.100.1", WebPort: 8443,
		Network: appconfig.Network{Mode: appconfig.NetworkL3, Transit: appconfig.NetworkTransit{Interface: "ens19", Address: "198.51.100.3/24", Gateway: "198.51.100.1"},
			ServiceAddress: "203.0.113.30/32", ServiceNetworks: []string{"203.0.113.0/24"}, Loopback: "203.0.113.32/32"}}
	good := &hajoin.Client{Base: srv.URL, Code: code.Code}
	if _, err := good.HelloAccept(t.Context(), bundle); err != nil {
		t.Fatal(err)
	}
	rq, err := h.Exchange.Take()
	if err != nil || rq == nil || rq.Action != hapair.ActionJoin || rq.Join.Bundle.PairKey != bundle.PairKey || rq.Join.WireGuardPrivate == "" {
		t.Fatalf("join request %+v %v", rq, err)
	}
	if pub, _ := hapair.WireGuardPublic(rq.Join.WireGuardPrivate); pub != code.PublicKey {
		t.Fatal("the join request's key is not the one the code vouched for")
	}
	// The code works once.
	if _, err := (&hajoin.Client{Base: srv.URL, Code: code.Code}).HelloAccept(t.Context(), bundle); err == nil {
		t.Fatal("a used code must not work again")
	}
	// Progress is signed and available after the code was used.
	hapair.FileSink{Path: h.Exchange.ProgressPath()}.Put(hapair.Progress{ID: "x", Kind: "join", State: hapair.StateRunning, Steps: []hapair.StepState{{Name: "Database", State: hapair.StateRunning}}})
	var got hapair.Progress
	if err := good.Progress(t.Context(), &got); err != nil || got.State != hapair.StateRunning || got.Steps[0].Name != "Database" {
		t.Fatalf("progress %+v %v", got, err)
	}
}

// A paired node cannot make a join code; an unpaired one can revoke its own.
func TestHAJoinCodeRules(t *testing.T) {
	s, h := haServer(t, &fakeCtl{}, pairedNode(t, t.TempDir()))
	if rec := as(s.Handler(), []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/join/code", nil); rec.Code != http.StatusConflict {
		t.Fatalf("paired: %d", rec.Code)
	}
	s2, h2 := haServer(t, &fakeCtl{}, filepath.Join(t.TempDir(), "none.yaml"))
	_ = h
	if rec := as(s2.Handler(), []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/join/code", nil); rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	if rec := as(s2.Handler(), []auth.Permission{auth.PermSystemWrite}, "DELETE", "/api/v1/ha/join/code", nil); rec.Code != http.StatusNoContent || h2.Offer.Info().Active {
		t.Fatalf("revoke %d", rec.Code)
	}
}

// The standby answers 503 ha.standby for the API and the console, and serves
// healthz, role, status, endpoint and the UI.
func TestStandbyHandler(t *testing.T) {
	ctl := &fakeCtl{fresh: true, status: ha.Status{Node: "b", Role: ha.RoleStandby, Peer: ha.PeerView{Role: ha.RoleActive}},
		role: hactl.Role{Paired: true, Node: "b", Role: "standby", PeerManagement: "192.0.2.20"}}
	s, _ := haServer(t, ctl, pairedNode(t, t.TempDir()))
	h := s.StandbyHandler()
	for _, p := range []string{"/api/v1/users", "/api/v1/cluster", "/api/v1/auth/login", "/api/v1/ha/switchover", "/p/core/x"} {
		for _, m := range []string{"GET", "POST"} {
			rec := as(h, []auth.Permission{auth.PermSystemWrite}, m, p, nil)
			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "ha.standby") || !strings.Contains(rec.Body.String(), "192.0.2.20") {
				t.Errorf("%s %s: %d %s", m, p, rec.Code, rec.Body)
			}
		}
	}
	for _, p := range []string{"/healthz", "/api/v1/ha/role", "/api/v1/ha/status", "/api/v1/ha/endpoint"} {
		if rec := as(h, nil, "GET", p, nil); rec.Code != 200 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	rec := as(h, nil, "GET", "/api/v1/ha/role", nil)
	var r HARole
	if json.Unmarshal(rec.Body.Bytes(), &r) != nil || r.Role != "standby" || r.PeerManagement != "192.0.2.20" {
		t.Fatalf("role %s", rec.Body)
	}
	// The status has no secrets: no join code, no key, no password.
	rec = as(h, nil, "GET", "/api/v1/ha/status", nil)
	for _, bad := range []string{"password", "pair_key", "wireguard_private"} {
		if strings.Contains(strings.ToLower(rec.Body.String()), bad) {
			t.Errorf("status shows %q", bad)
		}
	}
}
