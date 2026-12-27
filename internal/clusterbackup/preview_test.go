package clusterbackup

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// dumpOf makes a dump in the format DumpSQL writes, with the given user's password hash and an alert channel's token.
func dumpOf(hash, tgToken string, extraUser bool) func(context.Context, io.Writer) error {
	return func(_ context.Context, w io.Writer) error {
		gz := gzip.NewWriter(w)
		fmt.Fprint(gz, "-- EasyManager database dump\nSET NAMES binary;\n")
		fmt.Fprint(gz, "\nDROP TABLE IF EXISTS `users`;\nCREATE TABLE `users` (\n  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,\n  `username` varchar(64) NOT NULL,\n  `display_name` varchar(128) NOT NULL DEFAULT '',\n  `password_hash` varchar(255) NOT NULL,\n  `totp_secret_enc` varbinary(512) DEFAULT NULL,\n  `totp_enabled` tinyint(1) NOT NULL DEFAULT 0,\n  `disabled` tinyint(1) NOT NULL DEFAULT 0,\n  `kind` varchar(16) NOT NULL DEFAULT 'user',\n  `description` varchar(255) NOT NULL DEFAULT '',\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB;\n")
		rows := []string{"('1','admin','Admin'," + sqlQuote([]byte(hash)) + ",NULL,'0','0','user','')", "('2','ci','','','NULL','0','0','service','it\\'s ci')"}
		if extraUser {
			rows = append(rows, "('3','bob','Bob','h','NULL','0','1','user','')")
		}
		fmt.Fprintf(gz, "INSERT INTO `users` VALUES %s;\n", strings.Join(rows, ","))
		fmt.Fprint(gz, "\nDROP TABLE IF EXISTS `roles`;\nCREATE TABLE `roles` (\n  `id` bigint(20) unsigned NOT NULL,\n  `name` varchar(64) NOT NULL,\n  `description` varchar(255) NOT NULL DEFAULT '',\n  `builtin` tinyint(1) NOT NULL DEFAULT 0,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB;\nINSERT INTO `roles` VALUES ('1','admin','','1');\n")
		fmt.Fprint(gz, "\nCREATE TABLE `user_roles` (\n  `user_id` bigint(20) unsigned NOT NULL,\n  `role_id` bigint(20) unsigned NOT NULL\n) ENGINE=InnoDB;\nINSERT INTO `user_roles` VALUES ('1','1');\n")
		fmt.Fprint(gz, "\nCREATE TABLE `app_settings` (\n  `name` varchar(128) NOT NULL,\n  `value` longtext NOT NULL,\n  `updated_at` datetime(6) NOT NULL\n) ENGINE=InnoDB;\n")
		ch := `[{"id":"c1","type":"telegram","name":"ops","bot_token":"` + tgToken + `","chat":"-100"}]`
		fmt.Fprintf(gz, "INSERT INTO `app_settings` VALUES ('alerts.channels',%s,'2026-12-26'),('alerts.state','{\"x\":1}','2026-12-26');\n", sqlQuote([]byte(ch)))
		fmt.Fprint(gz, "\nCREATE TABLE `job_events` (\n  `id` bigint(20) NOT NULL\n) ENGINE=InnoDB;\n")
		return gz.Close()
	}
}

func startPreview(t *testing.T, e *env, id string, parts ...string) (string, *syncRun) {
	t.Helper()
	st, err := e.svc.StartPreview(context.Background(), PreviewRequest{ID: id, Secret: pass, Parts: parts, UserID: 7})
	if err != nil {
		t.Fatal(err)
	}
	return st.Preview, e.runs.Runs[len(e.runs.Runs)-1]
}

func partOf(t *testing.T, r *PreviewResult, kind string) PreviewPart {
	t.Helper()
	for _, p := range r.Parts {
		if p.Kind == kind {
			return p
		}
	}
	t.Fatalf("no part %s in %+v", kind, r.Parts)
	return PreviewPart{}
}

