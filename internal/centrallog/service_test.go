package centrallog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/Easy5GCore/EasyManager/internal/ws"
)

// fakeFleet is a cluster: nodes, their logs (answer) and the ePDG nodes' log shipping.
type fakeFleet struct {
	mu      sync.Mutex
	nodes   []Node
	answer  func(product, letter string, q url.Values) (int, any)
	queries map[string][]url.Values
	ship    map[string]oscfg.LogShip
	puts    map[string]int
	putErr  error
}

func (f *fakeFleet) LogNodes(context.Context) ([]Node, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.nodes), nil
}

func (f *fakeFleet) ProductLogs(_ context.Context, product, letter, rawQuery string) (int, []byte, error) {
	q, _ := url.ParseQuery(rawQuery)
	f.mu.Lock()
	if f.queries == nil {
		f.queries = map[string][]url.Values{}
	}
	f.queries[product+"-"+letter] = append(f.queries[product+"-"+letter], q)
	answer := f.answer
	f.mu.Unlock()
	status, body := answer(product, letter, q)
	b, _ := json.Marshal(body)
	return status, b, nil
}

func (f *fakeFleet) EpdgLogShip(_ context.Context, letter string) (oscfg.LogShip, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.ship[letter]
	l.Destinations = slices.Clone(l.Destinations)
	return l, nil
}

func (f *fakeFleet) PutEpdgLogShip(_ context.Context, letter string, l oscfg.LogShip) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return f.putErr
	}
	if f.ship == nil {
		f.ship = map[string]oscfg.LogShip{}
	}
	if f.puts == nil {
		f.puts = map[string]int{}
	}
	f.ship[letter] = l
	f.puts[letter]++
	return nil
}

func (f *fakeFleet) queriesOf(id string) []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.queries[id])
}

func (f *fakeFleet) shipOf(letter string) (oscfg.LogShip, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ship[letter], f.puts[letter]
}

// freePort is a TCP port free on loopback now.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

type rig struct {
	t      *testing.T
	s      *Service
	f      *fakeFleet
	cancel context.CancelFunc
	done   chan struct{}
	fwMu   sync.Mutex
	fw     [][]string
}

func newRig(t *testing.T, f *fakeFleet, opt func(*Options)) *rig {
	t.Helper()
	r := &rig{t: t, f: f}
	o := Options{Dir: t.TempDir(), Fleet: f, NoJournal: true, SyslogListen: "-", ReconcileEvery: 30 * time.Millisecond, WireEvery: time.Hour,
		Self:      func() (string, string) { return "EASYMANAGER", "" },
		Advertise: func() string { return "192.0.2.5" },
		Firewall: func(_ context.Context, from []string) error {
			r.fwMu.Lock()
			r.fw = append(r.fw, from)
			r.fwMu.Unlock()
			return nil
		}}
	if opt != nil {
		opt(&o)
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	r.s = s
	return r
}

func (r *rig) start() {
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel, r.done = cancel, make(chan struct{})
	go func() { r.s.Run(ctx); close(r.done) }()
	r.t.Cleanup(r.stop)
}

func (r *rig) stop() {
	if r.cancel != nil {
		r.cancel()
		<-r.done
		r.cancel = nil
		r.s.Close()
	}
}

func (r *rig) entries(q string) []*Entry {
	r.t.Helper()
	p, err := r.s.Query(context.Background(), mustFilter(r.t, q), "", "", 5000)
	if err != nil {
		r.t.Fatal(err)
	}
	return p.Entries
}

func line(i int, unit, fn, msg string) map[string]any {
	return map[string]any{"ts": t0.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano), "cursor": "c" + strconv.Itoa(i), "unit": unit,
		"priority": 6, "facility": 3, "ident": strings.TrimSuffix(unit, ".service"), "pid": "42", "message": msg, "function": fn}
}

// productLog is a node's journal as GET /api/v1/logs pages it (fn=system: all of it).
type productLog struct {
	mu    sync.Mutex
	lines []map[string]any
}

func (p *productLog) add(l map[string]any) {
	p.mu.Lock()
	p.lines = append(p.lines, l)
	p.mu.Unlock()
}

