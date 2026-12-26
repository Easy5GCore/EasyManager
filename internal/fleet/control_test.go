package fleet

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// twoCores serves a core pair on 127.0.0.1 (node a) and 127.0.0.2 (node b),
// one port, as two nodes of a pair share the API port. Their cluster views
// name the nodes by those addresses. activeLetter is the pair's active node.
func twoCores(t *testing.T, activeLetter string) (a, b *fakeCore) {
	t.Helper()
	la, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback listener:", err)
	}
	_, port, _ := net.SplitHostPort(la.Addr().String())
	lb, err := net.Listen("tcp", "127.0.0.2:"+port)
	if err != nil {
		la.Close()
		t.Skip("127.0.0.2 is not available:", err)
	}
	a, b = newFakeCoreOn(t, la), newFakeCoreOn(t, lb)
	m := fixture("active")
	core := &m.Pairs[0]
	core.Active = activeLetter
	core.Nodes[0].Management, core.Nodes[1].Management = "127.0.0.1", "127.0.0.2"
	core.Nodes[0].Role, core.Nodes[1].Role = "standby", "standby"
	for i := range core.Nodes {
		if core.Nodes[i].ID == activeLetter {
			core.Nodes[i].Role = "active"
		}
	}
	for _, f := range []*fakeCore{a, b} {
		f.set(m, 200)
	}
	a.letter, b.letter = "a", "b"
	// The standby serves the cluster view and 503s the rest.
	a.standby, b.standby = activeLetter != "a", activeLetter != "b"
	return a, b
}

func TestOtherCoreNodeIsRecordedAndMustBeConfirmed(t *testing.T) {
	s, _ := newService(t)
	a, b := twoCores(t, "a")
	adopt(t, s, a)
	ctx := context.Background()
	v, _ := s.View(ctx)
	if len(v.Core.Nodes) != 2 || v.Core.Nodes[1].URL != b.srv.URL || v.Core.Nodes[1].Pinned || !v.Core.Waiting || v.Core.Reading != "a" {
		t.Fatalf("core access %+v", v.Core)
	}
	if n := v.Pairs[0].Nodes[1]; n.APIURL != b.srv.URL || n.CertPin != "" {
		t.Errorf("node b %+v", n)
	}
	// Nothing is sent to the unconfirmed node, not even by a poll.
	before := b.requests.Load()
	s.Poll(ctx)
	if b.requests.Load() != before {
		t.Fatal("the unconfirmed node was called")
	}
	// A wrong letter, a wrong fingerprint, then the right one.
	var ie *InputError
	if _, _, err := s.ProbeOther(ctx, "a"); !errors.As(err, &ie) {
		t.Errorf("probe of the adopted node: %v", err)
	}
	u, cert, err := s.ProbeOther(ctx, "b")
	if err != nil || u != b.srv.URL || cert.Fingerprint != b.fingerprint() {
		t.Fatalf("probe: %s %+v %v", u, cert, err)
	}
	if b.requests.Load() != before {
		t.Fatal("the probe sent a request")
	}
	if _, err := s.PinOther(ctx, "b", Fingerprint(otherServer(t).Certificate().Raw)); !errors.Is(err, ErrPinChanged) {
		t.Errorf("wrong fingerprint: %v", err)
	}
	if _, err := s.PinOther(ctx, "b", cert.Fingerprint); err != nil {
		t.Fatal(err)
	}
	s.Poll(ctx)
	v, _ = s.View(ctx)
	if !v.Core.Nodes[1].Pinned || v.Core.Waiting || v.Pairs[0].Nodes[1].CertPin != cert.Fingerprint {
		t.Fatalf("after the pin: %+v", v.Core)
	}
	// The pin survives polls and a restart.
	s.Poll(ctx)
	s2 := New(s.o)
	if err := s2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if v, _ = s2.View(ctx); !v.Core.Nodes[1].Pinned {
		t.Error("the pin was lost at a restart")
	}
}

func TestReadsMoveToTheActiveCoreNode(t *testing.T) {
	s, _ := newService(t)
	// Adopted through the standby node a; node b is active.
	a, b := twoCores(t, "b")
	adopt(t, s, a)
	ctx := context.Background()
	v, _ := s.View(ctx)
	if v.Core.Reading != "a" {
		t.Fatalf("reading %q", v.Core.Reading)
	}
	_, cert, _ := s.ProbeOther(ctx, "b")
	if _, err := s.PinOther(ctx, "b", cert.Fingerprint); err != nil {
		t.Fatal(err)
	}
	s.Poll(ctx)
	v, _ = s.View(ctx)
	if v.Core.Reading != "b" || !v.Live.OK {
		t.Fatalf("after the poll: reading %q ok %v", v.Core.Reading, v.Live.OK)
	}
	// The active node b goes silent: the poll moves to a, which still serves the view.
	b.set(fixture("active"), 500)
	b.mu.Lock()
	b.status = 503
	b.mu.Unlock()
	s.Poll(ctx)
	if v, _ = s.View(ctx); !v.Live.OK || v.Live.Failures != 0 {
		t.Fatalf("failover read: %+v", v.Live)
	}
}

