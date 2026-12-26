package fleet

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
)

// dnsRig is an adopted, owned core and two EasyDNS nodes (fake): the core
// answers the transfer and lists both nodes.
type dnsRig struct {
	s      *Service
	core   *ownedNode
	dnsA   *ownedNode
	nodeB  *ownedNode
	fp     string
	fpB    string // node b's pin (a certificate of its own)
	ctx    context.Context
	expire time.Time
}

func newDNSRig(t *testing.T) *dnsRig {
	t.Helper()
	ver := "v0.3.0"
	r := &dnsRig{s: ownService(t, &ver), ctx: context.Background()}
	r.core = newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, r.s, r.core)
	if _, err := r.s.Own(r.ctx, OwnRequest{Product: "core", Code: r.core.code()}); err != nil {
		t.Fatal(err)
	}
	r.dnsA = newOwnedNode(t, ownerclaim.EasyDNS, false)
	r.nodeB = newOwnedNode(t, ownerclaim.EasyDNS, false)
	r.fp = Fingerprint(r.dnsA.srv.Certificate().Raw)
	r.fpB = Fingerprint(otherServer(t).Certificate().Raw) // httptest servers share one certificate
	// Both DNS nodes are the DNS pair's nodes at 127.0.0.1 (different ports).
	if _, err := r.s.o.DB.ExecContext(r.ctx, `UPDATE nodes SET mgmt_address = '127.0.0.1' WHERE pair_id = (SELECT id FROM pairs WHERE kind = 'dns')`); err != nil {
		t.Fatal(err)
	}
	port := func(n *ownedNode) int {
		ap := netip.MustParseAddrPort(strings.TrimPrefix(n.srv.URL, "https://"))
		return int(ap.Port())
	}
	r.expire = time.Now().Add(time.Hour)
	r.core.mu.Lock()
	r.core.transfer = map[string]any{"code": r.dnsA.code(), "fingerprint": r.fp, "address": net.JoinHostPort("127.0.0.1", strconv.Itoa(port(r.dnsA))),
		"node": "a", "expires_at": r.expire}
	r.core.easydnsNodes = []map[string]any{
		{"node": "a", "management": "127.0.0.1", "port": port(r.dnsA), "fingerprint": r.fp},
		{"node": "b", "management": "127.0.0.1", "port": port(r.nodeB), "fingerprint": r.fpB},
	}
	r.core.mu.Unlock()
	return r
}

