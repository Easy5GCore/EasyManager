package fleet

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/jobs"
	"github.com/Easy5GCore/EasyManager/internal/secrets"
	"github.com/Easy5GCore/EasyManager/internal/secretstore"
	"github.com/Easy5GCore/EasyManager/internal/testdb"
	"github.com/Easy5GCore/EasyManager/internal/ws"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

const testToken = "eo5g_testtoken_0123456789abcdef0123456789abcdef"

// fixture is a whole cluster as a core serves it: four pairs, eight nodes
// (RFC 5737 addresses, PLMN 001/01 names).
func fixture(coreRole string) cluster.Model {
	t0 := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	yes := true
	node := func(id, host, mgmt, transit, loop, role, ver string) cluster.Node {
		return cluster.Node{ID: id, Hostname: host, Management: mgmt, Transit: transit, Loopback: loop, Link: "",
			Role: role, Answering: &yes, Version: ver, LastHeard: &t0}
	}
	other := "standby"
	if coreRole == "standby" {
		other = "active"
	}
	return cluster.Model{SchemaID: cluster.Schema, At: t0, Reporter: "a", Pairs: []cluster.Pair{
		{Kind: "core", Product: "EasyOpen5GS", Name: "EASYOPEN5GS-00101", State: "ok", Paired: true, Active: "a", Source: "local",
			Nodes: []cluster.Node{node("a", "EASYOPEN5GS-00101", "192.0.2.10", "198.51.100.10", "203.0.113.30", coreRole, "v1.2.0"),
				node("b", "EASYOPEN5GS-00101-B", "192.0.2.11", "198.51.100.11", "203.0.113.31", other, "v1.2.0")}},
		{Kind: "ims", Product: "EasyIMS", Name: "EASYIMS-00101", State: "ok", Paired: true, Active: "a", Source: "link",
			Nodes: []cluster.Node{node("a", "EASYIMS-00101", "192.0.2.20", "198.51.100.20", "203.0.113.40", "active", "v0.9.1"),
				node("b", "EASYIMS-00101-B", "192.0.2.21", "198.51.100.21", "203.0.113.41", "standby", "v0.9.1")}},
		{Kind: "epdg", Product: "EasyCore-ePDG", Name: "EPDG-00101", State: "degraded", Paired: true, Active: "b", Source: "poll",
			Nodes: []cluster.Node{node("a", "EPDG-00101", "192.0.2.30", "198.51.100.30", "", "standby", ""),
				node("b", "EPDG-00101-B", "192.0.2.31", "198.51.100.31", "", "active", "")}},
		{Kind: "dns", Product: "EasyDNS", Name: "EASYDNS-00101", State: "ok", Paired: true, Active: "a", Source: "owner",
			Nodes: []cluster.Node{node("a", "EASYDNS-00101", "192.0.2.40", "198.51.100.40", "203.0.113.50", "active", "v0.3.0"),
				node("b", "EASYDNS-00101-B", "192.0.2.41", "198.51.100.41", "203.0.113.51", "standby", "v0.3.0")}},
	}}
}

// fakeCore serves GET /api/v1/ha/cluster over TLS and counts every request.
type fakeCore struct {
	srv      *httptest.Server
	mu       sync.Mutex
	model    cluster.Model
	status   int
	requests atomic.Int64
	methods  []string
	// standby: every call but the cluster view answers 503 ha.standby (as a
	// standby core does); letter is the node's own letter for its status.
	standby bool
	letter  string
	alerts  []CoreAlert
	// switchStatus/switchBody: the switchover's answer (0: accepted).
	switchStatus int
	switchBody   string
	bodies       []string
}

func newFakeCore(t *testing.T) *fakeCore { return newFakeCoreOn(t, nil) }

