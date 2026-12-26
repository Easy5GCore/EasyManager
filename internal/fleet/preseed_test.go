package fleet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"

	"github.com/Easy5GCore/EasyManager/internal/secretstore"
)

// preseedEnv is EasyManager (with its identity calling from callers) and a
// fake product node that was born from the preseed EasyManager made: the
// node's side is ownerclaim's own TakePreseed, run on a temporary seed file.
type preseedEnv struct {
	t     *testing.T
	s     *Service
	n     *ownedNode
	seed  *Seed
	path  string // the preseed file the node took
	extra string // cloud-init's copy of it
	key   string
}

func newPreseedEnv(t *testing.T, callers []string, sp ownerclaim.Spec, product, node string) *preseedEnv {
	t.Helper()
	ver := "1.0.0"
	s := ownService(t, &ver)
	id := s.o.Identity
	s.o.Identity = func() Identity {
		x := id()
		x.Callers = callers
		return x
	}
	n := newOwnedNode(t, sp, product == "core")
	addr := strings.TrimPrefix(n.srv.URL, "https://")
	seed, err := s.MakePreseed(context.Background(), PreseedRequest{Product: product, Node: node, Address: addr})
	if err != nil {
		t.Fatal(err)
	}
	// The node's first start: the seed file (with cloud-init's copy) becomes the offer and is shredded.
	b, err := seed.Answers.OwnerPreseed.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	e := &preseedEnv{t: t, s: s, n: n, seed: seed, path: filepath.Join(dir, "owner-preseed.json"), extra: filepath.Join(dir, "user-data.txt"), key: seed.Preseed.Product}
	if err := os.WriteFile(e.path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.extra, b, 0o600); err != nil {
		t.Fatal(err)
	}
	ap := netip.MustParseAddrPort(addr)
	o, err := sp.TakePreseed(e.path, []string{e.extra}, ap, Fingerprint(n.srv.Certificate().Raw), time.Now())
	if err != nil || o == nil {
		t.Fatalf("the node did not take the preseed: %v %v", o, err)
	}
	n.mu.Lock()
	n.offer = o
	n.enforceCaller = true
	n.mu.Unlock()
	return e
}

func (e *preseedEnv) setupSecret(ctx context.Context) (string, error) {
	return e.s.o.Secrets.Get(ctx, setupRef(e.key))
}

// The whole flow with fakes: EasyManager makes the preseed (secret and setup
// token sealed), the node takes it and shreds it, EasyManager claims without
// a code and without an adopted cluster, and ends up with the node's
// authenticated pin and an owner token.
func TestPreseedClaimEndToEnd(t *testing.T) {
	ctx := context.Background()
	e := newPreseedEnv(t, []string{"127.0.0.1"}, ownerclaim.EasyOpen5GS, "core", "")
	// The seed holds a verifier and a hash, and nothing that opens the node.
	sum := sha256.Sum256([]byte(mustGet(t, e.s, setupRef("core"))))
	if e.seed.Answers.SetupTokenSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("the seed's setup token hash is not the hash of the setup token EasyManager keeps")
	}
	secret := mustGet(t, e.s, secretRef("core"))
	for _, leak := range []string{secret, mustGet(t, e.s, setupRef("core"))} {
		b, _ := e.seed.Answers.OwnerPreseed.Marshal()
		if strings.Contains(string(b), leak) {
			t.Fatal("the preseed carries a secret")
		}
	}
	if got := e.seed.Answers.OwnerPreseed.CallerAddresses; len(got) != 1 || got[0] != "127.0.0.1" {
		t.Fatalf("caller addresses: %v", got)
	}
	// The node shredded the file and cloud-init's copy.
	for _, f := range []string{e.path, e.extra} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s survived", f)
		}
	}
	// The secrets are sealed in the store, not in the clear in the table.
	var n int
	if err := e.s.o.DB.QueryRow(`SELECT COUNT(*) FROM secrets WHERE name = ? AND ciphertext LIKE ?`, secretRef("core"), "%"+secret+"%").Scan(&n); err != nil || n != 0 {
		t.Fatalf("the secret is in the clear: %d %v", n, err)
	}
	ps, err := e.s.Preseeds(ctx)
	if err != nil || len(ps) != 1 || ps[0].State != PreseedPending || ps[0].Product != "core" {
		t.Fatalf("pending: %+v %v", ps, err)
	}

	res, err := e.s.ClaimPreseeded(ctx, "core", "", 0)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if res.Ownership.State != OwnerStateOwned && res.Ownership.TokenPrefix != "abcd1234" {
		t.Fatalf("ownership: %+v", res.Ownership)
	}
	e.s.mu.Lock()
	st := e.s.owners["core"]
	e.s.mu.Unlock()
	if st == nil || st.token != ownerTok {
		t.Fatalf("owner state: %+v", st)
	}
	wantPin, _ := ownerclaim.NormFingerprint(Fingerprint(e.n.srv.Certificate().Raw))
	if st.nodePin != wantPin || st.nodeURL != e.seed.Preseed.URL {
		t.Fatalf("pin %q url %q, want %q %q", st.nodePin, st.nodeURL, wantPin, e.seed.Preseed.URL)
	}
	if tok, err := e.s.o.Secrets.Get(ctx, OwnerCoreSecret); err != nil || tok != ownerTok {
		t.Fatalf("owner token secret: %q %v", tok, err)
	}
	// The one-time secret is gone, the preseed ended, the setup token stays for the first administrator.
	if _, err := e.s.o.Secrets.Get(ctx, secretRef("core")); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("the preseed secret survived the claim: %v", err)
	}
	if ps, _ := e.s.Preseeds(ctx); len(ps) != 0 {
		t.Fatalf("the preseed row survived: %+v", ps)
	}
	if tok, err := e.setupSecret(ctx); err != nil || tok == "" {
		t.Fatalf("the setup token is gone: %v", err)
	}
	// EasyManager's record reached the node with the owner token.
	if rec := e.n.lastPut(); rec.Product != "easymanager" || len(rec.CallerAddresses) != 1 {
		t.Fatalf("record: %+v", rec)
	}
	// A second claim has nothing to claim with.
	if _, err := e.s.ClaimPreseeded(ctx, "core", "", 0); !errors.Is(err, ErrOwned) {
		t.Fatalf("second claim: %v", err)
	}
}

