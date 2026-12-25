package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func testLog() (*Log, *memStore, *[]string) {
	m := &memStore{}
	var pushed []string
	l := newLog(context.Background(), 7, m, func(typ string, _ any) { pushed = append(pushed, typ) })
	return l, m, &pushed
}

func TestRecordKeepsOrderStepAndPhase(t *testing.T) {
	l, m, pushed := testLog()
	clock := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	l.now = func() time.Time { clock = clock.Add(time.Millisecond); return clock }

	l.Info("before the steps")
	l.at(0, "")
	l.Info("doing step 0")
	l.at(1, "")
	l.Warn("careful")
	l.at(0, PhaseUndo)
	l.Error("rollback problem")

	if len(m.events) != 4 {
		t.Fatalf("stored %d events, want 4", len(m.events))
	}
	want := []struct {
		seq   int
		phase string
		kind  string
		level string
	}{{-1, "", KindInfo, LevelInfo}, {0, "", KindInfo, LevelInfo}, {1, "", KindWarning, LevelWarn}, {0, PhaseUndo, KindError, LevelError}}
	for i, w := range want {
		e := m.events[i]
		if e.Seq != w.seq || e.Phase != w.phase || e.Kind != w.kind || e.Level != w.level {
			t.Errorf("event %d = seq %d phase %q kind %s level %s, want %+v", i, e.Seq, e.Phase, e.Kind, e.Level, w)
		}
		if i > 0 && (!e.TS.After(m.events[i-1].TS) || e.ID <= m.events[i-1].ID) {
			t.Errorf("event %d is out of order", i)
		}
	}
	if len(*pushed) != 4 {
		t.Errorf("pushed %d live events, want 4", len(*pushed))
	}
	st := l.Stats()
	if st.Events != 4 || st.Warnings != 1 || st.Errors != 1 {
		t.Errorf("stats = %+v", st)
	}
}

func TestNilLogIsANoOp(t *testing.T) {
	var l *Log
	l.Info("x")
	l.Secrets(map[string]string{"a": "secret-value"})
	l.File(FileDiff{Path: "/etc/x", After: "y"})
	l.UnitState("a.service", "active", "running", 1, 0)
	if got := l.Scrub("abc"); got != "abc" {
		t.Errorf("Scrub on nil log = %q", got)
	}
	if From(context.Background()) != nil {
		t.Error("From found a log in a plain context")
	}
}

func TestTrimOutputKeepsStartAndEnd(t *testing.T) {
	out := "START" + strings.Repeat("x", 100_000) + "END"
	got, cut := TrimOutput(out, MaxOutputBytes)
	if !cut {
		t.Fatal("not trimmed")
	}
	if !strings.HasPrefix(got, "START") || !strings.HasSuffix(got, "END") {
		t.Error("lost the start or the end of the output")
	}
	if !strings.Contains(got, "bytes omitted") {
		t.Error("no note about the trimmed output")
	}
	if len(got) > MaxOutputBytes+200 {
		t.Errorf("trimmed output is %d bytes", len(got))
	}
	short := "all of it"
	if got, cut := TrimOutput(short, MaxOutputBytes); cut || got != short {
		t.Error("short output was changed")
	}

	l, m, _ := testLog()
	l.Record(Event{Kind: KindCommand, Command: "nft -c", Output: out})
	e := m.events[0]
	if e.OutputBytes != len(out) || len(e.Output) > MaxOutputBytes+200 {
		t.Errorf("event output %d bytes, output_bytes %d", len(e.Output), e.OutputBytes)
	}
}