// newFakeCoreOn serves on ln (nil: a free port on 127.0.0.1).
func newFakeCoreOn(t *testing.T, ln net.Listener) *fakeCore {
	f := &fakeCore{model: fixture("active"), status: 200}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		f.mu.Lock()
		f.methods = append(f.methods, r.Method+" "+r.URL.Path)
		m, st, standby := f.model, f.status, f.standby
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"status":401,"detail":"invalid token"}`)
			return
		}
		if r.URL.Path != PathCluster && standby {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(503)
			_, _ = io.WriteString(w, `{"status":503,"code":"ha.standby","detail":"this node is the standby of a high-availability pair: use the active node"}`)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == PathStatus:
			f.mu.Lock()
			al, l := f.alerts, f.letter
			f.mu.Unlock()
			_ = json.NewEncoder(w).Encode(HAStatus{Node: l, Role: "active", Alerts: al})
			return
		case r.Method == http.MethodPost && r.URL.Path == PathSwitchover:
			b, _ := io.ReadAll(r.Body)
			f.mu.Lock()
			f.bodies = append(f.bodies, string(b))
			ss, sb := f.switchStatus, f.switchBody
			f.mu.Unlock()
			if ss != 0 {
				w.WriteHeader(ss)
				_, _ = io.WriteString(w, sb)
				return
			}
			_, _ = io.WriteString(w, `{"accepted":true,"reason":"started"}`)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != PathCluster {
			w.WriteHeader(404)
			return
		}
		if st != 200 {
			w.WriteHeader(st)
			return
		}
		_ = json.NewEncoder(w).Encode(m)
	})
	if ln == nil {
		f.srv = httptest.NewTLSServer(h)
	} else {
		f.srv = httptest.NewUnstartedServer(h)
		f.srv.Listener.Close()
		f.srv.Listener = ln
		f.srv.StartTLS()
	}
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCore) fingerprint() string { return Fingerprint(f.srv.Certificate().Raw) }

func (f *fakeCore) set(m cluster.Model, status int) {
	f.mu.Lock()
	f.model, f.status = m, status
	f.mu.Unlock()
}

// otherServer is a TLS server with its own certificate (httptest's servers
// all share one).
func otherServer(t *testing.T) *httptest.Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "other"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func newService(t *testing.T) (*Service, *sql.DB) {
	t.Helper()
	db := testdb.New(t)
	box, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	hub := ws.NewHub(log)
	s := New(Options{DB: db, Secrets: secretstore.New(db, box), Jobs: jobs.NewRunner(db, hub, log), Hub: hub, Log: log,
		Interval: time.Hour, Timeout: 5 * time.Second,
		Manager: func() Manager {
			return Manager{Hostname: "EASYMANAGER-00101", Management: "192.0.2.50", Version: "test"}
		}})
	return s, db
}

func TestFingerprintForms(t *testing.T) {
	want := "AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89"
	for _, in := range []string{want, strings.ToLower(want), strings.ReplaceAll(want, ":", ""), "sha256:" + strings.ReplaceAll(want, ":", " ")} {
		got, err := NormFingerprint(in)
		if err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	if _, err := NormFingerprint("AB:CD"); err == nil {
		t.Error("a short fingerprint is accepted")
	}
}

func TestCoreURLForms(t *testing.T) {
	for in, want := range map[string]string{
		"https://192.0.2.10:8443":         "https://192.0.2.10:8443",
		"https://192.0.2.10:8443/":        "https://192.0.2.10:8443",
		" https://core.example.net:8443 ": "https://core.example.net:8443",
		"https://[2001:db8::10]:8443":     "https://[2001:db8::10]:8443",
		"https://192.0.2.10:8443/api/v1":  "https://192.0.2.10:8443",
	} {
		if got, err := NormCoreURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"http://192.0.2.10:8443", "https://", "https://u:p@192.0.2.10", "https://192.0.2.10/core", "192.0.2.10:8443", "https://192.0.2.10?x=1"} {
		if _, err := NormCoreURL(bad); err == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
}

func TestProbeSendsNothing(t *testing.T) {
	f := newFakeCore(t)
	c, err := Probe(context.Background(), f.srv.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if c.Fingerprint != f.fingerprint() {
		t.Fatalf("fingerprint %s, want %s", c.Fingerprint, f.fingerprint())
	}
	if n := f.requests.Load(); n != 0 {
		t.Fatalf("the probe sent %d HTTP requests", n)
	}
}

func TestPinnedClientRefusesAnotherCertificate(t *testing.T) {
	f := newFakeCore(t)
	other := otherServer(t)
	core, err := NewCore(f.srv.URL, Fingerprint(other.Certificate().Raw), testToken, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.Cluster(context.Background()); !errors.Is(err, ErrFingerprint) {
		t.Fatalf("err %v, want ErrFingerprint", err)
	}
	if n := f.requests.Load(); n != 0 {
		t.Fatalf("%d requests reached a core with another certificate (the token went out)", n)
	}
	// The right pin, a wrong token: a clear 401.
	core, _ = NewCore(f.srv.URL, f.fingerprint(), "eo5g_wrong", 5*time.Second)
	var ce *CoreError
	if _, err := core.Cluster(context.Background()); !errors.As(err, &ce) || ce.Status != 401 || !strings.Contains(err.Error(), "refused the API token") {
		t.Fatalf("err %v", err)
	}
}

func TestCheckModel(t *testing.T) {
	m := fixture("active")
	m.SchemaID = "easycore.cluster/v2"
	if checkModel(&m) == nil {
		t.Error("another schema is accepted")
	}
	m = fixture("active")
	m.Pairs[1].Nodes[0].ID = "c"
	if checkModel(&m) == nil {
		t.Error("node c is accepted")
	}
	m = fixture("active")
	m.Pairs = m.Pairs[1:]
	if checkModel(&m) == nil {
		t.Error("a view without a core pair is accepted")
	}
}

func adopt(t *testing.T, s *Service, f *fakeCore) *AdoptResult {
	t.Helper()
	res, err := s.Adopt(context.Background(), AdoptRequest{CoreURL: f.srv.URL, Token: testToken, Fingerprint: f.fingerprint(), CreatedBy: 0})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestAdoptStoresTheClusterReadOnly(t *testing.T) {
	s, db := newService(t)
	f := newFakeCore(t)
	res := adopt(t, s, f)
	if res.Pairs != 4 || res.Nodes != 8 || res.JobID == 0 {
		t.Fatalf("result %+v", res)
	}
	v, err := s.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !v.Adopted || v.Cluster.Name != "EASYOPEN5GS-00101" || v.Cluster.Mode != ModeL3 || v.Cluster.OwnerState != OwnerAdopted ||
		v.Cluster.CoreFingerprint != f.fingerprint() || v.Cluster.AdoptedFrom != f.srv.URL {
		t.Fatalf("cluster %+v", v.Cluster)
	}
	if len(v.Pairs) != len(cluster.Kinds) {
		t.Fatalf("%d pairs", len(v.Pairs))
	}
	nodes := 0
	for i, p := range v.Pairs {
		if p.Kind == cluster.KindAGW && p.State == "absent" && len(p.Nodes) == 0 {
			continue // the fixture's core predates the Wi-Fi gateway
		}
		if p.Kind != cluster.Kinds[i] || len(p.Nodes) != 2 || p.Nodes[0].Letter != "a" || p.Nodes[1].Letter != "b" {
			t.Fatalf("pair %d: %+v", i, p)
		}
		nodes += len(p.Nodes)
	}
	if nodes != 8 {
		t.Fatalf("%d nodes", nodes)
	}
	core := v.Pairs[0]
	if core.Nodes[0].Role != "active" || core.Nodes[1].Role != "standby" || core.Nodes[0].Version != "v1.2.0" || core.Nodes[0].LastSeen == nil {
		t.Errorf("core nodes %+v", core.Nodes)
	}
	// The ePDG pair is active on b; its API is the HA controller's role port.
	if ep := v.Pairs[2]; ep.Active != "b" || ep.State != "degraded" || ep.Nodes[1].APIURL != "http://192.0.2.31:7846" {
		t.Errorf("epdg %+v", ep)
	}
	if ims := v.Pairs[1]; ims.Nodes[1].APIURL != "https://192.0.2.21:8443" || ims.Nodes[1].CertPin != "" {
		t.Errorf("ims b %+v", ims.Nodes[1])
	}
	// every kind is listed: the fixture's core predates the Wi-Fi gateway, whose absent entry EasyManager adds
	if v.Live.Model == nil || !v.Live.OK || len(v.Live.Model.Pairs) != len(cluster.Kinds) {
		t.Fatalf("live %+v", v.Live)
	}
	for _, p := range v.Live.Model.Pairs {
		if p.Switch != (cluster.Switch{}) {
			t.Errorf("%s: switch %+v (the core's own switch path is passed on as it is)", p.Kind, p.Switch)
		}
	}
	if !v.Manager.DBOK || !v.Manager.LastPollOK || v.Manager.LastPollAt == nil {
		t.Errorf("manager health %+v", v.Manager)
	}
	if v.Manager.Hostname != "EASYMANAGER-00101" {
		t.Errorf("manager %+v", v.Manager)
	}
	// Adopting only reads: no POST reached the core.
	f.mu.Lock()
	for _, m := range f.methods {
		if !strings.HasPrefix(m, "GET ") {
			t.Errorf("the core got %s", m)
		}
	}
	f.mu.Unlock()
	// The token is stored encrypted, never in the clear anywhere.
	if tok, err := s.o.Secrets.Get(context.Background(), TokenSecret); err != nil || tok != testToken {
		t.Errorf("token secret: %v", err)
	}
	for _, q := range []string{`SELECT COALESCE(CAST(input AS CHAR), '') FROM jobs`, `SELECT COALESCE(message, '') FROM job_events`,
		`SELECT CONCAT(core_url, core_pin, core_token_ref) FROM clusters`, `SELECT CAST(ciphertext AS CHAR) FROM secrets`} {
		rows, err := db.Query(q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		for rows.Next() {
			var x string
			_ = rows.Scan(&x)
			if strings.Contains(x, testToken) {
				t.Errorf("%s: the token is stored in the clear", q)
			}
		}
		rows.Close()
	}
	// One cluster at a time.
	if _, err := s.Adopt(context.Background(), AdoptRequest{CoreURL: f.srv.URL, Token: testToken, Fingerprint: f.fingerprint()}); !errors.Is(err, ErrAdopted) {
		t.Errorf("second adoption: %v", err)
	}
}

func TestPollFollowsTheCore(t *testing.T) {
	s, _ := newService(t)
	f := newFakeCore(t)
	adopt(t, s, f)
	// The core pair switched over; IMS lost node b.
	m := fixture("standby")
	m.Pairs[1].Paired, m.Pairs[1].Nodes = false, m.Pairs[1].Nodes[:1]
	m.Pairs[1].Nodes[0].Role = "single"
	// The ePDG pair cannot be read: its nodes stay as last known.
	m.Pairs[2].State, m.Pairs[2].Nodes = "unknown", nil
	f.set(m, 200)
	s.Poll(context.Background())
	v, _ := s.View(context.Background())
	if r := v.Pairs[0].Nodes; r[0].Role != "standby" || r[1].Role != "active" {
		t.Errorf("core roles after the switchover: %s %s", r[0].Role, r[1].Role)
	}
	if ims := v.Pairs[1]; ims.Paired || len(ims.Nodes) != 1 || ims.Nodes[0].Role != "single" {
		t.Errorf("ims %+v", ims)
	}
	if ep := v.Pairs[2]; ep.State != "unknown" || len(ep.Nodes) != 2 {
		t.Errorf("epdg while unknown: %+v", ep)
	}
	// The core fails: the stored model stays, the live view says why.
	f.set(m, 500)
	s.Poll(context.Background())
	v, _ = s.View(context.Background())
	if v.Live.OK || v.Live.Failures != 1 || !strings.Contains(v.Live.Error, "500") || v.Live.Model == nil || len(v.Pairs[0].Nodes) != 2 {
		t.Errorf("after a failed read: %+v", v.Live)
	}
	// A restart loads the adoption and the token again.
	s2 := New(s.o)
	if err := s2.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.set(fixture("active"), 200)
	s2.Poll(context.Background())
	v, _ = s2.View(context.Background())
	if !v.Live.OK || v.Pairs[0].Nodes[0].Role != "active" {
		t.Errorf("after a restart: %+v", v.Live)
	}
}

func TestAdoptFailures(t *testing.T) {
	s, _ := newService(t)
	f := newFakeCore(t)
	// A wrong token: the job fails, nothing stays.
	_, err := s.Adopt(context.Background(), AdoptRequest{CoreURL: f.srv.URL, Token: "eo5g_wrong", Fingerprint: f.fingerprint()})
	var re *ReachError
	if !errors.As(err, &re) || !strings.Contains(err.Error(), "401") {
		t.Fatalf("wrong token: %v", err)
	}
	if v, _ := s.View(context.Background()); v.Adopted {
		t.Fatal("a failed adoption left a cluster")
	}
	if _, err := s.o.Secrets.Get(context.Background(), TokenSecret); !errors.Is(err, secretstore.ErrNotFound) {
		t.Errorf("a failed adoption left the token: %v", err)
	}
	// Another certificate than the one confirmed.
	other := otherServer(t)
	if _, err := s.Adopt(context.Background(), AdoptRequest{CoreURL: f.srv.URL, Token: testToken, Fingerprint: Fingerprint(other.Certificate().Raw)}); !errors.Is(err, ErrPinChanged) {
		t.Fatalf("other certificate: %v", err)
	}
	for _, in := range []AdoptRequest{
		{CoreURL: "http://192.0.2.10:8443", Token: testToken, Fingerprint: f.fingerprint()},
		{CoreURL: f.srv.URL, Token: " ", Fingerprint: f.fingerprint()},
		{CoreURL: f.srv.URL, Token: testToken, Fingerprint: "AB"},
	} {
		var ie *InputError
		if _, err := s.Adopt(context.Background(), in); !errors.As(err, &ie) {
			t.Errorf("%+v: %v", in, err)
		}
	}
}

func TestForget(t *testing.T) {
	s, _ := newService(t)
	f := newFakeCore(t)
	adopt(t, s, f)
	c, err := s.Forget(context.Background())
	if err != nil || c.Name != "EASYOPEN5GS-00101" {
		t.Fatalf("forget: %+v %v", c, err)
	}
	v, _ := s.View(context.Background())
	if v.Adopted || len(v.Pairs) != 0 || v.Live.Model != nil {
		t.Fatalf("after forget: %+v", v)
	}
	if _, err := s.o.Secrets.Get(context.Background(), TokenSecret); !errors.Is(err, secretstore.ErrNotFound) {
		t.Errorf("the token stayed: %v", err)
	}
	before := f.requests.Load()
	s.Poll(context.Background())
	if f.requests.Load() != before {
		t.Error("a forgotten cluster is still read")
	}
	if _, err := s.Forget(context.Background()); !errors.Is(err, ErrNotAdopted) {
		t.Errorf("forget twice: %v", err)
	}
	// It can be adopted again.
	adopt(t, s, f)
}

// singleFixture is the single-node cluster: core, IMS, ePDG and EasyDNS one
// node each (no pair), L3 on the transit, no second core node.
func singleFixture() cluster.Model {
	m := fixture("active")
	for i := range m.Pairs {
		p := &m.Pairs[i]
		p.Paired, p.Active, p.State = false, "a", "ok"
		p.Nodes = p.Nodes[:1]
		p.Nodes[0].Role = "single"
	}
	return m
}

// A single-node cluster is adopted like any other: the core is the only core
// node (no second endpoint to confirm), the four pairs are stored as one node
// each in L3, and the view says so.
func TestAdoptASingleNodeCluster(t *testing.T) {
	s, _ := newService(t)
	f := newFakeCore(t)
	f.set(singleFixture(), 200)
	res := adopt(t, s, f)
	if res.Pairs != 4 || res.Nodes != 4 {
		t.Fatalf("pairs %d, nodes %d", res.Pairs, res.Nodes)
	}
	v, err := s.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v.Cluster.Mode != ModeL3 {
		t.Errorf("mode %q", v.Cluster.Mode)
	}
	if len(v.Core.Nodes) != 1 || v.Core.Waiting {
		t.Errorf("one core node, nothing to confirm: %+v", v.Core)
	}
	for _, p := range v.Pairs {
		if p.Kind == cluster.KindAGW && p.State == "absent" {
			continue // the fixture's core predates the Wi-Fi gateway
		}
		if p.Paired || len(p.Nodes) != 1 || p.Nodes[0].Letter != "a" || p.Nodes[0].Role != "single" || p.Active != "a" {
			t.Errorf("%s: %+v", p.Kind, p)
		}
	}
	if v.Live.Model == nil || len(v.Live.Model.Pairs) != len(cluster.Kinds) {
		t.Errorf("live model: %+v", v.Live.Model)
	}
}
