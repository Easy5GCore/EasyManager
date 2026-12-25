package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/aymanbagabas/go-udiff"
)

// KeepDetails is how many of the newest jobs keep their detailed logs and
// file diffs; older jobs keep their steps and summary only.
const KeepDetails = 300

type dbStore struct{ db *sql.DB }

func (s dbStore) addEvent(ctx context.Context, jobID uint64, e *Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO job_events (job_id, seq, phase, ts, kind, level, message, body) VALUES (?,?,?,?,?,?,?,?)`,
		jobID, e.Seq, e.Phase, e.TS, e.Kind, e.Level, e.Message, string(body))
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	e.ID = uint64(id)
	return nil
}

func nullStr(s string, keep bool) any {
	if !keep {
		return nil
	}
	return s
}

func (s dbStore) addFile(ctx context.Context, jobID uint64, f *ChangedFileContent) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO job_files (job_id, seq, phase, ts, component, path, action, language, added, removed,
		sha_before, sha_after, size_before, size_after, mode, owner, content_kept, note, before_content, after_content)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		jobID, f.Seq, f.Phase, f.TS, f.Component, f.Path, f.Action, f.Language, f.Added, f.Removed,
		f.SHABefore, f.SHAAfter, f.SizeBefore, f.SizeAfter, f.Mode, f.Owner, f.ContentKept, f.Note,
		nullStr(f.Before, f.ContentKept), nullStr(f.After, f.ContentKept))
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	f.ID = uint64(id)
	return nil
}

func (s dbStore) setReverted(ctx context.Context, jobID, fileID uint64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE job_files SET reverted = TRUE WHERE job_id = ? AND id = ?`, jobID, fileID)
	return err
}

// pruneDetails drops the detailed logs of all but the newest KeepDetails jobs.
func (r *Runner) pruneDetails(ctx context.Context) {
	var cutoff uint64
	err := r.db.QueryRowContext(ctx, `SELECT id FROM jobs ORDER BY id DESC LIMIT 1 OFFSET ?`, KeepDetails).Scan(&cutoff)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		r.log.Warn("job log pruning failed", "err", err)
		return
	}
	for _, q := range []string{
		`DELETE FROM job_events WHERE job_id <= ?`,
		`DELETE FROM job_files WHERE job_id <= ?`,
		`UPDATE jobs SET details_pruned = TRUE WHERE id <= ? AND details_pruned = FALSE`,
	} {
		if _, err := r.db.ExecContext(ctx, q, cutoff); err != nil {
			r.log.Warn("job log pruning failed", "err", err)
			return
		}
	}
}

// EventPage is a slice of a job's events.
type EventPage struct {
	Events []Event `json:"events"`
	// More is set when further events follow; fetch them with after=Last.
	More bool   `json:"more"`
	Last uint64 `json:"last" doc:"ID of the last event returned (or the after value when none)"`
}