func TestSwitchoverGoesToTheActiveNodeAndFallsBackFrom503(t *testing.T) {
	s, _ := newService(t)
	a, b := twoCores(t, "b")
	adopt(t, s, a)
	ctx := context.Background()
	// Only the standby is pinned: its 503 is the answer.
	out, err := s.Switchover(ctx, "epdg", "a")
	var ce *CoreError
	if !errors.As(err, &ce) || ce.Status != http.StatusServiceUnavailable || out.Via != "" && out.Via != a.srv.URL {
		t.Fatalf("through the standby only: %+v %v", out, err)
	}
	_, cert, _ := s.ProbeOther(ctx, "b")
	if _, err := s.PinOther(ctx, "b", cert.Fingerprint); err != nil {
		t.Fatal(err)
	}
	// Force the standby first: the call falls back once to the active node.
	s.mu.Lock()
	s.reading = a.srv.URL
	s.mu.Unlock()
	out, err = s.Switchover(ctx, "epdg", "a")
	if err != nil || !out.Accepted || out.Via != b.srv.URL {
		t.Fatalf("switchover: %+v %v", out, err)
	}
	a.mu.Lock()
	na := len(a.bodies)
	a.mu.Unlock()
	b.mu.Lock()
	nb, body := len(b.bodies), ""
	if nb > 0 {
		body = b.bodies[0]
	}
	b.mu.Unlock()
	if na != 0 || nb != 1 || !strings.Contains(body, `"pair":"epdg"`) || !strings.Contains(body, `"node":"a"`) {
		t.Fatalf("bodies: standby %d, active %d %s", na, nb, body)
	}
	// The next one goes straight to the node that served.
	if v, _ := s.View(ctx); v.Core.Reading != "b" {
		t.Errorf("reading %q", v.Core.Reading)
	}
	// A following poll is fast for a while.
	if d := s.nextInterval(); d != fastInterval {
		t.Errorf("interval after a switchover: %s", d)
	}
}

func TestSwitchoverIsNeverRepeated(t *testing.T) {
	s, _ := newService(t)
	f := newFakeCore(t)
	adopt(t, s, f)
	ctx := context.Background()
	// The pair refuses: the core's answer, once.
	f.mu.Lock()
	f.switchStatus, f.switchBody = 409, `{"status":409,"code":"ha.cluster_switchover","detail":"the standby is not caught up"}`
	f.mu.Unlock()
	_, err := s.Switchover(ctx, "core", "b")
	var ce *CoreError
	if !errors.As(err, &ce) || ce.Status != 409 || ce.Detail != "the standby is not caught up" {
		t.Fatalf("refusal: %v", err)
	}
	// A server error is not retried either.
	f.mu.Lock()
	f.switchStatus, f.switchBody = 500, `{}`
	f.bodies = nil
	f.mu.Unlock()
	if _, err := s.Switchover(ctx, "core", "b"); !errors.As(err, &ce) || ce.Status != 500 {
		t.Fatalf("500: %v", err)
	}
	f.mu.Lock()
	n := len(f.bodies)
	f.mu.Unlock()
	if n != 1 {
		t.Errorf("the switchover was sent %d times", n)
	}
	// A refused token says what it needs.
	f.mu.Lock()
	f.switchStatus, f.switchBody = 403, `{}`
	f.mu.Unlock()
	_, err = s.Switchover(ctx, "core", "b")
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "ha.write") {
		t.Errorf("403: %v", err)
	}
	var ie *InputError
	if _, err := s.Switchover(ctx, "radio", "b"); !errors.As(err, &ie) {
		t.Errorf("bad pair: %v", err)
	}
	if _, err := s.Switchover(ctx, "core", "c"); !errors.As(err, &ie) {
		t.Errorf("bad node: %v", err)
	}
	if _, err := s.Forget(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Switchover(ctx, "core", "b"); !errors.Is(err, ErrNotAdopted) {
		t.Errorf("without a cluster: %v", err)
	}
}

func TestFailoverRules(t *testing.T) {
	if !failsOver(errors.New("connection refused")) || !failsOver(&CoreError{Status: 503}) || failsOver(&CoreError{Status: 403}) || failsOver(&CoreError{Status: 401}) {
		t.Error("read failover rule")
	}
	if switchFailsOver(errors.New("timeout")) || !switchFailsOver(&CoreError{Status: 503}) || switchFailsOver(&CoreError{Status: 500}) ||
		!switchFailsOver(&net.OpError{Op: "dial"}) || switchFailsOver(&net.OpError{Op: "read"}) {
		t.Error("switchover failover rule")
	}
}