func (p *productLog) page(q url.Values) (int, any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	limit, _ := strconv.Atoi(q.Get("limit"))
	after := q.Get("after")
	if after == "" {
		// the newest page, oldest first
		from := max(len(p.lines)-limit, 0)
		out := p.lines[from:]
		page := map[string]any{"entries": out, "more": from > 0}
		if len(out) > 0 {
			page["newer_cursor"] = out[len(out)-1]["cursor"]
		}
		return 200, page
	}
	i := slices.IndexFunc(p.lines, func(l map[string]any) bool { return l["cursor"] == after })
	if i < 0 {
		return 422, map[string]any{"title": "Unprocessable Entity", "detail": "after: not a cursor of this journal"}
	}
	out := p.lines[i+1 : min(i+1+limit, len(p.lines))]
	next := after
	if len(out) > 0 {
		next = out[len(out)-1]["cursor"].(string)
	}
	return 200, map[string]any{"entries": out, "newer_cursor": next, "more": i+1+limit < len(p.lines)}
}

func TestPullSingleNode(t *testing.T) {
	core := &productLog{}
	for i := range 700 {
		core.add(line(i, "open5gs-amfd.service", "amf", fmt.Sprintf("amf line %d", i)))
	}
	f := &fakeFleet{nodes: []Node{{Product: ProductCore, Letter: "a", Hostname: "EASYOPEN5GS-00101", Role: "single", Management: "192.0.2.10", Owned: true}},
		answer: func(product, letter string, q url.Values) (int, any) { return core.page(q) }}
	r := newRig(t, f, nil)
	r.start()
	// the first read takes the newest 500 only
	waitFor(t, "the first page", func() bool { return len(r.entries("product=core")) == 500 })
	es := r.entries("product=core")
	if es[0].Message != "amf line 200" || es[499].Message != "amf line 699" || es[0].Host != "EASYOPEN5GS-00101" || es[0].Node != "a" ||
		es[0].Unit != "open5gs-amfd" || es[0].Function != "amf" || es[0].Fields["pid"] != "42" || es[0].Fields["facility"] != "daemon" {
		t.Fatalf("first page: %+v %v", es[0], es[0].Fields)
	}
	qs := f.queriesOf("core-a")
	if qs[0].Get("fn") != SystemFunction || qs[0].Get("after") != "" || qs[0].Get("limit") != "500" {
		t.Fatalf("first query: %v", qs[0])
	}
	// what comes later is read after the cursor, in order, with a big catch-up taking several pages
	for i := 700; i < 5000; i++ {
		core.add(line(i, "", "system", fmt.Sprintf("later %d", i)))
	}
	waitFor(t, "the catch-up", func() bool { return len(r.entries("product=core")) == 500+4300 })
	es = r.entries("product=core&q=later")
	if es[0].Message != "later 700" || es[len(es)-1].Message != "later 4999" || es[0].Unit != "" || es[0].Function != SystemFunction {
		t.Fatalf("catch-up: %q .. %q", es[0].Message, es[len(es)-1].Message)
	}
	waitFor(t, "a read after the newest entry", func() bool {
		qs := f.queriesOf("core-a")
		last := qs[len(qs)-1]
		return last.Get("after") == "c4999" && last.Get("limit") == "2000"
	})
	src, _ := r.s.reg.one("core-a")
	if src.State != StateReceiving || src.Received != 4800 || src.Method != MethodAPI {
		t.Fatalf("source: %+v", src)
	}
	// a restart resumes at the saved cursor (nothing read twice)
	dir := r.s.o.Dir
	r.stop()
	core.add(line(5000, "", "system", "after restart"))
	r2 := newRig(t, f, func(o *Options) { o.Dir = dir })
	r2.start()
	waitFor(t, "the entry after the restart", func() bool { return len(r2.entries("product=core&q=after+restart")) == 1 })
	if n := len(r2.entries("product=core")); n != 4801 {
		t.Fatalf("after restart: %d entries", n)
	}
}

