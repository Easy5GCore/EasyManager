package clusterbackup

// Mock restore: open a cluster backup and show, without restoring anything, every item a restore would change, per part,
// with a side-by-side diff of each item against the cluster as it is now. Each product part goes to the product's active
// node (each ePDG node's part to that node) as a staged inspect; the product lists its items and renders the diffs. Only
// EasyManager's own database part is rendered here, from the part's SQL dump, never loaded into a database.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// PreviewTTL is how long a preview (and the product stages behind it) is kept.
var PreviewTTL = 30 * time.Minute

// ItemsListTimeout bounds one part's item listing on its product.
var ItemsListTimeout = 10 * time.Minute

// Item statuses (the product contract).
const (
	ItemChanged   = "changed"
	ItemAdded     = "added"
	ItemRemoved   = "removed"
	ItemKept      = "kept"
	ItemUnchanged = "unchanged"
)

// Part preview states.
const (
	PreviewPending     = "pending"
	PreviewRunning     = "running"
	PreviewOK          = "ok"
	PreviewError       = "error"
	PreviewUnsupported = "unsupported"
)

// maxDiffText is the most text kept per side of an item.
const maxDiffText = 1 << 20

// Item is one thing a restore would touch.
type Item struct {
	ID       string `json:"id" doc:"Opaque; URL-escape it in a path"`
	Group    string `json:"group" enum:"files,database,secrets"`
	Kind     string `json:"kind" example:"file"`
	Name     string `json:"name"`
	Status   string `json:"status" enum:"changed,added,removed,kept,unchanged" doc:"added: in the backup, not on the host; removed: on the host, not in the backup (a restore removes it); kept: the restore keeps the host's own"`
	Diffable bool   `json:"diffable"`
	Summary  string `json:"summary"`
}

// ItemDiff is one item's two sides.
type ItemDiff struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Language  string `json:"language" example:"yaml" doc:"The Monaco language id: yaml, json, ini, shell, xml, sql or text"`
	Current   string `json:"current" doc:"The item now, on the cluster"`
	Backup    string `json:"backup" doc:"The item in the backup"`
	Masked    bool   `json:"masked" doc:"A secret was replaced by a keyed fingerprint on both sides"`
	Truncated bool   `json:"truncated" doc:"A side was cut at 1 MiB"`
	Note      string `json:"note,omitempty" required:"false"`
}

// Counts is the items of a part per status.
type Counts struct {
	Changed   int `json:"changed"`
	Added     int `json:"added"`
	Removed   int `json:"removed"`
	Kept      int `json:"kept"`
	Unchanged int `json:"unchanged"`
}

func countItems(items []Item) Counts {
	var c Counts
	for _, it := range items {
		switch it.Status {
		case ItemChanged:
			c.Changed++
		case ItemAdded:
			c.Added++
		case ItemRemoved:
			c.Removed++
		case ItemKept:
			c.Kept++
		default:
			c.Unchanged++
		}
	}
	return c
}

// PreviewPart is one part of a preview.
type PreviewPart struct {
	Part   string `json:"part" example:"EasyOpen5GS" doc:"The product"`
	Kind   string `json:"kind" enum:"core,ims,dns,epdg-a,epdg-b,easymanager" doc:"The part's key in the item URLs"`
	Node   string `json:"node,omitempty" required:"false" doc:"The node the part is compared with"`
	Title  string `json:"title" example:"EasyOpen5GS (Node A)"`
	Status string `json:"status" enum:"pending,running,ok,error,unsupported"`
	Error  string `json:"error,omitempty" required:"false"`
	// Notice is shown with the part (an old product, or EasyManager's own database).
	Notice string `json:"notice,omitempty" required:"false"`
	Stage  string `json:"stage,omitempty" required:"false" doc:"The product's inspect stage"`
	Counts Counts `json:"counts"`
	Items  []Item `json:"items"`
	// InspectCounts is what an older product's inspect said (it has no item list).
	InspectCounts map[string]any `json:"inspect_counts,omitempty" required:"false"`
}

// PreviewResult is a mock restore.
type PreviewResult struct {
	Preview   string        `json:"preview"`
	JobID     uint64        `json:"job_id"`
	State     string        `json:"state" enum:"running,done,failed"`
	Error     string        `json:"error,omitempty" required:"false"`
	Cluster   string        `json:"cluster"`
	BackupID  string        `json:"backup" doc:"The stored backup's id, or upload"`
	CreatedAt time.Time     `json:"created_at"`
	Expires   time.Time     `json:"expires_at"`
	Parts     []PreviewPart `json:"parts"`
}