func previewEnv(t *testing.T) (*env, string) {
	e := newEnv(t)
	e.svc.d.DumpDB = dumpOf("hash-one", "123:SECRETTOKEN", false)
	e.backup(pass)
	list, _ := e.svc.List()
	// The cluster now: the password changed, the channel token changed and a user was added.
	e.svc.d.DumpDB = dumpOf("hash-two", "123:OTHERTOKEN", true)
	for _, k := range []string{KindCore, KindIMS, KindDNS} {
		e.full[k].stagesDropped = nil
		e.full[k].items = []Item{
			{ID: "f:/etc/open5gs/amf.yaml", Group: "files", Kind: "file", Name: "/etc/open5gs/amf.yaml", Status: ItemChanged, Diffable: true, Summary: "12 lines differ"},
			{ID: "db:subscribers", Group: "database", Kind: "subscribers", Name: "Subscribers", Status: ItemUnchanged, Diffable: true},
		}
	}
	return e, list[0].ID
}

func TestPreviewAllParts(t *testing.T) {
	e, id := previewEnv(t)
	pid, run := startPreview(t, e, id)
	if run.Spec.Kind != "backup.preview" || run.Err != nil {
		t.Fatalf("job %+v err %v", run.Spec.Kind, run.Err)
	}
	// one step to open, one per part (6) and one to discard
	if len(run.Spec.Steps) != 8 {
		t.Fatalf("%d steps", len(run.Spec.Steps))
	}
	if len(e.rec.order) != 0 {
		t.Fatal("a preview restored something")
	}
	res, err := e.svc.Preview(pid)
	if err != nil || res.State != "done" {
		t.Fatalf("%v %+v", err, res)
	}
	core := partOf(t, res, KindCore)
	if core.Status != PreviewOK || core.Title != "EasyOpen5GS (Node A)" || core.Counts.Changed != 1 || core.Counts.Unchanged != 1 || core.Stage != "stage-core" {
		t.Fatalf("%+v", core)
	}
	if ep := partOf(t, res, KindEpdgB); ep.Status != PreviewOK || ep.Title != "EasyCore-ePDG (Node B)" || ep.Counts.Changed != 1 || ep.Stage != "estage-b" {
		t.Fatalf("%+v", ep)
	}
	if e.epdg["epdg-a"].pass == "" || e.epdg["epdg-a"].pass == pass {
		t.Fatalf("the ePDG node was given %q, want the part's own passphrase", e.epdg["epdg-a"].pass)
	}
	d, err := e.svc.PreviewItem(context.Background(), pid, KindCore, "f:/etc/open5gs/amf.yaml")
	if err != nil || d.Current != "a: 1\n" || d.Backup != "a: 2\n" {
		t.Fatalf("%v %+v", err, d)
	}
	if _, err := e.svc.PreviewItem(context.Background(), pid, KindCore, "f:/not/listed"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unlisted id was proxied: %v", err)
	}
	if ents, _ := os.ReadDir(e.svc.d.Dir); func() bool {
		for _, x := range ents {
			if strings.HasPrefix(x.Name(), ".stage-") {
				return true
			}
		}
		return false
	}() {
		t.Fatal("working copy left behind")
	}
	if !strings.Contains(strings.Join(e.audit, "\n"), "backup.preview "+id+" started") {
		t.Fatalf("not audited: %v", e.audit)
	}
}

func TestPreviewIDEscaped(t *testing.T) {
	e, id := previewEnv(t)
	pid, _ := startPreview(t, e, id, KindCore)
	if _, err := e.svc.PreviewItem(context.Background(), pid, KindCore, "f:/etc/open5gs/amf.yaml"); err != nil {
		t.Fatal(err)
	}
	p := e.full[KindCore].itemPaths
	if len(p) != 1 || !strings.HasSuffix(p[0], "/items/f:%2Fetc%2Fopen5gs%2Famf.yaml") {
		t.Fatalf("path %v", p)
	}
}

func TestPreviewFailingPartGoesOn(t *testing.T) {
	e, id := previewEnv(t)
	e.res.fail[KindCore] = errors.New("core unreachable")
	pid, run := startPreview(t, e, id)
	if run.Err != nil {
		t.Fatalf("job failed: %v", run.Err)
	}
	res, _ := e.svc.Preview(pid)
	if c := partOf(t, res, KindCore); c.Status != PreviewError || !strings.Contains(c.Error, "core unreachable") {
		t.Fatalf("%+v", c)
	}
	if run.Status["Compare the packet core (EasyOpen5GS)"] != "failed" {
		t.Fatalf("step states %v", run.Status)
	}
	if ims := partOf(t, res, KindIMS); ims.Status != PreviewOK {
		t.Fatalf("a later part was not done: %+v", ims)
	}
	if res.State != "done" {
		t.Fatal(res.State)
	}
}

