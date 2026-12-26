// Package jobs runs durable, multi-step workflows (wizards, provisioning
// sagas, config applies) with per-step progress, compensation and live
// events.
//
// A job is a sequence of steps. Each step has a Do and an optional Undo.
// If a step fails, completed steps are compensated in reverse order. If a
// compensation also fails, the job ends "partial" and the UI shows exactly
// which components are in which state, so nothing is hidden.
//
// Every job also keeps a detailed event log (see Log): what each step did,
// the commands and validators it ran with their output, the services it
// controlled, the databases it provisioned and the files it wrote, with
// the configuration files' masked content before and after for diffs.
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/ws"
)

// Status values.
const (
	StatusPending    = "pending"
	StatusRunning    = "running"
	StatusSucceeded  = "succeeded"
	StatusFailed     = "failed"
	StatusRolledBack = "rolled_back"
	StatusPartial    = "partial"

	StepPending            = "pending"
	StepRunning            = "running"
	StepSucceeded          = "succeeded"
	StepFailed             = "failed"
	StepSkipped            = "skipped"
	StepCompensated        = "compensated"
	StepCompensationFailed = "compensation_failed"
)

// SoftError ends a step in a state of its own (StepFailed or StepSkipped) without failing the job: the job goes on with
// the next step and ends succeeded. A backup that leaves a part out uses it, so the part's step shows red (failed) or
// neutral (skipped, not part of the cluster or not owned) while the backup as a whole is partial, not failed.
type SoftError struct {
	Status string // StepFailed or StepSkipped
	Msg    string
}

func (e *SoftError) Error() string { return e.Msg }

// Soft returns a SoftError (status StepFailed or StepSkipped).
func Soft(status, msg string) error {
	if status != StepFailed {
		status = StepSkipped
	}
	return &SoftError{Status: status, Msg: msg}
}

// StepContext is passed to step functions. Its context carries the job's
// Log, so agent calls made through a TracedAgent and From(ctx) record into
// the current step.
type StepContext struct {
	context.Context
	JobID uint64
	// Detail records a human-readable note for the current step (shown
	// under the step and kept in the event log).
	Detail func(string)
	// Values carries data between steps of the same job.
	Values map[string]any
	// Log is the job's detailed log.
	Log *Log
}

// Step is one unit of work.
type Step struct {
	Name string
	Do   func(*StepContext) error
	Undo func(*StepContext) error // optional compensation
}

// Spec describes a job to run.
type Spec struct {
	Kind      string
	Title     string
	CreatedBy uint64
	Input     any
	// Trigger says what started the job (shown on the job page).
	Trigger string
	// Prelude holds events recorded before the job was created (see NewPrelude).
	Prelude *Log
	Steps   []Step
	// Result, if set, produces the job's result after all steps succeed.
	Result func(*StepContext) any
}

