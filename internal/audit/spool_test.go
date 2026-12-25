package audit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSpool(t *testing.T) {
	path := SpoolPath(t.TempDir())
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, e := range []Entry{
		{Actor: Actor{Type: "user", ID: 3, Name: "admin", IP: "192.0.2.50"}, Action: "ha.leave.auth_failed", Result: ResultDenied, Details: map[string]any{"password": "hunter2"}},
		{Actor: Actor{Type: "user", ID: 3, Name: "admin", IP: "192.0.2.50"}, Action: "ha.leave", Details: map[string]any{"force": true}},
	} {
		if err := AppendSpool(path, at, e); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "hunter2") {
		t.Fatal("a secret reached the spool")
	}
	// The table cannot be written: everything stays for the next start.
	if n, err := ImportSpool(context.Background(), path, func(context.Context, Entry) error { return errors.New("read-only") }); err == nil || n != 0 {
		t.Fatalf("failed import: %d %v", n, err)
	}
	var got []Entry
	n, err := ImportSpool(context.Background(), path, func(_ context.Context, e Entry) error { got = append(got, e); return nil })
	if err != nil || n != 2 || len(got) != 2 {
		t.Fatalf("import: %d %v %+v", n, err, got)
	}
	if got[0].Action != "ha.leave.auth_failed" || got[0].Result != ResultDenied || got[1].Details["at"] != "2026-01-02T03:04:05Z" || got[1].Details["spooled"] != true || got[1].Actor.Name != "admin" {
		t.Errorf("entries %+v", got)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() != 0 {
		t.Error("the spool was not emptied by the import")
	}
	if n, err := ImportSpool(context.Background(), filepath.Join(t.TempDir(), "none"), nil); n != 0 || err != nil {
		t.Errorf("no spool: %d %v", n, err)
	}
}

// An entry spooled while the API runs (the root CLI on a single node) is
// imported within the interval, not at the API's next start.
func TestWatchSpool(t *testing.T) {
	path := filepath.Join(t.TempDir(), SpoolName)
	got := make(chan Entry, 4)
	write := func(_ context.Context, e Entry) error { got <- e; return nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go WatchSpool(ctx, path, 20*time.Millisecond, write, func(int, error) {})
	time.Sleep(50 * time.Millisecond)
	if err := AppendSpool(path, time.Now(), Entry{Actor: Actor{Type: "system", Name: "root (easymanagerctl)"}, Action: "ha.leave", Result: ResultSuccess}); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-got:
		if e.Action != "ha.leave" {
			t.Fatalf("imported %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the spooled entry was not imported while the API ran")
	}
	// The import empties the spool right after the write.
	for i := 0; i < 100; i++ {
		if fi, err := os.Stat(path); err == nil && fi.Size() == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() != 0 {
		t.Errorf("the spool was not emptied by the import: %v", err)
	}
}

// An entry appended while an import runs is kept for the next one.
func TestSpoolAppendDuringImport(t *testing.T) {
	path := filepath.Join(t.TempDir(), SpoolName)
	if err := AppendSpool(path, time.Now(), Entry{Action: "ha.leave.auth_failed", Result: ResultDenied}); err != nil {
		t.Fatal(err)
	}
	appended := make(chan error)
	n, err := ImportSpool(context.Background(), path, func(context.Context, Entry) error {
		// The CLI appends now: it waits for the importer's lock.
		go func() { appended <- AppendSpool(path, time.Now(), Entry{Action: "ha.leave", Result: ResultSuccess}) }()
		time.Sleep(50 * time.Millisecond)
		return nil
	})
	if err != nil || n != 1 {
		t.Fatalf("import: %d %v", n, err)
	}
	if err := <-appended; err != nil {
		t.Fatal(err)
	}
	var got []string
	if _, err := ImportSpool(context.Background(), path, func(_ context.Context, e Entry) error { got = append(got, e.Action); return nil }); err != nil || len(got) != 1 || got[0] != "ha.leave" {
		t.Fatalf("the entry appended during the import: %v %v", got, err)
	}
}
