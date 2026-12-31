package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// ownedNode is a product node as the node side of the contract serves it:
// the public claim endpoints (an ownerclaim Offer), the owner-token-only
// PUT /owner, POST /owner/rotate, /owner/sso and /owner/release, and (for
// a core) the cluster view with either the admin or the owner token.
type ownedNode struct {
	srv   *httptest.Server
	offer *ownerclaim.Offer
	sp    ownerclaim.Spec
	core  bool

	mu         sync.Mutex
	owner      string // the owner token, once claimed
	admin      string // an extra token that reads the cluster (the adoption token)
	puts       []OwnerRecord
	putAuth    []string
	putStatus  int // 0: 200
	ssoBodies  []map[string]string
	ssoURL     string
	rotated    int
	released   int
	releaseSt  int // 0: 200
	hellos     int
	failSwitch bool // the cluster view refuses the owner token
	// vouch: the node the SSO answers name (owner/sso and owner/dns/sso).
	vouch   *struct{ Name, URL, Fingerprint string }
	dnsBody []map[string]string
	// peers: GET /owner/nodes (both nodes of the pair).
	peers      []map[string]string
	nodesCalls int
	// the ePDG kit's API: GET /status answers role; POST /ha/switchover counts and answers switchStatus (0: 200)
	role         string
	switched     int
	switchStatus int
	// transfer: the core's POST /owner/dns/transfer answer (nil: 409
	// easydns.not_adopted); easydnsNodes: its GET /easydns nodes.
	transfer     map[string]any
	transfers    int
	easydnsNodes []map[string]any
	// putBodies are the raw bodies of PUT /owner (the keys EasyDNS accepts).
	putBodies []map[string]any
	// enforceCaller: the claim endpoints refuse a caller the offer's preseed
	// does not allow (Offer.CallerAllowed), as the products do.
	enforceCaller bool
	callerRefused int
}

const ownerTok = "eo5gs_abcd1234_ownertokensecret"