// Events returns the job's events with IDs above after, oldest first.
func (r *Runner) Events(ctx context.Context, jobID, after uint64, limit int) (*EventPage, error) {
	if limit <= 0 || limit > MaxEvents {
		limit = 1000
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id, body FROM job_events WHERE job_id = ? AND id > ? ORDER BY id LIMIT ?`, jobID, after, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &EventPage{Events: []Event{}, Last: after}
	for rows.Next() {
		var id uint64
		var body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		if len(out.Events) == limit {
			out.More = true
			break
		}
		var e Event
		if err := json.Unmarshal([]byte(body), &e); err != nil {
			e = Event{Kind: KindError, Level: LevelError, Message: "unreadable event: " + err.Error()}
		}
		e.ID = id
		out.Events = append(out.Events, e)
		out.Last = id
	}
	return out, rows.Err()
}

const fileCols = `id, seq, phase, ts, component, path, action, language, added, removed, sha_before, sha_after, size_before, size_after, mode, owner, content_kept, note, reverted`

func scanFile(sc interface{ Scan(...any) error }, extra ...any) (ChangedFile, error) {
	var f ChangedFile
	var sb, sa sql.NullInt64
	dest := append([]any{&f.ID, &f.Seq, &f.Phase, &f.TS, &f.Component, &f.Path, &f.Action, &f.Language, &f.Added, &f.Removed,
		&f.SHABefore, &f.SHAAfter, &sb, &sa, &f.Mode, &f.Owner, &f.ContentKept, &f.Note, &f.Reverted}, extra...)
	if err := sc.Scan(dest...); err != nil {
		return f, err
	}
	if sb.Valid {
		f.SizeBefore = &sb.Int64
	}
	if sa.Valid {
		f.SizeAfter = &sa.Int64
	}
	return f, nil
}

// Files lists the configuration files the job changed (without content).
func (r *Runner) Files(ctx context.Context, jobID uint64) ([]ChangedFile, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+fileCols+` FROM job_files WHERE job_id = ? ORDER BY id`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChangedFile{}
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// File returns one file change with its masked content before and after.
func (r *Runner) File(ctx context.Context, jobID, fileID uint64) (*ChangedFileContent, error) {
	var before, after sql.NullString
	f, err := scanFile(r.db.QueryRowContext(ctx, `SELECT `+fileCols+`, before_content, after_content FROM job_files WHERE job_id = ? AND id = ?`, jobID, fileID), &before, &after)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &ChangedFileContent{ChangedFile: f, Before: before.String, After: after.String}, nil
}

// WriteText writes a plain-text rendering of the job: header, steps with
// their events and command output, and (withDiffs) unified diffs of the
// files it changed.
func (r *Runner) WriteText(ctx context.Context, w io.Writer, jobID uint64, withDiffs bool) error {
	j, err := r.Get(ctx, jobID)
	if err != nil {
		return err
	}
	ts := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
	fmt.Fprintf(w, "EasyManager job #%d — %s\n", j.ID, j.Title)
	fmt.Fprintf(w, "Kind:     %s\n", j.Kind)
	fmt.Fprintf(w, "Status:   %s\n", j.Status)
	if j.CreatedByName != "" {
		fmt.Fprintf(w, "Started by: %s\n", j.CreatedByName)
	}
	if j.Trigger != "" {
		fmt.Fprintf(w, "Trigger:  %s\n", j.Trigger)
	}
	fmt.Fprintf(w, "Created:  %s\n", ts(j.CreatedAt))
	if j.StartedAt != nil {
		fmt.Fprintf(w, "Started:  %s\n", ts(*j.StartedAt))
	}
	if j.FinishedAt != nil {
		fmt.Fprintf(w, "Finished: %s\n", ts(*j.FinishedAt))
		if j.StartedAt != nil {
			fmt.Fprintf(w, "Duration: %s\n", fmtDuration(j.FinishedAt.Sub(*j.StartedAt)))
		}
	}
	if j.Summary != "" {
		fmt.Fprintf(w, "Summary:  %s\n", j.Summary)
	}
	if j.Error != "" {
		fmt.Fprintf(w, "Error:    %s\n", j.Error)
	}
	if len(j.Input) > 0 {
		fmt.Fprintf(w, "Input:    %s\n", j.Input)
	}
	if len(j.Result) > 0 {
		fmt.Fprintf(w, "Result:   %s\n", j.Result)
	}
	if j.DetailsPruned {
		fmt.Fprintf(w, "\n(The detailed log of this job was pruned: only the newest %d jobs keep it.)\n", KeepDetails)
	}
	fmt.Fprintf(w, "\nSteps:\n")
	for _, s := range j.Steps {
		d := ""
		if s.StartedAt != nil && s.FinishedAt != nil {
			d = " (" + fmtDuration(s.FinishedAt.Sub(*s.StartedAt)) + ")"
		}
		fmt.Fprintf(w, "  %d. %-60s %s%s\n", s.Seq+1, s.Name, s.Status, d)
		if s.Error != "" {
			fmt.Fprintf(w, "     error: %s\n", s.Error)
		}
	}
	fmt.Fprintf(w, "\nEvent log:\n")
	cur, curPhase := -2, ""
	var after uint64
	for {
		page, err := r.Events(ctx, jobID, after, 1000)
		if err != nil {
			return err
		}
		for _, e := range page.Events {
			if e.Seq != cur || e.Phase != curPhase {
				cur, curPhase = e.Seq, e.Phase
				switch {
				case e.Seq < 0:
					fmt.Fprintf(w, "\n== Job\n")
				case e.Seq < len(j.Steps):
					label := ""
					if e.Phase == PhaseUndo {
						label = " — rollback"
					}
					fmt.Fprintf(w, "\n== Step %d/%d: %s%s\n", e.Seq+1, len(j.Steps), j.Steps[e.Seq].Name, label)
				default:
					fmt.Fprintf(w, "\n== Step %d\n", e.Seq+1)
				}
			}
			writeEventText(w, ts(e.TS), e)
		}
		if !page.More {
			break
		}
		after = page.Last
	}
	files, err := r.Files(ctx, jobID)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	fmt.Fprintf(w, "\nFiles:\n")
	for _, f := range files {
		extra := ""
		if f.Reverted {
			extra = " (restored by rollback)"
		}
		fmt.Fprintf(w, "  %-9s %-60s +%d -%d%s\n", f.Action, f.Path, f.Added, f.Removed, extra)
	}
	if !withDiffs {
		fmt.Fprintf(w, "\n(File contents are shown only to users with the config.read permission.)\n")
		return nil
	}
	for _, f := range files {
		if f.Action == "unchanged" {
			continue
		}
		fc, err := r.File(ctx, jobID, f.ID)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "\n")
		if !fc.ContentKept {
			fmt.Fprintf(w, "--- %s\n(%s)\n", f.Path, fc.Note)
			continue
		}
		a, b := "a"+f.Path, "b"+f.Path
		if f.Action == "created" {
			a = "/dev/null"
		}
		if f.Action == "removed" {
			b = "/dev/null"
		}
		fmt.Fprint(w, udiff.Unified(a, b, fc.Before, fc.After))
	}
	return nil
}

func writeEventText(w io.Writer, ts string, e Event) {
	lvl := strings.ToUpper(e.Level)
	kind := strings.ToUpper(e.Kind)
	fmt.Fprintf(w, "[%s] %-5s %-8s %s\n", ts, lvl, kind, e.Message)
	if e.Command != "" && !strings.Contains(e.Message, e.Command) {
		fmt.Fprintf(w, "    $ %s\n", e.Command)
	}
	if e.ExitCode != nil || e.DurationMS > 0 {
		var parts []string
		if e.ExitCode != nil {
			parts = append(parts, fmt.Sprintf("exit %d", *e.ExitCode))
		}
		if e.DurationMS > 0 {
			parts = append(parts, fmt.Sprintf("%d ms", e.DurationMS))
		}
		fmt.Fprintf(w, "    (%s)\n", strings.Join(parts, ", "))
	}
	if e.SHABefore != "" || e.SHAAfter != "" {
		fmt.Fprintf(w, "    sha256 %s -> %s\n", orDash(e.SHABefore), orDash(e.SHAAfter))
	}
	keys := make([]string, 0, len(e.Fields))
	for k := range e.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := e.Fields[k]
		if strings.Contains(v, "\n") {
			fmt.Fprintf(w, "    %s:\n", k)
			for _, ln := range strings.Split(strings.TrimRight(v, "\n"), "\n") {
				fmt.Fprintf(w, "      %s\n", ln)
			}
			continue
		}
		fmt.Fprintf(w, "    %s: %s\n", k, v)
	}
	if e.Output != "" {
		for _, ln := range strings.Split(strings.TrimRight(e.Output, "\n"), "\n") {
			fmt.Fprintf(w, "    | %s\n", ln)
		}
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
