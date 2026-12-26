package clusterbackup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

const scheduleFile = "schedule.json"

// Schedule is the scheduled backup: a daily or weekly run (UTC), encrypted to an age public key so that nothing secret
// is kept at rest on EasyManager (restoring needs the private key, which stays with the operator).
type Schedule struct {
	Enabled   bool   `json:"enabled"`
	Frequency string `json:"frequency" enum:"daily,weekly" doc:"daily or weekly"`
	Time      string `json:"time" example:"02:30" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$" doc:"The time of day, UTC (HH:MM)"`
	Weekday   int    `json:"weekday" minimum:"0" maximum:"6" doc:"For weekly runs: the day, 0 is Sunday"`
	Keep      int    `json:"keep" minimum:"1" maximum:"365" doc:"How many scheduled backups to keep; older scheduled ones are deleted after each run (manual and imported backups are never deleted)"`
	// Recipient is the age public key (age1...) the scheduled files are encrypted to.
	Recipient string `json:"recipient" example:"age1..." doc:"The age public key scheduled backups are encrypted to (make a key pair with age-keygen and keep the private key safe: it opens the backups)"`
	// The next three are answers, not settings.
	NextRun    *time.Time `json:"next_run,omitempty" required:"false" doc:"When the next run is due (UTC)"`
	LastRun    *time.Time `json:"last_run,omitempty" required:"false"`
	LastStatus string     `json:"last_status,omitempty" required:"false" enum:",complete,partial,failed" doc:"How the last run ended"`
	LastBackup string     `json:"last_backup,omitempty" required:"false"`
	LastError  string     `json:"last_error,omitempty" required:"false"`
}

// DefaultSchedule is the schedule before one is set: off, daily at 02:30 UTC, keeping 7.
func DefaultSchedule() Schedule { return Schedule{Frequency: "daily", Time: "02:30", Keep: 7} }

func parseClock(s string) (h, m int, ok bool) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, 0, false
	}
	return t.Hour(), t.Minute(), true
}

// Validate checks the settings.
func (sc Schedule) Validate() error {
	if sc.Frequency != "daily" && sc.Frequency != "weekly" {
		return inputf("frequency is daily or weekly")
	}
	if _, _, ok := parseClock(sc.Time); !ok {
		return inputf("time is HH:MM (UTC)")
	}
	if sc.Weekday < 0 || sc.Weekday > 6 {
		return inputf("weekday is 0 (Sunday) to 6")
	}
	if sc.Keep < 1 || sc.Keep > 365 {
		return inputf("keep is 1 to 365")
	}
	if sc.Recipient != "" {
		if _, err := ParseRecipient(sc.Recipient); err != nil {
			return inputf("recipient is not a valid age public key (age1...): %v", err)
		}
	}
	if sc.Enabled && sc.Recipient == "" {
		return inputf("a scheduled backup needs an age public key (so no passphrase is kept at rest)")
	}
	return nil
}

// NextAfter is the first run strictly after t.
func (sc Schedule) NextAfter(t time.Time) time.Time {
	h, m, _ := parseClock(sc.Time)
	t = t.UTC()
	d := time.Date(t.Year(), t.Month(), t.Day(), h, m, 0, 0, time.UTC)
	if sc.Frequency == "weekly" {
		d = d.AddDate(0, 0, (sc.Weekday-int(d.Weekday())+7)%7)
	}
	for !d.After(t) {
		if sc.Frequency == "weekly" {
			d = d.AddDate(0, 0, 7)
		} else {
			d = d.AddDate(0, 0, 1)
		}
	}
	return d
}

// Schedule reads the schedule (the default when none was set), with its next run.
func (s *Service) Schedule() (Schedule, error) {
	sc := DefaultSchedule()
	b, err := os.ReadFile(s.d.Dir + "/" + scheduleFile)
	if err != nil && !os.IsNotExist(err) {
		return sc, err
	}
	if err == nil {
		if err := json.Unmarshal(b, &sc); err != nil {
			return DefaultSchedule(), err
		}
	}
	sc.NextRun = nil
	if sc.Enabled {
		from := s.d.Now()
		if sc.LastRun != nil {
			from = *sc.LastRun
		}
		n := sc.NextAfter(from)
		sc.NextRun = &n
	}
	return sc, nil
}

// SetSchedule stores the schedule's settings (the answers are kept).
func (s *Service) SetSchedule(in Schedule) (Schedule, error) {
	if err := in.Validate(); err != nil {
		return Schedule{}, err
	}
	cur, err := s.Schedule()
	if err != nil {
		cur = DefaultSchedule()
	}
	in.LastRun, in.LastStatus, in.LastBackup, in.LastError = cur.LastRun, cur.LastStatus, cur.LastBackup, cur.LastError
	if in.Enabled && in.LastRun == nil {
		// A schedule turned on starts counting now: the first run is the next due time, not a catch-up.
		now := s.d.Now().UTC()
		in.LastRun = &now
	}
	if err := s.storeSchedule(in); err != nil {
		return Schedule{}, err
	}
	s.notify()
	return s.Schedule()
}

func (s *Service) storeSchedule(sc Schedule) error {
	sc.NextRun = nil
	b, err := json.MarshalIndent(sc, "", "  ")
	if err != nil {
		return err
	}
	return writeFile0600(s.d.Dir+"/"+scheduleFile, b)
}

func (s *Service) noteRun(status, id, errText string) {
	sc, err := s.Schedule()
	if err != nil {
		return
	}
	now := s.d.Now().UTC()
	sc.LastRun, sc.LastStatus, sc.LastBackup, sc.LastError = &now, status, id, errText
	_ = s.storeSchedule(sc)
	s.notify()
}

// Due runs the scheduled backup when it is due and nothing else is running. Run calls it every half minute.
func (s *Service) Due(ctx context.Context) {
	sc, err := s.Schedule()
	if err != nil || !sc.Enabled || sc.NextRun == nil || s.d.Now().Before(*sc.NextRun) || s.Busy() {
		return
	}
	// Mark the run first so a failure to start is not retried every tick.
	s.noteRun("failed", "", "starting")
	if _, err := s.Create(ctx, Request{Recipient: sc.Recipient, Trigger: "scheduled", CreatedBy: "schedule"}); err != nil {
		s.d.Log.Warn("scheduled cluster backup did not start", "err", err)
		s.noteRun("failed", "", err.Error())
	}
}

// Run is the scheduler: it checks every 30 s until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Due(ctx)
		}
	}
}

// afterScheduled records the run and applies the retention.
func (s *Service) afterScheduled(sc *jobs.StepContext, e Entry) {
	s.noteRun(e.Status, e.ID, "")
	if cur, err := s.Schedule(); err == nil {
		if n, err := s.Prune(cur.Keep); err == nil && n > 0 {
			sc.Detail("Deleted older scheduled backups: " + itoa(n))
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// Prune keeps the newest keep scheduled backups and deletes the older scheduled ones. It returns how many it deleted.
func (s *Service) Prune(keep int) (int, error) {
	if keep < 1 {
		return 0, errors.New("keep at least one backup")
	}
	all, err := s.List()
	if err != nil {
		return 0, err
	}
	var sched []Entry
	for _, e := range all {
		if e.Trigger == "scheduled" {
			sched = append(sched, e)
		}
	}
	sort.Slice(sched, func(i, j int) bool { return sched[i].CreatedAt.After(sched[j].CreatedAt) })
	n := 0
	for i := keep; i < len(sched); i++ {
		if s.Delete(sched[i].ID) == nil {
			n++
		}
	}
	return n, nil
}
