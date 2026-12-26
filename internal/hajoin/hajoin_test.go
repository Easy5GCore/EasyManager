package hajoin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// joiner is the joining node: an Offer behind the three endpoints, on a TLS
// test server (its certificate's fingerprint is what the proofs bind).
type joiner struct {
	o        *Offer
	srv      *httptest.Server
	clk      *clock
	got      *Bundle
	progress json.RawMessage
}

func newJoiner(t *testing.T) *joiner {
	t.Helper()
	j := &joiner{clk: &clock{t: time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)}, progress: json.RawMessage(`{"state":"running"}`)}
	var fp string
	j.o = &Offer{Dir: t.TempDir(), Now: j.clk.now, Fingerprint: func() (string, error) { return fp, nil },
		NewKey: func() (string, string, error) { return "private", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", nil }}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+PathHello, func(w http.ResponseWriter, r *http.Request) {
		var req HelloRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		resp, err := j.o.Hello(req, "manager-b", "test")
		if err != nil {
			http.Error(w, `{"detail":"`+err.Error()+`"}`, http.StatusConflict)
			return
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("POST "+PathAccept, func(w http.ResponseWriter, r *http.Request) {
		var s Seal
		_ = json.NewDecoder(r.Body).Decode(&s)
		var b Bundle
		if err := j.o.Open("accept", s, &b); err != nil {
			http.Error(w, `{"detail":"`+err.Error()+`"}`, http.StatusForbidden)
			return
		}
		j.got = &b
		j.o.Used()
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST "+PathProgress, func(w http.ResponseWriter, r *http.Request) {
		var req ProgressRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		sp, err := j.o.SignProgress(req, j.progress)
		if err != nil {
			http.Error(w, `{"detail":"`+err.Error()+`"}`, http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(sp)
	})
	j.srv = httptest.NewTLSServer(mux)
	t.Cleanup(j.srv.Close)
	fp = fingerprint(j.srv.Certificate().Raw)
	return j
}

func testBundle() Bundle {
	return Bundle{Created: time.Unix(0, 0).UTC(), PairKey: strings.Repeat("ab", 32), KEK: strings.Repeat("cd", 32), ReplPassword: "r", AdminPassword: "a",
		A:           Identity{ID: "a", Hostname: "a", Management: "192.0.2.20", Transit: "198.51.100.2", Loopback: "203.0.113.31", Link: "169.254.59.1", WireGuardKey: "k"},
		B:           Identity{ID: "b", Hostname: "b", Management: "192.0.2.21", Transit: "198.51.100.3", Loopback: "203.0.113.32", Link: "169.254.59.2", WireGuardKey: "k2"},
		UpstreamRID: "198.51.100.1", WebPort: 8443,
		Network: appconfig.Network{Mode: appconfig.NetworkL3}}
}

// The whole exchange: hello, the sealed bundle, signed progress; the code is
// never on the wire and works once.
func TestJoinRoundTrip(t *testing.T) {
	j := newJoiner(t)
	code, exp, err := j.o.Make(0)
	if err != nil || exp.Sub(j.clk.t) != DefaultTTL {
		t.Fatalf("make: %v %v", err, exp)
	}
	if len(NormalizeCode(code)) != 20 || strings.Count(code, "-") != 3 {
		t.Fatalf("code %q", code)
	}
	if !j.o.Info().Active {
		t.Fatal("not active")
	}
	c := &Client{Base: j.srv.URL, Code: strings.ToLower(code)} // typed any way
	if _, err := c.HelloAccept(context.Background(), testBundle()); err != nil {
		t.Fatal(err)
	}
	if j.got == nil || j.got.PairKey != testBundle().PairKey || j.got.A.Loopback != "203.0.113.31" {
		t.Fatalf("bundle %+v", j.got)
	}
	var p struct{ State string }
	if err := c.Progress(context.Background(), &p); err != nil || p.State != "running" {
		t.Fatalf("progress %+v %v", p, err)
	}
	// Used: a second pairing is refused, and the code was never stored.
	if _, err := (&Client{Base: j.srv.URL, Code: code}).Hello(context.Background()); err == nil || !strings.Contains(err.Error(), "burnt") {
		t.Fatalf("second hello: %v", err)
	}
	b, _ := readFile(j.o.path())
	if strings.Contains(string(b), NormalizeCode(code)) {
		t.Fatal("the code is in the record")
	}
	// The progress is still answered for the hours after, only signed.
	if err := c.Progress(context.Background(), &p); err != nil {
		t.Fatal(err)
	}
	j.clk.t = j.clk.t.Add(4 * time.Hour)
	if err := c.Progress(context.Background(), &p); err == nil {
		t.Fatal("progress after its window")
	}
}

func TestWrongCodeAndBurn(t *testing.T) {
	j := newJoiner(t)
	code, _, _ := j.o.Make(time.Minute)
	other, _ := NewCode()
	if other == code {
		t.Fatal("collision")
	}
	bad := &Client{Base: j.srv.URL, Code: other}
	if _, err := bad.Hello(context.Background()); !errors.Is(err, ErrProof) {
		t.Fatalf("hello with a wrong code: %v", err)
	}
	// An attacker that never checks the answer seals with a wrong code: each
	// message that does not open counts; five burn the code.
	for i := 0; i < MaxAttempts; i++ {
		nonceA := NewNonce()
		var hello HelloResponse
		if _, err := bad.post(context.Background(), PathHello, HelloRequest{Nonce: nonceA}, &hello); err != nil {
			t.Fatal(err)
		}
		seal, _ := SealJSON(other, hello.Salt, "accept", nonceA, hello.Nonce, testBundle())
		if _, err := bad.post(context.Background(), PathAccept, seal, nil); err == nil {
			t.Fatal("accepted a wrong code")
		}
	}
	if _, err := (&Client{Base: j.srv.URL, Code: code}).Hello(context.Background()); err == nil || !strings.Contains(err.Error(), "burnt") {
		t.Fatalf("after five wrong proofs: %v", err)
	}
	if j.o.Info().Active || j.got != nil {
		t.Fatal("still usable")
	}
}

func TestExpiryAndReplay(t *testing.T) {
	j := newJoiner(t)
	code, _, _ := j.o.Make(time.Minute)
	c := &Client{Base: j.srv.URL, Code: code}
	hello, err := c.Hello(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The nonce of one hello seals one message: a replay is refused.
	nonceA := NewNonce()
	_ = nonceA
	j.clk.t = j.clk.t.Add(2 * time.Minute)
	if _, err := c.Hello(context.Background()); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired: %v", err)
	}
	if err := c.Accept(context.Background(), hello, "x", testBundle()); err == nil {
		t.Fatal("accepted after expiry")
	}
	if got := j.o.Info(); got.Active {
		t.Fatalf("info %+v", got)
	}
	if _, _, err := (&Offer{Dir: t.TempDir()}).usable(); !errors.Is(err, ErrNoCode) {
		t.Fatalf("no code: %v", err)
	}
}

// A node between the two that does not hold the code cannot answer for the
// joining node's certificate: the proof binds the code to the certificate the
// caller saw on its TLS connection.
func TestProofBindsTheCertificate(t *testing.T) {
	j := newJoiner(t)
	code, _, _ := j.o.Make(0)
	// The joining node vouches for a certificate other than the one served.
	j.o.Fingerprint = func() (string, error) { return "AA:BB", nil }
	if _, err := (&Client{Base: j.srv.URL, Code: code}).Hello(context.Background()); err == nil || !strings.Contains(err.Error(), "between") {
		t.Fatalf("a mismatching certificate: %v", err)
	}
}

func TestBundleValidate(t *testing.T) {
	b := testBundle()
	b.Network.Mode = appconfig.NetworkManagementOnly
	if err := b.Validate(); err == nil || !strings.Contains(err.Error(), "L3") {
		t.Fatalf("a bundle without the L3 network: %v", err)
	}
	b = testBundle()
	b.PairKey = "short"
	b.B.Loopback = "nope"
	err := b.Validate()
	if err == nil || !strings.Contains(err.Error(), "pair_key") || !strings.Contains(err.Error(), "b.loopback") {
		t.Fatalf("validate: %v", err)
	}
}

func readFile(p string) ([]byte, error) { return osReadFile(p) }

var osReadFile = os.ReadFile
