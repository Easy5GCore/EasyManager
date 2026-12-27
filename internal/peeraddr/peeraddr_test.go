package peeraddr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hanode"
)

func ip(s string) netip.Addr { return netip.MustParseAddr(s) }

const nodeYAML = `id: a
hostname: manager-a
management: 192.0.2.20
transit: 198.51.100.2
peer:
    id: b
    hostname: manager-b
    management: 192.0.2.21 # the other node
    transit: 198.51.100.3
`

func TestSetPeerManagementRewritesOnlyThePeerLine(t *testing.T) {
	out, changed, err := SetPeerManagement(nodeYAML, ip("192.0.2.99"))
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	want := strings.Replace(nodeYAML, "management: 192.0.2.21 # the other node", "management: 192.0.2.99 # the other node", 1)
	if out != want {
		t.Errorf("got:\n%s", out)
	}
	if !strings.Contains(out, "\nmanagement: 192.0.2.20\n") {
		t.Error("this node's own management line changed")
	}
	again, changed, err := SetPeerManagement(out, ip("192.0.2.99"))
	if err != nil || changed || again != out {
		t.Errorf("second run: changed=%v err=%v", changed, err)
	}
}

func TestSetPeerManagementRefusesAFileWithoutThePeerBlock(t *testing.T) {
	if _, _, err := SetPeerManagement("id: a\nmanagement: 192.0.2.20\n", ip("192.0.2.99")); err == nil {
		t.Error("no error without a peer block")
	}
	if _, _, err := SetPeerManagement("id: a\npeer:\n  id: b\nother:\n  management: 192.0.2.5\n", ip("192.0.2.99")); err == nil {
		t.Error("a management line outside the peer block was taken")
	}
}

func node(t *testing.T) *hanode.Node {
	t.Helper()
	return &hanode.Node{ID: "a", Management: ip("192.0.2.20"), Transit: ip("198.51.100.2"), Loopback: ip("203.0.113.31"), Link: ip("169.254.59.1"),
		Peer: hanode.Peer{ID: "b", Management: ip("192.0.2.21"), Transit: ip("198.51.100.3"), Loopback: ip("203.0.113.32"), Link: ip("169.254.59.2")}}
}