func TestPullFallbacks(t *testing.T) {
	ims := &productLog{}
	ims.add(line(1, "kamailio-pcscf.service", "pcscf", "REGISTER sip:ims.example"))
	var mu sync.Mutex
	oldVersion := true
	f := &fakeFleet{nodes: []Node{{Product: ProductIMS, Letter: "b", Hostname: "EASYIMS-00101-B", Role: "standby", Owned: true}},
		answer: func(_, _ string, q url.Values) (int, any) {
			mu.Lock()
			old := oldVersion
			mu.Unlock()
			if old && q.Get("fn") == SystemFunction {
				return 422, map[string]any{"title": "Unprocessable Entity", "detail": `fn: unknown function "system"`}
			}
			return ims.page(q)
		}}
	r := newRig(t, f, nil)
	r.start()
	waitFor(t, "the entry of an earlier version", func() bool { return len(r.entries("product=ims&node=b")) == 1 })
	src, _ := r.s.reg.one("ims-b")
	if !strings.Contains(src.Note, "update it") || src.State != StateReceiving {
		t.Fatalf("old version: %+v", src)
	}
	qs := f.queriesOf("ims-b")
	if qs[len(qs)-1].Has("fn") {
		t.Fatalf("still asking for the catch-all: %v", qs[len(qs)-1])
	}

	// the node's journal loses EasyManager's position: reading resumes at its newest entries
	ims.mu.Lock()
	ims.lines = []map[string]any{line(100, "kamailio-scscf.service", "scscf", "after vacuum")}
	ims.mu.Unlock()
	waitFor(t, "the entry after the vacuum", func() bool { return len(r.entries("q=after+vacuum")) == 1 })
	src, _ = r.s.reg.one("ims-b")
	if !strings.Contains(src.Note, "no longer had") {
		t.Fatalf("cursor gone: %+v", src)
	}

	// a node answering errors shows them on its source
	f.mu.Lock()
	f.answer = func(_, _ string, _ url.Values) (int, any) {
		return 503, map[string]any{"title": "Service Unavailable", "detail": "the agent is not running"}
	}
	f.mu.Unlock()
	waitFor(t, "the error", func() bool {
		s, _ := r.s.reg.one("ims-b")
		return strings.Contains(s.LastError, "the agent is not running")
	})
}

func TestNotOwnedNodes(t *testing.T) {
	f := &fakeFleet{nodes: []Node{
		{Product: ProductDNS, Letter: "a", Hostname: "EASYDNS-00101-A", NotOwnedNote: "EasyManager does not own EasyDNS"},
		{Product: ProductEPDG, Letter: "a", Hostname: "EPDG-00101-A", Addresses: []string{"192.0.2.40"}, NotOwnedNote: "not claimed"},
	}, answer: func(string, string, url.Values) (int, any) { return 500, nil }}
	r := newRig(t, f, nil)
	r.start()
	waitFor(t, "the sources", func() bool { return len(r.s.Sources()) == 3 })
	time.Sleep(100 * time.Millisecond)
	if len(f.queriesOf("dns-a")) != 0 {
		t.Fatal("a node EasyManager does not own was read")
	}
	if _, puts := f.shipOf("a"); puts != 0 {
		t.Fatal("an ePDG node EasyManager did not claim was changed")
	}
	got := map[string]Source{}
	for _, s := range r.s.Sources() {
		got[s.ID] = s
	}
	if got["dns-a"].State != StateError || !strings.Contains(got["dns-a"].LastError, "does not own") || got["epdg-a"].Method != MethodSyslog ||
		got["easymanager"].Method != MethodJournal {
		t.Fatalf("sources: %+v", got)
	}
	if _, err := r.s.Repair(context.Background(), "dns-a"); err == nil {
		t.Fatal("repair of a node not owned")
	}
	if _, err := r.s.Repair(context.Background(), "nope-a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("repair of an unknown source: %v", err)
	}
}