func newOwnedNode(t *testing.T, sp ownerclaim.Spec, core bool) *ownedNode {
	t.Helper()
	n := &ownedNode{sp: sp, core: core, admin: testToken, ssoURL: "/sso?ticket=t1"}
	mux := http.NewServeMux()
	fail := func(w http.ResponseWriter, err error) {
		var pe *ownerclaim.Error
		if !errors.As(err, &pe) {
			pe = ownerclaim.ErrMalformed
		}
		w.WriteHeader(pe.Status)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": pe.Code, "detail": err.Error()})
	}
	self := func() ownerclaim.NodeInfo {
		return ownerclaim.NodeInfo{Hostname: "n1", Address: n.offer.Address, Fingerprint: n.offer.Fingerprint}
	}
	callerOK := func(w http.ResponseWriter, r *http.Request) bool {
		n.mu.Lock()
		enforce := n.enforceCaller
		n.mu.Unlock()
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if !enforce || n.offer.CallerAllowed(host) {
			return true
		}
		n.mu.Lock()
		n.callerRefused++
		n.mu.Unlock()
		w.WriteHeader(403)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "owner.caller_not_allowed", "detail": "this claim came from an address the owner preseed does not allow"})
		return false
	}
	mux.HandleFunc("POST "+sp.PathHello, func(w http.ResponseWriter, r *http.Request) {
		if !callerOK(w, r) {
			return
		}
		n.mu.Lock()
		n.hellos++
		n.mu.Unlock()
		var h ownerclaim.Hello
		_ = json.NewDecoder(r.Body).Decode(&h)
		rep, err := n.offer.AcceptHello(h, self(), time.Now())
		if err != nil {
			fail(w, err)
			return
		}
		_ = json.NewEncoder(w).Encode(rep)
	})
	mux.HandleFunc("POST "+sp.PathClaim, func(w http.ResponseWriter, r *http.Request) {
		if !callerOK(w, r) {
			return
		}
		var c ownerclaim.Claim
		_ = json.NewDecoder(r.Body).Decode(&c)
		acc, err := n.offer.AcceptClaim(c, time.Now())
		if err != nil {
			fail(w, err)
			return
		}
		n.offer.MarkUsed(time.Now())
		n.mu.Lock()
		n.owner = ownerTok
		n.mu.Unlock()
		rep, err := acc.Reply(ownerTok, "abcd1234", "easymanager-owner", self())
		if err != nil {
			fail(w, err)
			return
		}
		_ = json.NewEncoder(w).Encode(rep)
	})
	auth := func(w http.ResponseWriter, r *http.Request, viewToo bool) bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		b := r.Header.Get("Authorization")
		if n.owner != "" && b == "Bearer "+n.owner && !(viewToo && n.failSwitch) {
			return true
		}
		if viewToo && b == "Bearer "+n.admin {
			return true
		}
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"status":401,"detail":"invalid token"}`)
		return false
	}
	mux.HandleFunc("PUT /api/v1/owner", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r, false) {
			return
		}
		var rec OwnerRecord
		var raw map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &rec)
		_ = json.Unmarshal(b, &raw)
		n.mu.Lock()
		n.putBodies = append(n.putBodies, raw)
		n.puts, n.putAuth = append(n.puts, rec), append(n.putAuth, r.Header.Get("Authorization"))
		st := n.putStatus
		n.mu.Unlock()
		if st != 0 {
			w.WriteHeader(st)
			_, _ = io.WriteString(w, `{"code":"owner.invalid","detail":"refused"}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	rotate := func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r, false) {
			return
		}
		n.mu.Lock()
		n.rotated++
		n.owner = "eo5gs_ffff0000_rotatedtoken"
		n.mu.Unlock()
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{"token":"eo5gs_ffff0000_rotatedtoken","token_prefix":"ffff0000"}`)
	}
	mux.HandleFunc("POST /api/v1/owner/rotate", rotate)
	// EasyDNS's own path for the rotation.
	mux.HandleFunc("POST /api/v1/owner/token/rotate", rotate)
	mux.HandleFunc("POST /api/v1/owner/dns/transfer", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r, false) {
			return
		}
		n.mu.Lock()
		n.transfers++
		t := n.transfer
		n.mu.Unlock()
		if t == nil {
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `{"code":"easydns.not_adopted","detail":"this core owns no EasyDNS servers"}`)
			return
		}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(t)
	})
	mux.HandleFunc("GET /api/v1/easydns", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r, false) {
			return
		}
		n.mu.Lock()
		nodes := n.easydnsNodes
		n.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"nodes": nodes})
	})
	mux.HandleFunc("POST /api/v1/owner/sso", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r, false) {
			return
		}
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		n.mu.Lock()
		n.ssoBodies = append(n.ssoBodies, b)
		u := n.ssoURL
		n.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"url": u})
	})
	mux.HandleFunc("GET /api/v1/owner/nodes", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r, false) {
			return
		}
		n.mu.Lock()
		p := n.peers
		n.nodesCalls++
		n.mu.Unlock()
		if p == nil {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"nodes": p})
	})
	mux.HandleFunc("POST /api/v1/owner/dns/sso", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r, false) {
			return
		}
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		n.mu.Lock()
		n.dnsBody = append(n.dnsBody, b)
		v := n.vouch
		n.mu.Unlock()
		if v == nil {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"url": "/sso?ticket=d1", "node": map[string]string{"name": v.Name, "url": v.URL, "fingerprint": v.Fingerprint}})
	})
	mux.HandleFunc("POST /api/v1/owner/release", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r, false) {
			return
		}
		n.mu.Lock()
		n.released++
		st := n.releaseSt
		n.mu.Unlock()
		if st != 0 {
			w.WriteHeader(st)
			_, _ = io.WriteString(w, `{"code":"owner.local_only","detail":"release is a local-admin action"}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("GET "+PathCluster, func(w http.ResponseWriter, r *http.Request) {
		if !n.core {
			w.WriteHeader(404)
			return
		}
		if !auth(w, r, true) {
			return
		}
		_ = json.NewEncoder(w).Encode(fixture("active"))
	})
	mux.HandleFunc("GET /api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r, false) {
			return
		}
		n.mu.Lock()
		role := n.role
		n.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"role": role, "paired": true})
	})
	mux.HandleFunc("POST /api/v1/ha/switchover", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r, false) {
			return
		}
		n.mu.Lock()
		n.switched++
		st := n.switchStatus
		n.mu.Unlock()
		if st != 0 {
			w.WriteHeader(st)
			_, _ = io.WriteString(w, `{"code":"ha.refused","detail":"the standby is not eligible"}`)
			return
		}
		_, _ = io.WriteString(w, `{"accepted":true,"reason":"Switchover: accepted"}`)
	})
	n.srv = httptest.NewTLSServer(mux)
	t.Cleanup(n.srv.Close)
	ap := netip.MustParseAddrPort(strings.TrimPrefix(n.srv.URL, "https://"))
	o, err := sp.NewOffer(ap, Fingerprint(n.srv.Certificate().Raw), time.Now(), 0)
	if err != nil {
		t.Fatal(err)
	}
	n.offer = o
	return n
}

func (n *ownedNode) code() string { return n.offer.Code() }

func (n *ownedNode) lastPut() OwnerRecord {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.puts) == 0 {
		return OwnerRecord{}
	}
	return n.puts[len(n.puts)-1]
}

// ownService is a service with EasyManager's identity set (RFC 5737 addresses).
func ownService(t *testing.T, ver *string) *Service {
	s, _ := newService(t)
	s.o.Identity = func() Identity {
		return Identity{Name: "EASYMANAGER-00101", Version: *ver, WebURL: "https://192.0.2.50:8443", APIURL: "https://192.0.2.50:8443",
			Pin: "AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89", Callers: []string{"192.0.2.50"},
			Management: "192.0.2.50", Transit: "198.51.100.50", Address: "203.0.113.50"}
	}
	return s
}