// Job is a stored job with its steps.
type Job struct {
	ID        uint64  `json:"id"`
	Kind      string  `json:"kind"`
	Title     string  `json:"title"`
	Status    string  `json:"status"`
	CreatedBy *uint64 `json:"created_by,omitempty"`
	// CreatedByName is the username of the user who started the job.
	CreatedByName string          `json:"created_by_name,omitempty"`
	Trigger       string          `json:"trigger,omitempty"`
	Input         json.RawMessage `json:"input,omitempty"`
	Result        json.RawMessage `json:"result,omitempty"`
	Error         string          `json:"error,omitempty"`
	Progress      int             `json:"progress"`
	// Summary is a one-line account of what the job did.
	Summary string `json:"summary,omitempty"`
	Stats   *Stats `json:"stats,omitempty"`
	// DetailsPruned is set when the job's detailed log was dropped (only
	// the newest jobs keep it).
	DetailsPruned bool       `json:"details_pruned,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	Steps         []JobStep  `json:"steps"`
}

// JobStep is a stored step.
type JobStep struct {
	Seq        int        `json:"seq"`
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	Detail     string     `json:"detail,omitempty"`
	Error      string     `json:"error,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Runner executes jobs.
type Runner struct {
	db  *sql.DB
	hub *ws.Hub
	log *slog.Logger
	wg  sync.WaitGroup

	mu     sync.Mutex
	active map[uint64]*Log
}

// NewRunner returns a runner.
func NewRunner(db *sql.DB, hub *ws.Hub, log *slog.Logger) *Runner {
	return &Runner{db: db, hub: hub, log: log, active: map[uint64]*Log{}}
}

// newLog returns the detailed log of job id, persisted and pushed live.
func (r *Runner) newLog(ctx context.Context, id uint64) *Log {
	var st store
	if r.db != nil {
		st = dbStore{db: r.db}
	}
	l := newLog(ctx, id, st, func(typ string, data any) { r.publish(id, typ, data) })
	l.onError = func(err error) {
		if r.log != nil {
			r.log.Warn("job log write failed", "job", id, "err", err)
		}
	}
	return l
}

func (r *Runner) logOf(id uint64) *Log {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[id]
}

// Wait blocks until running jobs finish (used at shutdown).
func (r *Runner) Wait() { r.wg.Wait() }

// RecoverInterrupted marks jobs left "running" by a previous process as
// failed, so they are visible and can be retried. Call once at startup.
func (r *Runner) RecoverInterrupted(ctx context.Context) error {
	var ids []uint64
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM jobs WHERE status IN (?, ?)`, StatusRunning, StatusPending)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id uint64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		l := newLog(ctx, id, dbStore{db: r.db}, nil)
		l.Record(Event{Kind: KindError, Level: LevelError,
			Message: "Interrupted: easymanager-api restarted while this job was running; steps still marked running did not finish"})
	}
	_, err = r.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, error = 'interrupted by a restart of easymanager-api', finished_at = ?
		  WHERE status IN (?, ?)`, StatusFailed, time.Now().UTC(), StatusRunning, StatusPending)
	return err
}

// Start records the job and runs it in the background. It returns the job ID.
func (r *Runner) Start(ctx context.Context, spec Spec) (uint64, error) {
	id, l, err := r.create(ctx, spec)
	if err != nil {
		return 0, err
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		// Jobs outlive the HTTP request that started them.
		_ = r.run(context.WithoutCancel(ctx), id, spec, l)
	}()
	return id, nil
}

// Run records and runs the job synchronously, returning its final state.
func (r *Runner) Run(ctx context.Context, spec Spec) (*Job, error) {
	id, l, err := r.create(ctx, spec)
	if err != nil {
		return nil, err
	}
	runErr := r.run(ctx, id, spec, l)
	j, err := r.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return j, runErr
}