// PreviewRequest starts a preview.
type PreviewRequest struct {
	ID        string
	Upload    string
	Secret    string
	Parts     []string
	CreatedBy string
	UserID    uint64
}

// PreviewStarted is what starting answers.
type PreviewStarted struct {
	Preview string `json:"preview"`
	JobID   uint64 `json:"job_id" doc:"The job (kind backup.preview)"`
}

type partRT struct {
	client Client
	tgt    Target
	stage  string
	epdg   bool
	local  map[string]ItemDiff // EasyManager's own part: the diffs are kept here
	ids    map[string]bool
}

type previewState struct {
	mu      sync.Mutex
	res     PreviewResult
	user    uint64
	rt      map[string]*partRT
	timer   *time.Timer
	dropped bool
}

type previewBook struct {
	mu sync.Mutex
	m  map[string]*previewState
}

func (s *Service) previewsLocked() map[string]*previewState {
	if s.pv.m == nil {
		s.pv.m = map[string]*previewState{}
	}
	return s.pv.m
}

func previewTitle(kind string, tgt Target) string {
	name := productOf(kind)
	switch kind {
	case KindManager:
		return "EasyManager (this node)"
	case KindEpdgA:
		return name + " (Node A)"
	case KindEpdgB:
		return name + " (Node B)"
	}
	if tgt.Node != "" {
		return name + " (Node " + strings.ToUpper(tgt.Node) + ")"
	}
	return name
}

// StartPreview opens the backup (a wrong passphrase is refused now) and starts the preview job. A user's earlier preview
// is discarded. It does not run while a backup or restore runs.
func (s *Service) StartPreview(ctx context.Context, r PreviewRequest) (*PreviewStarted, error) {
	s.sweepPreviews()
	var src string
	var srcName string
	switch {
	case (r.ID == "") == (r.Upload == ""):
		return nil, inputf("give a stored backup's id or an uploaded file's id")
	case r.ID != "":
		if _, err := s.Get(r.ID); err != nil {
			return nil, err
		}
		src, srcName = s.path(r.ID), r.ID
	default:
		if !upRe.MatchString(r.Upload) {
			return nil, ErrNotFound
		}
		src, srcName = s.uploadPath(r.Upload), "upload"
	}
	f, err := os.Open(src)
	if err != nil {
		return nil, ErrNotFound
	}
	rd, err := Open(f, r.Secret)
	f.Close()
	if err != nil {
		s.d.Audit(ctx, "backup.preview", srcName, "failure", err.Error(), nil)
		return nil, err
	}
	man := rd.Manifest()
	if s.Busy() {
		return nil, ErrBusy
	}
	want := map[string]bool{}
	for _, k := range r.Parts {
		if man.Part(k) == nil {
			return nil, inputf("the backup has no part %q", k)
		}
		want[k] = true
	}
	var kinds []string // parts that are in the file and wanted
	st := &previewState{user: r.UserID, rt: map[string]*partRT{}}
	for _, k := range AllKinds {
		p := man.Part(k)
		if p == nil || (len(want) > 0 && !want[k]) {
			continue
		}
		pp := PreviewPart{Part: productOf(k), Kind: k, Node: p.Node, Title: previewTitle(k, Target{Node: p.Node}), Status: PreviewPending, Items: []Item{}}
		if p.Status != PartOK {
			pp.Status, pp.Error = PreviewError, "Not in this backup: "+orStr(p.Error, p.Status)
		} else {
			kinds = append(kinds, k)
		}
		st.res.Parts = append(st.res.Parts, pp)
	}
	if len(st.res.Parts) == 0 {
		return nil, inputf("the backup has no part to preview")
	}
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	now := s.d.Now()
	st.res.Preview = hex.EncodeToString(id)
	st.res.State = "running"
	st.res.Cluster = man.Cluster
	st.res.BackupID = srcName
	st.res.CreatedAt = now
	st.res.Expires = now.Add(PreviewTTL)

	stage, err := os.MkdirTemp(s.d.Dir, ".stage-")
	if err != nil {
		return nil, err
	}
	var once sync.Once
	cleanup := func() { once.Do(func() { os.RemoveAll(stage) }) }
	paths := map[string]string{}
	mk := masker{key: randomKey()}
	steps := []jobs.Step{{
		Name: "Open the backup and check every part",
		Do: func(sc *jobs.StepContext) error {
			sc.Log.Secret("backup-passphrase", r.Secret)
			for _, k := range kinds {
				sc.Log.Secret("part-passphrase-"+k, man.Part(k).Passphrase)
			}
			f, err := os.Open(src)
			if err != nil {
				cleanup()
				s.failPreview(st, err)
				return err
			}
			defer f.Close()
			_, p, err := Extract(f, r.Secret, kinds, stage)
			if err != nil {
				cleanup()
				s.failPreview(st, err)
				return err
			}
			paths = p
			sc.Detail(fmt.Sprintf("%d part(s) verified", len(p)))
			return nil
		},
		Undo: func(*jobs.StepContext) error { cleanup(); return nil },
	}}
	for _, k := range kinds {
		steps = append(steps, jobs.Step{Name: "Compare " + restoreTitle2(k), Do: func(sc *jobs.StepContext) error {
			p := man.Part(k)
			s.setPartState(st, k, func(pp *PreviewPart) { pp.Status = PreviewRunning })
			err := s.previewPart(sc, st, k, p, paths[k], &mk)
			if err != nil {
				msg := scrub(err.Error(), r.Secret, p.Passphrase)
				s.setPartState(st, k, func(pp *PreviewPart) { pp.Status, pp.Error = PreviewError, msg })
				s.notify()
				return jobs.Soft(jobs.StepFailed, msg)
			}
			s.notify()
			return nil
		}})
	}
	steps = append(steps, jobs.Step{Name: "Discard the working copy", Do: func(sc *jobs.StepContext) error {
		cleanup()
		st.mu.Lock()
		if st.res.State == "running" {
			st.res.State = "done"
		}
		st.mu.Unlock()
		s.notify()
		return nil
	}})

	// A user's earlier preview is dropped first.
	s.dropUserPreviews(ctx, r.UserID)
	s.pv.mu.Lock()
	s.previewsLocked()[st.res.Preview] = st
	s.pv.mu.Unlock()
	st.timer = time.AfterFunc(PreviewTTL, func() { s.dropPreview(context.Background(), st.res.Preview) })

	jobID, err := s.d.Jobs.Start(ctx, jobs.Spec{
		Kind: "backup.preview", Title: "Mock restore: compare a backup with the cluster", CreatedBy: r.UserID, Trigger: "Backups",
		Input: map[string]any{"backup": srcName, "cluster": man.Cluster, "parts": kinds},
		Steps: steps,
	})
	if err != nil {
		cleanup()
		s.dropPreview(ctx, st.res.Preview)
		return nil, err
	}
	st.mu.Lock()
	st.res.JobID = jobID
	st.mu.Unlock()
	s.d.Audit(ctx, "backup.preview", srcName, "started", "", map[string]any{"parts": kinds, "job_id": jobID, "preview": st.res.Preview})
	return &PreviewStarted{Preview: st.res.Preview, JobID: jobID}, nil
}

