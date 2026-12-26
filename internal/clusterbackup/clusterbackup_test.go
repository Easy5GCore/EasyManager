package clusterbackup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

const pass = "correct horse battery staple"

func openFile(t *testing.T, e *env, id string) []byte {
	t.Helper()
	b, err := os.ReadFile(e.svc.path(id))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBackupAllPartsManifestAndChecksums(t *testing.T) {
	e := newEnv(t)
	run := e.backup(pass)
	list, _ := e.svc.List()
	if len(list) != 1 {
		t.Fatalf("list = %d", len(list))
	}
	en := list[0]
	if en.Status != "complete" || !strings.HasPrefix(en.ID, "easycore-TEST-00101-20261226T010000Z") || !strings.HasSuffix(en.File, ".easycore-backup") {
		t.Fatalf("entry %+v", en)
	}
	if len(run.Spec.Steps) != 7 {
		t.Fatalf("steps = %d (one per part and the file)", len(run.Spec.Steps))
	}
	raw := openFile(t, e, en.ID)
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != en.SHA256 {
		t.Fatal("entry sha256 is not the file's")
	}
	if st, _ := os.Stat(e.svc.path(en.ID)); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	m, parts, err := Extract(bytes.NewReader(raw), pass, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if m.FormatVersion != FormatVersion || m.Cluster != "TEST-00101" || m.ManagerVersion != "v0.5.0" || m.Partial {
		t.Fatalf("manifest %+v", m)
	}
	if len(m.Parts) != 6 || len(parts) != 6 {
		t.Fatalf("parts %d/%d", len(m.Parts), len(parts))
	}
	for _, p := range m.Parts {
		if p.Status != PartOK || p.File != PartFile(p.Kind) || p.Passphrase == "" {
			t.Fatalf("part %+v", p)
		}
		b, _ := os.ReadFile(parts[p.Kind])
		s := sha256.Sum256(b)
		if hex.EncodeToString(s[:]) != p.SHA256 || int64(len(b)) != p.Size {
			t.Fatalf("part %s checksum/size", p.Kind)
		}
	}
	core := m.Part(KindCore)
	if core.ProductFormat != 3 || core.Hostname != "CORE-A" || core.Node != "a" {
		t.Fatalf("core part %+v", core)
	}
	if b, _ := os.ReadFile(parts[KindCore]); !strings.HasSuffix(string(b), core.Passphrase) {
		t.Fatal("the product backup was not made with the part's own passphrase")
	}
	// the product's own stored copy is removed once downloaded
	if len(e.full[KindCore].deleted) != 1 {
		t.Fatalf("product copy deleted: %v", e.full[KindCore].deleted)
	}
	// per-part passphrases are random and distinct, and not the outer one
	seen := map[string]bool{pass: true}
	for _, p := range m.Parts {
		if seen[p.Passphrase] {
			t.Fatal("a part passphrase repeats")
		}
		seen[p.Passphrase] = true
	}
	if m.Plan.Name != "TEST-00101" || len(m.Plan.Pairs) != 4 {
		t.Fatalf("plan %+v", m.Plan)
	}
}

func TestInspectWrongPassphraseRefused(t *testing.T) {
	e := newEnv(t)
	e.backup(pass)
	list, _ := e.svc.List()
	if _, err := e.svc.InspectStored(context.Background(), list[0].ID, "not the passphrase at all"); !errors.Is(err, ErrWrongSecret) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.svc.InspectStored(context.Background(), list[0].ID, ""); !errors.Is(err, ErrWrongSecret) {
		t.Fatalf("empty: %v", err)
	}
	in, err := e.svc.InspectStored(context.Background(), list[0].ID, pass)
	if err != nil || !in.Verified {
		t.Fatal(err)
	}
	for _, p := range in.Manifest.Parts {
		if p.Passphrase != "" {
			t.Fatal("inspect serves a part passphrase")
		}
	}
	if len(in.Hints) != 6 || in.Hints[0].Kind != KindDNS || in.Hints[1].Kind != KindCore {
		t.Fatalf("hints %+v", in.Hints)
	}
	var core Hint
	for _, h := range in.Hints {
		if h.Kind == KindCore {
			core = h
		}
	}
	if !core.Restorable || !strings.Contains(core.Warning, "affects service") {
		t.Fatalf("core hint %+v", core)
	}
}

func TestDamagedFileFailsChecksum(t *testing.T) {
	e := newEnv(t)
	e.backup(pass)
	list, _ := e.svc.List()
	// build a file whose manifest does not match its part
	dir := t.TempDir()
	part := filepath.Join(dir, "p")
	_ = os.WriteFile(part, []byte("data"), 0o600)
	var buf bytes.Buffer
	m := Manifest{CreatedAt: time.Now(), Parts: []Part{{Kind: KindDNS, Status: PartOK}}}
	if _, err := Write(&buf, Sealer{Passphrase: pass}, m, []StagedPart{{Part: m.Parts[0], Path: part}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(bytes.NewReader(buf.Bytes()), pass); err != nil {
		t.Fatal(err)
	}
	b := openFile(t, e, list[0].ID)
	b[len(b)/2] ^= 0xff
	if _, err := Verify(bytes.NewReader(b), pass); err == nil {
		t.Fatal("a damaged file verified")
	}
}

func TestPartialBackupWhenProductMissing(t *testing.T) {
	e := newEnv(t)
	e.res.skip[KindIMS] = "EasyManager does not own EasyIMS yet"
	e.res.fail[KindDNS] = errors.New("connection refused with " + pass)
	run := e.backup(pass)
	list, _ := e.svc.List()
	if list[0].Status != "partial" {
		t.Fatalf("status %s", list[0].Status)
	}
	ims, dns := findPart(list[0].Parts, KindIMS), findPart(list[0].Parts, KindDNS)
	if ims.Status != PartSkipped || ims.File != "" || !strings.Contains(ims.Error, "does not own") {
		t.Fatalf("ims %+v", ims)
	}
	if dns.Status != PartFailed || strings.Contains(dns.Error, pass) {
		t.Fatalf("dns %+v", dns)
	}
	if got := run.Details[stepTitle(KindIMS)]; len(got) == 0 || !strings.HasPrefix(got[0], "Not included: ") {
		t.Fatalf("details %v", got)
	}
	// the steps say so too: failed (red) for a failure, skipped (neutral) for a part not included; the job itself did
	// not fail (backup() checks), and the parts that worked ended without a soft state
	if got := run.Status[stepTitle(KindDNS)]; got != jobs.StepFailed {
		t.Errorf("the failed part's step is %q, want failed", got)
	}
	if got := run.Status[stepTitle(KindIMS)]; got != jobs.StepSkipped {
		t.Errorf("the skipped part's step is %q, want skipped", got)
	}
	if got := run.Status[stepTitle(KindCore)]; got != "" {
		t.Errorf("a part that worked has no soft state: %q", got)
	}
	m, _, err := Extract(bytes.NewReader(openFile(t, e, list[0].ID)), pass, nil, t.TempDir())
	if err != nil || !m.Partial || len(m.Parts) != 6 {
		t.Fatalf("manifest %v %+v", err, m)
	}
	// a partial backup still restores the parts it has
	if _, err := e.svc.Restore(context.Background(), RestoreRequest{ID: list[0].ID, Secret: pass, Kinds: []string{KindIMS}}); err == nil {
		t.Fatal("restored a part that is not in the file")
	}
}

func findPart(ps []Part, kind string) Part {
	for _, p := range ps {
		if p.Kind == kind {
			return p
		}
	}
	return Part{}
}

func TestRestoreOrderAndConfirmedHostnames(t *testing.T) {
	e := newEnv(t)
	e.backup(pass)
	list, _ := e.svc.List()
	id := list[0].ID
	if _, err := e.svc.Restore(context.Background(), RestoreRequest{ID: id, Secret: "wrong wrong wrong", Kinds: []string{KindCore}}); !errors.Is(err, ErrWrongSecret) {
		t.Fatalf("wrong secret: %v", err)
	}
	if len(e.runs.Runs) != 1 || e.svc.Busy() {
		t.Fatal("a refused restore started a job or left the service busy")
	}
	if _, err := e.svc.Restore(context.Background(), RestoreRequest{ID: id, Secret: pass, Kinds: []string{KindManager}}); err == nil {
		t.Fatal("EasyManager's own database was restorable")
	}
	_, err := e.svc.Restore(context.Background(), RestoreRequest{ID: id, Secret: pass, Kinds: []string{KindEpdgA, KindEpdgB, KindIMS, KindCore, KindDNS}})
	if err != nil {
		t.Fatal(err)
	}
	r := e.runs.Runs[1]
	if r.Err != nil {
		t.Fatalf("restore failed at %q: %v", r.Failed, r.Err)
	}
	// DNS, core, IMS, ePDG standby (b) then active (a)
	want := []string{KindDNS, KindCore, KindIMS, KindEpdgB, KindEpdgA}
	if strings.Join(e.rec.order, ",") != strings.Join(want, ",") {
		t.Fatalf("order %v want %v", e.rec.order, want)
	}
	m, _, _ := Extract(bytes.NewReader(openFile(t, e, id)), pass, []string{KindCore}, t.TempDir())
	if e.rec.passes[KindCore] != m.Part(KindCore).Passphrase {
		t.Fatal("the product was restored with another passphrase than the part's")
	}
	if e.svc.Busy() {
		t.Fatal("still busy after the restore")
	}
	if ents, _ := os.ReadDir(e.svc.d.Dir); func() bool {
		for _, x := range ents {
			if strings.HasPrefix(x.Name(), ".stage-") {
				return true
			}
		}
		return false
	}() {
		t.Fatal("staging directory left behind")
	}
}

func TestRestoreOrderEpdgActiveB(t *testing.T) {
	if got := RestoreOrder(testPlan("b")); strings.Join(got, ",") != "dns,core,ims,epdg-a,epdg-b" {
		t.Fatalf("%v", got)
	}
	if got := RestoreOrder(testPlan("a")); strings.Join(got, ",") != "dns,core,ims,epdg-b,epdg-a" {
		t.Fatalf("%v", got)
	}
}

func TestRestoreStopsAtFirstFailure(t *testing.T) {
	e := newEnv(t)
	e.backup(pass)
	list, _ := e.svc.List()
	e.res.targets[KindCore] = Target{Product: "EasyOpen5GS", Node: "a", Hostname: "WRONG-NAME", Version: "v1.4.0"} // the product refuses the typed host name
	if _, err := e.svc.Restore(context.Background(), RestoreRequest{ID: list[0].ID, Secret: pass, Kinds: []string{KindDNS, KindCore, KindIMS}}); err != nil {
		t.Fatal(err)
	}
	r := e.runs.Runs[1]
	if r.Err == nil || !strings.Contains(r.Failed, "packet core") {
		t.Fatalf("failed %q err %v", r.Failed, r.Err)
	}
	if strings.Join(e.rec.order, ",") != "dns" {
		t.Fatalf("IMS was restored after the core failed: %v", e.rec.order)
	}
	if e.svc.Busy() {
		t.Fatal("busy after a failed restore")
	}
}

func TestVersionCheck(t *testing.T) {
	cases := []struct {
		b, c string
		ok   bool
	}{
		{"v1.4.0", "v1.4.0", true}, {"v1.3.9", "v1.4.0", true}, {"v1.5.0", "v1.4.0", false}, {"v2.0.0", "v1.9.9", false},
		{"v1.4.1", "v1.4.0", false}, {"dev", "v1.4.0", true}, {"", "v1.4.0", true}, {"v1.4.0-12-gabc", "v1.4.0", true}, {"0.9.0", "v0.10.0", true},
	}
	for _, c := range cases {
		if ok, note := CheckVersion(c.b, c.c); ok != c.ok || note == "" {
			t.Errorf("CheckVersion(%q,%q) = %v %q", c.b, c.c, ok, note)
		}
	}
	e := newEnv(t)
	e.backup(pass)
	list, _ := e.svc.List()
	e.plan.Pairs[0].Nodes[0].Version = "v1.2.0" // the running core is older than the backup's
	if _, err := e.svc.Restore(context.Background(), RestoreRequest{ID: list[0].ID, Secret: pass, Kinds: []string{KindCore}}); err == nil || !strings.Contains(err.Error(), "upgrade first") {
		t.Fatalf("err = %v", err)
	}
	in, _ := e.svc.InspectStored(context.Background(), list[0].ID, pass)
	for _, h := range in.Hints {
		if h.Kind == KindCore && h.Restorable {
			t.Fatal("hint says a newer backup is restorable onto an older core")
		}
	}
}

func TestSecretsNeverInManifestSidecarAuditOrDetails(t *testing.T) {
	e := newEnv(t)
	run := e.backup(pass)
	list, _ := e.svc.List()
	id := list[0].ID
	m, _, _ := Extract(bytes.NewReader(openFile(t, e, id)), pass, nil, t.TempDir())
	secrets := []string{pass}
	for _, p := range m.Parts {
		secrets = append(secrets, p.Passphrase)
	}
	check := func(what string, b []byte) {
		for _, s := range secrets {
			if s != "" && bytes.Contains(b, []byte(s)) {
				t.Errorf("%s holds a secret", what)
			}
		}
	}
	meta, _ := os.ReadFile(e.svc.meta(id))
	check("the index entry", meta)
	check("the encrypted file (in the clear)", openFile(t, e, id))
	check("the audit", []byte(strings.Join(e.audit, "\n")))
	var det []string
	for _, d := range run.Details {
		det = append(det, d...)
	}
	check("the job details", []byte(strings.Join(det, "\n")))
	in, _ := e.svc.InspectStored(context.Background(), id, pass)
	b, _ := jsonBytes(in)
	check("the inspection", b)
	check("the list", mustJSON(list))
	if run.Spec.Input == nil {
		t.Fatal("no input")
	}
	check("the job input", mustJSON(run.Spec.Input))
}

func TestPassphraseRules(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.Create(context.Background(), Request{Passphrase: "short"}); err == nil {
		t.Fatal("a short passphrase was accepted")
	}
	if _, err := e.svc.Create(context.Background(), Request{Recipient: "not-a-key"}); err == nil {
		t.Fatal("a bad recipient was accepted")
	}
	if len(e.runs.Runs) != 0 || e.svc.Busy() {
		t.Fatal("a refused request started something")
	}
}

func TestAgeRecipientBackupOpensWithPrivateKey(t *testing.T) {
	e := newEnv(t)
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Create(context.Background(), Request{Recipient: id.Recipient().String(), Trigger: "scheduled"}); err != nil {
		t.Fatal(err)
	}
	list, _ := e.svc.List()
	if list[0].Encryption != "age-key" || list[0].Trigger != "scheduled" {
		t.Fatalf("%+v", list[0])
	}
	in, err := e.svc.InspectStored(context.Background(), list[0].ID, "# created\n"+id.String()+"\n")
	if err != nil || !in.Verified {
		t.Fatal(err)
	}
	if _, err := e.svc.InspectStored(context.Background(), list[0].ID, pass); err == nil {
		t.Fatal("a passphrase opened an age-key backup")
	}
}

func TestDeleteAndIDValidation(t *testing.T) {
	e := newEnv(t)
	e.backup(pass)
	list, _ := e.svc.List()
	for _, bad := range []string{"../etc/passwd", "a/b", "", ".hidden", "x..y"} {
		if _, err := e.svc.Get(bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) = %v", bad, err)
		}
	}
	if err := e.svc.Delete(list[0].ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := e.svc.List(); len(l) != 0 {
		t.Fatal("not deleted")
	}
	if err := e.svc.Delete(list[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
}

func TestBusyRefusesSecondBackup(t *testing.T) {
	e := newEnv(t)
	if err := e.svc.acquire(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Create(context.Background(), Request{Passphrase: pass}); !errors.Is(err, ErrBusy) {
		t.Fatalf("%v", err)
	}
	e.svc.release()
}

func jsonBytes(v any) ([]byte, error) { return mustJSON(v), nil }

var _ = io.EOF