func (r *Runner) create(ctx context.Context, spec Spec) (uint64, *Log, error) {
	var input any
	if spec.Input != nil {
		b, err := json.Marshal(spec.Input)
		if err != nil {
			return 0, nil, err
		}
		input = string(b)
	}
	var createdBy any
	if spec.CreatedBy != 0 {
		createdBy = spec.CreatedBy
	}
	trigger := spec.Trigger
	if len(trigger) > 255 {
		trigger = validPrefix(trigger[:255])
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT INTO jobs (kind, title, status, created_by, trigger_desc, input) VALUES (?,?,?,?,?,?)`,
		spec.Kind, spec.Title, StatusPending, createdBy, trigger, input)
	if err != nil {
		return 0, nil, err
	}
	id64, _ := res.LastInsertId()
	for i, s := range spec.Steps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO job_steps (job_id, seq, name, status) VALUES (?,?,?,?)`,
			id64, i, s.Name, StepPending); err != nil {
			return 0, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	id := uint64(id64)
	r.pruneDetails(ctx)
	l := r.newLog(ctx, id)
	l.adopt(spec.Prelude)
	r.mu.Lock()
	r.active[id] = l
	r.mu.Unlock()
	r.publish(id, "created", map[string]any{"kind": spec.Kind, "title": spec.Title})
	return id, l, nil
}

func (r *Runner) publish(id uint64, typ string, data any) {
	if r.hub == nil {
		return
	}
	r.hub.Publish(ws.Event{Topic: fmt.Sprintf("job:%d", id), Type: typ, Data: data})
}

func (r *Runner) setStep(ctx context.Context, id uint64, seq int, status, detail, errStr string) {
	if l := r.logOf(id); l != nil {
		detail, errStr = l.Scrub(detail), l.Scrub(errStr)
	}
	now := time.Now().UTC()
	var q string
	switch status {
	case StepRunning:
		q = `UPDATE job_steps SET status = ?, started_at = ?, detail = COALESCE(NULLIF(?, ''), detail), error = NULLIF(?, '') WHERE job_id = ? AND seq = ?`
	default:
		q = `UPDATE job_steps SET status = ?, finished_at = ?, detail = COALESCE(NULLIF(?, ''), detail), error = NULLIF(?, '') WHERE job_id = ? AND seq = ?`
	}
	if _, err := r.db.ExecContext(ctx, q, status, now, detail, errStr, id, seq); err != nil {
		r.log.Error("job step update failed", "job", id, "seq", seq, "err", err)
	}
	r.publish(id, "step", map[string]any{"seq": seq, "status": status, "detail": detail, "error": errStr})
}

func (r *Runner) setJob(ctx context.Context, id uint64, status string, progress int, errStr string, result any, finished bool) {
	var summary string
	var statsJSON any
	if l := r.logOf(id); l != nil {
		errStr = l.Scrub(errStr)
		st := l.Stats()
		summary = st.Summary()
		if len(summary) > 512 {
			summary = validPrefix(summary[:512])
		}
		if b, err := json.Marshal(st); err == nil {
			statsJSON = string(b)
		}
	}
	var resJSON any
	if result != nil {
		if b, err := json.Marshal(result); err == nil {
			resJSON = string(b)
		}
	}
	now := time.Now().UTC()
	var err error
	if finished {
		_, err = r.db.ExecContext(ctx, `UPDATE jobs SET status = ?, progress = ?, error = NULLIF(?, ''), result = COALESCE(?, result), finished_at = ?,
			summary = ?, stats = COALESCE(?, stats) WHERE id = ?`,
			status, progress, errStr, resJSON, now, summary, statsJSON, id)
	} else {
		_, err = r.db.ExecContext(ctx, `UPDATE jobs SET status = ?, progress = ?, started_at = COALESCE(started_at, ?), summary = ?, stats = COALESCE(?, stats) WHERE id = ?`,
			status, progress, now, summary, statsJSON, id)
	}
	if err != nil {
		r.log.Error("job update failed", "job", id, "err", err)
	}
	r.publish(id, "status", map[string]any{"status": status, "progress": progress, "error": errStr, "result": result, "summary": summary})
}

func (r *Runner) run(ctx context.Context, id uint64, spec Spec, l *Log) error {
	defer func() {
		r.mu.Lock()
		delete(r.active, id)
		r.mu.Unlock()
	}()
	ctx = WithLog(ctx, l)
	sc := &StepContext{Context: ctx, JobID: id, Values: map[string]any{}, Log: l}
	n := len(spec.Steps)
	jobStart := time.Now()
	l.at(-1, "")
	l.Record(Event{Kind: KindStep, Level: LevelInfo, Action: "begin", Message: fmt.Sprintf("Job started: %s (%d steps)", spec.Title, n)})
	r.setJob(ctx, id, StatusRunning, 0, "", nil, false)

	done := []int{}
	var failErr error
	failedAt := -1
	for i, s := range spec.Steps {
		seq := i
		l.at(i, "")
		sc.Detail = func(d string) {
			l.Info(d)
			r.setStep(ctx, id, seq, StepRunning, d, "")
		}
		r.setStep(ctx, id, i, StepRunning, "", "")
		l.Record(Event{Kind: KindStep, Level: LevelDebug, Action: "start", Message: fmt.Sprintf("Step %d/%d started: %s", i+1, n, s.Name)})
		start := time.Now()
		err := safeCall(s.Do, sc)
		dur := time.Since(start)
		var soft *SoftError
		if errors.As(err, &soft) {
			lvl, act := LevelInfo, "skip"
			if soft.Status == StepFailed {
				lvl, act = LevelError, "fail"
			}
			l.Record(Event{Kind: KindStep, Level: lvl, Action: act, DurationMS: dur.Milliseconds(), Message: fmt.Sprintf("Step ended %s after %s: %s", soft.Status, fmtDuration(dur), soft.Msg)})
			r.setStep(ctx, id, i, soft.Status, "", soft.Msg)
			done = append(done, i)
			r.setJob(ctx, id, StatusRunning, (i+1)*100/max(n, 1), "", nil, false)
			continue
		}
		if err != nil {
			l.Record(Event{Kind: KindStep, Level: LevelError, Action: "fail", DurationMS: dur.Milliseconds(),
				Message: fmt.Sprintf("Step failed after %s: %s", fmtDuration(dur), err)})
			r.setStep(ctx, id, i, StepFailed, "", err.Error())
			failErr = err
			failedAt = i
			break
		}
		l.Record(Event{Kind: KindStep, Level: LevelDebug, Action: "succeed", DurationMS: dur.Milliseconds(),
			Message: fmt.Sprintf("Step succeeded in %s", fmtDuration(dur))})
		r.setStep(ctx, id, i, StepSucceeded, "", "")
		done = append(done, i)
		r.setJob(ctx, id, StatusRunning, (i+1)*100/max(n, 1), "", nil, false)
	}

	if failErr == nil {
		var result any
		if spec.Result != nil {
			result = spec.Result(sc)
		}
		l.at(-1, "")
		l.Record(Event{Kind: KindStep, Level: LevelInfo, Action: "finish", DurationMS: time.Since(jobStart).Milliseconds(),
			Message: fmt.Sprintf("Job succeeded in %s", fmtDuration(time.Since(jobStart)))})
		r.setJob(ctx, id, StatusSucceeded, 100, "", result, true)
		return nil
	}

	for i := failedAt + 1; i < n; i++ {
		l.at(i, "")
		l.Record(Event{Kind: KindStep, Level: LevelInfo, Action: "skip", Message: "Skipped: an earlier step failed"})
		r.setStep(ctx, id, i, StepSkipped, "", "")
	}
	compensationFailed := false
	for k := len(done) - 1; k >= 0; k-- {
		i := done[k]
		s := spec.Steps[i]
		if s.Undo == nil {
			continue
		}
		seq := i
		l.at(i, PhaseUndo)
		sc.Detail = func(d string) {
			l.Info(d)
			r.setStep(ctx, id, seq, StepSucceeded, d, "")
		}
		l.Record(Event{Kind: KindStep, Level: LevelWarn, Action: "undo", Message: "Rolling back this step because a later step failed"})
		start := time.Now()
		err := safeCall(s.Undo, sc)
		dur := time.Since(start)
		if err != nil {
			compensationFailed = true
			l.Record(Event{Kind: KindStep, Level: LevelError, Action: "undo_fail", DurationMS: dur.Milliseconds(),
				Message: fmt.Sprintf("Rollback of this step failed after %s: %s", fmtDuration(dur), err)})
			r.setStep(ctx, id, i, StepCompensationFailed, "", err.Error())
		} else {
			l.Record(Event{Kind: KindStep, Level: LevelInfo, Action: "undone", DurationMS: dur.Milliseconds(),
				Message: fmt.Sprintf("Rolled back in %s", fmtDuration(dur))})
			r.setStep(ctx, id, i, StepCompensated, "", "")
		}
	}
	status := StatusRolledBack
	if compensationFailed {
		status = StatusPartial
	} else if len(done) == 0 {
		status = StatusFailed
	}
	l.at(-1, "")
	l.Record(Event{Kind: KindStep, Level: LevelError, Action: "finish", DurationMS: time.Since(jobStart).Milliseconds(),
		Message: fmt.Sprintf("Job %s after %s: step %d (%s) failed: %s", strings.ReplaceAll(status, "_", " "),
			fmtDuration(time.Since(jobStart)), failedAt+1, spec.Steps[failedAt].Name, failErr)})
	r.setJob(ctx, id, status, 100, failErr.Error(), nil, true)
	return failErr
}

func safeCall(f func(*StepContext) error, sc *StepContext) (err error) {
	if f == nil {
		return nil
	}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("internal error: %v", p)
		}
	}()
	return f(sc)
}

