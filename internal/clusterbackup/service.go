package clusterbackup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// Errors the API maps to its answers.
var (
	ErrBusy     = errors.New("a backup or restore is already running: wait for it to finish")
	ErrNotFound = errors.New("no such backup")
	ErrInput    = errors.New("invalid input")
)

// InputError is a request the caller has to fix.
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func inputf(format string, a ...any) error { return &InputError{fmt.Sprintf(format, a...)} }

// JobRunner starts a job (the jobs package's Runner).
type JobRunner interface {
	Start(ctx context.Context, spec jobs.Spec) (uint64, error)
}

// Deps are what the service uses.
type Deps struct {
	// Dir holds the backups (0700), their index entries and the schedule.
	Dir      string
	Resolver Resolver
	// Plan reads the cluster as it is now.
	Plan func(ctx context.Context) (Plan, error)
	// DumpDB writes a gzip-compressed SQL dump of EasyManager's own database.
	DumpDB func(ctx context.Context, w io.Writer) error
	Jobs   JobRunner
	Now    func() time.Time
	// Version is EasyManager's version.
	Version string
	Log     *slog.Logger
	// Audit records a backup action (never a secret).
	Audit  func(ctx context.Context, action, target, result, errText string, details map[string]any)
	Poller Poller
	// Notify tells the pages the backups or the schedule changed (nil: nobody listens).
	Notify func()
	// NewPassphrase makes the random per-part passphrase (nil: 32 random bytes).
	NewPassphrase func() string
}

// Service makes, stores and restores cluster backups.
type Service struct {
	d    Deps
	mu   sync.Mutex
	busy bool
	pv   previewBook
}

// New returns the service and removes staging directories a crash left.
func New(d Deps) (*Service, error) {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Audit == nil {
		d.Audit = func(context.Context, string, string, string, string, map[string]any) {}
	}
	if d.NewPassphrase == nil {
		d.NewPassphrase = randomPassphrase
	}
	if err := os.MkdirAll(d.Dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(d.Dir, 0o700)
	s := &Service{d: d}
	if ents, err := os.ReadDir(d.Dir); err == nil {
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".stage-") || strings.HasPrefix(e.Name(), ".upload-") {
				_ = os.RemoveAll(filepath.Join(d.Dir, e.Name()))
			}
		}
	}
	return s, nil
}

func randomPassphrase() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// SetAudit sets the audit hook after the service is built (the API makes it).
func (s *Service) SetAudit(f func(ctx context.Context, action, target, result, errText string, details map[string]any)) {
	s.mu.Lock()
	s.d.Audit = f
	s.mu.Unlock()
}

func (s *Service) notify() {
	if s.d.Notify != nil {
		s.d.Notify()
	}
}

func (s *Service) acquire() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return ErrBusy
	}
	s.busy = true
	return nil
}

func (s *Service) release() {
	s.mu.Lock()
	s.busy = false
	s.mu.Unlock()
}

