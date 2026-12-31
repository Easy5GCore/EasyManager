package epdghistory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type stErr struct {
	status int
	code   string
}

func (e *stErr) Error() string       { return "status " + http.StatusText(e.status) }
func (e *stErr) HTTPStatus() int     { return e.status }
func (e *stErr) ProblemCode() string { return e.code }

// fakeNodes serves event feeds per node and kind.
type fakeNodes struct {
	mu     sync.Mutex
	boot   map[string]string
	events map[string][]string // key node:kind -> JSON events, seq = index+1
	fail   map[string]error
	ims    []imsRecord
	subs   []subscriber
	imsErr error
}

func newFake() *fakeNodes {
	return &fakeNodes{boot: map[string]string{}, events: map[string][]string{}, fail: map[string]error{}}
}

func (f *fakeNodes) EpdgOwnedNodes() []string { return []string{"a", "b"} }

func (f *fakeNodes) EpdgCall(_ context.Context, letter, _, path string, _, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kind := "tunnel"
	if strings.HasPrefix(path, "/api/v1/buckets/events") {
		kind = "bucket"
	}
	k := letter + ":" + kind
	if err := f.fail[k]; err != nil {
		return err
	}
	u, _ := url.Parse(path)
	after := 0
	if a := u.Query().Get("after"); a != "" {
		for _, c := range a {
			after = after*10 + int(c-'0')
		}
	}
	boot := f.boot[k]
	if boot == "" {
		boot = "boot1"
	}
	all := f.events[k]
	var evs []json.RawMessage
	for i := after; i < len(all); i++ {
		evs = append(evs, json.RawMessage(all[i]))
	}
	b, _ := json.Marshal(Page{BootID: boot, Next: uint64(len(all)), Events: evs})
	return json.Unmarshal(b, out)
}

func (f *fakeNodes) CoreCall(_ context.Context, _, path string, _, out any) error {
	b, _ := json.Marshal(map[string]any{"items": f.subs, "total": len(f.subs)})
	return json.Unmarshal(b, out)
}

func (f *fakeNodes) ImsCall(_ context.Context, _, path string, _, out any) error {
	if f.imsErr != nil {
		return f.imsErr
	}
	b, _ := json.Marshal(map[string]any{"records": f.ims})
	return json.Unmarshal(b, out)
}

var t0 = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

func ev(typ string, at time.Duration, kv string) string {
	s := `{"seq":1,"at":"` + t0.Add(at).Format(time.RFC3339) + `","type":"` + typ + `"`
	if kv != "" {
		s += "," + kv
	}
	return s + "}"
}

const who = `"imsi":"001010000000001","address":"192.0.2.30","node":"a","inner_ip":"10.10.0.2","apn":"ims"`

