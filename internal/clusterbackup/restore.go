package clusterbackup

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// Hint says what restoring one part does now.
type Hint struct {
	Kind        string   `json:"kind"`
	Product     string   `json:"product"`
	Node        string   `json:"node,omitempty" required:"false"`
	Restorable  bool     `json:"restorable" doc:"The part can be restored onto this cluster now"`
	Reason      string   `json:"reason,omitempty" required:"false" doc:"Why it cannot be (not in the file, EasyManager's own database, a newer product version, the product is missing)"`
	Impact      string   `json:"impact" doc:"What restoring the part changes"`
	Warning     string   `json:"warning,omitempty" required:"false" doc:"What to know before restoring it on a running cluster"`
	VersionNote string   `json:"version_note,omitempty" required:"false" doc:"How the backup's product version compares with the running one"`
	Current     string   `json:"current_version,omitempty" required:"false" doc:"The product version running now on the node it would be restored onto"`
	Order       int      `json:"order" doc:"Its place in the restore (1 first); 0 when it is not restored"`
	Warnings    []string `json:"warnings,omitempty" required:"false"`
}

// Inspection is what opening a backup shows, without restoring anything.
type Inspection struct {
	Manifest Manifest `json:"manifest" doc:"The manifest, without the per-part passphrases"`
	Verified bool     `json:"verified" doc:"Every part was decrypted and matches its SHA-256 and size in the manifest"`
	Hints    []Hint   `json:"restore" doc:"Per part: what a restore changes, in the order it would run, and whether it can run now"`
}

var impacts = map[string][2]string{
	KindDNS:     {"Replaces EasyDNS's zones and configuration on its active node; the standby follows by replication.", ""},
	KindCore:    {"Replaces the packet core's database, plan, subscribers, SUCI keys, links and secrets on its active node, then redeploys the restored plan; everyone is signed out of the core.", "Restoring the core's subscribers and keys while the cluster is live affects service: UEs may drop and re-attach. Do it in a quiet period."},
	KindIMS:     {"Replaces EasyIMS's database and configuration (HSS, Kamailio, MMTel, SMSC, Asterisk) on its active node; everyone is signed out of EasyIMS.", "Registered users and calls in progress are interrupted while EasyIMS restarts its services."},
	KindEpdgA:   {"Replaces the ePDG node A's site settings, certificates, rendered configuration and HA keys, then re-applies them.", "Wi-Fi calling clients on that node reconnect; restore the standby node first."},
	KindEpdgB:   {"Replaces the ePDG node B's site settings, certificates, rendered configuration and HA keys, then re-applies them.", "Wi-Fi calling clients on that node reconnect; restore the standby node first."},
	KindAgwA:    {"Replaces the Wi-Fi gateway node A's site settings, daemon configuration, RadSec and API certificates, then re-applies them.", "Wi-Fi sessions on that node end and phones reconnect; restore the standby node first."},
	KindAgwB:    {"Replaces the Wi-Fi gateway node B's site settings, daemon configuration, RadSec and API certificates, then re-applies them.", "Wi-Fi sessions on that node end and phones reconnect; restore the standby node first."},
	KindManager: {"EasyManager's own database (users, tokens, schedules, audit). It is not restored onto the running EasyManager.", ""},
}

// RestoreOrder is the order the parts are restored in: DNS, core, IMS, the ePDG standby node then the active one, the
// Wi-Fi gateway's standby node then its active one. EasyManager's own database is never restored onto the running
// EasyManager.
func RestoreOrder(plan Plan) []string {
	order := []string{KindDNS, KindCore, KindIMS}
	first, second := KindEpdgA, KindEpdgB
	gFirst, gSecond := KindAgwA, KindAgwB
	for _, p := range plan.Pairs {
		if p.Kind == "epdg" && p.Active == "a" {
			first, second = KindEpdgB, KindEpdgA
		}
		if p.Kind == "agw" && p.Active == "a" {
			gFirst, gSecond = KindAgwB, KindAgwA
		}
	}
	order = append(order, first, second)
	if planHas(plan, "agw") {
		order = append(order, gFirst, gSecond)
	}
	return order
}

var semverRe = regexp.MustCompile(`^v?(\d+)\.(\d+)(?:\.(\d+))?`)

func parseVersion(v string) ([3]int, bool) {
	m := semverRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return [3]int{}, false
	}
	var out [3]int
	for i := 0; i < 3; i++ {
		if m[i+1] != "" {
			out[i], _ = strconv.Atoi(m[i+1])
		}
	}
	return out, true
}

// CheckVersion compares the version that made a backup with the one running now. A backup from a newer version is not
// restored onto an older one (the older one may not understand it); the same or an older one is (the product migrates
// it). A version that is not a release number (a development build) is allowed with a note.
func CheckVersion(backup, current string) (ok bool, note string) {
	b, bok := parseVersion(backup)
	c, cok := parseVersion(current)
	switch {
	case backup == "" || current == "":
		return true, "The version is not known; the product checks the backup itself."
	case !bok || !cok:
		return true, fmt.Sprintf("Versions %q and %q cannot be compared; the product checks the backup itself.", backup, current)
	case b == c:
		return true, "Same version."
	case b[0] > c[0] || (b[0] == c[0] && (b[1] > c[1] || (b[1] == c[1] && b[2] > c[2]))):
		return false, fmt.Sprintf("The backup was made by %s, newer than the running %s: upgrade first.", backup, current)
	}
	return true, fmt.Sprintf("The backup was made by %s, older than the running %s: the product migrates it.", backup, current)
}