// Busy reports a backup or restore running.
func (s *Service) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// FileID is the id (and file stem) of a backup of cluster made at t.
func FileID(cluster string, t time.Time) string {
	c := strings.Trim(unsafeName.ReplaceAllString(cluster, "-"), "-.")
	if c == "" {
		c = "cluster"
	}
	return "easycore-" + c + "-" + t.UTC().Format("20060102T150405Z")
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,200}$`)

func validID(id string) bool { return idRe.MatchString(id) && !strings.Contains(id, "..") }

// Entry is one stored backup, as the list shows it. It holds no secret.
type Entry struct {
	ID         string    `json:"id" example:"easycore-EASYOPEN5GS-00101-20261226T010000Z" doc:"The backup's id (its file name without the extension)"`
	File       string    `json:"file" example:"easycore-EASYOPEN5GS-00101-20261226T010000Z.easycore-backup"`
	Size       int64     `json:"size" doc:"The file's size in bytes"`
	SHA256     string    `json:"sha256" doc:"SHA-256 of the file, to check a downloaded copy"`
	CreatedAt  time.Time `json:"created_at"`
	Cluster    string    `json:"cluster"`
	Trigger    string    `json:"trigger" enum:"manual,scheduled,imported"`
	Status     string    `json:"status" enum:"complete,partial" doc:"complete: every part is in the file; partial: at least one part is not, see the parts"`
	Encryption string    `json:"encryption" enum:"passphrase,age-key" doc:"How the file is encrypted: a passphrase, or an age public key (scheduled runs)"`
	Manager    string    `json:"easymanager_version"`
	CreatedBy  string    `json:"created_by,omitempty" required:"false"`
	JobID      uint64    `json:"job_id,omitempty" required:"false" doc:"The job that made it"`
	Parts      []Part    `json:"parts" doc:"The parts, without their per-part passphrases"`
}

func (s *Service) path(id string) string { return filepath.Join(s.d.Dir, id+Extension) }
func (s *Service) meta(id string) string { return filepath.Join(s.d.Dir, id+".json") }

func writeFile0600(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Service) saveEntry(e Entry) error {
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	return writeFile0600(s.meta(e.ID), b)
}

// List returns the stored backups, newest first.
func (s *Service) List() ([]Entry, error) {
	ents, err := os.ReadDir(s.d.Dir)
	if err != nil {
		return nil, err
	}
	out := []Entry{}
	for _, de := range ents {
		n := de.Name()
		if !strings.HasSuffix(n, ".json") || n == scheduleFile {
			continue
		}
		id := strings.TrimSuffix(n, ".json")
		e, err := s.Get(id)
		if err != nil {
			continue
		}
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// Get returns one stored backup.
func (s *Service) Get(id string) (*Entry, error) {
	if !validID(id) {
		return nil, ErrNotFound
	}
	b, err := os.ReadFile(s.meta(id))
	if err != nil {
		return nil, ErrNotFound
	}
	var e Entry
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, ErrNotFound
	}
	st, err := os.Stat(s.path(id))
	if err != nil {
		return nil, ErrNotFound
	}
	e.Size = st.Size()
	if e.Parts == nil {
		e.Parts = []Part{}
	}
	return &e, nil
}

// Open opens a stored backup's file for download.
func (s *Service) Open(id string) (*os.File, *Entry, error) {
	e, err := s.Get(id)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(s.path(id))
	if err != nil {
		return nil, nil, ErrNotFound
	}
	return f, e, nil
}

// Delete removes a stored backup.
func (s *Service) Delete(id string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	if err := os.Remove(s.path(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(s.meta(id))
	s.notify()
	return nil
}

// Request is a backup to make.
type Request struct {
	// Passphrase encrypts the file (12 characters or more); Recipient (an age public key) is used instead for scheduled runs.
	Passphrase string
	Recipient  string
	Trigger    string // manual or scheduled
	CreatedBy  string
	UserID     uint64
}

// MinPassphrase is the shortest passphrase.
const MinPassphrase = 12

func (r Request) sealer() (Sealer, error) {
	switch {
	case r.Recipient != "":
		sl := Sealer{Recipient: r.Recipient}
		if _, err := sl.recipient(); err != nil {
			return sl, inputf("the age public key is not valid: %v", err)
		}
		return sl, nil
	case len([]rune(r.Passphrase)) < MinPassphrase:
		return Sealer{}, inputf("the passphrase needs at least %d characters (the backup holds every key and subscriber of the cluster; there is no unencrypted backup)", MinPassphrase)
	}
	return Sealer{Passphrase: r.Passphrase}, nil
}

// StepNames are the job steps of a backup, one per part and a last one that writes the file.
func stepTitle(kind string) string {
	switch kind {
	case KindDNS:
		return "Back up EasyDNS"
	case KindCore:
		return "Back up the packet core (EasyOpen5GS)"
	case KindIMS:
		return "Back up EasyIMS"
	case KindEpdgA:
		return "Back up the ePDG, node A"
	case KindEpdgB:
		return "Back up the ePDG, node B"
	case KindAgwA:
		return "Back up the Wi-Fi gateway, node A"
	case KindAgwB:
		return "Back up the Wi-Fi gateway, node B"
	}
	return "Back up EasyManager's database"
}

// Create starts the backup job and returns its id. The file is written when the job ends.
func (s *Service) Create(ctx context.Context, r Request) (uint64, error) {
	seal, err := r.sealer()
	if err != nil {
		return 0, err
	}
	if r.Trigger == "" {
		r.Trigger = "manual"
	}
	if err := s.acquire(); err != nil {
		return 0, err
	}
	released := false
	defer func() {
		if !released {
			s.release()
		}
	}()
	plan, err := s.d.Plan(ctx)
	if err != nil {
		return 0, fmt.Errorf("reading the cluster: %w", err)
	}
	now := s.d.Now().UTC()
	id := FileID(plan.Name, now)
	stage, err := os.MkdirTemp(s.d.Dir, ".stage-")
	if err != nil {
		return 0, err
	}
	b := &run{s: s, id: id, seal: seal, req: r, plan: plan, now: now, stage: stage}
	b.man = Manifest{Cluster: plan.Name, CreatedAt: now, ManagerVersion: s.d.Version, Trigger: r.Trigger, Plan: plan}
	var steps []jobs.Step
	for _, kind := range PartKinds(plan) {
		steps = append(steps, jobs.Step{Name: stepTitle(kind), Do: func(sc *jobs.StepContext) error { return b.part(sc, kind) }})
	}
	steps = append(steps, jobs.Step{Name: "Encrypt everything into one file", Do: b.finish})
	jobID, err := s.d.Jobs.Start(ctx, jobs.Spec{
		Kind: "backup.cluster", Title: "Cluster backup", CreatedBy: r.UserID, Trigger: orStr(map[string]string{"scheduled": "Backups, schedule"}[r.Trigger], "Backups"),
		Input: map[string]any{"cluster": plan.Name, "trigger": r.Trigger, "encryption": b.encryption()},
		Steps: steps,
		Result: func(*jobs.StepContext) any {
			return map[string]any{"id": id, "status": b.status(), "parts": b.man.Public().Parts}
		},
	})
	if err != nil {
		os.RemoveAll(stage)
		return 0, err
	}
	released = true
	return jobID, nil
}

// run is one backup in progress.
type run struct {
	s     *Service
	id    string
	seal  Sealer
	req   Request
	plan  Plan
	now   time.Time
	stage string
	man   Manifest
	jobID uint64
	mu    sync.Mutex
}

func (b *run) encryption() string {
	if b.seal.Recipient != "" {
		return "age-key"
	}
	return "passphrase"
}

func (b *run) status() string {
	for _, p := range b.man.Parts {
		if p.Status != PartOK {
			return "partial"
		}
	}
	return "complete"
}

func (b *run) addPart(p Part) {
	b.mu.Lock()
	b.man.Parts = append(b.man.Parts, p)
	b.mu.Unlock()
}

// part takes one part. A product that is not part of the cluster, not owned or not reachable leaves the part out and the
// backup goes on (it ends partial, and says so); only a failure to write the file fails the job.
func (b *run) part(sc *jobs.StepContext, kind string) error {
	p := Part{Kind: kind, Product: productOf(kind), Status: PartOK}
	pass := b.s.d.NewPassphrase()
	p.Passphrase = pass
	if sc.Log != nil {
		sc.Log.Secret("part-passphrase-"+kind, pass)
		if b.seal.Passphrase != "" {
			sc.Log.Secret("backup-passphrase", b.seal.Passphrase)
		}
	}
	path := filepath.Join(b.stage, filepath.Base(PartFile(kind)))
	var err error
	switch kind {
	case KindManager:
		err = b.dumpDB(sc, path)
	default:
		var c Client
		var tgt Target
		c, tgt, err = b.s.d.Resolver.Resolve(sc, kind)
		p.Node, p.Hostname = tgt.Node, tgt.Hostname
		p.ProductVersion = tgt.Version
		if err == nil {
			var pb *ProductBackup
			if IsNodePart(kind) {
				pb, err = takeEpdg(sc, c, pass, path)
			} else {
				pb, err = takeFull(sc, c, pass, path, b.s.d.Poller)
			}
			if err == nil {
				p.ProductFormat = pb.ProductFormat
				p.ProductVersion = orStr(pb.Version, p.ProductVersion)
			}
		}
	}
	if err != nil {
		var skip *SkipError
		p.Passphrase = ""
		if errors.As(err, &skip) {
			p.Status = PartSkipped
		} else {
			p.Status = PartFailed
		}
		p.Error = scrub(err.Error(), b.seal.Passphrase, pass)
		sc.Detail(map[string]string{PartSkipped: "Not included: ", PartFailed: "Failed: "}[p.Status] + p.Error)
		b.addPart(p)
		// The step says so too: red (failed) for a failure, neutral (skipped) for a part that is not part of the
		// cluster or not owned. The job goes on and ends succeeded (partial).
		if p.Status == PartFailed {
			return jobs.Soft(jobs.StepFailed, p.Error)
		}
		return jobs.Soft(jobs.StepSkipped, p.Error)
	}
	if st, serr := os.Stat(path); serr == nil {
		sc.Detail(fmt.Sprintf("Done (%s)", humanBytes(st.Size())))
	}
	b.addPart(p)
	return nil
}

func scrub(msg string, secrets ...string) string {
	for _, sec := range secrets {
		if len(sec) >= 6 {
			msg = strings.ReplaceAll(msg, sec, "***")
		}
	}
	return msg
}

func (b *run) dumpDB(sc *jobs.StepContext, path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	err = b.s.d.DumpDB(sc, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// finish orders the parts, writes the encrypted file and its index entry, and removes the staging directory.
func (b *run) finish(sc *jobs.StepContext) error {
	defer os.RemoveAll(b.stage)
	defer b.s.release()
	b.jobID = sc.JobID
	order := map[string]int{}
	for i, k := range AllKinds {
		order[k] = i
	}
	b.mu.Lock()
	sort.Slice(b.man.Parts, func(i, j int) bool { return order[b.man.Parts[i].Kind] < order[b.man.Parts[j].Kind] })
	b.mu.Unlock()
	var staged []StagedPart
	for _, p := range b.man.Parts {
		if p.Status == PartOK {
			staged = append(staged, StagedPart{Part: p, Path: filepath.Join(b.stage, filepath.Base(PartFile(p.Kind)))})
		}
	}
	tmp := b.s.path(b.id) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	m, err := Write(f, b.seal, b.man, staged)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		b.s.d.Audit(sc, "backup.create", b.id, "failure", err.Error(), nil)
		return fmt.Errorf("writing the backup: %w", err)
	}
	if err := os.Rename(tmp, b.s.path(b.id)); err != nil {
		os.Remove(tmp)
		return err
	}
	sum, size, err := hashFile(b.s.path(b.id))
	if err != nil {
		return err
	}
	e := Entry{ID: b.id, File: b.id + Extension, Size: size, SHA256: sum, CreatedAt: b.now, Cluster: m.Cluster, Trigger: b.req.Trigger,
		Status: b.status(), Encryption: b.encryption(), Manager: b.s.d.Version, CreatedBy: b.req.CreatedBy, JobID: b.jobID, Parts: m.Public().Parts}
	if m.Partial {
		e.Status = "partial"
	}
	if err := b.s.saveEntry(e); err != nil {
		return err
	}
	sc.Detail(fmt.Sprintf("%s (%s, %s)", e.File, humanBytes(size), e.Status))
	b.s.d.Audit(sc, "backup.create", b.id, "success", "", map[string]any{"size": size, "sha256": sum, "status": e.Status, "trigger": b.req.Trigger, "encryption": e.Encryption})
	if b.req.Trigger == "scheduled" {
		b.s.afterScheduled(sc, e)
	}
	b.s.notify()
	return nil
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// SHA256Hex is the hex SHA-256 of b (tests).
func SHA256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