func TestEventLimits(t *testing.T) {
	l, m, _ := testLog()
	for i := 0; i < MaxEvents+100; i++ {
		l.Info("event")
	}
	if len(m.events) != MaxEvents+1 {
		t.Fatalf("stored %d events, want %d (+1 limit note)", len(m.events), MaxEvents+1)
	}
	last := m.events[len(m.events)-1]
	if last.Kind != KindWarning || !strings.Contains(last.Message, "limit") {
		t.Errorf("no limit note, last event = %+v", last)
	}
	st := l.Stats()
	if st.Dropped != 100 || st.Events != MaxEvents+100 {
		t.Errorf("stats = events %d dropped %d", st.Events, st.Dropped)
	}
	// Errors still make it past the limit.
	l.Error("the step failed: disk full")
	if got := m.events[len(m.events)-1]; got.Message != "the step failed: disk full" {
		t.Errorf("error past the limit not stored: %+v", got)
	}

	// The byte bound applies as well.
	l2, m2, _ := testLog()
	big := strings.Repeat("y", MaxOutputBytes)
	for i := 0; i < 1000; i++ {
		l2.Record(Event{Kind: KindCommand, Output: big})
	}
	total := 0
	for _, e := range m2.events {
		total += e.size()
	}
	if total > MaxEventBytes+MaxOutputBytes {
		t.Errorf("stored %d bytes of events", total)
	}
	if l2.Stats().Dropped == 0 {
		t.Error("nothing dropped over the byte limit")
	}
}

func TestMessagesAreBounded(t *testing.T) {
	l, m, _ := testLog()
	l.Info(strings.Repeat("é", MaxMessageBytes))
	if n := len(m.events[0].Message); n > MaxMessageBytes+40 {
		t.Errorf("message is %d bytes", n)
	}
	if !strings.HasSuffix(m.events[0].Message, "bytes)") {
		t.Error("no note on the cut message")
	}
}

const secretVal = "s3cr3t-Pa55word-xyz"

func noSecret(t *testing.T, what string, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), secretVal) || strings.Contains(string(b), "hunter22") {
		t.Errorf("%s contains a secret value: %s", what, b)
	}
}

func TestSecretsAreScrubbed(t *testing.T) {
	l, m, _ := testLog()
	l.Secrets(map[string]string{"amf.amf.url_amf": secretVal, "tiny": "abc"})
	l.Record(Event{Kind: KindCommand, Message: "connect with " + secretVal, Command: "mysql -p" + secretVal,
		Output: "line 1\nERROR password " + secretVal + " rejected\n", Fields: map[string]string{"dsn": "mysql://u:" + secretVal + "@h/db"},
		State: secretVal, Result: secretVal})
	e := m.events[0]
	noSecret(t, "event", e)
	if !strings.Contains(e.Output, "«secret:amf.amf.url_amf»") {
		t.Errorf("secret not replaced by its placeholder: %q", e.Output)
	}
	// Values too short to search for are left alone (files mask them by key).
	if l.Scrub("abc") != "abc" {
		t.Error("a 3-byte value was scrubbed")
	}
	// Existing placeholders survive, even when a secret value occurs in them.
	l.Secret("secret", "secret:")
	in := "x «secret:a.b.secret» y secret: z"
	if got := l.Scrub(in); got != "x «secret:a.b.secret» y «secret:secret» z" {
		t.Errorf("Scrub(%q) = %q", in, got)
	}
	// Step errors are scrubbed through the same log.
	if got := l.Scrub("access denied for " + secretVal); strings.Contains(got, secretVal) {
		t.Errorf("Scrub left the value: %q", got)
	}
	// Longest value first: a secret containing another is replaced whole.
	l.Secrets(map[string]string{"long": secretVal + "-more", "short": secretVal})
	if got := l.Scrub(secretVal + "-more"); got != "«secret:long»" {
		t.Errorf("nested secrets: %q", got)
	}
}