// The transfer: the core makes the code, EasyManager shows the fingerprint,
// claims only for the one the operator confirmed, and owns EasyDNS itself.
func TestOwnEasyDNSByTransfer(t *testing.T) {
	r := newDNSRig(t)
	s, ctx := r.s, r.ctx
	if o := stateOf(t, s, "dns"); o.State != OwnerStateThroughCore || o.Label != "Owned Through the Core" {
		t.Fatalf("before: %+v", o)
	}
	// No transfer open, a wrong or a malformed fingerprint: nothing is claimed.
	var ie *InputError
	if _, err := s.Own(ctx, OwnRequest{Product: "dns", Fingerprint: r.fp}); !errors.As(err, &ie) {
		t.Errorf("no transfer: %v", err)
	}
	tr, err := s.TransferDNS(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Fingerprint != r.fp || tr.Node != "a" || tr.Address != r.core.transfer["address"] || !tr.ExpiresAt.Equal(r.expire) {
		t.Fatalf("transfer: %+v", tr)
	}
	if r.core.transfers != 1 {
		t.Fatalf("the core was asked %d times", r.core.transfers)
	}
	if _, err := s.Own(ctx, OwnRequest{Product: "dns"}); !errors.As(err, &ie) {
		t.Errorf("no fingerprint: %v", err)
	}
	if _, err := s.Own(ctx, OwnRequest{Product: "dns", Fingerprint: r.fpB}); !errors.As(err, &ie) || !strings.Contains(err.Error(), r.fp) {
		t.Errorf("wrong fingerprint: %v", err)
	}
	if r.dnsA.hellos != 0 {
		t.Fatal("EasyDNS was contacted before the fingerprint was confirmed")
	}

	// The confirmed fingerprint (any spelling): the claim.
	res, err := s.Own(ctx, OwnRequest{Product: "dns", Fingerprint: strings.ToLower(strings.ReplaceAll(r.fp, ":", ""))})
	if err != nil {
		t.Fatal(err)
	}
	if res.Ownership.State != OwnerStateOwned || res.Ownership.Label != "Owned" || res.Ownership.TokenPrefix != "abcd1234" || res.RecordError != "" || res.TokenInUse {
		t.Fatalf("result %+v", res)
	}
	if tok, err := s.o.Secrets.Get(ctx, OwnerDNSSecret); err != nil || tok != ownerTok {
		t.Fatalf("stored token %q %v", tok, err)
	}
	if o := stateOf(t, s, "dns"); o.State != OwnerStateOwned || o.Label != "Owned" || !o.RecordOK {
		t.Fatalf("after: %+v", o)
	}
	// The core is still read with its own token, the DNS token is a separate secret.
	if o := stateOf(t, s, "core"); o.State != OwnerStateOwned {
		t.Errorf("core: %+v", o)
	}
	// EasyDNS's record has only the fields its PUT /owner takes.
	r.dnsA.mu.Lock()
	body := r.dnsA.putBodies[len(r.dnsA.putBodies)-1]
	r.dnsA.mu.Unlock()
	if len(body) != 5 || body["product"] != "easymanager" || body["name"] != "EASYMANAGER-00101" {
		t.Errorf("EasyDNS record %v", body)
	}
	// The code is spent: a second claim is refused locally, and the pending code is gone.
	if _, err := s.Own(ctx, OwnRequest{Product: "dns", Fingerprint: r.fp}); !errors.Is(err, ErrOwned) {
		t.Errorf("second claim: %v", err)
	}
	if _, err := s.TransferDNS(ctx); !errors.Is(err, ErrOwned) {
		t.Errorf("transfer while owned: %v", err)
	}

	// The console goes straight to EasyDNS with its own owner SSO, not
	// through the core's relay; the second node was named by the core.
	tg, err := s.ConsoleTarget(ctx, "dns-a")
	if err != nil || !tg.Known || tg.Base != r.dnsA.srv.URL || tg.Pin != r.fp {
		t.Fatalf("dns-a: %+v %v", tg, err)
	}
	tk, err := s.ConsoleSignIn(ctx, tg, ConsoleUser{Name: "ana", DisplayName: "Ana", Roles: []string{"operator"}}, "/zones")
	if err != nil || tk.Base != r.dnsA.srv.URL || tk.Pin != r.fp || tk.Path != "/sso?ticket=t1" {
		t.Fatalf("ticket %+v %v", tk, err)
	}
	r.dnsA.mu.Lock()
	sso := r.dnsA.ssoBodies
	r.dnsA.mu.Unlock()
	r.core.mu.Lock()
	relays := len(r.core.dnsBody)
	r.core.mu.Unlock()
	if len(sso) != 1 || sso[0]["user"] != "ana" || sso[0]["role"] != "operator" || sso[0]["return_to"] != "/zones" || relays != 0 {
		t.Errorf("sso %v, relays %d", sso, relays)
	}
	tb, err := s.ConsoleTarget(ctx, "dns-b")
	if err != nil || !tb.Known || tb.Base != r.nodeB.srv.URL || tb.Pin != r.fpB {
		t.Fatalf("dns-b: %+v %v", tb, err)
	}
	// Open uses the owner SSO too.
	op, err := s.Open(ctx, OpenRequest{Product: "dns", User: "ana", Roles: []string{"admin"}})
	if err != nil || !op.SSO {
		t.Fatalf("open: %+v %v", op, err)
	}

	// Rotation uses EasyDNS's own path; release asks EasyDNS and forgets the token.
	if o, err := s.Rotate(ctx, "dns"); err != nil || o.TokenPrefix != "ffff0000" {
		t.Fatalf("rotate: %+v %v", o, err)
	}
	if r.dnsA.rotated != 1 {
		t.Errorf("rotations: %d", r.dnsA.rotated)
	}
	rel, err := s.Release(ctx, "dns")
	if err != nil || !rel.OnNode || !strings.Contains(rel.Note, "core owns it again") {
		t.Fatalf("release: %+v %v", rel, err)
	}
	if o := stateOf(t, s, "dns"); o.State != OwnerStateThroughCore || o.Label != "Owned Through the Core" {
		t.Errorf("after the release: %+v", o)
	}
	if _, err := s.o.Secrets.Get(ctx, OwnerDNSSecret); err == nil {
		t.Error("the DNS owner token is still stored")
	}
	// Back to the relay through the core.
	if tg, _ = s.ConsoleTarget(ctx, "dns-b"); tg.Known {
		t.Error("a learned EasyDNS node outlived the release")
	}
}

// A transfer code that expired is refused before EasyDNS is contacted; the
// core without EasyDNS gives a clear error; the core must be owned.
func TestEasyDNSTransferRefusals(t *testing.T) {
	r := newDNSRig(t)
	s, ctx := r.s, r.ctx
	if _, err := s.TransferDNS(ctx); err != nil {
		t.Fatal(err)
	}
	s.o.Now = func() time.Time { return r.expire.Add(time.Minute) }
	var ie *InputError
	if _, err := s.Own(ctx, OwnRequest{Product: "dns", Fingerprint: r.fp}); !errors.As(err, &ie) || !strings.Contains(err.Error(), "expired") {
		t.Errorf("expired: %v", err)
	}
	if r.dnsA.hellos != 0 {
		t.Error("EasyDNS was contacted with an expired code")
	}
	// The core owns no EasyDNS: its refusal comes through.
	r.core.mu.Lock()
	r.core.transfer = nil
	r.core.mu.Unlock()
	var or *OwnerRefused
	if _, err := s.TransferDNS(ctx); !errors.As(err, &or) || or.Status != 409 {
		t.Errorf("not adopted: %v", err)
	}
	// A core EasyManager does not own cannot transfer.
	ver := "v0.3.0"
	s2 := ownService(t, &ver)
	adoptNode(t, s2, newOwnedNode(t, ownerclaim.EasyOpen5GS, true))
	var no *NotOwnedError
	if _, err := s2.TransferDNS(ctx); !errors.As(err, &no) {
		t.Errorf("core not owned: %v", err)
	}
}

// EasyDNS without an owner: a local owner code, no transfer.
func TestOwnEasyDNSWithALocalCode(t *testing.T) {
	r := newDNSRig(t)
	res, err := r.s.Own(r.ctx, OwnRequest{Product: "dns", Code: r.dnsA.code()})
	if err != nil || res.Ownership.State != OwnerStateOwned {
		t.Fatalf("local code: %+v %v", res, err)
	}
	if r.core.transfers != 0 {
		t.Error("the core was asked for a transfer")
	}
	if _, err := ownerclaim.EasyDNS.ParseCode(r.dnsA.code()); err != nil {
		t.Fatal(err)
	}
}
