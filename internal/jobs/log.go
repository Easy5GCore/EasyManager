package jobs

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aymanbagabas/go-udiff"
)

// Event kinds.
const (
	KindStep     = "step"     // a step started, finished, failed, was skipped or rolled back
	KindInfo     = "info"     // what the job is doing
	KindCommand  = "command"  // a command or validator run (command line, exit code, output)
	KindService  = "service"  // a systemd unit action or an observed unit state
	KindDatabase = "database" // a database or account action
	KindFile     = "file"     // a file written, removed or left unchanged
	KindRead     = "read"     // a file read or checked (debug)
	KindSecret   = "secret"   // a secret generated or replaced (name only, never the value)
	KindWarning  = "warning"
	KindError    = "error"
)

// Event levels.
const (
	LevelDebug = "debug"
	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"
)

// PhaseUndo marks events recorded while a step is being rolled back.
const PhaseUndo = "undo"

// Size bounds of a job's detailed log.
const (
	// MaxEvents is the most events stored per job; later ones are counted
	// but not stored (errors get a little headroom past the limit).
	MaxEvents = 5000
	// MaxEventBytes bounds the stored size of a job's events.
	MaxEventBytes = 4 << 20
	// MaxOutputBytes bounds the output kept per command; the middle of
	// longer output is cut out, keeping its start and end.
	MaxOutputBytes = 16 << 10
	// MaxMessageBytes bounds an event's one-line message.
	MaxMessageBytes = 4 << 10
	// MaxFileBytes bounds each side (before/after) of a stored file diff.
	MaxFileBytes = 512 << 10
	// MaxJobFileBytes bounds the file content stored per job.
	MaxJobFileBytes = 16 << 20
	// MaxFiles bounds the file rows stored per job.
	MaxFiles = 2000

	errorHeadroom = 200
	minSecretLen  = 6
)

// Event is one entry of a job's detailed log.
type Event struct {
	ID    uint64    `json:"id"`
	Seq   int       `json:"seq" doc:"Step index; -1 for job-level events"`
	Phase string    `json:"phase,omitempty" doc:"undo while the step is being rolled back"`
	TS    time.Time `json:"ts"`
	Kind  string    `json:"kind" enum:"step,info,command,service,database,file,read,secret,warning,error"`
	Level string    `json:"level" enum:"debug,info,warn,error"`
	// Message is a one-line description of what happened.
	Message    string `json:"message"`
	DurationMS int64  `json:"duration_ms,omitempty"`

	// Commands and validators.
	Command  string `json:"command,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Output   string `json:"output,omitempty"`
	// OutputBytes is the full output size when Output was trimmed.
	OutputBytes int `json:"output_bytes,omitempty"`

	// Services, databases and files.
	Unit   string `json:"unit,omitempty"`
	Action string `json:"action,omitempty" doc:"Unit action (restart, reload, ...) or file action (created, modified, removed, unchanged)"`
	Result string `json:"result,omitempty"`
	// NoOp marks a unit action that changed nothing (a start of a unit
	// that was already running): it isn't counted as a service action.
	NoOp  bool   `json:"no_op,omitempty"`
	State string `json:"state,omitempty"`
	Path  string `json:"path,omitempty"`
	// SHABefore and SHAAfter are the sha256 of the live file (secrets in
	// place) before and after the write.
	SHABefore string `json:"sha_before,omitempty"`
	SHAAfter  string `json:"sha_after,omitempty"`
	Size      *int64 `json:"size,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Owner     string `json:"owner,omitempty"`
	Database  string `json:"database,omitempty"`
	// Fields carries further details (names of secrets substituted,
	// schemas loaded, process IDs, ...).
	Fields map[string]string `json:"fields,omitempty"`
}