func restoreTitle2(kind string) string {
	if kind == KindManager {
		return "EasyManager's database"
	}
	return restoreTitle(kind)
}

func (s *Service) failPreview(st *previewState, err error) {
	st.mu.Lock()
	st.res.State, st.res.Error = "failed", err.Error()
	st.mu.Unlock()
}

func (s *Service) setPartState(st *previewState, kind string, f func(*PreviewPart)) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for i := range st.res.Parts {
		if st.res.Parts[i].Kind == kind {
			f(&st.res.Parts[i])
		}
	}
}

// previewPart compares one part with the cluster.
func (s *Service) previewPart(sc *jobs.StepContext, st *previewState, kind string, p *Part, path string, mk *masker) error {
	if kind == KindManager {
		items, diffs, err := s.previewManager(sc, path, mk)
		if err != nil {
			return err
		}
		rt := &partRT{local: diffs, ids: idSet(items)}
		st.mu.Lock()
		st.rt[kind] = rt
		st.mu.Unlock()
		s.setPartState(st, kind, func(pp *PreviewPart) {
			pp.Status, pp.Items, pp.Counts = PreviewOK, items, countItems(items)
			pp.Notice = "EasyManager's own database is not restored onto the running EasyManager. This shows how it differs from the backup."
		})
		sc.Detail(fmt.Sprintf("%d item(s)", len(items)))
		return nil
	}
	c, tgt, err := s.d.Resolver.Resolve(sc, kind)
	if err != nil {
		return err
	}
	epdg := kind == KindEpdgA || kind == KindEpdgB
	var stage string
	var inspCounts map[string]any
	if epdg {
		stage, err = epdgInspectUpload(sc, c, tgt, path, p.Passphrase)
	} else {
		stage, inspCounts, err = fullInspectUpload(sc, c, path, p.Passphrase)
	}
	var he *HTTPError
	if err != nil {
		if epdg && errors.As(err, &he) && (he.Status == http.StatusNotFound || he.Status == http.StatusMethodNotAllowed) {
			s.setPartState(st, kind, func(pp *PreviewPart) {
				pp.Status, pp.Node, pp.Title = PreviewUnsupported, tgt.Node, previewTitle(kind, tgt)
			})
			s.setPartState(st, kind, func(pp *PreviewPart) { pp.Notice = unsupportedNotice })
			return nil
		}
		return err
	}
	rt := &partRT{client: c, tgt: tgt, stage: stage, epdg: epdg}
	var out struct {
		Items []Item `json:"items"`
	}
	// A product reads its live databases to list the items: a large one takes longer than the client's default minute.
	lctx, lcancel := context.WithTimeout(sc, ItemsListTimeout)
	err = c.JSON(lctx, http.MethodGet, previewPath(epdg, stage)+"/items", nil, nil, &out)
	lcancel()
	if err != nil {
		if errors.As(err, &he) && he.Status == http.StatusNotFound {
			// A product too old to list items: its stage is kept for the cleanup, the counts are the inspect's.
			st.mu.Lock()
			st.rt[kind] = rt
			st.mu.Unlock()
			s.setPartState(st, kind, func(pp *PreviewPart) {
				pp.Status, pp.Node, pp.Title, pp.Stage, pp.InspectCounts = PreviewUnsupported, tgt.Node, previewTitle(kind, tgt), stage, inspCounts
				pp.Notice = unsupportedNotice
			})
			return nil
		}
		dropStage(c, epdg, stage)
		return fmt.Errorf("listing the items: %w", err)
	}
	if out.Items == nil {
		out.Items = []Item{}
	}
	sortItems(out.Items)
	rt.ids = idSet(out.Items)
	st.mu.Lock()
	st.rt[kind] = rt
	st.mu.Unlock()
	s.setPartState(st, kind, func(pp *PreviewPart) {
		pp.Status, pp.Node, pp.Title, pp.Stage = PreviewOK, tgt.Node, previewTitle(kind, tgt), stage
		pp.Items, pp.Counts = out.Items, countItems(out.Items)
	})
	sc.Detail(fmt.Sprintf("%d item(s) on %s", len(out.Items), tgt.Hostname))
	return nil
}