func TestFileDiffs(t *testing.T) {
	l, m, pushed := testLog()
	l.Secrets(map[string]string{"hss.config.password": secretVal})
	l.at(3, "")
	before := "a: 1\nb: «secret:hss.config.password»\nc: 3\n"
	// A stray raw value (not at a secret key) is scrubbed as well.
	after := "a: 1\nb: «secret:hss.config.password»\nc: 4\n# was " + secretVal + "\n"
	l.noteWrite("/etc/example/config.yaml", writeMeta{shaBefore: "aaa", shaAfter: "bbb", mode: "0640", owner: "root:hss"})
	l.File(FileDiff{Component: "hss", Path: "/etc/example/config.yaml", Language: "yaml", Before: before, After: after, Existed: true})
	l.File(FileDiff{Component: "dns", Path: "/etc/bind/new.zone", After: "x\ny\n"})
	l.File(FileDiff{Component: "dns", Path: "/etc/bind/old.zone", Before: "z\n", Existed: true, Removed: true})
	l.File(FileDiff{Component: "hosts", Path: "/etc/hosts", Unchanged: true, Note: "already as rendered"})

	if len(m.files) != 4 {
		t.Fatalf("%d files recorded", len(m.files))
	}
	noSecret(t, "files", m.files)
	f := m.files[0]
	if f.Action != "modified" || f.Added != 2 || f.Removed != 1 || f.Seq != 3 || !f.ContentKept {
		t.Errorf("modified file = %+v", f.ChangedFile)
	}
	if f.SHABefore != "aaa" || f.SHAAfter != "bbb" || f.Mode != "0640" || f.Owner != "root:hss" {
		t.Errorf("write metadata not attached: %+v", f.ChangedFile)
	}
	if !strings.Contains(f.After, "«secret:hss.config.password»") || !strings.Contains(f.After, "# was «secret:hss.config.password»") {
		t.Errorf("after = %q", f.After)
	}
	if m.files[1].Action != "created" || m.files[1].Added != 2 || m.files[1].Language != "plaintext" {
		t.Errorf("created file = %+v", m.files[1].ChangedFile)
	}
	if m.files[2].Action != "removed" || m.files[2].Removed != 1 {
		t.Errorf("removed file = %+v", m.files[2].ChangedFile)
	}
	if u := m.files[3]; u.Action != "unchanged" || u.ContentKept || u.Note != "already as rendered" {
		t.Errorf("unchanged file = %+v", u.ChangedFile)
	}
	if l.Stats().FilesUnchanged != 1 {
		t.Errorf("stats = %+v", l.Stats())
	}
	files := 0
	for _, p := range *pushed {
		if p == "file" {
			files++
		}
	}
	if files != 4 {
		t.Errorf("pushed %d file events", files)
	}

	// A rollback that writes the file marks its change reverted.
	l.at(3, PhaseUndo)
	l.noteWrite("/etc/example/config.yaml", writeMeta{})
	if !m.files[0].Reverted || m.files[1].Reverted {
		t.Error("rollback write didn't mark the change reverted")
	}
}

func TestFileDiffSizeLimits(t *testing.T) {
	l, m, _ := testLog()
	huge := strings.Repeat("line\n", MaxFileBytes/5+10)
	l.File(FileDiff{Path: "/etc/big.cfg", Before: "a\n", After: huge, Existed: true})
	f := m.files[0]
	if f.ContentKept || f.Before != "" || f.After != "" || !strings.Contains(f.Note, "larger than") {
		t.Errorf("oversized file kept: kept=%v note=%q", f.ContentKept, f.Note)
	}
	if f.Added == 0 {
		t.Error("line counts missing for a large file")
	}

	// The per-job total.
	l2, m2, _ := testLog()
	chunk := strings.Repeat("z", MaxFileBytes-10)
	for i := 0; i < MaxJobFileBytes/MaxFileBytes+2; i++ {
		l2.File(FileDiff{Path: "/etc/f.cfg", After: chunk})
	}
	kept, total := 0, 0
	for _, f := range m2.files {
		if f.ContentKept {
			kept++
			total += len(f.Before) + len(f.After)
		} else if !strings.Contains(f.Note, "limit") {
			t.Errorf("note = %q", f.Note)
		}
	}
	if total > MaxJobFileBytes || kept == len(m2.files) {
		t.Errorf("kept %d of %d files, %d bytes", kept, len(m2.files), total)
	}
}

