// Package clusterdiag builds the cluster support bundle: one EasyManager job that has every node of the cluster
// (the core, EasyIMS, EasyDNS and ePDG nodes, and EasyManager itself) build its own support bundle through its API,
// downloads each into a staging directory and packs them into one tar.gz with a manifest as its last member. A node
// that is not owned, not reachable or fails leaves its part out and the bundle ends partial and says so, as the
// cluster backup does.
package clusterdiag

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	ErrBusy     = errors.New("a cluster support bundle is already being built: wait for it to finish")
	ErrNotFound = errors.New("no such cluster support bundle")
)

// Keep is how many cluster bundles are kept (the newest).
const Keep = 5

// IDPattern is the shape of a cluster bundle id.
const IDPattern = `^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}$`

var idRe = regexp.MustCompile(IDPattern)

// ValidID reports whether id is a cluster bundle id.
func ValidID(id string) bool { return idRe.MatchString(id) }

// Args are the bundle's options, passed to every node.
type Args struct {
	Note         string `json:"note,omitempty" maxLength:"200" doc:"A note kept in every bundle's manifest (a ticket number)"`
	MaxMB        int    `json:"max_mb,omitempty" minimum:"0" maximum:"256" doc:"Cap of each node's bundle in MiB (4 to 256; 0: 16)"`
	JournalLines int    `json:"journal_lines,omitempty" minimum:"0" maximum:"5000" doc:"Journal lines per unit (50 to 5000; 0: 500)"`
	NoJournal    bool   `json:"no_journal,omitempty" doc:"Leave the journals out (a small bundle)"`
}

func (a *Args) defaults() {
	if a.MaxMB == 0 {
		a.MaxMB = 16
	}
	if a.JournalLines == 0 {
		a.JournalLines = 500
	}
}

// Node is one node's diagnostics API, however it is reached (EasyManager's own, or a product or ePDG node through its
// forwarder).
type Node interface {
	// Start queues the node's support bundle and returns its job id.
	Start(ctx context.Context, a Args) (string, error)
	// State reads the job: its state (queued, running, succeeded, failed, canceled...) and error.
	State(ctx context.Context, id string) (state, errText string, err error)
	// Fetch opens the finished bundle.
	Fetch(ctx context.Context, id string) (name string, body io.ReadCloser, err error)
	// Delete removes the bundle from the node (best effort).
	Delete(ctx context.Context, id string) error
}

// Candidate is one node of the cluster: Skip says why it is left out (not part of the cluster, not owned).
type Candidate struct {
	Key   string // core-a, ims-b, dns-a, epdg-a, manager
	Title string
	Node  Node
	Skip  string
}

// SkipError: a node is left out (EasyManager does not own its product, the ePDG node is not claimed): not a failure.
type SkipError struct{ Reason string }

func (e *SkipError) Error() string { return e.Reason }

// JobRunner starts a job (the jobs package's Runner).
type JobRunner interface {
	Start(ctx context.Context, spec jobs.Spec) (uint64, error)
}

// Deps are what the service uses.
type Deps struct {
	// Dir holds the finished bundles and their manifests (0700).
	Dir string
	// Nodes lists the cluster's nodes now.
	Nodes func(ctx context.Context) ([]Candidate, error)
	Jobs  JobRunner
	Now   func() time.Time
	// Poll is the interval between reads of a node's job (default 1 s); NodeTimeout bounds one node (default 6 minutes).
	Poll        time.Duration
	NodeTimeout time.Duration
	Version     string
	// Notify tells the pages the list changed (may be nil).
	Notify func()
}

