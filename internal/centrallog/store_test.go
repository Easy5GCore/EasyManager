package centrallog

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	st, err := OpenStore(filepath.Join(t.TempDir(), "central-log.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

var t0 = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

func ent(i int, product, node, unit, fn string, prio int, msg string) *Entry {
	return &Entry{Time: t0.Add(time.Duration(i) * time.Second), Received: t0.Add(time.Duration(i) * time.Second), Product: product, Node: node,
		Host: product + "-" + node, Unit: unit, Function: fn, Priority: prio, Message: msg, Fields: map[string]string{"pid": fmt.Sprint(i)}}
}

func mustFilter(t *testing.T, q string) Filter {
	t.Helper()
	v, err := url.ParseQuery(q)
	if err != nil {
		t.Fatal(err)
	}
	f, err := ParseFilter(v, t0.Add(time.Hour))
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return f
}

func seed(t *testing.T, st *Store) {
	t.Helper()
	var l []*Entry
	for i := range 100 {
		switch {
		case i%10 == 0:
			l = append(l, ent(i, ProductIMS, "a", "kamailio-pcscf", "pcscf", 6, fmt.Sprintf("REGISTER sip:001010000000%03d@ims.example Call-ID: abc-%d from 192.0.2.%d", i, i, i)))
		case i%10 == 1:
			l = append(l, ent(i, ProductCore, "b", "open5gs-amfd", "amf", 3, fmt.Sprintf("[amf] ERROR: NG setup failed for 198.51.100.%d", i)))
		case i%10 == 2:
			l = append(l, ent(i, ProductEPDG, "a", "charon", "charon", 4, "IKE_SA established with 2001:db8::1"))
		default:
			l = append(l, ent(i, ProductEasyManager, "", "easymanager-api", "easymanager", 6, fmt.Sprintf("http GET /api/v1/cluster %d", i)))
		}
	}
	if err := st.insert(context.Background(), l, map[string]string{"cursor:ims-a": "s=1"}); err != nil {
		t.Fatal(err)
	}
	for i, e := range l {
		if e.ID != fmt.Sprint(i+1) {
			t.Fatalf("entry %d got id %q", i, e.ID)
		}
	}
}

func TestStoreQueryFilters(t *testing.T) {
	st := testStore(t)
	seed(t, st)
	ctx := context.Background()
	cases := []struct {
		q    string
		want int
	}{
		{"", 100},
		{"product=ims", 10},
		{"product=ims,core", 20},
		{"node=b", 10},
		{"fn=pcscf", 10},
		{"unit=charon", 10},
		{"prio=3", 10},
		{"prio=4", 20},
		{"q=register", 10},         // case-insensitive, via the text index
		{"q=REG", 10},              // three characters: the index
		{"q=RE", 10},               // two: a scan
		{"q=NG+setup&prio=3", 10},  // with priority
		{"q=^REGISTER&re=1", 10},   // regex
		{"callid=abc-10", 1},       // literal; abc-100 does not exist, abc-10 only once
		{"sub=001010000000030", 1}, // a whole number
		{"sub=00101000000003", 0},  // not a part of one
		{"ip=192.0.2.5", 0},        // 192.0.2.50 is not 192.0.2.5
		{"ip=192.0.2.50", 1},
		{"ip=2001:db8::1", 10},
		{"since=2026-12-28T10:00:50Z", 50},
		{"since=2026-12-28T10:00:50Z&until=2026-12-28T10:01:00Z", 10},
		{"host=ims-a", 10},
	}
	for _, c := range cases {
		p, err := st.Query(ctx, mustFilter(t, c.q), 0, 0, 1000)
		if err != nil {
			t.Fatalf("%q: %v", c.q, err)
		}
		if len(p.Entries) != c.want {
			t.Errorf("%q: %d entries, want %d", c.q, len(p.Entries), c.want)
		}
	}
}

func TestStorePaging(t *testing.T) {
	st := testStore(t)
	seed(t, st)
	ctx := context.Background()
	p, err := st.Query(ctx, Filter{MaxPriority: 7}, 0, 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 30 || p.Entries[0].ID != "71" || p.Entries[29].ID != "100" || !p.More || p.OlderCursor != "71" || p.NewerCursor != "100" {
		t.Fatalf("newest page: %d entries %s..%s more=%v older=%s newer=%s", len(p.Entries), p.Entries[0].ID, p.Entries[29].ID, p.More, p.OlderCursor, p.NewerCursor)
	}
	older, _ := st.Query(ctx, Filter{MaxPriority: 7}, 71, 0, 30)
	if older.Entries[0].ID != "41" || older.Entries[29].ID != "70" || !older.More {
		t.Fatalf("older page: %s..%s", older.Entries[0].ID, older.Entries[29].ID)
	}
	last, _ := st.Query(ctx, Filter{MaxPriority: 7}, 11, 0, 30)
	if len(last.Entries) != 10 || last.More {
		t.Fatalf("oldest page: %d more=%v", len(last.Entries), last.More)
	}
	newer, _ := st.Query(ctx, Filter{MaxPriority: 7}, 0, 95, 30)
	if len(newer.Entries) != 5 || newer.Entries[0].ID != "96" || newer.NewerCursor != "100" || newer.More {
		t.Fatalf("newer page: %d %s more=%v", len(newer.Entries), newer.NewerCursor, newer.More)
	}
	none, _ := st.Query(ctx, Filter{MaxPriority: 7}, 0, 100, 30)
	if len(none.Entries) != 0 || none.NewerCursor != "100" {
		t.Fatalf("caught up: %d %s", len(none.Entries), none.NewerCursor)
	}
	// text filters page through the rows in chunks
	ims, _ := st.Query(ctx, mustFilter(t, "q=REGISTER"), 0, 0, 3)
	if len(ims.Entries) != 3 || ims.Entries[2].ID != "91" || !ims.More {
		t.Fatalf("text page: %d", len(ims.Entries))
	}
	if ims.Entries[0].Fields["pid"] != "70" {
		t.Fatalf("fields: %v", ims.Entries[0].Fields)
	}
	if v, _ := st.State(ctx, "cursor:ims-a"); v != "s=1" {
		t.Fatalf("state %q", v)
	}
}

func TestStorePrune(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	// three days: one bucket each
	for d := range 3 {
		var l []*Entry
		for i := range 100 {
			e := ent(d*1000+i, ProductCore, "a", "open5gs-smfd", "smf", 6, fmt.Sprintf("day %d session %d established", d, i))
			e.Time = t0.AddDate(0, 0, d).Add(time.Duration(i) * time.Second)
			e.Received = e.Time
			l = append(l, e)
		}
		if err := st.insert(ctx, l, nil); err != nil {
			t.Fatal(err)
		}
	}
	u, _ := st.Usage(ctx)
	if u.Buckets != 3 || u.Entries != 300 {
		t.Fatalf("three days: %+v", u)
	}
	n, err := st.PruneAge(ctx, t0.AddDate(0, 0, 1))
	if err != nil || n != 100 {
		t.Fatalf("age: %d %v", n, err)
	}
	u, _ = st.Usage(ctx)
	if u.Buckets != 2 || u.Entries != 200 || !u.Oldest.Equal(t0.AddDate(0, 0, 1)) {
		t.Fatalf("after age prune: %+v", u)
	}
	// a bucket that is only partly older stays whole
	if n, _ := st.PruneAge(ctx, t0.AddDate(0, 0, 1).Add(50*time.Second)); n != 0 {
		t.Fatalf("partly old bucket dropped: %d", n)
	}

	// the size limit: small buckets, then the oldest go until the log fits
	st.SetRollBytes(64 << 10)
	day := t0.AddDate(0, 0, 3)
	for b := range 20 {
		var l []*Entry
		for i := range 300 {
			e := ent(b*300+i, ProductCore, "a", "open5gs-smfd", "smf", 6, fmt.Sprintf("size %d session %d established for imsi-001010000%06d with a longer message", b, i, i))
			e.Time, e.Received = day, day
			l = append(l, e)
		}
		if err := st.insert(ctx, l, nil); err != nil {
			t.Fatal(err)
		}
	}
	u, _ = st.Usage(ctx)
	if u.Buckets < 6 {
		t.Fatalf("size rolls: %d buckets", u.Buckets)
	}
	target := u.UsedBytes / 2
	if _, err := st.PruneSize(ctx, target); err != nil {
		t.Fatal(err)
	}
	u2, _ := st.Usage(ctx)
	if u2.UsedBytes > target || u2.Entries == 0 || u2.Buckets >= u.Buckets {
		t.Fatalf("after size prune: used %d target %d entries %d buckets %d", u2.UsedBytes, target, u2.Entries, u2.Buckets)
	}
	// the newest entries stay and the text index finds them; pruned ones are gone
	p, _ := st.Query(ctx, mustFilter(t, "q=size+19+session+299+"), 0, 0, 10)
	if len(p.Entries) != 1 {
		t.Fatalf("newest after prune: %d", len(p.Entries))
	}
	p, _ = st.Query(ctx, mustFilter(t, "q=day+1+session"), 0, 0, 10)
	if len(p.Entries) != 0 {
		t.Fatalf("pruned entries found: %d", len(p.Entries))
	}
	// paging crosses buckets
	all, _ := st.Query(ctx, Filter{MaxPriority: 7}, 0, 0, 5000)
	if int64(len(all.Entries)) != u2.Entries {
		t.Fatalf("query across buckets: %d of %d", len(all.Entries), u2.Entries)
	}
	for i := 1; i < len(all.Entries); i++ {
		if all.Entries[i].Seq() != all.Entries[i-1].Seq()+1 {
			t.Fatalf("ids not in order at %d", i)
		}
	}
	// ids keep growing after everything was pruned, also across a reopen
	top, _ := st.MaxID(ctx)
	if _, err := st.PruneAge(ctx, day.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	path := st.Path()
	st.Close()
	st2, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	e := ent(1, ProductCore, "a", "x", "x", 6, "after")
	if err := st2.insert(ctx, []*Entry{e}, nil); err != nil {
		t.Fatal(err)
	}
	if e.Seq() != top+1 {
		t.Fatalf("id after emptying: %d, want %d", e.Seq(), top+1)
	}
}