func TestSummary(t *testing.T) {
	cases := []struct {
		s    Stats
		want string
	}{
		{Stats{FilesModified: 9, FilesCreated: 3, ServiceActions: map[string]int{"restart": 4, "enable": 4}, Databases: 4, Commands: 5},
			"12 files changed (3 new), 4 services restarted, 4 databases provisioned, 5 checks run"},
		{Stats{FilesModified: 1, ServiceActions: map[string]int{"reload": 1}, Commands: 1, CommandsFailed: 1, Errors: 2},
			"1 file changed, 1 service reloaded, 1 check run (1 failed), 2 errors"},
		{Stats{FilesUnchanged: 30}, "no file changes"},
		// Starts of running units and stops of stopped ones aren't changes.
		{Stats{FilesRestored: 2, ServiceNoOps: map[string]int{"start": 14}}, "14 services already running, 2 files restored by rollback"},
		{Stats{ServiceActions: map[string]int{"start": 2, "restart": 1}, ServiceNoOps: map[string]int{"start": 12, "enable": 14}},
			"1 service restarted, 2 services started (12 already running)"},
		{Stats{ServiceNoOps: map[string]int{"stop": 1, "restart": 3}}, "1 service already stopped"},
		{Stats{FilesModified: 2, FilesRemoved: 1, FilesRestored: 3, Warnings: 1}, "3 files changed (1 removed), 3 files restored by rollback, 1 warning"},
		{Stats{}, ""},
	}
	for _, c := range cases {
		if got := c.s.Summary(); got != c.want {
			t.Errorf("Summary(%+v) = %q, want %q", c.s, got, c.want)
		}
	}
}

func TestStatsCountWhatHappened(t *testing.T) {
	l, _, _ := testLog()
	l.at(0, "")
	zero, one := 0, 1
	l.Record(Event{Kind: KindCommand, ExitCode: &zero})
	l.Record(Event{Kind: KindCommand, ExitCode: &one, Level: LevelError})
	l.Record(Event{Kind: KindService, Action: "restart", Result: "done"})
	l.Record(Event{Kind: KindService, Action: "restart", Result: "failed", Level: LevelError})
	l.Record(Event{Kind: KindService, Action: "start", Result: "done", NoOp: true})
	l.Record(Event{Kind: KindService, Action: "start", Result: "done", NoOp: true})
	l.Record(Event{Kind: KindDatabase, Database: "amf"})
	l.Record(Event{Kind: KindFile, Action: "created"})
	l.Record(Event{Kind: KindFile, Action: "modified"})
	l.Record(Event{Kind: KindFile, Action: "removed"})
	l.at(0, PhaseUndo)
	l.Record(Event{Kind: KindFile, Action: "modified"})
	st := l.Stats()
	if st.Commands != 2 || st.CommandsFailed != 1 || st.ServiceActions["restart"] != 1 || st.Databases != 1 ||
		st.ServiceActions["start"] != 0 || st.ServiceNoOps["start"] != 2 ||
		st.FilesCreated != 1 || st.FilesModified != 1 || st.FilesRemoved != 1 || st.FilesRestored != 1 || st.Errors != 2 {
		t.Errorf("stats = %+v", st)
	}
}

func TestPreludeIsAdopted(t *testing.T) {
	pre := NewPrelude()
	pre.Secrets(map[string]string{"a.b.c": secretVal})
	pre.Info("validated")
	l, m, _ := testLog()
	l.at(2, "")
	l.adopt(pre)
	if len(m.events) != 1 || m.events[0].Seq != -1 || m.events[0].Message != "validated" {
		t.Fatalf("adopted events = %+v", m.events)
	}
	if got := l.Scrub(secretVal); got != "«secret:a.b.c»" {
		t.Errorf("prelude secrets not adopted: %q", got)
	}
	// Adopting keeps the current step for later events.
	l.Info("next")
	if m.events[1].Seq != 2 {
		t.Errorf("seq after adopt = %d", m.events[1].Seq)
	}
}

func TestUnitStateRecordsChangesOnly(t *testing.T) {
	l, m, _ := testLog()
	for i := 0; i < 5; i++ {
		l.UnitState("named.service", "activating", "start", 0, 0)
	}
	l.UnitState("named.service", "active", "running", 1234, 0)
	l.UnitState("named.service", "active", "running", 1234, 0)
	l.UnitState("named.service", "failed", "failed", 0, 1)
	if len(m.events) != 3 {
		t.Fatalf("%d events, want 3 transitions", len(m.events))
	}
	if m.events[0].Level != LevelWarn || m.events[1].Level != LevelInfo || m.events[2].Level != LevelError {
		t.Errorf("levels = %s %s %s", m.events[0].Level, m.events[1].Level, m.events[2].Level)
	}
	if !strings.Contains(m.events[1].Message, "PID 1234") {
		t.Errorf("message = %q", m.events[1].Message)
	}
}