func adoptNode(t *testing.T, s *Service, n *ownedNode) {
	t.Helper()
	if _, err := s.Adopt(context.Background(), AdoptRequest{CoreURL: n.srv.URL, Token: testToken, Fingerprint: Fingerprint(n.srv.Certificate().Raw)}); err != nil {
		t.Fatal(err)
	}
}

func stateOf(t *testing.T, s *Service, kind string) Ownership {
	t.Helper()
	v, err := s.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Ownership) != len(cluster.Kinds) {
		t.Fatalf("ownership list: %+v", v.Ownership)
	}
	for _, o := range v.Ownership {
		if o.Product == kind {
			return o
		}
	}
	t.Fatalf("no %s", kind)
	return Ownership{}
}

func TestOwnTheCore(t *testing.T) {
	ver := "v0.3.0"
	s := ownService(t, &ver)
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, s, core)
	ctx := context.Background()
	if o := stateOf(t, s, "core"); o.State != OwnerStateNotOwned || o.Label != "Not Owned" {
		t.Fatalf("before: %+v", o)
	}
	res, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()})
	if err != nil {
		t.Fatal(err)
	}
	if res.JobID == 0 || !res.TokenInUse || res.RecordError != "" || res.Ownership.State != OwnerStateOwned || res.Ownership.TokenPrefix != "abcd1234" {
		t.Fatalf("result %+v", res)
	}
	// The token is stored, encrypted, and is not in the view.
	if tok, err := s.o.Secrets.Get(ctx, OwnerCoreSecret); err != nil || tok != ownerTok {
		t.Fatalf("stored token %q %v", tok, err)
	}
	b, _ := json.Marshal(mustView(t, s))
	if strings.Contains(string(b), "ownertokensecret") {
		t.Fatal("the owner token is in the view")
	}
	// EasyManager's record, sent with the owner token.
	rec := core.lastPut()
	if rec.Name != "EASYMANAGER-00101" || rec.Product != "easymanager" || rec.Version != "v0.3.0" || rec.URL != "https://192.0.2.50:8443" ||
		len(rec.Nodes) != 1 || rec.Nodes[0].URL != "https://192.0.2.50:8443" || !strings.HasPrefix(rec.Nodes[0].Fingerprint, "AB:CD") ||
		len(rec.CallerAddresses) != 1 || rec.CallerAddresses[0] != "192.0.2.50" ||
		rec.Management != "192.0.2.50" || rec.Transit != "198.51.100.50" || rec.Address != "203.0.113.50" {
		t.Fatalf("record %+v", rec)
	}
	if core.putAuth[0] != "Bearer "+ownerTok {
		t.Errorf("record auth %q", core.putAuth[0])
	}
	// The adoption token is gone and the poll reads with the owner token.
	if _, err := s.o.Secrets.Get(ctx, TokenSecret); err == nil {
		t.Error("the adoption token is still stored")
	}
	core.mu.Lock()
	core.admin = "revoked"
	core.mu.Unlock()
	s.Poll(ctx)
	if v := mustView(t, s); !v.Live.OK {
		t.Fatalf("poll with the owner token: %+v", v.Live)
	}
	// Per pair: core owned, ims not owned, ePDG and EasyDNS through the core.
	for kind, want := range map[string][2]string{"core": {OwnerStateOwned, "Owned"}, "ims": {OwnerStateNotOwned, "Not Owned"},
		"epdg": {OwnerStateThroughCore, "Through Core"}, "dns": {OwnerStateThroughCore, "Owned Through the Core"}} {
		if o := stateOf(t, s, kind); o.State != want[0] || o.Label != want[1] {
			t.Errorf("%s: %+v", kind, o)
		}
	}
	// A second claim is refused locally.
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()}); !errors.Is(err, ErrOwned) {
		t.Errorf("second claim: %v", err)
	}
	// A restart keeps the ownership and reads with the owner token.
	s2 := New(s.o)
	if err := s2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	s2.Poll(ctx)
	if v := mustView(t, s2); !v.Live.OK || stateOf(t, s2, "core").State != OwnerStateOwned {
		t.Fatalf("after a restart: %+v", v.Live)
	}
	// Rotate: the new token is stored and used.
	o, err := s.Rotate(ctx, "core")
	if err != nil || o.TokenPrefix != "ffff0000" {
		t.Fatalf("rotate %+v %v", o, err)
	}
	if tok, _ := s.o.Secrets.Get(ctx, OwnerCoreSecret); tok != "eo5gs_ffff0000_rotatedtoken" {
		t.Errorf("rotated token not stored: %q", tok)
	}
	s.Poll(ctx)
	if v := mustView(t, s); !v.Live.OK {
		t.Fatalf("poll after rotate: %+v", v.Live)
	}
	// Release: the node says release is local; EasyManager forgets the token.
	core.mu.Lock()
	core.releaseSt = 403
	core.mu.Unlock()
	r, err := s.Release(ctx, "core")
	if err != nil || r.OnNode || !strings.Contains(r.Note, "local-admin") {
		t.Fatalf("release %+v %v", r, err)
	}
	if _, err := s.o.Secrets.Get(ctx, OwnerCoreSecret); err == nil {
		t.Error("the owner token is still stored")
	}
	if o := stateOf(t, s, "core"); o.State != OwnerStateNotOwned {
		t.Errorf("after release: %+v", o)
	}
	if _, err := s.Release(ctx, "core"); !errors.Is(err, ErrNotOwned) {
		t.Errorf("second release: %v", err)
	}
}