// Inspect decrypts a backup file, checks every SHA-256 and size and returns what it holds and what a restore would do.
func (s *Service) Inspect(ctx context.Context, r io.Reader, secret string) (*Inspection, error) {
	m, err := Verify(r, secret)
	if err != nil {
		return nil, err
	}
	return &Inspection{Manifest: m.Public(), Verified: true, Hints: s.hints(ctx, m)}, nil
}

// InspectStored inspects a stored backup.
func (s *Service) InspectStored(ctx context.Context, id, secret string) (*Inspection, error) {
	f, _, err := s.Open(id)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	in, err := s.Inspect(ctx, f, secret)
	if err != nil {
		s.d.Audit(ctx, "backup.inspect", id, "failure", err.Error(), nil)
		return nil, err
	}
	s.d.Audit(ctx, "backup.inspect", id, "success", "", map[string]any{"cluster": in.Manifest.Cluster, "partial": in.Manifest.Partial})
	return in, nil
}

func (s *Service) hints(ctx context.Context, m *Manifest) []Hint {
	plan, perr := s.d.Plan(ctx)
	order := RestoreOrder(plan)
	pos := map[string]int{}
	for i, k := range order {
		pos[k] = i + 1
	}
	var out []Hint
	for _, k := range append(append([]string{}, order...), KindManager) {
		p := m.Part(k)
		if p == nil {
			continue
		}
		h := Hint{Kind: k, Product: p.Product, Node: p.Node, Impact: impacts[k][0], Warning: impacts[k][1], Order: pos[k]}
		switch {
		case p.Status != PartOK:
			h.Reason = "Not in this backup: " + orStr(p.Error, p.Status)
		case k == KindManager:
			h.Reason = "EasyManager's own database is not restored onto the running EasyManager (see the guide: restoring onto a fresh EasyManager)."
			h.Order = 0
		case perr != nil:
			h.Reason = "The cluster cannot be read now: " + perr.Error()
		default:
			cur := currentVersion(plan, k)
			h.Current = cur
			ok, note := CheckVersion(p.ProductVersion, cur)
			h.VersionNote = note
			h.Restorable = ok
			if !ok {
				h.Reason = note
			}
			if !pairPresent(plan, k) {
				h.Restorable, h.Reason = false, productOf(k)+" is not part of this cluster now."
			}
		}
		out = append(out, h)
	}
	return out
}

func pairKind(kind string) string {
	if kind == KindEpdgA || kind == KindEpdgB {
		return "epdg"
	}
	if IsAgwPart(kind) {
		return "agw"
	}
	return kind
}

func pairPresent(plan Plan, kind string) bool {
	for _, p := range plan.Pairs {
		if p.Kind == pairKind(kind) {
			return len(p.Nodes) > 0
		}
	}
	return false
}

// currentVersion is the version running on the node a part would be restored onto.
func currentVersion(plan Plan, kind string) string {
	for _, p := range plan.Pairs {
		if p.Kind != pairKind(kind) {
			continue
		}
		want := p.Active
		if kind == KindEpdgA || kind == KindAgwA {
			want = "a"
		} else if kind == KindEpdgB || kind == KindAgwB {
			want = "b"
		}
		for _, n := range p.Nodes {
			if n.Letter == want {
				return n.Version
			}
		}
		if len(p.Nodes) > 0 {
			return p.Nodes[0].Version
		}
	}
	return ""
}

// RestoreRequest is a restore of chosen parts onto the current cluster.
type RestoreRequest struct {
	ID        string
	Secret    string
	Kinds     []string
	CreatedBy string
	UserID    uint64
}