func TestPreviewOlderProductWithoutItems(t *testing.T) {
	e, id := previewEnv(t)
	e.full[KindIMS].noItems = true
	e.epdg["epdg-a"].old = true
	pid, _ := startPreview(t, e, id)
	res, _ := e.svc.Preview(pid)
	ims := partOf(t, res, KindIMS)
	if ims.Status != PreviewUnsupported || !strings.Contains(ims.Notice, "Preview not supported by this version") || ims.Stage == "" {
		t.Fatalf("%+v", ims)
	}
	if a := partOf(t, res, KindEpdgA); a.Status != PreviewUnsupported {
		t.Fatalf("%+v", a)
	}
	if partOf(t, res, KindCore).Status != PreviewOK {
		t.Fatal("others should still work")
	}
	// the stage of the old product is dropped on delete
	if err := e.svc.DropPreview(context.Background(), pid); err != nil {
		t.Fatal(err)
	}
	if got := e.full[KindIMS].stagesDropped; len(got) != 1 || got[0] != "stage-ims" {
		t.Fatalf("dropped %v", got)
	}
}

func TestPreviewManagerPartMaskedAndNotLoaded(t *testing.T) {
	e, id := previewEnv(t)
	pid, _ := startPreview(t, e, id, KindManager)
	res, _ := e.svc.Preview(pid)
	em := partOf(t, res, KindManager)
	if em.Status != PreviewOK || em.Notice == "" {
		t.Fatalf("%+v", em)
	}
	byID := map[string]Item{}
	for _, it := range em.Items {
		byID[it.ID] = it
	}
	if byID["db:users"].Status != ItemChanged {
		t.Fatalf("users %+v", byID["db:users"])
	}
	if byID["db:setting:alerts.channels"].Status != ItemChanged {
		t.Fatalf("channels %+v", byID["db:setting:alerts.channels"])
	}
	if _, ok := byID["db:setting:alerts.state"]; ok {
		t.Fatal("runtime state was listed")
	}
	if byID["db:service-accounts"].Status != ItemUnchanged || byID["db:roles"].Status != ItemUnchanged {
		t.Fatalf("%+v", byID)
	}
	ctx := context.Background()
	u, err := e.svc.PreviewItem(ctx, pid, KindManager, "db:users")
	if err != nil {
		t.Fatal(err)
	}
	all := u.Current + u.Backup
	for _, leak := range []string{"hash-one", "hash-two"} {
		if strings.Contains(all, leak) {
			t.Fatalf("password hash leaked: %s", all)
		}
	}
	if !u.Masked || !strings.Contains(u.Backup, "admin | display name: Admin | roles: admin | enabled: yes") || !strings.Contains(u.Current, "bob") || strings.Contains(u.Backup, "bob") {
		t.Fatalf("%+v", u)
	}
	bs := regexpSecrets(u.Backup)
	cs := regexpSecrets(u.Current)
	if len(bs) == 0 || len(cs) == 0 || bs[0] == cs[0] {
		t.Fatalf("the changed hash should show as another fingerprint: %v %v", bs, cs)
	}
	ch, _ := e.svc.PreviewItem(ctx, pid, KindManager, "db:setting:alerts.channels")
	if strings.Contains(ch.Current+ch.Backup, "TOKEN") || ch.Language != "json" || !strings.Contains(ch.Backup, `"chat": "-100"`) {
		t.Fatalf("%+v", ch)
	}
	// service account description with an escaped quote parses
	sa, _ := e.svc.PreviewItem(ctx, pid, KindManager, "db:service-accounts")
	if !strings.Contains(sa.Backup, "it's ci") {
		t.Fatalf("%q", sa.Backup)
	}
}

func regexpSecrets(s string) []string {
	var out []string
	for {
		i := strings.Index(s, "«secret ")
		if i < 0 {
			return out
		}
		s = s[i:]
		j := strings.Index(s, "»")
		out = append(out, s[:j])
		s = s[j:]
	}
}