// ErrNotFound is returned for unknown jobs.
var ErrNotFound = errors.New("job not found")

// Get returns a job with its steps.
func (r *Runner) Get(ctx context.Context, id uint64) (*Job, error) {
	var j Job
	var createdBy sql.NullInt64
	var input, result, errStr, userName, stats sql.NullString
	var started, finished sql.NullTime
	err := r.db.QueryRowContext(ctx,
		`SELECT j.id, j.kind, j.title, j.status, j.created_by, u.username, j.trigger_desc, j.input, j.result, j.error, j.progress,
		        j.summary, j.stats, j.details_pruned, j.created_at, j.started_at, j.finished_at
		   FROM jobs j LEFT JOIN users u ON u.id = j.created_by WHERE j.id = ?`, id).
		Scan(&j.ID, &j.Kind, &j.Title, &j.Status, &createdBy, &userName, &j.Trigger, &input, &result, &errStr, &j.Progress,
			&j.Summary, &stats, &j.DetailsPruned, &j.CreatedAt, &started, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if createdBy.Valid {
		v := uint64(createdBy.Int64)
		j.CreatedBy = &v
	}
	j.CreatedByName = userName.String
	j.Stats = parseStats(stats)
	if input.Valid {
		j.Input = json.RawMessage(input.String)
	}
	if result.Valid {
		j.Result = json.RawMessage(result.String)
	}
	j.Error = errStr.String
	if started.Valid {
		j.StartedAt = &started.Time
	}
	if finished.Valid {
		j.FinishedAt = &finished.Time
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT seq, name, status, detail, error, started_at, finished_at FROM job_steps WHERE job_id = ? ORDER BY seq`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	j.Steps = []JobStep{}
	for rows.Next() {
		var s JobStep
		var detail, e sql.NullString
		var st, fi sql.NullTime
		if err := rows.Scan(&s.Seq, &s.Name, &s.Status, &detail, &e, &st, &fi); err != nil {
			return nil, err
		}
		s.Detail, s.Error = detail.String, e.String
		if st.Valid {
			s.StartedAt = &st.Time
		}
		if fi.Valid {
			s.FinishedAt = &fi.Time
		}
		j.Steps = append(j.Steps, s)
	}
	return &j, rows.Err()
}

// List returns recent jobs (without steps), newest first.
func (r *Runner) List(ctx context.Context, kind string, limit int) ([]Job, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT j.id, j.kind, j.title, j.status, j.created_by, u.username, j.trigger_desc, j.progress, j.summary, j.stats, j.details_pruned,
	             j.error, j.created_at, j.started_at, j.finished_at
	        FROM jobs j LEFT JOIN users u ON u.id = j.created_by`
	args := []any{}
	if kind != "" {
		q += ` WHERE j.kind = ?`
		args = append(args, kind)
	}
	q += fmt.Sprintf(` ORDER BY j.id DESC LIMIT %d`, limit)
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		var j Job
		var createdBy sql.NullInt64
		var errStr, userName, stats sql.NullString
		var st, fi sql.NullTime
		if err := rows.Scan(&j.ID, &j.Kind, &j.Title, &j.Status, &createdBy, &userName, &j.Trigger, &j.Progress, &j.Summary, &stats,
			&j.DetailsPruned, &errStr, &j.CreatedAt, &st, &fi); err != nil {
			return nil, err
		}
		if createdBy.Valid {
			v := uint64(createdBy.Int64)
			j.CreatedBy = &v
		}
		j.CreatedByName = userName.String
		j.Stats = parseStats(stats)
		j.Error = errStr.String
		if st.Valid {
			j.StartedAt = &st.Time
		}
		if fi.Valid {
			j.FinishedAt = &fi.Time
		}
		j.Steps = []JobStep{}
		out = append(out, j)
	}
	return out, rows.Err()
}

func parseStats(s sql.NullString) *Stats {
	if !s.Valid || s.String == "" {
		return nil
	}
	var st Stats
	if json.Unmarshal([]byte(s.String), &st) != nil {
		return nil
	}
	return &st
}