func TestEpdgWiring(t *testing.T) {
	port := freePort(t)
	user := oscfg.LogDestination{Name: "siem", Host: "198.51.100.9", Port: 514, Proto: "udp"}
	f := &fakeFleet{
		nodes: []Node{
			{Product: ProductEPDG, Letter: "a", Hostname: "EPDG-00101-A", Management: "127.0.0.1", Addresses: []string{"127.0.0.1", "203.0.113.31"}, Owned: true},
			{Product: ProductEPDG, Letter: "b", Hostname: "EPDG-00101-B", Management: "192.0.2.42", Addresses: []string{"192.0.2.42"}, Owned: true},
		},
		ship: map[string]oscfg.LogShip{
			"a": {Destinations: []oscfg.LogDestination{user}},
			"b": {Destinations: []oscfg.LogDestination{user, {Name: "easymanager", Host: "192.0.2.99", Port: 5514, Proto: "tcp"}}},
		},
		answer: func(string, string, url.Values) (int, any) { return 500, nil }}
	r := newRig(t, f, func(o *Options) { o.SyslogListen = "127.0.0.1:" + strconv.Itoa(port) })
	r.start()
	want := oscfg.LogDestination{Name: "easymanager", Host: "192.0.2.5", Port: port, Proto: "tcp"}
	waitFor(t, "both nodes wired", func() bool {
		_, pa := f.shipOf("a")
		_, pb := f.shipOf("b")
		return pa == 1 && pb == 1
	})
	for _, l := range []string{"a", "b"} {
		got, _ := f.shipOf(l)
		if !slices.Equal(got.Destinations, []oscfg.LogDestination{user, want}) {
			t.Fatalf("node %s: %+v", l, got.Destinations)
		}
	}
	srcB, _ := r.s.reg.one("epdg-b")
	if !strings.Contains(srcB.Note, "pointed elsewhere") {
		t.Fatalf("note on b: %+v", srcB)
	}
	// the firewall opens the receiver to every ePDG address
	r.fwMu.Lock()
	fw := r.fw[len(r.fw)-1]
	r.fwMu.Unlock()
	if !slices.Equal(fw, []string{"127.0.0.1/32", "192.0.2.42/32", "203.0.113.31/32"}) {
		t.Fatalf("firewall: %v", fw)
	}
	// a repair with nothing to change changes nothing
	if _, err := r.s.Repair(context.Background(), "epdg-a"); err != nil {
		t.Fatal(err)
	}
	if _, pa := f.shipOf("a"); pa != 1 {
		t.Fatalf("repair re-wrote an unchanged destination: %d", pa)
	}

	// node A's syslog arrives on the receiver (it sends from 127.0.0.1)
	var c net.Conn
	waitFor(t, "the receiver", func() bool {
		var err error
		c, err = net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
		return err == nil
	})
	_, _ = io.WriteString(c, "<30>Dec 28 10:00:00 EPDG-00101-A charon[7]: 05[IKE] IKE_SA ePDG established\n")
	waitFor(t, "the ePDG entry", func() bool { return len(r.entries("product=epdg&node=a")) == 1 })
	c.Close()

	// release: EasyManager's destination goes, the operator's stays
	r.s.BeforeRelease(context.Background(), "epdg-b")
	got, _ := f.shipOf("b")
	if !slices.Equal(got.Destinations, []oscfg.LogDestination{user}) {
		t.Fatalf("after release: %+v", got.Destinations)
	}
	// a failing node shows the error on its source
	f.mu.Lock()
	f.putErr = errors.New("the node answered 409: another job runs")
	f.ship["a"] = oscfg.LogShip{}
	f.mu.Unlock()
	_, _ = r.s.Repair(context.Background(), "epdg-a")
	srcA, _ := r.s.reg.one("epdg-a")
	if !strings.Contains(srcA.LastError, "another job runs") {
		t.Fatalf("error on a: %+v", srcA)
	}
}

func TestSettingsRefusesFillingTheDisk(t *testing.T) {
	r := newRig(t, &fakeFleet{answer: func(string, string, url.Values) (int, any) { return 500, nil }}, nil)
	ctx := context.Background()
	v, err := r.s.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.MaxAgeDays != DefaultMaxAgeDays || v.EffectiveMaxSizeMB <= 0 || v.ReserveBytes < 1<<30 {
		t.Fatalf("defaults: %+v", v)
	}
	var inv *InvalidError
	if _, err := r.s.PutSettings(ctx, Settings{MaxSizeMB: v.MaxAllowedMB + 1, MaxAgeDays: 7}); !errors.As(err, &inv) || !strings.Contains(err.Error(), "fill") {
		t.Fatalf("too big: %v", err)
	}
	if _, err := r.s.PutSettings(ctx, Settings{MaxSizeMB: 10, MaxAgeDays: 7}); !errors.As(err, &inv) {
		t.Fatalf("too small: %v", err)
	}
	if _, err := r.s.PutSettings(ctx, Settings{MaxSizeMB: 64, MaxAgeDays: 0}); !errors.As(err, &inv) {
		t.Fatalf("no age: %v", err)
	}
	if v.MaxAllowedMB >= 64 {
		got, err := r.s.PutSettings(ctx, Settings{MaxSizeMB: 64, MaxAgeDays: 3})
		if err != nil || got.MaxSizeMB != 64 || got.MaxAgeDays != 3 {
			t.Fatalf("saved: %+v %v", got, err)
		}
	}
}