const unsupportedNotice = "Preview not supported by this version: upgrade it."

func idSet(items []Item) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, it := range items {
		m[it.ID] = true
	}
	return m
}

var statusRank = map[string]int{ItemChanged: 0, ItemAdded: 0, ItemRemoved: 0, ItemKept: 1, ItemUnchanged: 2}

func sortItems(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := statusRank[items[i].Status], statusRank[items[j].Status]
		if a != b {
			return a < b
		}
		return items[i].Name < items[j].Name
	})
}

// previewPath is a stage's path on the product: the full-backup products or the ePDG kit.
func previewPath(epdg bool, stage string) string {
	if epdg {
		return "/api/v1/backups/inspect/" + url.PathEscape(stage)
	}
	return "/api/v1/backups/full/inspect/" + url.PathEscape(stage)
}

func dropStage(c Client, epdg bool, stage string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = c.JSON(ctx, http.MethodDelete, previewPath(epdg, stage), nil, nil, nil)
}

// fullInspectUpload uploads a core, IMS or DNS part to the node and opens it (staged inspect). It returns the stage and
// the counts the product's inspect gave, if it gave any.
func fullInspectUpload(ctx context.Context, c Client, path, pass string) (string, map[string]any, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	resp, err := c.Raw(ctx, http.MethodPost, "/api/v1/backups/full/upload", "application/octet-stream", f)
	if err != nil {
		return "", nil, fmt.Errorf("uploading the part: %w", err)
	}
	var up struct {
		ID string `json:"id"`
	}
	if err := decode(resp, &up); err != nil || up.ID == "" {
		return "", nil, fmt.Errorf("uploading the part: %w", orErr(err, "the product gave no upload id"))
	}
	var insp struct {
		Stage  string         `json:"stage"`
		Counts map[string]any `json:"counts"`
	}
	if err := c.JSON(ctx, http.MethodPost, "/api/v1/backups/full/inspect", nil, map[string]any{"upload": up.ID, "passphrase": pass}, &insp); err != nil {
		return "", nil, fmt.Errorf("the product could not open the part: %w", err)
	}
	if insp.Stage == "" {
		return "", nil, errors.New("the product gave no stage")
	}
	return insp.Stage, insp.Counts, nil
}