func TestMaskerKeyedAndPerPreview(t *testing.T) {
	a, b := masker{key: randomKey()}, masker{key: randomKey()}
	if a.mask("pw") != a.mask("p"+"w") || a.mask("pw") == b.mask("pw") || a.mask("") != "" {
		t.Fatal("mask is not stable per key and different across keys")
	}
	if !strings.HasPrefix(a.mask("pw"), "«secret ") || len(a.mask("pw")) != len("«secret »")+8 {
		t.Fatal(a.mask("pw"))
	}
}

func TestParseDumpEscapes(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("CREATE TABLE `t` (\n  `a` int,\n  `b` text\n) ENGINE=x;\nINSERT INTO `t` VALUES ('1','x\\ny\\\\z\\'q'),('2',NULL),(3,'it''s');\n")
	d, err := parseDump(&buf, map[string]bool{"t": true})
	if err != nil {
		t.Fatal(err)
	}
	r := d["t"].recs()
	if len(r) != 3 || r[0]["b"] != "x\ny\\z'q" || r[1]["b"] != "" || r[2]["a"] != "3" || r[2]["b"] != "it's" {
		t.Fatalf("%+v", r)
	}
}

func TestPreviewExpiryDropsStages(t *testing.T) {
	e, id := previewEnv(t)
	pid, _ := startPreview(t, e, id, KindCore, KindEpdgA)
	e.clock = e.clock.Add(PreviewTTL + time.Minute)
	if _, err := e.svc.Preview(pid); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired preview still there: %v", err)
	}
	if got := e.full[KindCore].stagesDropped; len(got) != 1 {
		t.Fatalf("core stage not dropped: %v", got)
	}
	if got := e.epdg["epdg-a"].dropped; len(got) != 1 || got[0] != "estage-a" {
		t.Fatalf("epdg stage not dropped: %v", got)
	}
}

func TestPreviewNewOneReplacesUsersOld(t *testing.T) {
	e, id := previewEnv(t)
	first, _ := startPreview(t, e, id, KindCore)
	second, _ := startPreview(t, e, id, KindCore)
	if _, err := e.svc.Preview(first); !errors.Is(err, ErrNotFound) {
		t.Fatal("the user's first preview was kept")
	}
	if _, err := e.svc.Preview(second); err != nil {
		t.Fatal(err)
	}
	if len(e.full[KindCore].stagesDropped) != 1 {
		t.Fatalf("%v", e.full[KindCore].stagesDropped)
	}
}

func TestPreviewRefusedDuringRestoreAndWrongPassphrase(t *testing.T) {
	e, id := previewEnv(t)
	if err := e.svc.acquire(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.StartPreview(context.Background(), PreviewRequest{ID: id, Secret: pass}); !errors.Is(err, ErrBusy) {
		t.Fatalf("preview during a restore: %v", err)
	}
	e.svc.release()
	n := len(e.runs.Runs)
	if _, err := e.svc.StartPreview(context.Background(), PreviewRequest{ID: id, Secret: "wrong wrong wrong"}); !errors.Is(err, ErrWrongSecret) {
		t.Fatalf("%v", err)
	}
	if len(e.runs.Runs) != n {
		t.Fatal("a refused preview started a job")
	}
	// a preview does not hold the service: a backup still runs
	startPreview(t, e, id, KindCore)
	if e.svc.Busy() {
		t.Fatal("a preview left the service busy")
	}
}

func TestPreviewUpload(t *testing.T) {
	e, id := previewEnv(t)
	b := openFile(t, e, id)
	up, _, err := e.svc.Upload(bytes.NewReader(b), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	st, err := e.svc.StartPreview(context.Background(), PreviewRequest{Upload: up, Secret: pass, Parts: []string{KindDNS}, UserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	res, _ := e.svc.Preview(st.Preview)
	if res.BackupID != "upload" || len(res.Parts) != 1 || res.Parts[0].Status != PreviewOK {
		t.Fatalf("%+v", res)
	}
	if _, err := e.svc.StartPreview(context.Background(), PreviewRequest{ID: id, Upload: up, Secret: pass}); err == nil {
		t.Fatal("both sources accepted")
	}
}