func TestLiveStreamAndFacets(t *testing.T) {
	// The entries are stamped from t0 and the facets cover the last day: the clock is t0's, not the wall clock's.
	r := newRig(t, &fakeFleet{answer: func(string, string, url.Values) (int, any) { return 500, nil }}, func(o *Options) {
		o.Now = func() time.Time { return t0.Add(time.Hour) }
	})
	r.start()
	topic := "logs.central:?product=ims&q=REGISTER"
	var mu sync.Mutex
	var events []ws.Event
	stop, err := r.s.liveStream(context.Background(), topic, func(e ws.Event) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	ctx := context.Background()
	batch := []*Entry{
		ent(1, ProductIMS, "a", "kamailio-pcscf", "pcscf", 6, "REGISTER sip:001010000000001@ims.example"),
		ent(2, ProductCore, "a", "open5gs-amfd", "amf", 6, "REGISTER is not a core word"),
		ent(3, ProductIMS, "b", "kamailio-scscf", "scscf", 6, "INVITE sip:x"),
	}
	if err := r.s.w.AppendWait(ctx, batch, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the live frame", func() bool { mu.Lock(); defer mu.Unlock(); return len(events) > 0 })
	mu.Lock()
	ev := events[0]
	mu.Unlock()
	lb := ev.Data.(LiveBatch)
	if ev.Topic != topic || ev.Type != "entries" || len(lb.Entries) != 1 || lb.Entries[0].Message != batch[0].Message || lb.Entries[0].ID == "" {
		t.Fatalf("live: %+v", ev)
	}
	if _, err := r.s.liveStream(ctx, "logs.central:?re=1&q=(", func(ws.Event) {}); err == nil {
		t.Fatal("a bad pattern was accepted")
	}
	fc := r.s.Facets()
	if !slices.Equal(fc.Products, []string{"core", "ims"}) || !slices.Contains(fc.Units, "kamailio-scscf") || !slices.Contains(fc.Functions, "amf") {
		t.Fatalf("facets: %+v", fc)
	}
	// the facets come back after a restart from the store
	dir := r.s.o.Dir
	r.stop()
	r2 := newRig(t, &fakeFleet{answer: func(string, string, url.Values) (int, any) { return 500, nil }}, func(o *Options) {
		o.Dir = dir
		o.Now = func() time.Time { return t0.Add(time.Hour) }
	})
	r2.start()
	waitFor(t, "seeded facets", func() bool { return slices.Contains(r2.s.Facets().Units, "kamailio-pcscf") })
}

func TestLiveFilter(t *testing.T) {
	f, err := LiveFilter("logs.central:?product=core,ims&prio=3&since=1h", t0)
	if err != nil || !slices.Equal(f.Products, []string{"core", "ims"}) || f.MaxPriority != 3 || !f.Since.IsZero() {
		t.Fatalf("%+v %v", f, err)
	}
	if f, err := LiveFilter("logs.central", t0); err != nil || f.MaxPriority != 7 {
		t.Fatalf("no query: %+v %v", f, err)
	}
	if _, err := LiveFilter("logs.centralx:?", t0); err == nil {
		t.Fatal("wrong topic accepted")
	}
	if _, err := LiveFilter("logs.central:?product=nope", t0); err == nil {
		t.Fatal("unknown product accepted")
	}
}

func TestExport(t *testing.T) {
	r := newRig(t, &fakeFleet{answer: func(string, string, url.Values) (int, any) { return 500, nil }}, nil)
	seed(t, r.s.store)
	ctx := context.Background()
	var b bytes.Buffer
	n, err := r.s.Export(ctx, mustFilter(t, "product=ims"), FormatJSONL, 3, &b)
	if err != nil || n != 3 {
		t.Fatalf("jsonl: %d %v", n, err)
	}
	var recs []exportLine
	sc := bufio.NewScanner(&b)
	for sc.Scan() {
		var l exportLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, l)
	}
	// the newest three, oldest first
	if len(recs) != 3 || recs[0].ID != "71" || recs[2].ID != "91" || recs[0].Severity != "info" || recs[0].Product != "ims" {
		t.Fatalf("jsonl records: %+v", recs)
	}
	b.Reset()
	n, err = r.s.Export(ctx, mustFilter(t, "since=2026-12-28T10:00:00Z&product=core"), FormatSyslog, 1000, &b)
	if err != nil || n != 10 {
		t.Fatalf("syslog: %d %v", n, err)
	}
	first, _, _ := strings.Cut(b.String(), "\n")
	if !strings.HasPrefix(first, "<27>1 2026-12-28T10:00:01.000000Z core-b open5gs-amfd 1 amf [easymanager@32473 product=\"core\" node=\"b\"") {
		t.Fatalf("syslog line: %s", first)
	}
	if _, err := r.s.Export(ctx, Filter{MaxPriority: 7}, "xml", 1, &b); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func TestJournalFollower(t *testing.T) {
	rec := func(i int, unit, transport, msg string) string {
		b, _ := json.Marshal(map[string]any{"__REALTIME_TIMESTAMP": strconv.FormatInt(t0.Add(time.Duration(i)*time.Second).UnixMicro(), 10),
			"__CURSOR": "s=" + strconv.Itoa(i), "PRIORITY": "6", "SYSLOG_FACILITY": "3", "_SYSTEMD_UNIT": unit, "_TRANSPORT": transport,
			"SYSLOG_IDENTIFIER": strings.TrimSuffix(unit, ".service"), "_PID": "9", "MESSAGE": msg})
		return string(b) + "\n"
	}
	var mu sync.Mutex
	var calls [][]string
	journal := func(ctx context.Context, args ...string) (io.ReadCloser, func() error, error) {
		mu.Lock()
		calls = append(calls, args)
		n := len(calls)
		mu.Unlock()
		var out string
		if n == 1 {
			out = rec(1, "easymanager-api.service", "stdout", `time=2026-12-28T10:00:01Z level=WARN msg="central log: test"`) +
				rec(2, "frr.service", "journal", "ospfd: neighbour up") +
				rec(3, "", "kernel", "eth0: link up")
		}
		pr, pw := io.Pipe()
		go func() {
			_, _ = io.WriteString(pw, out)
			<-ctx.Done()
			pw.Close()
		}()
		return pr, func() error { return nil }, nil
	}
	r := newRig(t, &fakeFleet{answer: func(string, string, url.Values) (int, any) { return 500, nil }}, func(o *Options) {
		o.NoJournal, o.Journal = false, journal
		o.Self = func() (string, string) { return "EASYMANAGER-A", "a" }
	})
	r.start()
	waitFor(t, "the journal entries", func() bool { return len(r.entries("product=easymanager")) == 3 })
	es := r.entries("product=easymanager")
	if es[0].Function != "easymanager" || es[0].Priority != 4 || es[0].Unit != "easymanager-api" || es[0].Host != "EASYMANAGER-A" || es[0].Node != "a" {
		t.Fatalf("api line: %+v", es[0])
	}
	if es[1].Function != "routing" || es[2].Unit != "kernel" || es[2].Function != "kernel" {
		t.Fatalf("frr/kernel: %+v %+v", es[1], es[2])
	}
	src, _ := r.s.reg.one("easymanager-a")
	if src.State != StateReceiving || src.Method != MethodJournal {
		t.Fatalf("journal source: %+v", src)
	}
	// the cursor is kept: a restart resumes after it
	dir := r.s.o.Dir
	r.stop()
	r2 := newRig(t, &fakeFleet{answer: func(string, string, url.Values) (int, any) { return 500, nil }}, func(o *Options) {
		o.Dir, o.NoJournal, o.Journal = dir, false, journal
	})
	r2.start()
	waitFor(t, "the second start", func() bool { mu.Lock(); defer mu.Unlock(); return len(calls) == 2 })
	mu.Lock()
	args := calls[1]
	mu.Unlock()
	if !slices.Contains(args, "--after-cursor=s=3") || slices.Contains(args, "-n") {
		t.Fatalf("resume: %v", args)
	}
}

func TestProblemDetail(t *testing.T) {
	if got := problemDetail(http.StatusForbidden, []byte(`{"title":"Forbidden","detail":"not the owner token"}`)); got != "the node answered 403: not the owner token" {
		t.Fatal(got)
	}
	if got := problemDetail(http.StatusBadGateway, []byte("<html>")); got != "the node answered 502: Bad Gateway" {
		t.Fatal(got)
	}
}