func mustView(t *testing.T, s *Service) *View {
	t.Helper()
	v, err := s.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOwnRefusals(t *testing.T) {
	ver := "v0.3.0"
	s := ownService(t, &ver)
	ctx := context.Background()
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()}); !errors.Is(err, ErrNotAdopted) {
		t.Fatalf("not adopted: %v", err)
	}
	adoptNode(t, s, core)
	var ie *InputError
	if _, err := s.Own(ctx, OwnRequest{Product: "dns", Code: core.code()}); !errors.As(err, &ie) {
		t.Errorf("dns: %v", err)
	}
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: "eims-owner1:xyz"}); !errors.As(err, &ie) {
		t.Errorf("another product's code: %v", err)
	}
	// The right address and certificate, another secret: the node refuses the proof.
	wrong := ownerclaim.EasyOpen5GS.Encode(ownerclaim.Code{Address: netip.MustParseAddrPort(core.offer.Address), Fingerprint: core.offer.Fingerprint, Secret: ownerclaim.NewSecret()})
	var or *OwnerRefused
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: wrong}); !errors.As(err, &or) {
		t.Fatalf("wrong code: %v", err)
	}
	// Another certificate than the code's: stopped at the TLS handshake, nothing sent.
	other := otherServer(t)
	hellos := core.hellos
	ap := netip.MustParseAddrPort(strings.TrimPrefix(other.URL, "https://"))
	mismatch := ownerclaim.EasyOpen5GS.Encode(ownerclaim.Code{Address: ap, Fingerprint: core.offer.Fingerprint, Secret: ownerclaim.NewSecret()})
	var re *ReachError
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: mismatch}); !errors.As(err, &re) || !strings.Contains(err.Error(), "fingerprint") {
		t.Fatalf("fingerprint mismatch: %v", err)
	}
	if core.hellos != hellos {
		t.Error("a hello was sent to the node")
	}
	// Nothing was stored by any refusal, and the adoption token still reads.
	if _, err := s.o.Secrets.Get(ctx, OwnerCoreSecret); err == nil {
		t.Error("an owner token was stored")
	}
	if o := stateOf(t, s, "core"); o.State != OwnerStateNotOwned {
		t.Errorf("state %+v", o)
	}
	s.Poll(ctx)
	if !mustView(t, s).Live.OK {
		t.Error("the adoption token stopped working")
	}
	// The right code still works after the wrong ones (one wrong proof does not burn it).
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()}); err != nil {
		t.Fatalf("the right code after wrong ones: %v", err)
	}
}

func TestOwnEasyIMSAndTheRecordFollowsEasyManager(t *testing.T) {
	ver := "v0.3.0"
	s := ownService(t, &ver)
	ctx := context.Background()
	now := time.Now()
	s.o.Now = func() time.Time { return now }
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, s, core)
	ims := newOwnedNode(t, ownerclaim.EasyIMS, false)
	ims.mu.Lock()
	ims.putStatus = 500 // the record is not accepted yet
	ims.mu.Unlock()
	res, err := s.Own(ctx, OwnRequest{Product: "ims", Code: ims.code()})
	if err != nil {
		t.Fatal(err)
	}
	if res.RecordError == "" || res.TokenInUse {
		t.Fatalf("result %+v", res)
	}
	if o := stateOf(t, s, "ims"); o.State != OwnerStateOwned || o.RecordOK || o.RecordError == "" {
		t.Fatalf("ims %+v", o)
	}
	if tok, _ := s.o.Secrets.Get(ctx, OwnerIMSSecret); tok != ownerTok {
		t.Errorf("ims token %q", tok)
	}
	// The core is unaffected by owning EasyIMS: still read with the adoption token.
	if _, err := s.o.Secrets.Get(ctx, TokenSecret); err != nil {
		t.Errorf("adoption token: %v", err)
	}
	// The poller sends the record again after a wait, once the product accepts it.
	ims.mu.Lock()
	ims.putStatus = 0
	n := len(ims.puts)
	ims.mu.Unlock()
	s.Poll(ctx)
	ims.mu.Lock()
	same := len(ims.puts) == n
	ims.mu.Unlock()
	if !same {
		t.Fatal("the record was sent again before the retry wait")
	}
	now = now.Add(time.Minute)
	s.Poll(ctx)
	if o := stateOf(t, s, "ims"); !o.RecordOK || o.RecordError != "" || o.RecordAt == nil {
		t.Fatalf("after the retry: %+v", o)
	}
	// A new version is sent as a new record; an unchanged one is not.
	ims.mu.Lock()
	n = len(ims.puts)
	ims.mu.Unlock()
	s.Poll(ctx)
	ver = "v0.4.0"
	now = now.Add(time.Minute)
	s.Poll(ctx)
	ims.mu.Lock()
	got := len(ims.puts)
	ims.mu.Unlock()
	if got != n+1 || ims.lastPut().Version != "v0.4.0" {
		t.Fatalf("records sent: %d (was %d), last %+v", got, n, ims.lastPut())
	}
	// Forgetting the cluster forgets both owner tokens.
	if _, err := s.Forget(ctx); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{OwnerIMSSecret, OwnerCoreSecret} {
		if _, err := s.o.Secrets.Get(ctx, ref); err == nil {
			t.Errorf("%s survived forgetting", ref)
		}
	}
}