// Restore restores the chosen parts of a stored backup onto the current cluster as a job, in the safe order. It stops at
// the first part that fails, so a later product is never restored on top of a half-restored one.
func (s *Service) Restore(ctx context.Context, r RestoreRequest) (uint64, error) {
	e, err := s.Get(r.ID)
	if err != nil {
		return 0, err
	}
	if len(r.Kinds) == 0 {
		return 0, inputf("choose at least one part to restore")
	}
	// A wrong passphrase is refused now, before anything is touched.
	f, err := os.Open(s.path(r.ID))
	if err != nil {
		return 0, ErrNotFound
	}
	rd, err := Open(f, r.Secret)
	f.Close()
	if err != nil {
		s.d.Audit(ctx, "backup.restore", r.ID, "failure", err.Error(), nil)
		return 0, err
	}
	man := rd.Manifest()
	want := map[string]bool{}
	for _, k := range r.Kinds {
		p := man.Part(k)
		switch {
		case k == KindManager:
			return 0, inputf("EasyManager's own database is not restored onto the running EasyManager")
		case p == nil:
			return 0, inputf("the backup has no part %q", k)
		case p.Status != PartOK:
			return 0, inputf("the part %q is not in this backup: %s", k, orStr(p.Error, p.Status))
		}
		want[k] = true
	}
	plan, err := s.d.Plan(ctx)
	if err != nil {
		return 0, fmt.Errorf("reading the cluster: %w", err)
	}
	for _, k := range r.Kinds {
		if !pairPresent(plan, k) {
			return 0, inputf("%s is not part of this cluster now", productOf(k))
		}
		if ok, note := CheckVersion(man.Part(k).ProductVersion, currentVersion(plan, k)); !ok {
			return 0, inputf("%s: %s", productOf(k), note)
		}
	}
	if err := s.acquire(); err != nil {
		return 0, err
	}
	stage, err := os.MkdirTemp(s.d.Dir, ".stage-")
	if err != nil {
		s.release()
		return 0, err
	}
	var once sync.Once
	cleanup := func() { once.Do(func() { os.RemoveAll(stage); s.release() }) }
	paths := map[string]string{}
	var kinds []string
	for _, k := range RestoreOrder(plan) {
		if want[k] {
			kinds = append(kinds, k)
		}
	}
	steps := []jobs.Step{{
		Name: "Open the backup and check every part",
		Do: func(sc *jobs.StepContext) error {
			sc.Log.Secret("backup-passphrase", r.Secret)
			for _, k := range kinds {
				if p := man.Part(k); p != nil {
					sc.Log.Secret("part-passphrase-"+k, p.Passphrase)
				}
			}
			f, err := os.Open(s.path(r.ID))
			if err != nil {
				cleanup()
				return err
			}
			defer f.Close()
			_, p, err := Extract(f, r.Secret, kinds, stage)
			if err != nil {
				cleanup()
				return err
			}
			paths = p
			sc.Detail(fmt.Sprintf("%d part(s) verified", len(p)))
			return nil
		},
		Undo: func(*jobs.StepContext) error { cleanup(); return nil },
	}}
	for i, k := range kinds {
		last := i == len(kinds)-1
		steps = append(steps, jobs.Step{Name: "Restore " + restoreTitle(k), Do: func(sc *jobs.StepContext) error {
			if last {
				defer cleanup()
			}
			return s.restorePart(sc, k, man.Part(k), paths[k], r)
		}})
	}
	jobID, err := s.d.Jobs.Start(ctx, jobs.Spec{
		Kind: "backup.restore", Title: "Restore from cluster backup", CreatedBy: r.UserID, Trigger: "Backups",
		Input: map[string]any{"id": r.ID, "cluster": e.Cluster, "parts": kinds},
		Steps: steps,
	})
	if err != nil {
		cleanup()
		return 0, err
	}
	s.d.Audit(ctx, "backup.restore", r.ID, "started", "", map[string]any{"parts": kinds, "job_id": jobID})
	return jobID, nil
}

func restoreTitle(kind string) string {
	switch kind {
	case KindDNS:
		return "EasyDNS"
	case KindCore:
		return "the packet core (EasyOpen5GS)"
	case KindIMS:
		return "EasyIMS"
	case KindEpdgA:
		return "the ePDG, node A"
	case KindAgwA:
		return "the Wi-Fi gateway, node A"
	case KindAgwB:
		return "the Wi-Fi gateway, node B"
	}
	return "the ePDG, node B"
}

func (s *Service) restorePart(sc *jobs.StepContext, kind string, p *Part, path string, r RestoreRequest) error {
	fail := func(err error) error {
		s.d.Audit(sc, "backup.restore.part", r.ID, "failure", scrub(err.Error(), r.Secret, p.Passphrase), map[string]any{"part": kind})
		return fmt.Errorf("%s: %w", scrub(err.Error(), r.Secret, p.Passphrase), errStopped)
	}
	c, tgt, err := s.d.Resolver.Resolve(sc, kind)
	if err != nil {
		return fail(err)
	}
	if ok, note := CheckVersion(p.ProductVersion, tgt.Version); !ok {
		return fail(fmt.Errorf("%s", note))
	}
	if IsNodePart(kind) {
		err = restoreEpdg(sc, c, tgt, filepath.Clean(path), p.Passphrase, s.d.Poller, sc.Detail)
	} else {
		var rep *RestoreReport
		rep, err = restoreFull(sc, c, tgt, filepath.Clean(path), p.Passphrase, s.d.Poller, sc.Detail)
		if rep != nil && len(rep.Warnings) > 0 {
			sc.Detail("Product warnings: " + strings.Join(rep.Warnings, "; "))
		}
	}
	if err != nil {
		return fail(err)
	}
	s.d.Audit(sc, "backup.restore.part", r.ID, "success", "", map[string]any{"part": kind, "node": tgt.Node})
	sc.Detail("Restored on " + tgt.Hostname)
	return nil
}

var errStopped = fmt.Errorf("the restore stopped here; later parts were not restored")
