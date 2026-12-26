package clusterbackup

import (
	"context"
	"testing"
	"time"

	"filippo.io/age"
)

func TestScheduleNextRun(t *testing.T) {
	d := Schedule{Enabled: true, Frequency: "daily", Time: "02:30", Keep: 3}
	at := func(s string) time.Time { x, _ := time.Parse(time.RFC3339, s); return x }
	if got := d.NextAfter(at("2026-12-26T01:00:00Z")); !got.Equal(at("2026-12-26T02:30:00Z")) {
		t.Fatal(got)
	}
	if got := d.NextAfter(at("2026-12-26T02:30:00Z")); !got.Equal(at("2026-12-27T02:30:00Z")) {
		t.Fatalf("a run is strictly after: %v", got)
	}
	w := Schedule{Frequency: "weekly", Weekday: 1, Time: "23:15"} // Monday
	if got := w.NextAfter(at("2026-12-26T10:00:00Z")); !got.Equal(at("2026-12-28T23:15:00Z")) {
		t.Fatal(got) // 2026-12-26 is a Saturday
	}
	if got := w.NextAfter(at("2026-12-28T23:15:00Z")); !got.Equal(at("2027-01-04T23:15:00Z")) {
		t.Fatal(got)
	}
}

func TestScheduleValidation(t *testing.T) {
	id, _ := age.GenerateHybridIdentity()
	ok := Schedule{Enabled: true, Frequency: "daily", Time: "02:30", Keep: 7, Recipient: id.Recipient().String()}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*Schedule){
		"no key":      func(s *Schedule) { s.Recipient = "" },
		"bad key":     func(s *Schedule) { s.Recipient = "age1xyz" },
		"bad time":    func(s *Schedule) { s.Time = "25:00" },
		"bad freq":    func(s *Schedule) { s.Frequency = "hourly" },
		"keep 0":      func(s *Schedule) { s.Keep = 0 },
		"bad weekday": func(s *Schedule) { s.Weekday = 7 },
	} {
		s := ok
		mut(&s)
		if s.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	off := Schedule{Frequency: "daily", Time: "02:30", Keep: 7}
	if off.Validate() != nil {
		t.Fatal("a disabled schedule needs no key")
	}
}

func TestScheduledRunsWithoutPassphraseAndRetention(t *testing.T) {
	e := newEnv(t)
	ident, _ := age.GenerateHybridIdentity()
	sc, err := e.svc.SetSchedule(Schedule{Enabled: true, Frequency: "daily", Time: "02:30", Keep: 2, Recipient: ident.Recipient().String()})
	if err != nil {
		t.Fatal(err)
	}
	if sc.NextRun == nil || !sc.NextRun.Equal(time.Date(2026, 12, 26, 2, 30, 0, 0, time.UTC)) {
		t.Fatalf("next %v", sc.NextRun)
	}
	// a manual backup exists too: it is never pruned
	e.backup(pass)
	for day := 0; day < 4; day++ {
		e.svc.Due(context.Background()) // not due yet on the first pass
		e.clock = e.clock.Add(25 * time.Hour)
		e.svc.Due(context.Background())
	}
	list, _ := e.svc.List()
	var sched, manual int
	for _, en := range list {
		if en.Trigger == "scheduled" {
			sched++
		} else {
			manual++
		}
	}
	if sched != 2 || manual != 1 {
		t.Fatalf("scheduled %d manual %d (keep 2, manual kept)", sched, manual)
	}
	cur, _ := e.svc.Schedule()
	if cur.LastStatus != "complete" || cur.LastBackup == "" || cur.LastRun == nil {
		t.Fatalf("%+v", cur)
	}
	// disabled: nothing runs
	cur.Enabled = false
	if _, err := e.svc.SetSchedule(cur); err != nil {
		t.Fatal(err)
	}
	n := len(e.runs.Runs)
	e.clock = e.clock.Add(48 * time.Hour)
	e.svc.Due(context.Background())
	if len(e.runs.Runs) != n {
		t.Fatal("a disabled schedule ran")
	}
}

func TestScheduleNotDueBeforeTime(t *testing.T) {
	e := newEnv(t)
	ident, _ := age.GenerateHybridIdentity()
	if _, err := e.svc.SetSchedule(Schedule{Enabled: true, Frequency: "daily", Time: "02:30", Keep: 2, Recipient: ident.Recipient().String()}); err != nil {
		t.Fatal(err)
	}
	e.svc.Due(context.Background())
	if len(e.runs.Runs) != 0 {
		t.Fatal("ran before its time")
	}
	e.clock = time.Date(2026, 12, 26, 2, 31, 0, 0, time.UTC)
	e.svc.Due(context.Background())
	if len(e.runs.Runs) != 1 {
		t.Fatal("did not run when due")
	}
	e.svc.Due(context.Background())
	if len(e.runs.Runs) != 1 {
		t.Fatal("ran twice for one slot")
	}
}

func TestPrune(t *testing.T) {
	e := newEnv(t)
	ident, _ := age.GenerateHybridIdentity()
	for i := 0; i < 4; i++ {
		e.clock = e.clock.Add(time.Hour)
		if _, err := e.svc.Create(context.Background(), Request{Recipient: ident.Recipient().String(), Trigger: "scheduled"}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := e.svc.Prune(1)
	if err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
	l, _ := e.svc.List()
	if len(l) != 1 || !l[0].CreatedAt.Equal(e.clock) {
		t.Fatalf("kept %+v", l)
	}
	if _, err := e.svc.Prune(0); err == nil {
		t.Fatal("pruned everything")
	}
}

func TestClassicX25519KeysStillWork(t *testing.T) {
	e := newEnv(t)
	//lint:ignore SA1019 the compatibility with older age-keygen keys is what is tested
	id, _ := age.GenerateX25519Identity()
	if _, err := e.svc.Create(context.Background(), Request{Recipient: id.Recipient().String(), Trigger: "scheduled"}); err != nil {
		t.Fatal(err)
	}
	l, _ := e.svc.List()
	if _, err := e.svc.InspectStored(context.Background(), l[0].ID, id.String()); err != nil {
		t.Fatal(err)
	}
}