func TestOpenGivesAOneTimeSignInURL(t *testing.T) {
	ver := "v0.3.0"
	s := ownService(t, &ver)
	ctx := context.Background()
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, s, core)
	// Not owned: the plain address, never a call to the product.
	r, err := s.Open(ctx, OpenRequest{Product: "ims", ReturnTo: "/system", User: "ana", DisplayName: "Ana", Roles: []string{"admin"}})
	if err != nil || r.SSO || r.URL != "https://192.0.2.20:8443" || r.Node != "a" {
		t.Fatalf("plain link %+v %v", r, err)
	}
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()}); err != nil {
		t.Fatal(err)
	}
	r, err = s.Open(ctx, OpenRequest{Product: "core", ReturnTo: "/system", User: "ana", DisplayName: "Ana Lopez", Roles: []string{"viewer", "operator"}})
	if err != nil || !r.SSO || r.URL != core.srv.URL+"/sso?ticket=t1" {
		t.Fatalf("sso %+v %v", r, err)
	}
	core.mu.Lock()
	b := core.ssoBodies[0]
	core.mu.Unlock()
	if b["user"] != "ana" || b["display_name"] != "Ana Lopez" || b["role"] != "operator" || b["return_to"] != "/system" {
		t.Errorf("sso body %+v", b)
	}
	// An absolute URL from the product is kept; a return_to with a host is refused; the ePDG gets its plain link.
	core.mu.Lock()
	core.ssoURL = "https://192.0.2.10:8443/sso?ticket=t2"
	core.mu.Unlock()
	if r, err = s.Open(ctx, OpenRequest{Product: "core", Node: "b", User: "ana", Roles: []string{"admin"}}); err != nil || r.URL != "https://192.0.2.10:8443/sso?ticket=t2" {
		t.Fatalf("absolute %+v %v", r, err)
	}
	var ie *InputError
	if _, err := s.Open(ctx, OpenRequest{Product: "core", ReturnTo: "https://evil.example/", User: "ana"}); !errors.As(err, &ie) {
		t.Errorf("return_to with a host: %v", err)
	}
	if r, err = s.Open(ctx, OpenRequest{Product: "epdg", User: "ana"}); err != nil || r.SSO || r.Node != "b" {
		t.Errorf("epdg %+v %v", r, err)
	}
}

func TestRolesAndReturnTo(t *testing.T) {
	for in, want := range map[string]string{"admin": "admin", "operator": "operator", "viewer": "viewer", "automation-readonly": "viewer", "": "viewer"} {
		if got := ProductRole([]string{in}); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	if ProductRole([]string{"operator", "admin"}) != "admin" || ProductRole(nil) != "viewer" {
		t.Error("role precedence")
	}
	for _, ok := range []string{"", "/", "/system?tab=a"} {
		if _, err := SafeReturnTo(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"//evil.example", "http://x/", "system", "/a\\b", "/a\nb"} {
		if _, err := SafeReturnTo(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The owner token never reaches a log or an error text.
func TestOwnerTokenIsNotInTheJobLog(t *testing.T) {
	ver := "v0.3.0"
	s := ownService(t, &ver)
	ctx := context.Background()
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, s, core)
	res, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()})
	if err != nil {
		t.Fatal(err)
	}
	var blob string
	rows, err := s.o.DB.QueryContext(ctx, `SELECT CONCAT(message, ' ', CAST(body AS CHAR)) FROM job_events WHERE job_id = ?`, res.JobID)
	if err != nil {
		t.Skipf("job events not readable here: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m string
		_ = rows.Scan(&m)
		blob += m + "\n"
	}
	if blob == "" {
		t.Skip("no job events")
	}
	if strings.Contains(blob, "ownertokensecret") || strings.Contains(blob, core.code()) {
		t.Fatal("the job log holds a secret")
	}
	_ = cluster.KindCore
}

// peerNode is a second node of a pair: its own TLS server (another certificate) with an owner SSO.
func peerNode(t *testing.T, tickets *[]map[string]string) *httptest.Server {
	t.Helper()
	srv := otherServer(t)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/api/v1/owner/sso" && r.Header.Get("Authorization") == "Bearer "+ownerTok {
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			*tickets = append(*tickets, b)
			_, _ = io.WriteString(w, `{"url":"/sso?ticket=nodeB"}`)
			return
		}
		w.WriteHeader(401)
	})
	return srv
}