// Part is one node's part of the bundle.
type Part struct {
	Node   string `json:"node" doc:"core-a, core-b, ims-a, ims-b, dns-a, dns-b, epdg-a, epdg-b or manager"`
	Title  string `json:"title"`
	Status string `json:"status" enum:"ok,failed,skipped"`
	Reason string `json:"reason,omitempty" doc:"Why a part is failed or skipped"`
	File   string `json:"file,omitempty" doc:"The member of the archive: the node's own support bundle (tar.gz)"`
	Bytes  int64  `json:"bytes,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

// BundleManifest is the archive's last member and the index entry.
type BundleManifest struct {
	ID      string    `json:"id"`
	Created time.Time `json:"created"`
	Version string    `json:"version" doc:"EasyManager's version"`
	Status  string    `json:"status" enum:"complete,partial"`
	Note    string    `json:"note,omitempty"`
	Parts   []Part    `json:"parts"`
	Bytes   int64     `json:"bytes" doc:"The size of the archive"`
	SHA256  string    `json:"sha256" doc:"The archive's digest; not set while the manifest is inside the archive"`
}

// Service builds and keeps cluster support bundles.
type Service struct {
	d  Deps
	mu sync.Mutex
	// busyUntil: a bundle is being built until then (a job that died without reaching its last step is forgotten after
	// every node's time-out)
	busyUntil time.Time
}

// New returns the service and removes staging directories a crash left.
func New(d Deps) (*Service, error) {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Poll == 0 {
		d.Poll = time.Second
	}
	if d.NodeTimeout == 0 {
		d.NodeTimeout = 6 * time.Minute
	}
	if err := os.MkdirAll(d.Dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(d.Dir, 0o700)
	if ents, err := os.ReadDir(d.Dir); err == nil {
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".stage-") {
				_ = os.RemoveAll(filepath.Join(d.Dir, e.Name()))
			}
		}
	}
	return &Service{d: d}, nil
}

// SetNodes sets the node lister after the service is built (the API makes it).
func (s *Service) SetNodes(f func(ctx context.Context) ([]Candidate, error)) {
	s.mu.Lock()
	s.d.Nodes = f
	s.mu.Unlock()
}

func (s *Service) notify() {
	if s.d.Notify != nil {
		s.d.Notify()
	}
}

func newID(now time.Time) string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return now.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b)
}

// Start begins a cluster support bundle and returns its id and the job id.
func (s *Service) Start(ctx context.Context, a Args, userID uint64) (id string, jobID uint64, err error) {
	a.defaults()
	now := s.d.Now()
	s.mu.Lock()
	if now.Before(s.busyUntil) {
		s.mu.Unlock()
		return "", 0, ErrBusy
	}
	s.busyUntil = now.Add(time.Minute)
	s.mu.Unlock()
	released := false
	defer func() {
		if !released {
			s.mu.Lock()
			s.busyUntil = time.Time{}
			s.mu.Unlock()
		}
	}()
	s.mu.Lock()
	nodes := s.d.Nodes
	s.mu.Unlock()
	if nodes == nil {
		return "", 0, errors.New("no node lister is set")
	}
	cands, err := nodes(ctx)
	if err != nil {
		return "", 0, err
	}
	s.mu.Lock()
	s.busyUntil = now.Add(time.Duration(len(cands))*s.d.NodeTimeout + 2*time.Minute)
	s.mu.Unlock()
	id = newID(now)
	stage := filepath.Join(s.d.Dir, ".stage-"+id)
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return "", 0, err
	}
	r := &run{s: s, id: id, a: a, now: now, stage: stage}
	var steps []jobs.Step
	for _, c := range cands {
		steps = append(steps, jobs.Step{Name: "Collect " + c.Title, Do: func(sc *jobs.StepContext) error { return r.part(sc, c) }})
	}
	steps = append(steps, jobs.Step{Name: "Pack everything into one archive", Do: r.finish})
	jobID, err = s.d.Jobs.Start(ctx, jobs.Spec{
		Kind: "support.cluster", Title: "Cluster support bundle", CreatedBy: userID, Trigger: "Diagnostics",
		Input: map[string]any{"id": id, "note": a.Note, "max_mb": a.MaxMB, "nodes": len(cands)}, Steps: steps,
		Result: func(*jobs.StepContext) any { return map[string]any{"id": id, "status": r.status(), "parts": r.parts()} },
	})
	if err != nil {
		_ = os.RemoveAll(stage)
		return "", 0, err
	}
	released = true
	return id, jobID, nil
}

type run struct {
	s     *Service
	id    string
	a     Args
	now   time.Time
	stage string
	mu    sync.Mutex
	list  []Part
}

func (r *run) add(p Part) {
	r.mu.Lock()
	r.list = append(r.list, p)
	r.mu.Unlock()
}

func (r *run) parts() []Part {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Part(nil), r.list...)
}

func (r *run) status() string {
	for _, p := range r.parts() {
		if p.Status != "ok" {
			return "partial"
		}
	}
	return "complete"
}

// part takes one node's bundle. A node that is left out or fails ends its step failed or skipped and the job goes on.
func (r *run) part(sc *jobs.StepContext, c Candidate) error {
	p := Part{Node: c.Key, Title: c.Title, Status: "ok"}
	fail := func(status, why string) error {
		p.Status, p.Reason = status, why
		r.add(p)
		return jobs.Soft(map[string]string{"failed": jobs.StepFailed}[status], why)
	}
	if c.Skip != "" || c.Node == nil {
		return fail("skipped", c.Skip)
	}
	ctx, cancel := context.WithTimeout(sc.Context, r.s.d.NodeTimeout)
	defer cancel()
	jid, err := c.Node.Start(ctx, r.a)
	if err != nil {
		var sk *SkipError
		if errors.As(err, &sk) {
			return fail("skipped", sk.Reason)
		}
		return fail("failed", err.Error())
	}
	sc.Detail("job " + jid)
	for {
		st, msg, err := c.Node.State(ctx, jid)
		if err != nil {
			return fail("failed", err.Error())
		}
		if st == "succeeded" {
			break
		}
		if st == "failed" || st == "canceled" || st == "reverted" {
			if msg == "" {
				msg = "the node's bundle job " + st
			}
			return fail("failed", msg)
		}
		select {
		case <-ctx.Done():
			return fail("failed", "the node did not finish its bundle in time")
		case <-time.After(r.s.d.Poll):
		}
	}
	name, body, err := c.Node.Fetch(ctx, jid)
	if err != nil {
		return fail("failed", err.Error())
	}
	defer body.Close()
	member := c.Key + "/" + safeName(name)
	dst := filepath.Join(r.stage, c.Key+"__"+safeName(name))
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fail("failed", "staging the node's bundle: "+err.Error())
	}
	h := sha256.New()
	n, cerr := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, int64(r.a.MaxMB)<<20+(1<<20)))
	if e := f.Close(); cerr == nil {
		cerr = e
	}
	if cerr != nil {
		return fail("failed", "downloading the node's bundle: "+cerr.Error())
	}
	p.File, p.Bytes, p.SHA256 = member, n, hex.EncodeToString(h.Sum(nil))
	r.add(p)
	_ = c.Node.Delete(ctx, jid)
	return nil
}

func safeName(n string) string {
	n = filepath.Base(n)
	n = regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(n, "_")
	if n == "" || n == "." || n == ".." {
		return "bundle.tar.gz"
	}
	return n
}

// finish packs the parts into one archive (the manifest is its last member) and prunes the old ones.
func (r *run) finish(sc *jobs.StepContext) error {
	defer os.RemoveAll(r.stage)
	defer func() {
		r.s.mu.Lock()
		r.s.busyUntil = time.Time{}
		r.s.mu.Unlock()
	}()
	man := BundleManifest{ID: r.id, Created: r.now.UTC(), Version: r.s.d.Version, Status: r.status(), Note: r.a.Note, Parts: r.parts()}
	sort.SliceStable(man.Parts, func(i, j int) bool { return man.Parts[i].Node < man.Parts[j].Node })
	tmp := filepath.Join(r.s.d.Dir, ".stage-"+r.id+".tar.gz")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	cw := &countWriter{w: io.MultiWriter(f, h)}
	gz := gzip.NewWriter(cw)
	tw := tar.NewWriter(gz)
	for _, p := range man.Parts {
		if p.File == "" {
			continue
		}
		if err := addFile(tw, filepath.Join(r.stage, strings.ReplaceAll(p.File, "/", "__")), p.File, r.now); err != nil {
			f.Close()
			_ = os.Remove(tmp)
			return err
		}
	}
	mb, _ := json.MarshalIndent(man, "", "  ")
	mb = append(mb, '\n')
	err = tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o600, Size: int64(len(mb)), ModTime: r.now})
	if err == nil {
		_, err = tw.Write(mb)
	}
	if e := tw.Close(); err == nil {
		err = e
	}
	if e := gz.Close(); err == nil {
		err = e
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	man.Bytes, man.SHA256 = cw.n, hex.EncodeToString(h.Sum(nil))
	ib, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(r.s.d.Dir, r.id+".json"), append(ib, '\n'), 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(r.s.d.Dir, r.id+".tar.gz")); err != nil {
		_ = os.Remove(filepath.Join(r.s.d.Dir, r.id+".json"))
		return err
	}
	r.s.prune()
	r.s.notify()
	if man.Status == "partial" {
		return jobs.Soft(jobs.StepFailed, "some nodes are left out of the bundle: see the manifest")
	}
	return nil
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func addFile(tw *tar.Writer, path, name string, mod time.Time) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: st.Size(), ModTime: mod}); err != nil {
		return err
	}
	_, err = io.Copy(tw, in)
	return err
}

func (s *Service) prune() {
	l, err := s.List()
	if err != nil {
		return
	}
	for i := Keep; i < len(l); i++ {
		_ = s.Delete(l[i].ID)
	}
}

// List returns the finished bundles, newest first.
func (s *Service) List() ([]BundleManifest, error) {
	ents, err := os.ReadDir(s.d.Dir)
	if err != nil {
		return nil, err
	}
	out := []BundleManifest{}
	for _, e := range ents {
		id := strings.TrimSuffix(e.Name(), ".json")
		if id == e.Name() || !ValidID(id) {
			continue
		}
		if m, err := s.Get(id); err == nil {
			out = append(out, *m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// Get reads one bundle's manifest.
func (s *Service) Get(id string) (*BundleManifest, error) {
	if !ValidID(id) {
		return nil, ErrNotFound
	}
	b, err := os.ReadFile(filepath.Join(s.d.Dir, id+".json"))
	if err != nil {
		return nil, ErrNotFound
	}
	var m BundleManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("reading the manifest of %s: %w", id, err)
	}
	return &m, nil
}

// Open opens the archive.
func (s *Service) Open(id string) (*os.File, *BundleManifest, error) {
	m, err := s.Get(id)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(filepath.Join(s.d.Dir, id+".tar.gz"))
	if err != nil {
		return nil, nil, ErrNotFound
	}
	return f, m, nil
}

// Delete removes a bundle.
func (s *Service) Delete(id string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(s.d.Dir, id+".tar.gz"))
	err := os.Remove(filepath.Join(s.d.Dir, id+".json"))
	s.notify()
	return err
}