// epdgInspectUpload sends an ePDG node's part to the node's inspect. The kit takes the passphrase the way its /restore
// does (a multipart form: passphrase, node and the file). This one small function is where that is decided.
func epdgInspectUpload(ctx context.Context, c Client, tgt Target, path, pass string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := mw.WriteField("passphrase", pass)
		if err == nil {
			err = mw.WriteField("node", tgt.Node)
		}
		if err == nil {
			var fw io.Writer
			if fw, err = mw.CreateFormFile("file", "epdg-"+tgt.Node+".age"); err == nil {
				_, err = io.Copy(fw, f)
			}
		}
		if err == nil {
			err = mw.Close()
		}
		_ = pw.CloseWithError(err)
	}()
	resp, err := c.Raw(ctx, http.MethodPost, "/api/v1/backups/inspect", mw.FormDataContentType(), pr)
	_ = pr.Close()
	if err != nil {
		return "", fmt.Errorf("uploading the part to the ePDG node: %w", err)
	}
	var out struct {
		Stage string `json:"stage"`
	}
	if err := decode(resp, &out); err != nil {
		return "", err
	}
	if out.Stage == "" {
		return "", errors.New("the ePDG node gave no stage")
	}
	return out.Stage, nil
}

// Preview returns a preview as it is now.
func (s *Service) Preview(id string) (*PreviewResult, error) {
	s.sweepPreviews()
	st := s.previewState(id)
	if st == nil {
		return nil, ErrNotFound
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	res := st.res
	res.Parts = append([]PreviewPart(nil), st.res.Parts...)
	return &res, nil
}

func (s *Service) previewState(id string) *previewState {
	s.pv.mu.Lock()
	defer s.pv.mu.Unlock()
	return s.previewsLocked()[id]
}

// PreviewItem returns one item's diff: from the product (through the owner client) or, for EasyManager's database, from here.
func (s *Service) PreviewItem(ctx context.Context, id, kind, item string) (*ItemDiff, error) {
	s.sweepPreviews()
	st := s.previewState(id)
	if st == nil {
		return nil, ErrNotFound
	}
	st.mu.Lock()
	rt := st.rt[kind]
	st.mu.Unlock()
	if rt == nil || !rt.ids[item] {
		return nil, ErrNotFound
	}
	if rt.local != nil {
		d, ok := rt.local[item]
		if !ok {
			return nil, ErrNotFound
		}
		return &d, nil
	}
	var d ItemDiff
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := rt.client.JSON(cctx, http.MethodGet, previewPath(rt.epdg, rt.stage)+"/items/"+url.PathEscape(item), nil, nil, &d); err != nil {
		var he *HTTPError
		if errors.As(err, &he) && he.Status == http.StatusNotFound {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if d.ID == "" {
		d.ID = item
	}
	return &d, nil
}

// DropPreview discards a preview: every product stage is deleted. Audited by the caller.
func (s *Service) DropPreview(ctx context.Context, id string) error {
	if s.previewState(id) == nil {
		return ErrNotFound
	}
	s.dropPreview(ctx, id)
	s.d.Audit(ctx, "backup.preview.delete", id, "success", "", nil)
	return nil
}

func (s *Service) dropPreview(ctx context.Context, id string) {
	s.pv.mu.Lock()
	st := s.previewsLocked()[id]
	delete(s.previewsLocked(), id)
	s.pv.mu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	if st.dropped {
		st.mu.Unlock()
		return
	}
	st.dropped = true
	if st.timer != nil {
		st.timer.Stop()
	}
	rts := make([]*partRT, 0, len(st.rt))
	for _, rt := range st.rt {
		rts = append(rts, rt)
	}
	st.mu.Unlock()
	for _, rt := range rts {
		if rt.client != nil && rt.stage != "" {
			dropStage(rt.client, rt.epdg, rt.stage)
		}
	}
}

func (s *Service) dropUserPreviews(ctx context.Context, user uint64) {
	var ids []string
	s.pv.mu.Lock()
	for id, st := range s.previewsLocked() {
		if st.user == user {
			ids = append(ids, id)
		}
	}
	s.pv.mu.Unlock()
	for _, id := range ids {
		s.dropPreview(ctx, id)
	}
}

// sweepPreviews drops the previews that expired.
func (s *Service) sweepPreviews() {
	now := s.d.Now()
	var ids []string
	s.pv.mu.Lock()
	for id, st := range s.previewsLocked() {
		st.mu.Lock()
		exp := st.res.Expires
		st.mu.Unlock()
		if !exp.IsZero() && now.After(exp) {
			ids = append(ids, id)
		}
	}
	s.pv.mu.Unlock()
	for _, id := range ids {
		s.dropPreview(context.Background(), id)
	}
}

func randomKey() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}