func TestRequestValidate(t *testing.T) {
	n := node(t)
	if a, err := (Announcement{Node: "b", Management: "192.0.2.99"}).Validate(*n); err != nil || a != ip("192.0.2.99") {
		t.Fatalf("%v %v", a, err)
	}
	for name, r := range map[string]Announcement{
		"from itself":       {Node: "a", Management: "192.0.2.99"},
		"not an address":    {Node: "b", Management: "peer.example"},
		"ipv6":              {Node: "b", Management: "2001:db8::1"},
		"unspecified":       {Node: "b", Management: "0.0.0.0"},
		"this node's own":   {Node: "b", Management: "192.0.2.20"},
		"the pair's link":   {Node: "b", Management: "169.254.59.2"},
		"the peer's router": {Node: "b", Management: "198.51.100.3"},
	} {
		if _, err := r.Validate(*n); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

type fakeSender struct {
	calls []Announcement
	links []netip.Addr
	err   error
}

func (f *fakeSender) Send(_ context.Context, link netip.Addr, r Announcement) error {
	f.calls, f.links = append(f.calls, r), append(f.links, link)
	return f.err
}

func rec(t *testing.T, n *hanode.Node, s Sender) (*Reconciler, string) {
	dir := t.TempDir()
	clock := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	return &Reconciler{StateDir: dir, Node: func() (*hanode.Node, error) { return n, nil }, Sender: s, Now: func() time.Time { clock = clock.Add(time.Second); return clock }}, dir
}

func TestReconcilerTellsThePeerOverTheLinkThenClears(t *testing.T) {
	s := &fakeSender{}
	r, dir := rec(t, node(t), s)
	if r.Step(context.Background()) {
		t.Fatal("a step without a pending announcement did something")
	}
	if err := Write(dir, Pending{Management: "192.0.2.20", Since: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if Note(dir) == "" {
		t.Error("no note while pending")
	}
	if !r.Step(context.Background()) {
		t.Fatal("pending, but no step")
	}
	if len(s.calls) != 1 || s.calls[0] != (Announcement{Node: "a", Management: "192.0.2.20"}) || s.links[0] != ip("169.254.59.2") {
		t.Fatalf("sent %+v to %v", s.calls, s.links)
	}
	if _, ok, _ := Read(dir); ok || Note(dir) != "" {
		t.Error("still pending after the peer took it")
	}
}

func TestReconcilerKeepsTryingWhileThePeerIsDown(t *testing.T) {
	s := &fakeSender{err: errors.New("connection refused")}
	r, dir := rec(t, node(t), s)
	_ = Write(dir, Pending{Management: "192.0.2.20"})
	r.Step(context.Background())
	r.Step(context.Background())
	p, ok, _ := Read(dir)
	if !ok || p.Tries != 2 || p.LastError != "connection refused" || p.Since.IsZero() {
		t.Fatalf("%+v ok=%v", p, ok)
	}
	if !strings.Contains(Note(dir), "connection refused") || !strings.Contains(Note(dir), "192.0.2.20") {
		t.Errorf("note: %q", Note(dir))
	}
	s.err = nil // the peer is back
	r.Step(context.Background())
	if _, ok, _ := Read(dir); ok {
		t.Error("still pending after the peer answered")
	}
}

func TestReconcilerAnnouncesTheAddressItHoldsNow(t *testing.T) {
	s := &fakeSender{}
	n := node(t)
	r, dir := rec(t, n, s)
	_ = Write(dir, Pending{Management: "192.0.2.77"}) // re-addressed again since
	r.Step(context.Background())
	if s.calls[0].Management != "192.0.2.20" {
		t.Errorf("announced %s", s.calls[0].Management)
	}
}

func TestReconcilerDropsAnAnnouncementOfANodeThatLeftItsPair(t *testing.T) {
	s := &fakeSender{}
	r, dir := rec(t, nil, s)
	r.Node = func() (*hanode.Node, error) { return nil, nil }
	_ = Write(dir, Pending{Management: "192.0.2.20"})
	r.Step(context.Background())
	if _, ok, _ := Read(dir); ok || len(s.calls) != 0 {
		t.Errorf("pending=%v calls=%d", ok, len(s.calls))
	}
}

func TestReconcilerKeepsItWhenTheNodeFileCannotBeRead(t *testing.T) {
	s := &fakeSender{}
	r, dir := rec(t, nil, s)
	r.Node = func() (*hanode.Node, error) { return nil, errors.New("unreadable") }
	_ = Write(dir, Pending{Management: "192.0.2.20"})
	r.Step(context.Background())
	if _, ok, _ := Read(dir); !ok || len(s.calls) != 0 {
		t.Errorf("pending=%v calls=%d", ok, len(s.calls))
	}
}

func TestClientPostsTheRequestAndReportsRefusals(t *testing.T) {
	status := http.StatusAccepted
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 200)
		n, _ := r.Body.Read(b)
		got = r.Method + " " + r.URL.Path + " " + string(b[:n])
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"detail":"busy"}`))
	}))
	defer srv.Close()
	c := &Client{Base: func(netip.Addr) string { return srv.URL }}
	if err := c.Send(context.Background(), ip("169.254.59.2"), Announcement{Node: "a", Management: "192.0.2.20"}); err != nil {
		t.Fatal(err)
	}
	if got != `POST /api/v1/ha/peer-address {"node":"a","management":"192.0.2.20"}` {
		t.Errorf("sent %q", got)
	}
	status = http.StatusConflict
	if err := c.Send(context.Background(), ip("169.254.59.2"), Announcement{Node: "a", Management: "192.0.2.20"}); err == nil || !strings.Contains(err.Error(), "409") {
		t.Errorf("a refusal gave %v", err)
	}
	srv.Close()
	if err := c.Send(context.Background(), ip("169.254.59.2"), Announcement{Node: "a", Management: "192.0.2.20"}); err == nil {
		t.Error("a dead peer gave no error")
	}
}

func TestPendingFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if _, ok, err := Read(dir); ok || err != nil {
		t.Fatalf("empty: %v %v", ok, err)
	}
	want := Pending{Management: "192.0.2.20", Since: time.Date(2026, 12, 27, 1, 2, 3, 0, time.UTC), Tries: 3, LastError: "x"}
	if err := Write(dir, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Read(dir)
	if err != nil || !ok || got.Management != want.Management || got.Tries != 3 || !got.Since.Equal(want.Since) {
		t.Fatalf("%+v %v %v", got, ok, err)
	}
	if err := Clear(dir); err != nil {
		t.Fatal(err)
	}
	if err := Clear(dir); err != nil {
		t.Fatalf("clearing twice: %v", err)
	}
	if _, err := os.Stat(Path(dir)); !os.IsNotExist(err) {
		t.Error("file left")
	}
}