func TestAlerts(t *testing.T) {
	s, _ := newService(t)
	f := newFakeCore(t)
	f.alerts = []CoreAlert{{Key: "waiting-routers", Level: "warning", Text: "waiting for the routers", Since: time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)}}
	f.letter = "a"
	m := fixture("active")
	m.Pairs[2].State, m.Pairs[2].Reason = "degraded", "the standby does not follow"
	no := false
	m.Pairs[3].Nodes[1].Answering, m.Pairs[3].Nodes[1].Detail = &no, "no heartbeat"
	m.Pairs[1].Nodes[1].Version = "v0.9.2"
	m.BGP = []cluster.BGPSession{{From: cluster.BGPEnd{Pair: "core", Node: "a"}, To: cluster.BGPEnd{Pair: "ims", Node: "b"}, State: "Active"}}
	f.set(m, 200)
	adopt(t, s, f)
	al := s.Alerts()
	if !al.Adopted || al.Telegram == "" || al.PolledAt == nil {
		t.Fatalf("alerts %+v", al)
	}
	got := map[string]Alert{}
	for _, a := range al.Items {
		got[a.Key] = a
	}
	for key, sev := range map[string]string{"core:a:waiting-routers": SeverityWarning, "pair:epdg:degraded": SeverityWarning, "node:dns:b:silent": SeverityCritical,
		"pair:ims:versions": SeverityInfo, "bgp:core-a:ims-b": SeverityWarning} {
		a, ok := got[key]
		if !ok || a.Severity != sev || a.Text == "" || a.Since.IsZero() || a.URL == "" {
			t.Errorf("%s: %+v (%v)", key, a, ok)
		}
	}
	if len(al.Items) != 5 {
		t.Errorf("%d alerts: %+v", len(al.Items), al.Items)
	}
	if a := got["core:a:waiting-routers"]; a.Since.Year() != 2026 || a.Since.Hour() != 9 || a.Product != "EasyOpen5GS" || a.Source != "core" || !strings.HasSuffix(a.URL, "/ha") {
		t.Errorf("core alert %+v", a)
	}
	// Critical first.
	if al.Items[0].Severity != SeverityCritical || al.Items[len(al.Items)-1].Severity != SeverityInfo {
		t.Errorf("order: %+v", al.Items)
	}
	// Derived alerts keep their first-seen time, and go when the condition does.
	first := got["pair:epdg:degraded"].Since
	s.Poll(context.Background())
	for _, a := range s.Alerts().Items {
		if a.Key == "pair:epdg:degraded" && !a.Since.Equal(first) {
			t.Error("since moved between polls")
		}
	}
	f.set(fixture("active"), 200)
	f.mu.Lock()
	f.alerts = nil
	f.mu.Unlock()
	s.Poll(context.Background())
	if n := len(s.Alerts().Items); n != 1 { // the ePDG pair is degraded in the fixture
		t.Errorf("after the fixes: %d alerts: %+v", n, s.Alerts().Items)
	}
	// The core stops answering: EasyManager's own alert, critical.
	f.set(fixture("active"), 500)
	s.Poll(context.Background())
	if a := s.Alerts().Items; len(a) == 0 || a[0].Key != "manager:core-unreachable" || a[0].Severity != SeverityCritical {
		t.Errorf("unreachable: %+v", a)
	}
	// No cluster, no alerts.
	if _, err := s.Forget(context.Background()); err != nil {
		t.Fatal(err)
	}
	if al := s.Alerts(); al.Adopted || len(al.Items) != 0 {
		t.Errorf("after forget %+v", al)
	}
}

func TestSeverityOf(t *testing.T) {
	for in, want := range map[string]string{"critical": SeverityCritical, "error": SeverityCritical, "warning": SeverityWarning, "warn": SeverityWarning, "info": SeverityInfo, "": SeverityInfo} {
		if got := severityOf(in); got != want {
			t.Errorf("%q: %s", in, got)
		}
	}
}

// A single node is one by design: no alert calls it a pair, and having no standby is not a fault.
func TestAlertsForASingleNodeClusterNeverSayPair(t *testing.T) {
	s, _ := newService(t)
	f := newFakeCore(t)
	f.letter = "a"
	m := singleFixture()
	for i := range m.Pairs {
		if m.Pairs[i].Kind == "ims" {
			m.Pairs[i].State, m.Pairs[i].Reason = "degraded", "no standby is configured"
		}
		if m.Pairs[i].Kind == "epdg" {
			m.Pairs[i].State, m.Pairs[i].Reason = "degraded", "the ePDG does not answer on its admin API"
		}
		if m.Pairs[i].Kind == "dns" {
			m.Pairs[i].State = "down"
		}
	}
	f.set(m, 200)
	adopt(t, s, f)
	got := map[string]Alert{}
	for _, a := range s.Alerts().Items {
		if strings.Contains(strings.ToLower(a.Text), "pair") {
			t.Errorf("a single node's alert says pair: %q", a.Text)
		}
		got[a.Key] = a
	}
	if _, ok := got["pair:ims:degraded"]; ok {
		t.Error("a missing standby is not a degradation of a single node")
	}
	if a, ok := got["pair:epdg:degraded"]; !ok || !strings.Contains(a.Text, "node is degraded") {
		t.Errorf("a real fault still shows, worded for a node: %+v", a)
	}
	if a, ok := got["pair:dns:down"]; !ok || !strings.Contains(a.Text, "node is down") {
		t.Errorf("down: %+v", a)
	}
	// the own job's text ("Both nodes ... are known") follows the same rule
	if !s.pairIsSingle(context.Background(), "ims") {
		t.Error("a single-node pair is told apart, so the own job words it for one node")
	}
}
