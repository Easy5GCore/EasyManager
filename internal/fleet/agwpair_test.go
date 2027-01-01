package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

const testJoinCode = "ABCD-EFGH-JKMN-PQRS-TVWX"

// fakeAgwPair is two gateway nodes' pairing APIs.
type fakeAgwPair struct {
	paired  map[string]bool
	phase   string // node a's session phase ("" none)
	checkOK bool
	calls   []string
	started agwHAPairStart
	now     time.Time
}

func (f *fakeAgwPair) Now() time.Time { return f.now }
func (f *fakeAgwPair) Sleep(_ context.Context, d time.Duration) error {
	f.now = f.now.Add(d)
	if f.phase == "running" {
		f.phase, f.paired["b"] = "done", true
	}
	return nil
}

func (f *fakeAgwPair) AgwOwnedNodes() []string { return []string{"a", "b"} }

func (f *fakeAgwPair) AgwCallTimeout(ctx context.Context, n, method, path string, in, out any, _ time.Duration) error {
	return f.AgwCall(ctx, n, method, path, in, out)
}

func (f *fakeAgwPair) AgwCall(_ context.Context, n, method, path string, in, out any) error {
	f.calls = append(f.calls, n+" "+method+" "+path)
	role := map[string]string{"a": "active", "b": "standby"}
	session := func() map[string]any {
		return map[string]any{"phase": f.phase, "stage": "join", "peer_address": "192.0.2.12", "error": "boom " + testJoinCode,
			"checks": []map[string]any{{"name": "Same product and version", "ok": f.checkOK, "detail": "d"}}}
	}
	var v any
	switch method + " " + path {
	case "GET " + agwHAStatusPath:
		st := map[string]any{}
		if f.paired[n] {
			st = map[string]any{"role": role[n], "eligible": n == "b" && f.phase != "failed"}
		}
		v = map[string]any{"paired": f.paired[n], "status": st}
	case "GET " + agwPairingPath:
		if n == "b" && f.paired[n] {
			return &AgwError{Status: 503, Code: "ha.standby"}
		}
		if f.phase != "" {
			v = map[string]any{"session": session()}
		} else {
			v = map[string]any{}
		}
	case "GET " + agwProgressPath:
		v = map[string]any{"state": "running"}
	case "GET /api/v1/settings":
		ip := map[string]string{"a": "192.0.2.11", "b": "192.0.2.12"}[n]
		vals := map[string]string{"NODE_NAME": "agw-" + n, "MGMT_IP": ip, "TRANSIT_IP": "198.51.100." + ip[len(ip)-2:]}
		for _, k := range AgwProfile.MustHave {
			if vals[k] == "" {
				vals[k] = "x"
			}
		}
		v = map[string]any{"values": vals}
	case "POST " + agwOfferPath:
		v = map[string]any{"code": testJoinCode, "fingerprint": "AA:BB"}
	case "POST " + agwSessionPath:
		f.started, f.phase = in.(agwHAPairStart), "checked"
		v = session()
	case "DELETE " + agwSessionPath:
		f.phase = ""
	case "POST " + agwConfirmPath, "POST " + agwRetryPath:
		f.phase, f.paired["a"] = "running", true
		v = session()
	default:
		return errors.New("unexpected " + method + " " + path)
	}
	if out == nil || v == nil {
		return nil
	}
	b, _ := json.Marshal(v)
	return json.Unmarshal(b, out)
}

func newFakeAgwPair() *fakeAgwPair {
	return &fakeAgwPair{paired: map[string]bool{}, checkOK: true, now: time.Unix(0, 0)}
}

func (f *fakeAgwPair) run() (string, error) {
	p := NewAgwPair(f, EpdgBootstrapRequest{
		A: EpdgBootstrapNode{Loopback: "203.0.113.12", LinkIP: "203.0.113.1", UpstreamRID: "192.0.2.1"},
		B: EpdgBootstrapNode{Loopback: "203.0.113.13", LinkIP: "203.0.113.2", UpstreamRID: "192.0.2.1"},
	})
	p.Clock = f
	var out []string
	detail := func(s string) { out = append(out, s) }
	for _, s := range []func(context.Context, func(string)) error{p.preflight, p.offer, p.session, p.confirm, p.wait} {
		if err := s(context.Background(), detail); err != nil {
			return strings.Join(append(out, err.Error()), "\n"), err
		}
	}
	return strings.Join(out, "\n"), nil
}

func (f *fakeAgwPair) called(c string) bool {
	for _, x := range f.calls {
		if x == c {
			return true
		}
	}
	return false
}

func TestAgwPairHappyPathThenAgain(t *testing.T) {
	f := newFakeAgwPair()
	log, err := f.run()
	if err != nil {
		t.Fatal(err)
	}
	s := f.started
	if s.Mode != "pair" || s.PeerAddress != "192.0.2.12" || s.Code != testJoinCode || s.Fingerprint != "AA:BB" || s.UpstreamRID != "192.0.2.1" ||
		s.Own.Link != "203.0.113.1" || s.Peer.Loopback != "203.0.113.13" || s.Own.Transit == s.Peer.Transit {
		t.Errorf("session request: %+v", s)
	}
	if strings.Contains(log, testJoinCode) {
		t.Error("the job log holds the join code")
	}
	f.calls = nil
	if _, err := f.run(); err != nil {
		t.Fatal(err)
	}
	if f.called("b POST "+agwOfferPath) || f.called("a POST "+agwSessionPath) {
		t.Errorf("a made pair was paired again: %v", f.calls)
	}
}

func TestAgwPairResumesAFailedJoin(t *testing.T) {
	for _, bPaired := range []bool{false, true} {
		f := newFakeAgwPair()
		f.phase, f.paired["a"], f.paired["b"] = "failed", true, bPaired
		if _, err := f.run(); err != nil {
			t.Fatal(err)
		}
		if !f.called("a POST "+agwRetryPath) || f.called("b POST "+agwOfferPath) {
			t.Errorf("b paired %t: %v", bPaired, f.calls)
		}
	}
}

func TestAgwPairFailedCheck(t *testing.T) {
	f := newFakeAgwPair()
	f.checkOK = false
	log, err := f.run()
	if err == nil || !strings.Contains(err.Error(), "Same product and version") {
		t.Fatalf("err: %v", err)
	}
	if !f.called("a DELETE "+agwSessionPath) || f.called("a POST "+agwConfirmPath) || strings.Contains(log, testJoinCode) {
		t.Errorf("calls %v, log %s", f.calls, log)
	}
}