func TestConsoleTargetsAndSignIn(t *testing.T) {
	ver := "v0.3.0"
	s := ownService(t, &ver)
	ctx := context.Background()
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, s, core)
	// Without ownership nothing is opened: the core, and EasyDNS through it.
	var no *NotOwnedError
	for _, seg := range []string{"core", "ims-b", "dns"} {
		if _, err := s.ConsoleTarget(ctx, seg); !errors.As(err, &no) {
			t.Errorf("%s: %v", seg, err)
		}
	}
	if !strings.Contains((&NotOwnedError{Product: "dns", Needs: "core"}).Error(), "through the packet core") {
		t.Error("the DNS wording")
	}
	var ie *InputError
	for _, bad := range []string{"epdg", "core-c", "../core", "", "core-a/x"} {
		if _, err := s.ConsoleTarget(ctx, bad); !errors.As(err, &ie) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// The second node: its own certificate, its own SSO. The core lists both nodes.
	var tickets []map[string]string
	nodeB := peerNode(t, &tickets)
	fpB := Fingerprint(nodeB.Certificate().Raw)
	core.mu.Lock()
	core.peers = []map[string]string{
		{"letter": "a", "name": "core-a", "url": core.srv.URL, "fingerprint": Fingerprint(core.srv.Certificate().Raw)},
		{"letter": "b", "name": "core-b", "url": nodeB.URL, "fingerprint": strings.ToLower(fpB)},
	}
	core.mu.Unlock()
	for _, q := range []string{`UPDATE nodes SET mgmt_address = '127.0.0.1' WHERE pair_id = (SELECT id FROM pairs WHERE kind = 'core')`,
		`UPDATE clusters SET core_alt_url = '` + nodeB.URL + `'`} {
		if _, err := s.o.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	s.cur.altURL = nodeB.URL
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()}); err != nil {
		t.Fatal(err)
	}
	// The claim learned the other node, and stored its pin as the second core node.
	if core.nodesCalls == 0 {
		t.Fatal("the node list was not read after the claim")
	}
	var altPin string
	if err := s.o.DB.QueryRowContext(ctx, `SELECT core_alt_pin FROM clusters`).Scan(&altPin); err != nil || altPin != fpB {
		t.Fatalf("core_alt_pin %q %v", altPin, err)
	}
	if v := mustView(t, s); !v.Core.Nodes[1].Pinned || v.Core.Waiting {
		t.Errorf("the second core node is not pinned: %+v", v.Core)
	}
	// The adopted node is known; the active node is the one a path without a letter means.
	tg, err := s.ConsoleTarget(ctx, "core")
	if err != nil || tg.Node != "a" || !tg.Known || tg.Base != core.srv.URL || tg.Pin != Fingerprint(core.srv.Certificate().Raw) {
		t.Fatalf("core target %+v %v", tg, err)
	}
	tk, err := s.ConsoleSignIn(ctx, tg, ConsoleUser{Name: "ana", DisplayName: "Ana", Roles: []string{"admin"}}, "")
	if err != nil || tk.Path != "/sso?ticket=t1" || tk.Base != core.srv.URL {
		t.Fatalf("ticket %+v %v", tk, err)
	}
	if b := core.ssoBodies[0]; b["user"] != "ana" || b["role"] != "admin" || b["return_to"] != "/" || b["node"] != "" {
		t.Errorf("sso body %+v (the node call takes no node)", b)
	}
	// Node B: pinned from the list, and its own /owner/sso is called directly.
	tb, err := s.ConsoleTarget(ctx, "core-b")
	if err != nil || !tb.Known || tb.Base != nodeB.URL || tb.Pin != fpB {
		t.Fatalf("core-b %+v %v", tb, err)
	}
	if !tb.Standby || tg.Standby {
		t.Errorf("standby flags: a %v, b %v", tg.Standby, tb.Standby)
	}
	tk, err = s.ConsoleSignIn(ctx, tb, ConsoleUser{Name: "ana", Roles: []string{"operator"}}, "")
	if err != nil || tk.Base != nodeB.URL || tk.Pin != fpB || tk.Path != "/sso?ticket=nodeB" || len(tickets) != 1 || tickets[0]["role"] != "operator" {
		t.Fatalf("node b ticket %+v %v %v", tk, err, tickets)
	}
	if len(core.ssoBodies) != 1 {
		t.Error("node B's ticket was asked of node A")
	}
	// A node outside the pair's addresses in the list is refused.
	core.mu.Lock()
	core.peers[1]["url"] = "https://198.51.100.99:8443"
	core.mu.Unlock()
	s.ConsoleForget(tb)
	s.mu.Lock()
	delete(s.learned, "core-b")
	s.mu.Unlock()
	if tb, _ = s.ConsoleTarget(ctx, "core-b"); tb.Base == "https://198.51.100.99:8443" {
		t.Error("a node outside the pair was accepted")
	}
}