// ChangedFile is one configuration file a job wrote, removed or left as it was.
type ChangedFile struct {
	ID        uint64    `json:"id"`
	Seq       int       `json:"seq"`
	Phase     string    `json:"phase,omitempty"`
	TS        time.Time `json:"ts"`
	Component string    `json:"component,omitempty"`
	Path      string    `json:"path"`
	Action    string    `json:"action" enum:"created,modified,removed,unchanged"`
	Language  string    `json:"language"`
	Added     int       `json:"added"`
	Removed   int       `json:"removed"`
	SHABefore string    `json:"sha_before,omitempty"`
	SHAAfter  string    `json:"sha_after,omitempty"`
	// SizeBefore and SizeAfter are byte sizes of the live file.
	SizeBefore *int64 `json:"size_before,omitempty"`
	SizeAfter  *int64 `json:"size_after,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Owner      string `json:"owner,omitempty"`
	// ContentKept is false when the content wasn't stored (unchanged file,
	// or over the size limits); Note says why.
	ContentKept bool   `json:"content_kept"`
	Note        string `json:"note,omitempty"`
	// Reverted is set when the job's rollback restored the previous file.
	Reverted bool `json:"reverted,omitempty"`
}

// ChangedFileContent is a file change with its masked content before and after.
type ChangedFileContent struct {
	ChangedFile
	Before string `json:"before"`
	After  string `json:"after"`
}

// Stats counts what a job did. They're derived from its events.
type Stats struct {
	Events         int            `json:"events"`
	Dropped        int            `json:"dropped,omitempty" doc:"Events counted but not stored (over the log's size limits)"`
	Commands       int            `json:"commands"`
	CommandsFailed int            `json:"commands_failed,omitempty"`
	FilesCreated   int            `json:"files_created"`
	FilesModified  int            `json:"files_modified"`
	FilesRemoved   int            `json:"files_removed"`
	FilesUnchanged int            `json:"files_unchanged"`
	FilesRestored  int            `json:"files_restored,omitempty"`
	ServiceActions map[string]int `json:"service_actions,omitempty" doc:"Unit actions that changed a unit's state, by action (restart, reload, start, ...)"`
	ServiceNoOps   map[string]int `json:"service_noops,omitempty" doc:"Unit actions that found the unit already in the wanted state (a start of a running unit, a stop of a stopped one), by action"`
	Databases      int            `json:"databases"`
	Warnings       int            `json:"warnings"`
	Errors         int            `json:"errors"`
}

// FilesChanged is the number of files created, modified or removed.
func (s Stats) FilesChanged() int { return s.FilesCreated + s.FilesModified + s.FilesRemoved }

var serviceVerbs = []struct{ action, verb, already string }{
	{"restart", "restarted", ""}, {"reload", "reloaded", ""}, {"start", "started", "already running"}, {"stop", "stopped", "already stopped"},
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Summary is a one-line description such as "12 files changed (3 new),
// 4 services restarted".
func (s Stats) Summary() string {
	var parts []string
	if n := s.FilesChanged(); n > 0 {
		p := plural(n, "file changed", "files changed")
		var sub []string
		if s.FilesCreated > 0 {
			sub = append(sub, fmt.Sprintf("%d new", s.FilesCreated))
		}
		if s.FilesRemoved > 0 {
			sub = append(sub, fmt.Sprintf("%d removed", s.FilesRemoved))
		}
		if len(sub) > 0 {
			p += " (" + strings.Join(sub, ", ") + ")"
		}
		parts = append(parts, p)
	} else if s.FilesUnchanged > 0 {
		parts = append(parts, "no file changes")
	}
	for _, v := range serviceVerbs {
		n, same := s.ServiceActions[v.action], s.ServiceNoOps[v.action]
		switch {
		case n > 0 && same > 0 && v.already != "":
			parts = append(parts, plural(n, "service "+v.verb, "services "+v.verb)+fmt.Sprintf(" (%d %s)", same, v.already))
		case n > 0:
			parts = append(parts, plural(n, "service "+v.verb, "services "+v.verb))
		case same > 0 && v.already != "":
			parts = append(parts, plural(same, "service "+v.already, "services "+v.already))
		}
	}
	if s.Databases > 0 {
		parts = append(parts, plural(s.Databases, "database provisioned", "databases provisioned"))
	}
	if s.Commands > 0 {
		p := plural(s.Commands, "check run", "checks run")
		if s.CommandsFailed > 0 {
			p += fmt.Sprintf(" (%d failed)", s.CommandsFailed)
		}
		parts = append(parts, p)
	}
	if s.FilesRestored > 0 {
		parts = append(parts, plural(s.FilesRestored, "file restored by rollback", "files restored by rollback"))
	}
	if s.Warnings > 0 {
		parts = append(parts, plural(s.Warnings, "warning", "warnings"))
	}
	if s.Errors > 0 {
		parts = append(parts, plural(s.Errors, "error", "errors"))
	}
	return strings.Join(parts, ", ")
}

// FileDiff is a configuration file a job wrote or removed, for the job's
// "files changed" record. Before and After must carry secret placeholders
// («secret:NAME»), never values; known secret values are scrubbed again.
type FileDiff struct {
	Component string
	Path      string
	Language  string
	// Before is the masked content before the job ("" if the file didn't exist).
	Before string
	// After is the masked content written ("" when removed).
	After   string
	Existed bool
	Removed bool
	// Unchanged records a file the job left as it was (no content kept).
	Unchanged bool
	// Note explains an unchanged file (for example "already as rendered").
	Note string
}

// store persists a job's events and file changes.
type store interface {
	addEvent(ctx context.Context, jobID uint64, e *Event) error
	addFile(ctx context.Context, jobID uint64, f *ChangedFileContent) error
	setReverted(ctx context.Context, jobID, fileID uint64) error
}

// memStore keeps events in memory (preludes and tests).
type memStore struct {
	events []Event
	files  []ChangedFileContent
}

func (m *memStore) addEvent(_ context.Context, _ uint64, e *Event) error {
	e.ID = uint64(len(m.events) + 1)
	m.events = append(m.events, *e)
	return nil
}

func (m *memStore) addFile(_ context.Context, _ uint64, f *ChangedFileContent) error {
	f.ID = uint64(len(m.files) + 1)
	m.files = append(m.files, *f)
	return nil
}

func (m *memStore) setReverted(_ context.Context, _ uint64, id uint64) error {
	for i := range m.files {
		if m.files[i].ID == id {
			m.files[i].Reverted = true
		}
	}
	return nil
}

type writeMeta struct {
	shaBefore, shaAfter   string
	sizeBefore, sizeAfter *int64
	mode, owner           string
}

type secretValue struct{ name, value string }

// Log records one job's detailed event log and the files it changed. All
// methods are safe on a nil *Log (they do nothing), so code shared between
// jobs and other callers can log unconditionally through From(ctx).
type Log struct {
	jobID   uint64
	ctx     context.Context
	store   store
	publish func(typ string, data any)
	now     func() time.Time
	onError func(error)

	mu        sync.Mutex
	seq       int
	phase     string
	secrets   []secretValue
	secretSet map[string]bool
	replacer  *strings.Replacer
	stored    int
	bytes     int
	limitNote bool
	files     int
	fileBytes int
	stats     Stats
	units     map[string]string
	writes    map[string]writeMeta
	fileIDs   map[string]uint64 // path -> latest file change
	mem       *memStore         // set for preludes
}

func newLog(ctx context.Context, jobID uint64, st store, publish func(string, any)) *Log {
	return &Log{jobID: jobID, ctx: context.WithoutCancel(ctx), store: st, publish: publish, now: func() time.Time { return time.Now().UTC() },
		seq: -1, secretSet: map[string]bool{}, units: map[string]string{}, writes: map[string]writeMeta{}, fileIDs: map[string]uint64{}}
}

// NewPrelude returns a log that buffers events in memory, for work done
// before a job is created (such as the validation that gates an apply).
// Pass it as Spec.Prelude: its events become the job's first events.
func NewPrelude() *Log {
	m := &memStore{}
	l := newLog(context.Background(), 0, m, nil)
	l.mem = m
	return l
}

type ctxKey struct{}
type tolerantKey struct{}

// WithLog returns a context that carries l, so From finds it.
func WithLog(ctx context.Context, l *Log) context.Context {
	return context.WithValue(ctx, ctxKey{}, l)
}

// JobID returns the ID of the job whose step ctx belongs to (0 outside a
// running job, including in a prelude).
func JobID(ctx context.Context) uint64 {
	if sc, ok := ctx.(*StepContext); ok {
		return sc.JobID
	}
	if l := From(ctx); l != nil {
		return l.jobID
	}
	return 0
}

// From returns the job log carried by ctx, or nil (a no-op log) outside jobs.
func From(ctx context.Context) *Log {
	if ctx == nil {
		return nil
	}
	l, _ := ctx.Value(ctxKey{}).(*Log)
	return l
}

// Tolerant marks agent calls made with the returned context as allowed to
// fail: their failures are recorded as warnings rather than errors.
func Tolerant(ctx context.Context) context.Context {
	return context.WithValue(ctx, tolerantKey{}, true)
}

func isTolerant(ctx context.Context) bool {
	v, _ := ctx.Value(tolerantKey{}).(bool)
	return v
}

// at sets the step and phase new events are recorded under.
func (l *Log) at(seq int, phase string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.seq, l.phase = seq, phase
	l.mu.Unlock()
}

// Phase returns the phase events are currently recorded under.
func (l *Log) Phase() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.phase
}

// Secrets registers secret values (by placeholder name) that must never
// appear in the log: every later event, step error and file diff has them
// replaced by «secret:NAME». Values shorter than 6 bytes are too generic
// to search for; files mask them by key instead.
func (l *Log) Secrets(m map[string]string) {
	if l == nil || len(m) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		l.addSecretLocked(n, m[n])
	}
}

// Secret registers one secret value.
func (l *Log) Secret(name, value string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.addSecretLocked(name, value)
}

func (l *Log) addSecretLocked(name, value string) {
	if len(value) < minSecretLen || l.secretSet[value] {
		return
	}
	l.secretSet[value] = true
	l.secrets = append(l.secrets, secretValue{name: name, value: value})
	// Longest first, so a secret containing another is replaced whole.
	sort.SliceStable(l.secrets, func(i, j int) bool { return len(l.secrets[i].value) > len(l.secrets[j].value) })
	pairs := make([]string, 0, 2*len(l.secrets))
	for _, s := range l.secrets {
		pairs = append(pairs, s.value, "«secret:"+s.name+"»")
	}
	l.replacer = strings.NewReplacer(pairs...)
}

var placeholderRe = regexp.MustCompile(`«secret:[^»\n]{1,200}»`)

// Scrub replaces registered secret values in s by their placeholders.
// Existing placeholders are left alone.
func (l *Log) Scrub(s string) string {
	if l == nil || s == "" {
		return s
	}
	l.mu.Lock()
	r := l.replacer
	l.mu.Unlock()
	return scrubWith(r, s)
}

func scrubWith(r *strings.Replacer, s string) string {
	if r == nil || s == "" {
		return s
	}
	locs := placeholderRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return r.Replace(s)
	}
	var b strings.Builder
	prev := 0
	for _, loc := range locs {
		b.WriteString(r.Replace(s[prev:loc[0]]))
		b.WriteString(s[loc[0]:loc[1]])
		prev = loc[1]
	}
	b.WriteString(r.Replace(s[prev:]))
	return b.String()
}

// TrimOutput bounds command output to max bytes, keeping its start and its
// end (where errors usually are) and noting how much was cut.
func TrimOutput(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	head := max * 3 / 8
	tail := max - head
	h := validPrefix(s[:head])
	t := validSuffix(s[len(s)-tail:])
	omitted := len(s) - len(h) - len(t)
	return fmt.Sprintf("%s\n… %d bytes omitted (output is %d bytes; the start and the end are kept) …\n%s", h, omitted, len(s), t), true
}

func trimMessage(s string) string {
	if len(s) <= MaxMessageBytes {
		return s
	}
	return validPrefix(s[:MaxMessageBytes]) + fmt.Sprintf(" … (%d bytes)", len(s))
}

func validPrefix(s string) string {
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func validSuffix(s string) string {
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[1:]
	}
	return s
}

func (e *Event) size() int {
	n := len(e.Message) + len(e.Output) + len(e.Command) + len(e.Path) + 200
	for k, v := range e.Fields {
		n += len(k) + len(v)
	}
	return n
}

// Record stores an event under the current step: it scrubs secrets, trims
// the output, applies the size bounds, updates the stats, persists it and
// pushes it to live viewers.
func (l *Log) Record(e Event) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recordLocked(e, true)
}

func (l *Log) recordLocked(e Event, current bool) {
	if current {
		e.Seq, e.Phase = l.seq, l.phase
	}
	if e.TS.IsZero() {
		e.TS = l.now()
	}
	if e.Level == "" {
		e.Level = LevelInfo
	}
	if e.Kind == "" {
		e.Kind = KindInfo
	}
	r := l.replacer
	e.Message = trimMessage(scrubWith(r, strings.ToValidUTF8(e.Message, "\uFFFD")))
	e.Command = trimMessage(scrubWith(r, e.Command))
	if e.Output != "" {
		out := scrubWith(r, e.Output)
		if t, cut := TrimOutput(out, MaxOutputBytes); cut {
			e.Output, e.OutputBytes = t, len(out)
		} else {
			e.Output = out
		}
	}
	for k, v := range e.Fields {
		e.Fields[k] = trimMessage(scrubWith(r, v))
	}
	e.State = scrubWith(r, e.State)
	e.Result = scrubWith(r, e.Result)

	l.count(e)
	sz := e.size()
	over := l.stored >= MaxEvents || l.bytes+sz > MaxEventBytes
	if over && e.Level == LevelError && l.stored < MaxEvents+errorHeadroom {
		over = false // errors always make it, within a little headroom
	}
	if over {
		l.stats.Dropped++
		if !l.limitNote {
			l.limitNote = true
			note := Event{Seq: e.Seq, Phase: e.Phase, TS: e.TS, Kind: KindWarning, Level: LevelWarn,
				Message: fmt.Sprintf("The job's detailed log reached its limit (%d events or %d MiB): later events are counted but not stored, except errors", MaxEvents, MaxEventBytes>>20)}
			l.persist(&note)
		}
		return
	}
	l.stored++
	l.bytes += sz
	l.persist(&e)
}

func (l *Log) persist(e *Event) {
	if l.store != nil {
		ctx, cancel := context.WithTimeout(l.ctx, 10*time.Second)
		err := l.store.addEvent(ctx, l.jobID, e)
		cancel()
		if err != nil && l.onError != nil {
			l.onError(err)
		}
	}
	if l.publish != nil {
		l.publish("event", *e)
	}
}

func (l *Log) count(e Event) {
	s := &l.stats
	s.Events++
	switch e.Level {
	case LevelWarn:
		s.Warnings++
	case LevelError:
		s.Errors++
	}
	switch e.Kind {
	case KindCommand:
		s.Commands++
		if e.ExitCode != nil && *e.ExitCode != 0 || e.Level == LevelError {
			s.CommandsFailed++
		}
	case KindService:
		if e.Action != "" && e.Result == "done" {
			m := &s.ServiceActions
			if e.NoOp {
				m = &s.ServiceNoOps
			}
			if *m == nil {
				*m = map[string]int{}
			}
			(*m)[e.Action]++
		}
	case KindDatabase:
		if e.Level != LevelError && e.Database != "" {
			s.Databases++
		}
	case KindFile:
		if e.Level == LevelError {
			break
		}
		if e.Phase == PhaseUndo {
			if e.Action != "unchanged" && e.Action != "" {
				s.FilesRestored++
			}
			break
		}
		switch e.Action {
		case "created":
			s.FilesCreated++
		case "modified":
			s.FilesModified++
		case "removed":
			s.FilesRemoved++
		case "unchanged":
			s.FilesUnchanged++
		}
	}
}

// Stats returns what the job did so far.
func (l *Log) Stats() Stats {
	if l == nil {
		return Stats{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.stats
	s.ServiceActions = maps.Clone(s.ServiceActions)
	s.ServiceNoOps = maps.Clone(s.ServiceNoOps)
	return s
}

// Info records what the job is doing.
func (l *Log) Info(msg string) { l.Record(Event{Kind: KindInfo, Level: LevelInfo, Message: msg}) }

// Infof records a formatted info event.
func (l *Log) Infof(format string, args ...any) { l.Info(fmt.Sprintf(format, args...)) }

// Debug records a detail hidden by default in the UI.
func (l *Log) Debug(msg string) { l.Record(Event{Kind: KindInfo, Level: LevelDebug, Message: msg}) }

// Warn records a warning.
func (l *Log) Warn(msg string) { l.Record(Event{Kind: KindWarning, Level: LevelWarn, Message: msg}) }

// Error records an error with its full message.
func (l *Log) Error(msg string) { l.Record(Event{Kind: KindError, Level: LevelError, Message: msg}) }

// SecretEvent records something done with a secret, by name only.
func (l *Log) SecretEvent(name, msg string) {
	l.Record(Event{Kind: KindSecret, Level: LevelInfo, Message: msg, Fields: map[string]string{"secret": "«secret:" + name + "»"}})
}

// UnitState records a unit's observed state when it differs from the last
// one recorded in this job (so polling loops log transitions, not polls).
func (l *Log) UnitState(unit, active, sub string, pid uint32, restarts uint32) {
	if l == nil {
		return
	}
	key := fmt.Sprintf("%s/%s/%d/%d", active, sub, pid, restarts)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.units[unit] == key {
		return
	}
	l.units[unit] = key
	level := LevelInfo
	switch active {
	case "failed":
		level = LevelError
	case "active":
	case "inactive":
		level = LevelInfo
	default:
		level = LevelWarn
	}
	msg := fmt.Sprintf("%s is %s (%s)", unit, active, sub)
	fields := map[string]string{"restarts": fmt.Sprint(restarts)}
	if pid != 0 {
		msg += fmt.Sprintf(", PID %d", pid)
		fields["pid"] = fmt.Sprint(pid)
	}
	if restarts > 0 {
		msg += fmt.Sprintf(", restarted %d times by systemd", restarts)
	}
	l.recordLocked(Event{Kind: KindService, Level: level, Message: msg, Unit: unit, State: active + " (" + sub + ")", Fields: fields}, true)
}

// noteWrite remembers what a write did to path, for the file change
// recorded next, and marks earlier changes reverted when a rollback writes.
func (l *Log) noteWrite(path string, m writeMeta) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.writes[path] = m
	if l.phase != PhaseUndo {
		return
	}
	if id, ok := l.fileIDs[path]; ok && l.store != nil {
		ctx, cancel := context.WithTimeout(l.ctx, 10*time.Second)
		err := l.store.setReverted(ctx, l.jobID, id)
		cancel()
		if err != nil && l.onError != nil {
			l.onError(err)
		}
		if l.publish != nil {
			l.publish("file_reverted", map[string]any{"id": id, "path": path})
		}
	}
}

// File records a configuration file the job wrote, removed or left
// unchanged, keeping its masked content before and after for the diff.
func (l *Log) File(d FileDiff) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.replacer
	fc := ChangedFileContent{ChangedFile: ChangedFile{Seq: l.seq, Phase: l.phase, TS: l.now(), Component: d.Component, Path: d.Path, Language: d.Language}}
	if fc.Language == "" {
		fc.Language = "plaintext"
	}
	switch {
	case d.Unchanged:
		fc.Action = "unchanged"
	case d.Removed:
		fc.Action = "removed"
	case !d.Existed:
		fc.Action = "created"
	default:
		fc.Action = "modified"
	}
	if m, ok := l.writes[d.Path]; ok && !d.Unchanged {
		fc.SHABefore, fc.SHAAfter, fc.SizeBefore, fc.SizeAfter, fc.Mode, fc.Owner = m.shaBefore, m.shaAfter, m.sizeBefore, m.sizeAfter, m.mode, m.owner
	}
	if d.Unchanged {
		fc.Note = d.Note
		if fc.Note == "" {
			fc.Note = "left unchanged"
		}
		l.recordLocked(Event{Kind: KindFile, Level: LevelDebug, Action: "unchanged", Path: d.Path,
			Message: "Unchanged: " + d.Path + " (" + fc.Note + ")"}, true)
	} else {
		before, after := scrubWith(r, strings.ToValidUTF8(d.Before, "\uFFFD")), scrubWith(r, strings.ToValidUTF8(d.After, "\uFFFD"))
		switch {
		case len(before) > MaxFileBytes || len(after) > MaxFileBytes:
			fc.Note = fmt.Sprintf("content not kept: larger than %d KiB (before %d bytes, after %d bytes)", MaxFileBytes>>10, len(before), len(after))
		case l.fileBytes+len(before)+len(after) > MaxJobFileBytes:
			fc.Note = fmt.Sprintf("content not kept: the job's file content limit (%d MiB) was reached", MaxJobFileBytes>>20)
		default:
			fc.Before, fc.After, fc.ContentKept = before, after, true
			l.fileBytes += len(before) + len(after)
		}
		if len(before) <= 4*MaxFileBytes && len(after) <= 4*MaxFileBytes {
			fc.Added, fc.Removed = DiffStats(before, after)
		}
	}
	if l.files >= MaxFiles {
		l.stats.Dropped++
		return
	}
	l.files++
	if l.store != nil {
		ctx, cancel := context.WithTimeout(l.ctx, 30*time.Second)
		err := l.store.addFile(ctx, l.jobID, &fc)
		cancel()
		if err != nil && l.onError != nil {
			l.onError(err)
		}
	}
	if fc.ID != 0 {
		l.fileIDs[d.Path] = fc.ID
	}
	if l.publish != nil {
		l.publish("file", fc.ChangedFile)
	}
}

// DiffStats counts the lines added and removed between two texts.
func DiffStats(before, after string) (added, removed int) {
	if before == after {
		return 0, 0
	}
	d := udiff.Unified("a", "b", before, after)
	for _, ln := range strings.Split(d, "\n") {
		switch {
		case strings.HasPrefix(ln, "+++"), strings.HasPrefix(ln, "---"):
		case strings.HasPrefix(ln, "+"):
			added++
		case strings.HasPrefix(ln, "-"):
			removed++
		}
	}
	return added, removed
}

// adopt moves a prelude's events and secrets into l, as job-level events.
func (l *Log) adopt(p *Log) {
	if l == nil || p == nil || p.mem == nil {
		return
	}
	p.mu.Lock()
	events := append([]Event(nil), p.mem.events...)
	secrets := append([]secretValue(nil), p.secrets...)
	p.mu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range secrets {
		l.addSecretLocked(s.name, s.value)
	}
	for _, e := range events {
		e.ID, e.Seq, e.Phase = 0, -1, ""
		l.recordLocked(e, false)
	}
}

func fmtMode(m uint32) string {
	if m == 0 {
		return ""
	}
	return fmt.Sprintf("%04o", m)
}

func fmtOwner(owner, group string) string {
	switch {
	case owner == "" && group == "":
		return ""
	case group == "":
		return owner
	}
	return owner + ":" + group
}

// fmtDuration renders a duration for event messages.
func fmtDuration(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return fmt.Sprintf("%d µs", d.Microseconds())
	case d < time.Second:
		return fmt.Sprintf("%d ms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1f s", d.Seconds())
	}
	return d.Round(time.Second).String()
}

// fmtSize renders a byte count.
func fmtSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