func newSvc(t *testing.T, f *fakeNodes) (*Service, *[]map[string]any) {
	t.Helper()
	var mu sync.Mutex
	pub := &[]map[string]any{}
	s, err := New(Options{Dir: t.TempDir(), Caller: f, Product: f, Now: func() time.Time { return t0.Add(time.Hour) },
		Publish: func(topic, typ string, data any) {
			mu.Lock()
			defer mu.Unlock()
			if topic != Topic || typ != "rows" {
				t.Errorf("topic %s type %s", topic, typ)
			}
			b, _ := json.Marshal(data)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			*pub = append(*pub, m)
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, pub
}

func pull(s *Service, node, kind string) *feed {
	f := &feed{node: node, kind: kind}
	s.mu.Lock()
	s.feeds[node+":"+kind] = f
	s.mu.Unlock()
	s.pullFeed(context.Background(), f)
	return f
}

func TestSessionsAndCallsPairUpAndDown(t *testing.T) {
	f := newFake()
	f.events["a:tunnel"] = []string{
		ev("tunnel_up", 0, who),
		ev("call_start", 5*time.Second, who+`,"ebi":6,"qci":1`),
		ev("call_end", 65*time.Second, who+`,"ebi":6,"qci":1,"cause":"pgw","duration_s":60`),
		ev("tunnel_down", 30*time.Minute, who+`,"cause":"ue","duration_s":1800`),
	}
	s, pub := newSvc(t, f)
	pull(s, "a", "tunnel")
	ss, n, err := s.Sessions(context.Background(), Filter{}, "")
	if err != nil || n != 1 || ss[0].DownAt == nil || ss[0].Cause != "ue" || *ss[0].DurationS != 1800 || ss[0].Address != "192.0.2.30" || ss[0].Node != "a" {
		t.Fatalf("%+v %d %v", ss, n, err)
	}
	cs, n, _ := s.Calls(context.Background(), Filter{}, "")
	if n != 1 || cs[0].EndAt == nil || *cs[0].DurationS != 60 || cs[0].Kind != "voice" || cs[0].Correlated != "pending" {
		t.Fatalf("%+v", cs)
	}
	if len(*pub) == 0 {
		t.Fatal("no ws rows")
	}
	// a second pull with nothing new changes nothing and does not apply twice
	pull(s, "a", "tunnel")
	if _, n, _ := s.Sessions(context.Background(), Filter{}, ""); n != 1 {
		t.Fatal("applied twice")
	}
}

func TestOpenRowsAndFilters(t *testing.T) {
	f := newFake()
	f.events["a:tunnel"] = []string{ev("tunnel_up", 0, who), ev("tunnel_up", time.Minute, strings.Replace(who, "0001", "0002", 1)+"")}
	f.subs = []subscriber{{IMSI: "001010000000001", MSISDN: []string{"+15550100"}}, {IMSI: "001010000000002", MSISDN: []string{"15550101"}}}
	s, _ := newSvc(t, f)
	pull(s, "a", "tunnel")
	ctx := context.Background()
	if _, n, _ := s.Sessions(ctx, Filter{Open: true}, ""); n != 2 {
		t.Fatalf("open %d", n)
	}
	ss, n, _ := s.Sessions(ctx, Filter{}, "5550101")
	if n != 1 || ss[0].IMSI != "001010000000002" || ss[0].MSISDN != "15550101" {
		t.Fatalf("msisdn filter: %+v", ss)
	}
	if _, n, _ := s.Sessions(ctx, Filter{}, "999"); n != 0 {
		t.Fatal("an unknown number matches nothing")
	}
	if _, n, _ := s.Sessions(ctx, Filter{Node: "b"}, ""); n != 0 {
		t.Fatal("node filter")
	}
	if _, n, _ := s.Sessions(ctx, Filter{IMSI: "0002"}, ""); n != 1 {
		t.Fatal("imsi filter")
	}
	if _, n, _ := s.Sessions(ctx, Filter{Address: "192.0.2.3"}, ""); n != 2 {
		t.Fatal("address filter")
	}
	if _, n, _ := s.Sessions(ctx, Filter{From: t0.Add(time.Hour)}, ""); n != 2 {
		t.Fatal("open rows overlap any later window")
	}
	if _, n, _ := s.Sessions(ctx, Filter{To: t0.Add(-time.Hour)}, ""); n != 0 {
		t.Fatal("time filter")
	}
}

func TestNewBootClosesOpenRowsAndStartsOver(t *testing.T) {
	f := newFake()
	f.events["a:tunnel"] = []string{ev("tunnel_up", 0, who), ev("call_start", time.Second, who+`,"ebi":6,"qci":1`)}
	s, _ := newSvc(t, f)
	fd := pull(s, "a", "tunnel")
	f.mu.Lock()
	f.boot["a:tunnel"] = "boot2"
	f.events["a:tunnel"] = []string{ev("tunnel_up", 2*time.Hour, who)}
	f.mu.Unlock()
	s.pullFeed(context.Background(), fd)
	ss, n, _ := s.Sessions(context.Background(), Filter{}, "")
	if n != 2 {
		t.Fatalf("%d sessions: %+v", n, ss)
	}
	var closed, open int
	for _, x := range ss {
		if x.DownAt == nil {
			open++
		} else if x.Inferred && x.Cause == CauseRestart {
			closed++
		}
	}
	if closed != 1 || open != 1 {
		t.Fatalf("closed %d open %d", closed, open)
	}
	cs, _, _ := s.Calls(context.Background(), Filter{}, "")
	if len(cs) != 1 || cs[0].EndAt == nil || !cs[0].Inferred {
		t.Fatalf("call %+v", cs)
	}
}

func TestStandbyIsNotAnErrorAndAFailedNodeIsClosed(t *testing.T) {
	f := newFake()
	f.events["a:tunnel"] = []string{ev("tunnel_up", 0, who)}
	s, _ := newSvc(t, f)
	s.o.Now = time.Now
	fd := pull(s, "a", "tunnel")
	f.mu.Lock()
	f.fail["a:tunnel"] = &stErr{status: 503}
	f.mu.Unlock()
	s.pullFeed(context.Background(), fd)
	if fd.state != "standby" {
		t.Fatalf("503 is a standby: %s", fd.state)
	}
	if ss, _, _ := s.Sessions(context.Background(), Filter{Open: true}, ""); len(ss) != 1 {
		t.Fatal("a standby's 503 closes nothing")
	}
	DeadAfter = 0
	defer func() { DeadAfter = 30 * time.Second }()
	f.mu.Lock()
	f.fail["a:tunnel"] = errors.New("connection refused")
	f.mu.Unlock()
	s.pullFeed(context.Background(), fd)
	if fd.state != "unreachable" {
		t.Fatal(fd.state)
	}
	ss, _, _ := s.Sessions(context.Background(), Filter{}, "")
	if len(ss) != 1 || ss[0].DownAt == nil || ss[0].Cause != CauseNodeFailure || !ss[0].Inferred {
		t.Fatalf("%+v", ss)
	}
	// the node comes back and reports the real end: the row is corrected
	f.mu.Lock()
	delete(f.fail, "a:tunnel")
	f.events["a:tunnel"] = append(f.events["a:tunnel"], ev("tunnel_down", 3*time.Hour, who+`,"cause":"ue","duration_s":10800`))
	f.mu.Unlock()
	s.pullFeed(context.Background(), fd)
	ss, _, _ = s.Sessions(context.Background(), Filter{}, "")
	if len(ss) != 1 || ss[0].Inferred || ss[0].Cause != "ue" {
		t.Fatalf("%+v", ss)
	}
}

func TestBucketEventsAndFailoverAdoption(t *testing.T) {
	f := newFake()
	f.events["a:tunnel"] = []string{ev("tunnel_up", 0, who), ev("call_start", time.Second, who+`,"ebi":6,"qci":1`)}
	f.events["b:bucket"] = []string{
		`{"seq":1,"at":"` + t0.Add(time.Minute).Format(time.RFC3339) + `","type":"bucket_move","address":"192.0.2.31","from":"a","to":"b","reason":"handback","released":2,"skipped_calls":1,"duration_ms":850}`,
		`{"seq":2,"at":"` + t0.Add(2*time.Minute).Format(time.RFC3339) + `","type":"bucket_adopt","address":"192.0.2.30","from":"a","to":"b","reason":"failover"}`,
	}
	s, _ := newSvc(t, f)
	pull(s, "a", "tunnel")
	pull(s, "b", "bucket")
	ctx := context.Background()
	ms, n, _ := s.Moves(ctx, Filter{})
	if n != 2 {
		t.Fatalf("%d moves", n)
	}
	var move HistoryMove
	for _, m := range ms {
		if m.Type == "bucket_move" {
			move = m
		}
	}
	if move.From != "a" || move.To != "b" || move.Reason != "handback" || move.Released != 2 || move.SkippedCalls != 1 || move.DurationMS != 850 || move.Node != "b" {
		t.Fatalf("%+v", move)
	}
	ss, _, _ := s.Sessions(ctx, Filter{}, "")
	if ss[0].DownAt == nil || ss[0].Cause != CauseNodeFailure {
		t.Fatalf("the adopted address ended the dead node's tunnel: %+v", ss[0])
	}
	if cs, _, _ := s.Calls(ctx, Filter{}, ""); cs[0].EndAt == nil {
		t.Fatal("and its call")
	}
	if _, n, _ := s.Moves(ctx, Filter{Reason: "failover"}); n != 1 {
		t.Fatal("reason filter")
	}
	if _, n, _ := s.Moves(ctx, Filter{Node: "a", Address: "192.0.2.31"}); n != 1 {
		t.Fatal("node and address filter")
	}
}

func TestLostEventsLeaveAGapMarker(t *testing.T) {
	f := newFake()
	s, _ := newSvc(t, f)
	if _, err := s.store.AddGap(context.Background(), "a", "tunnel", 42, t0); err != nil {
		t.Fatal(err)
	}
	ms, _, _ := s.Moves(context.Background(), Filter{Type: "gap"})
	if len(ms) != 1 || !strings.Contains(ms[0].Detail, "42") {
		t.Fatalf("%+v", ms)
	}
}

func TestCorrelationWithIMSCallRecords(t *testing.T) {
	f := newFake()
	f.events["a:tunnel"] = []string{
		ev("tunnel_up", 0, who),
		ev("call_start", 10*time.Second, who+`,"ebi":6,"qci":1`),
		ev("call_end", 70*time.Second, who+`,"ebi":6,"qci":1,"cause":"pgw","duration_s":60`),
	}
	f.subs = []subscriber{{IMSI: "001010000000001", MSISDN: []string{"+15550100"}}}
	end := t0.Add(68 * time.Second)
	f.ims = []imsRecord{
		{CallID: "far", StartedAt: t0.Add(-3 * time.Hour), EndedAt: &end, From: "1", To: "2", Result: "busy"},
		{CallID: "abc", StartedAt: t0.Add(8 * time.Second), EndedAt: &end, From: "15550100", To: "15550199", Result: "answered"},
	}
	s, _ := newSvc(t, f)
	pull(s, "a", "tunnel")
	s.correlate(context.Background())
	cs, _, _ := s.Calls(context.Background(), Filter{}, "")
	c := cs[0]
	if c.Correlated != "matched" || c.From != "15550100" || c.To != "15550199" || c.Result != "answered" || c.IMSCallID != "abc" || c.MSISDN != "15550100" {
		t.Fatalf("%+v", c)
	}
	// no record fits, inside the matching window: stays pending; after it: none
	f2 := newFake()
	f2.events = f.events
	f2.subs = f.subs
	s2, _ := newSvc(t, f2)
	s2.o.Now = func() time.Time { return t0.Add(100 * time.Second) }
	pull(s2, "a", "tunnel")
	s2.correlate(context.Background())
	if cs, _, _ := s2.Calls(context.Background(), Filter{}, ""); cs[0].Correlated != "pending" {
		t.Fatalf("%+v", cs[0])
	}
	s2.o.Now = func() time.Time { return t0.Add(time.Hour + MatchWithin) }
	s2.correlate(context.Background())
	if cs, _, _ := s2.Calls(context.Background(), Filter{}, ""); cs[0].Correlated != "none" {
		t.Fatalf("%+v", cs[0])
	}
	// IMS unreachable: nothing is decided
	f3 := newFake()
	f3.events, f3.subs, f3.imsErr = f.events, f.subs, errors.New("down")
	s3, _ := newSvc(t, f3)
	s3.o.Now = func() time.Time { return t0.Add(10 * time.Hour) }
	pull(s3, "a", "tunnel")
	s3.correlate(context.Background())
	if cs, _, _ := s3.Calls(context.Background(), Filter{}, ""); cs[0].Correlated != "pending" {
		t.Fatalf("an unreachable IMS decides nothing: %+v", cs[0])
	}
}

func TestRetentionDropsByAgeAndSize(t *testing.T) {
	f := newFake()
	s, _ := newSvc(t, f)
	ctx := context.Background()
	old := make([]Event, 0, 3000)
	for i := 0; i < 3000; i++ {
		old = append(old, Event{Type: "tunnel_up", At: t0.Add(-100 * 24 * time.Hour), IMSI: "001010000000009", Address: "192.0.2.30", Node: "a", InnerIP: strings.Repeat("x", 200)})
	}
	if _, err := s.store.ApplyTunnel(ctx, "a", old, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.ApplyTunnel(ctx, "a", []Event{{Type: "tunnel_up", At: t0, IMSI: "001010000000001", Address: "192.0.2.30"}}, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRetention(ctx, HistoryRetention{MaxMB: 10, Days: 30}); err != nil {
		t.Fatal(err)
	}
	c, _ := s.store.Counts(ctx)
	if c.Sessions != 1 {
		t.Fatalf("age: %+v", c)
	}
	if err := (HistoryRetention{MaxMB: 1, Days: 1}).Validate(); err == nil {
		t.Fatal("limits are checked")
	}
	var evs []Event
	for i := 0; i < 20000; i++ {
		evs = append(evs, Event{Type: "tunnel_up", At: t0.Add(time.Duration(i) * time.Second), IMSI: "001010000000003", Address: "192.0.2.3" + string(rune('0'+i%9)), Node: "a", InnerIP: strings.Repeat("y", 300)})
	}
	if _, err := s.store.ApplyTunnel(ctx, "a", evs, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.Prune(ctx, s.o.Now(), 365*24*time.Hour, 2<<20); err != nil {
		t.Fatal(err)
	}
	c2, _ := s.store.Counts(ctx)
	if c2.Sessions >= 20000 {
		t.Fatalf("size limit dropped nothing: %+v", c2)
	}
}

func TestTimelineAndExport(t *testing.T) {
	f := newFake()
	f.events["a:tunnel"] = []string{ev("tunnel_up", 0, who), ev("tunnel_down", time.Minute, who+`,"cause":"move","duration_s":60`)}
	f.events["b:tunnel"] = []string{ev("tunnel_up", 2*time.Minute, strings.Replace(who, `"node":"a"`, `"node":"b"`, 1))}
	f.subs = []subscriber{{IMSI: "001010000000001", MSISDN: []string{"15550100"}}}
	s, _ := newSvc(t, f)
	pull(s, "a", "tunnel")
	pull(s, "b", "tunnel")
	tl, err := s.Timeline(context.Background(), "", "5550100", t0.Add(-time.Hour), t0.Add(2*time.Hour))
	if err != nil || len(tl.Sessions) != 2 || tl.Sessions[0].Node != "a" || tl.Sessions[1].Node != "b" || tl.MSISDN != "15550100" {
		t.Fatalf("%+v %v", tl, err)
	}
	if _, err := s.Timeline(context.Background(), "", "777", time.Time{}, time.Time{}); err == nil {
		t.Fatal("unknown number")
	}
	var buf bytes.Buffer
	n, err := s.Export(context.Background(), KindSessions, Filter{}, "", 100, &buf)
	if err != nil || n != 2 || !strings.HasPrefix(buf.String(), "up_at,down_at,duration_s,node,address,imsi,msisdn") || !strings.Contains(buf.String(), "15550100") {
		t.Fatalf("%d %v\n%s", n, err, buf.String())
	}
	for _, k := range []string{KindCalls, KindMoves} {
		if _, err := s.Export(context.Background(), k, Filter{}, "", 10, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Export(context.Background(), "x", Filter{}, "", 10, &bytes.Buffer{}); err == nil {
		t.Fatal("unknown kind")
	}
}

func TestOldKitIsUnsupportedNotFailed(t *testing.T) {
	f := newFake()
	f.fail["a:tunnel"] = &stErr{status: 404}
	s, _ := newSvc(t, f)
	fd := pull(s, "a", "tunnel")
	if fd.state != "unsupported" {
		t.Fatal(fd.state)
	}
	st, err := s.Status(context.Background())
	if err != nil || st.HistoryRetention.Days != 30 || st.Bytes == 0 {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestCallsSinceCountsRealCallsPerNodeAndAddress(t *testing.T) {
	s, _ := newSvc(t, newFake())
	ctx := context.Background()
	now := t0.Add(time.Hour)
	add := func(node, addr string, ebi int, age time.Duration, corr int) {
		t.Helper()
		_, err := s.store.db.ExecContext(ctx, `INSERT INTO calls (node, imsi, address, ebi, qci, start_ms, end_ms, corr) VALUES (?, '001010000000001', ?, ?, 1, ?, ?, ?)`,
			node, addr, ebi, ms(now.Add(-age)), ms(now.Add(-age+5*time.Second)), corr)
		if err != nil {
			t.Fatal(err)
		}
	}
	add("a", "192.0.2.30", 6, time.Hour, 1)                   // bearer, matched: counts
	add("a", "192.0.2.30", 6, 2*time.Hour, 2)                 // bearer, no IMS record: counts (found by a QCI bearer)
	add("a", "192.0.2.30", 0, 3*time.Hour, 1)                 // media, matched: counts
	add("b", "192.0.2.40", 0, 4*time.Hour, 0)                 // media, pending: counts
	add("b", "192.0.2.40", 0, 5*time.Hour, 2)                 // media, no IMS call (data burst): left out
	add("b", "192.0.2.40", 6, 25*time.Hour, 1)                // outside 24 h: left out
	add("b", "192.0.2.40", 0, 23*time.Hour+50*time.Minute, 1) // inside the window: counts
	got, err := s.store.CallsSince(ctx, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.ByNode["a"] != 3 || got.ByNode["b"] != 2 {
		t.Fatalf("by node %v", got.ByNode)
	}
	if got.ByAddress["192.0.2.30"] != 3 || got.ByAddress["192.0.2.40"] != 2 {
		t.Fatalf("by address %v", got.ByAddress)
	}
}