// A pin the user confirmed is never replaced by what the product lists.
func TestConfirmedPeerPinIsKept(t *testing.T) {
	ver := "v0.3.0"
	s := ownService(t, &ver)
	ctx := context.Background()
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, s, core)
	var tickets []map[string]string
	nodeB := peerNode(t, &tickets)
	other := otherServer(t)
	confirmed := Fingerprint(other.Certificate().Raw)
	listed := Fingerprint(nodeB.Certificate().Raw)
	for _, q := range []string{`UPDATE nodes SET mgmt_address = '127.0.0.1' WHERE pair_id = (SELECT id FROM pairs WHERE kind = 'core')`,
		`UPDATE clusters SET core_alt_url = '` + nodeB.URL + `', core_alt_pin = '` + confirmed + `'`} {
		if _, err := s.o.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	s.cur.altURL, s.cur.altPin = nodeB.URL, confirmed
	core.mu.Lock()
	core.peers = []map[string]string{{"letter": "b", "name": "core-b", "url": nodeB.URL, "fingerprint": listed}}
	core.mu.Unlock()
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()}); err != nil {
		t.Fatal(err)
	}
	var pin string
	_ = s.o.DB.QueryRowContext(ctx, `SELECT core_alt_pin FROM clusters`).Scan(&pin)
	if pin != confirmed {
		t.Fatalf("the confirmed pin was replaced: %q", pin)
	}
	if n := stateOf(t, s, "core").PeerNote; !strings.Contains(n, "keeps the confirmed pin") || !strings.Contains(n, listed) {
		t.Errorf("mismatch not reported: %q", n)
	}
}