func mustGet(t *testing.T, s *Service, name string) string {
	t.Helper()
	v, err := s.o.Secrets.Get(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The node refuses a claim from an address the preseed does not name, and
// that does not burn the offer: with the right address the claim works.
func TestPreseedCallerEnforced(t *testing.T) {
	ctx := context.Background()
	// EasyManager says it calls from 192.0.2.50, but the fake node sees 127.0.0.1.
	e := newPreseedEnv(t, []string{"192.0.2.50"}, ownerclaim.EasyIMS, "ims", "")
	for i := 0; i < 3; i++ {
		_, err := e.s.ClaimPreseeded(ctx, "ims", "", 0)
		var or *OwnerRefused
		if !errors.As(err, &or) || or.Status != 403 || or.Code != "owner.caller_not_allowed" {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if e.n.callerRefused < 3 {
		t.Fatalf("the node saw %d refused claims", e.n.callerRefused)
	}
	if st := stateOf(t, e.s, "ims"); st.State == OwnerStateOwned {
		t.Fatal("a refused caller owns the node")
	}
	ps, _ := e.s.Preseeds(ctx)
	if len(ps) != 1 || !strings.Contains(ps[0].LastError, "caller") && !strings.Contains(ps[0].LastError, "allow") {
		t.Fatalf("the refusal is not shown on the preseed: %+v", ps)
	}
	if e.n.offer.Burnt || e.n.offer.Failures != 0 {
		t.Fatalf("the offer was counted against: %+v", e.n.offer)
	}
	// The address EasyManager really calls from is the one the node sees.
	e.n.mu.Lock()
	e.n.enforceCaller = false
	e.n.mu.Unlock()
	if _, err := e.s.ClaimPreseeded(ctx, "ims", "", 0); err != nil {
		t.Fatalf("claim after the caller check passed: %v", err)
	}
}

// The poller claims a pending preseed once the node answers, and nothing else.
func TestPreseedPoller(t *testing.T) {
	ctx := context.Background()
	e := newPreseedEnv(t, []string{"127.0.0.1"}, ownerclaim.EasyDNS, "dns", "")
	e.s.pollPreseeds(ctx)
	if st := stateOf(t, e.s, "dns"); st.State != OwnerStateOwned {
		t.Fatalf("the poller did not claim the node that answers: %+v", st)
	}
	if ps, _ := e.s.Preseeds(ctx); len(ps) != 0 {
		t.Fatalf("pending after the claim: %+v", ps)
	}
	// A node that is not up yet is left alone, with no job and no error.
	ver := "1"
	s := ownService(t, &ver)
	id := s.o.Identity
	s.o.Identity = func() Identity { x := id(); x.Callers = []string{"127.0.0.1"}; return x }
	if _, err := s.MakePreseed(ctx, PreseedRequest{Product: "ims", Address: "127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	s.pollPreseeds(ctx)
	ps, _ := s.Preseeds(ctx)
	if len(ps) != 1 || ps[0].LastError != "" || ps[0].LastTry != nil {
		t.Fatalf("a node that is not up: %+v", ps)
	}
}

// An expired preseed is refused, and its secret does not outlive it.
func TestPreseedExpiry(t *testing.T) {
	ctx := context.Background()
	ver := "1"
	s := ownService(t, &ver)
	id := s.o.Identity
	s.o.Identity = func() Identity { x := id(); x.Callers = []string{"127.0.0.1"}; return x }
	if _, err := s.MakePreseed(ctx, PreseedRequest{Product: "core", Address: "192.0.2.30"}); err != nil {
		t.Fatal(err)
	}
	s.o.Now = func() time.Time { return time.Now().Add(3 * time.Hour) }
	ps, _ := s.Preseeds(ctx)
	if len(ps) != 1 || ps[0].State != PreseedExpired {
		t.Fatalf("state: %+v", ps)
	}
	var ie *InputError
	if _, err := s.ClaimPreseeded(ctx, "core", "", 0); !errors.As(err, &ie) || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("claim: %v", err)
	}
	s.pollPreseeds(ctx)
	if _, err := s.o.Secrets.Get(ctx, secretRef("core")); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("the secret outlived the preseed: %v", err)
	}
}

// Inputs: the address forms, the ePDG's node, no known callers, nothing pending, drop.
func TestPreseedInputs(t *testing.T) {
	ctx := context.Background()
	for in, want := range map[string]string{
		"192.0.2.30":              "https://192.0.2.30:8443",
		"192.0.2.30:9443":         "https://192.0.2.30:9443",
		"https://192.0.2.30":      "https://192.0.2.30:8443",
		"https://192.0.2.30:9443": "https://192.0.2.30:9443",
		"[2001:db8::30]":          "https://[2001:db8::30]:8443",
		"core.example.test":       "https://core.example.test:8443",
	} {
		if got, err := normNodeURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "http://192.0.2.30", "https://u:p@192.0.2.30", "192.0.2.30/x"} {
		if _, err := normNodeURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	ver := "1"
	s := ownService(t, &ver)
	id := s.o.Identity
	// No known callers: the node would take a claim from anywhere.
	s.o.Identity = func() Identity { x := id(); x.Callers = nil; return x }
	var ie *InputError
	if _, err := s.MakePreseed(ctx, PreseedRequest{Product: "core", Address: "192.0.2.30"}); !errors.As(err, &ie) || !strings.Contains(err.Error(), "addresses it calls") {
		t.Fatalf("no callers: %v", err)
	}
	s.o.Identity = func() Identity { x := id(); x.Callers = []string{"192.0.2.50"}; return x }
	for _, req := range []PreseedRequest{{Product: "epdg", Address: "192.0.2.30"}, {Product: "core", Node: "a", Address: "192.0.2.30"}, {Product: "bogus", Address: "192.0.2.30"}} {
		if _, err := s.MakePreseed(ctx, req); !errors.As(err, &ie) {
			t.Errorf("%+v: %v", req, err)
		}
	}
	seed, err := s.MakePreseed(ctx, PreseedRequest{Product: "epdg", Node: "b", Address: "192.0.2.31"})
	if err != nil || seed.Preseed.Product != "epdg-b" {
		t.Fatalf("epdg node: %+v %v", seed, err)
	}
	if _, err := s.ClaimPreseeded(ctx, "ims", "", 0); !errors.Is(err, ErrNoPreseed) {
		t.Fatalf("nothing pending: %v", err)
	}
	if err := s.DropPreseed(ctx, "epdg", "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.o.Secrets.Get(ctx, secretRef("epdg-b")); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("drop left the secret: %v", err)
	}
	if _, err := s.o.Secrets.Get(ctx, setupRef("epdg-b")); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("drop left the setup token: %v", err)
	}
	if err := s.DropPreseed(ctx, "epdg", "b"); !errors.Is(err, ErrNoPreseed) {
		t.Fatalf("second drop: %v", err)
	}
}

// What EasyManager puts in the answer file is what the installer's parser
// takes: the file the parser makes from it is a preseed the node accepts.
func TestPreseedAnswersRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	ctx := context.Background()
	ver := "1"
	s := ownService(t, &ver)
	id := s.o.Identity
	s.o.Identity = func() Identity { x := id(); x.Callers = []string{"192.0.2.50", "198.51.100.0/24"}; return x }
	seed, err := s.MakePreseed(ctx, PreseedRequest{Product: "ims", Address: "192.0.2.31"})
	if err != nil {
		t.Fatal(err)
	}
	answers, err := json.Marshal(seed.Answers)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "answers.json")
	if err := os.WriteFile(file, answers, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `. ../../packaging/answers.sh && answers_load "$1" && answers_py preseed "$1"`
	cmd := exec.Command("bash", "-c", script, "bash", file)
	cmd.Env = append(os.Environ(), "ANS_PRODUCT=easyims", "ANS_SUPPORTED=listen port hostname timezone setup_token_sha256 owner_preseed release")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the installer's parser refused EasyManager's answers: %v\n%s", err, out)
	}
	p, err := ownerclaim.EasyIMS.ParsePreseed(out, time.Now())
	if err != nil {
		t.Fatalf("the node refuses what the installer wrote: %v\n%s", err, out)
	}
	if p.Verifier != seed.Answers.OwnerPreseed.Verifier || p.Manager.Name != seed.Answers.OwnerPreseed.Manager.Name ||
		strings.Join(p.CallerAddresses, ",") != "192.0.2.50,198.51.100.0/24" || !p.NotAfter.Equal(seed.Answers.OwnerPreseed.NotAfter) {
		t.Fatalf("the preseed changed on the way: %+v vs %+v", p, seed.Answers.OwnerPreseed)
	}
}
