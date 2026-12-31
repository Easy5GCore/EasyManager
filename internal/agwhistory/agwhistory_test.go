package agwhistory

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type fake struct {
	evs map[string][]AgwEvent
	err map[string]error
}

func (f *fake) AgwOwnedNodes() []string { return []string{"a", "b"} }
func (f *fake) AgwCall(_ context.Context, l, _, _ string, _ any, out any) error {
	if e := f.err[l]; e != nil {
		return e
	}
	b, _ := json.Marshal(map[string]any{"count": len(f.evs[l]), "events": f.evs[l]})
	return json.Unmarshal(b, out)
}

func TestIngestDedupesAndBuildsTimelines(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	f := &fake{evs: map[string][]AgwEvent{
		"a": {
			{ID: 1, Time: t0, Type: "auth", Result: "success", IMSI: "001010000000001", MAC: "AA:BB:CC:00:00:01", AP: "ap1", SSID: "Hotspot"},
			{ID: 2, Time: t0.Add(time.Second), Type: "attach", Result: "ok", IMSI: "001010000000001", IP: "10.45.0.2", APN: "wifi"},
			{ID: 3, Time: t0.Add(2 * time.Second), Type: "auth", Result: "failure", Cause: "aaa_rejected", IMSI: "001010000000002"},
		},
	}, err: map[string]error{"b": errors.New("down")}}
	s, err := New(Options{Dir: t.TempDir(), Caller: f, Now: func() time.Time { return t0.Add(time.Minute) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	s.Once(ctx)
	s.Once(ctx) // the same ring again: nothing new
	st, err := s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Events != 3 || st.ByType["auth"] != 2 || st.LastError == "" {
		t.Fatalf("status %+v", st)
	}
	tl, err := s.Store().Timeline(ctx, "aa:bb:cc:00:00:01", time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Events) != 1 || tl.Auths != 1 || tl.IMSI != "001010000000001" {
		t.Fatalf("timeline by MAC %+v", tl)
	}
	tl, _ = s.Store().Timeline(ctx, "001010000000001", time.Time{}, time.Time{})
	if len(tl.Events) != 2 || tl.Attaches != 1 || tl.Events[0].Type != "auth" || tl.Events[0].Node != "a" {
		t.Fatalf("timeline by IMSI %+v", tl)
	}
	ok, failed, _ := s.Store().AuthStats(ctx, t0.Add(-time.Hour))
	if ok != 1 || failed != 1 {
		t.Fatalf("auth stats %d %d", ok, failed)
	}
	evs, n, _ := s.Store().List(ctx, Filter{Type: "auth", Result: "failure"})
	if n != 1 || evs[0].Cause != "aaa_rejected" {
		t.Fatalf("list %d %+v", n, evs)
	}
	if _, err := s.SetRetention(ctx, AgwRetention{Days: 0, SizeMB: 10}); err == nil {
		t.Fatal("a bad retention was taken")
	}
	if _, err := s.SetRetention(ctx, AgwRetention{Days: 1, SizeMB: 64}); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.Store().Prune(ctx, t0.Add(48*time.Hour), 24*time.Hour, 0); d != 3 {
		t.Fatalf("pruned %d", d)
	}
}