func TestConsoleDNSThroughTheCore(t *testing.T) {
	ver := "v0.3.0"
	s := ownService(t, &ver)
	ctx := context.Background()
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, s, core)
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()}); err != nil {
		t.Fatal(err)
	}
	// EasyDNS's node, as the core vouches for it: an address of the DNS pair (the model's EasyDNS nodes).
	dns := otherServer(t)
	fp := Fingerprint(dns.Certificate().Raw)
	if _, err := s.o.DB.ExecContext(ctx, `UPDATE nodes SET mgmt_address = '127.0.0.1' WHERE pair_id = (SELECT id FROM pairs WHERE kind = 'dns') AND letter = 'a'`); err != nil {
		t.Fatal(err)
	}
	core.mu.Lock()
	core.vouch = &struct{ Name, URL, Fingerprint string }{"EASYDNS-00101", dns.URL, fp}
	core.mu.Unlock()
	tg, err := s.ConsoleTarget(ctx, "dns-a")
	if err != nil || tg.Known || tg.Product != "dns" {
		t.Fatalf("dns target %+v %v", tg, err)
	}
	tk, err := s.ConsoleSignIn(ctx, tg, ConsoleUser{Name: "ana", DisplayName: "Ana", Roles: []string{"operator"}}, "")
	if err != nil || tk.Base != dns.URL || tk.Pin != fp || tk.Path != "/sso?ticket=d1" {
		t.Fatalf("ticket %+v %v", tk, err)
	}
	core.mu.Lock()
	b := core.dnsBody[0]
	core.mu.Unlock()
	if b["user"] != "ana" || b["role"] != "operator" || b["node"] != "a" {
		t.Errorf("relay body %+v", b)
	}
	// The pin was learned from the core's answer: the next path knows the node.
	if tg, _ = s.ConsoleTarget(ctx, "dns-a"); !tg.Known || tg.Pin != fp {
		t.Errorf("dns-a after the sign-in: %+v", tg)
	}
	// ...until the node's certificate fails: it is forgotten.
	s.ConsoleForget(tg)
	if tg, _ = s.ConsoleTarget(ctx, "dns-a"); tg.Known {
		t.Error("still known after ConsoleForget")
	}
	// A ticket on another host is refused.
	if _, err := ticketPath("https://evil.example/sso?ticket=x", "https://192.0.2.40:8443"); err == nil {
		t.Error("a ticket on another host was accepted")
	}
	if p, err := ticketPath("https://192.0.2.40:8443/sso?ticket=x", "https://192.0.2.40:8443"); err != nil || p != "/sso?ticket=x" {
		t.Errorf("same host: %q %v", p, err)
	}
	for _, bad := range []string{"//evil.example/x", "sso?ticket=1", ""} {
		if _, err := ticketPath(bad, "https://192.0.2.40:8443"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The standby node scope: only its operations are forwarded, to the named node, with the owner token.
func TestStandbyStream(t *testing.T) {
	for _, ok := range []struct{ m, p string }{
		{"GET", "/api/v1/system"}, {"POST", "/api/v1/system/reboot"}, {"PUT", "/api/v1/system/host"}, {"POST", "/api/v1/services/named.service/action"},
		{"GET", "/api/v1/services/frr.service/logs"}, {"PUT", "/api/v1/system/tls"},
	} {
		if !StandbyPathAllowed(ok.m, ok.p) {
			t.Errorf("%s %s refused", ok.m, ok.p)
		}
	}
	for _, bad := range []struct{ m, p string }{
		{"GET", "/api/v1/users"}, {"DELETE", "/api/v1/system/time"}, {"POST", "/api/v1/ha/switchover"}, {"GET", "/api/v1/system/../users"},
		{"GET", "/api/v1/services/a/b/action"}, {"GET", "/api/v1/system?x=1"}, {"POST", "/api/v1/owner/sso"}, {"GET", "/system"},
	} {
		if StandbyPathAllowed(bad.m, bad.p) {
			t.Errorf("%s %s allowed", bad.m, bad.p)
		}
	}
	ver := "v0.3.0"
	s := ownService(t, &ver)
	ctx := context.Background()
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, s, core)
	nodeB := otherServer(t)
	var got []string
	nodeB.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"version":"x"}`)
	})
	fpB := Fingerprint(nodeB.Certificate().Raw)
	core.mu.Lock()
	core.peers = []map[string]string{
		{"letter": "a", "name": "core-a", "url": core.srv.URL, "fingerprint": Fingerprint(core.srv.Certificate().Raw)},
		{"letter": "b", "name": "core-b", "url": nodeB.URL, "fingerprint": strings.ToLower(fpB)},
	}
	core.mu.Unlock()
	for _, q := range []string{`UPDATE nodes SET mgmt_address = '127.0.0.1' WHERE pair_id = (SELECT id FROM pairs WHERE kind = 'core')`,
		`UPDATE clusters SET core_alt_url = '` + nodeB.URL + `'`} {
		if _, err := s.o.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	s.cur.altURL = nodeB.URL
	// Not owned yet.
	var no *NotOwnedError
	if _, err := s.StandbyStream(ctx, "core", "b", "GET", "/api/v1/system", "", "", nil); !errors.As(err, &no) {
		t.Fatalf("not owned: %v", err)
	}
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()}); err != nil {
		t.Fatal(err)
	}
	resp, err := s.StandbyStream(ctx, "core", "b", "GET", "/api/v1/system", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"version"`) || len(got) != 1 || got[0] != "GET /api/v1/system Bearer "+ownerTok {
		t.Fatalf("%d %s %v", resp.StatusCode, b, got)
	}
	var ie *InputError
	if _, err := s.StandbyStream(ctx, "core", "b", "GET", "/api/v1/users", "", "", nil); !errors.As(err, &ie) || len(got) != 1 {
		t.Errorf("outside the scope: %v %v", err, got)
	}
	// The one forwarder: core-b is the standby, so ProductStream takes the standby scope and the owner token by itself.
	var ss *StandbyScopeError
	if _, _, err := s.ProductStream(ctx, "core-b", "GET", "/api/v1/users", "", "", -1, nil); !errors.As(err, &ss) || len(got) != 1 {
		t.Errorf("standby, outside the scope: %v %v", err, got)
	}
	resp, tgt, err := s.ProductStream(ctx, "core-b", "GET", "/api/v1/system", "", "", -1, nil)
	if err != nil || tgt == nil || !tgt.Standby || tgt.Node != "b" {
		t.Fatalf("standby, in scope: %v %+v", err, tgt)
	}
	resp.Body.Close()
	if len(got) != 2 || got[1] != "GET /api/v1/system Bearer "+ownerTok {
		t.Errorf("standby call: %v", got)
	}
	// The active node is not limited to the scope; an unknown node is refused before any call.
	if resp, tgt, err = s.ProductStream(ctx, "core-a", "GET", "/api/v1/users", "", "", -1, nil); err != nil && errors.As(err, &ss) {
		t.Errorf("active node refused by the standby scope: %v", err)
	} else if err == nil {
		resp.Body.Close()
		if tgt.Standby {
			t.Errorf("node a is the active node: %+v", tgt)
		}
	}
	if _, _, err := s.ProductStream(ctx, "core-c", "GET", "/api/v1/system", "", "", -1, nil); !errors.As(err, &ie) || len(got) != 2 {
		t.Errorf("unknown node: %v %v", err, got)
	}
}

// The release operations of the products' standby scope (the same list in the products).
func TestStandbyScopeHasTheReleaseOperations(t *testing.T) {
	for _, ok := range []struct{ m, p string }{
		{"GET", "/api/v1/system/releases"}, {"POST", "/api/v1/system/releases"}, {"DELETE", "/api/v1/system/releases/1.4.0"},
		{"GET", "/api/v1/system/upgrade"}, {"POST", "/api/v1/system/upgrade"}, {"POST", "/api/v1/system/upgrade/rollback"},
	} {
		if !StandbyPathAllowed(ok.m, ok.p) {
			t.Errorf("%s %s refused", ok.m, ok.p)
		}
	}
	for _, bad := range []struct{ m, p string }{
		{"DELETE", "/api/v1/system/upgrade"}, {"PUT", "/api/v1/system/releases"}, {"DELETE", "/api/v1/system/releases/../x"}, {"POST", "/api/v1/system/upgrade/x"},
	} {
		if StandbyPathAllowed(bad.m, bad.p) {
			t.Errorf("%s %s allowed", bad.m, bad.p)
		}
	}
}
