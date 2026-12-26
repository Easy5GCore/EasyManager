package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/clusterbackup"
	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

type skipAll struct{}

func (skipAll) Resolve(context.Context, string) (clusterbackup.Client, clusterbackup.Target, error) {
	return nil, clusterbackup.Target{}, clusterbackup.Skip("not part of this test")
}

type inlineJobs struct{ n uint64 }

func (j *inlineJobs) Start(ctx context.Context, spec jobs.Spec) (uint64, error) {
	j.n++
	for _, st := range spec.Steps {
		sc := &jobs.StepContext{Context: ctx, JobID: j.n, Values: map[string]any{}, Detail: func(string) {}}
		if err := st.Do(sc); err != nil {
			var soft *jobs.SoftError
			if errors.As(err, &soft) {
				continue
			}
			return j.n, err
		}
	}
	return j.n, nil
}

func backupServer(t *testing.T) (http.Handler, *[]audit.Entry) {
	t.Helper()
	clusterbackup.WorkFactor = 10
	svc, err := clusterbackup.New(clusterbackup.Deps{Dir: t.TempDir() + "/b", Resolver: skipAll{}, Jobs: &inlineJobs{}, Version: "v0.0.0-test",
		Now:    func() time.Time { return time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC) },
		Plan:   func(context.Context) (clusterbackup.Plan, error) { return clusterbackup.Plan{Name: "TEST-00101"}, nil },
		DumpDB: func(_ context.Context, w io.Writer) error { _, err := io.WriteString(w, "-- dump"); return err }})
	if err != nil {
		t.Fatal(err)
	}
	var entries []audit.Entry
	s := NewServer(Deps{Config: appconfig.Defaults(), Backups: svc, Log: slog.New(slog.DiscardHandler)})
	s.onAudit = func(e audit.Entry) { entries = append(entries, e) }
	svc.SetAudit(s.BackupAudit())
	return s.Handler(), &entries
}

func TestBackupEndpointsPermissionsAndFlow(t *testing.T) {
	h, entries := backupServer(t)
	admin := []auth.Permission{auth.PermBackupFull, auth.PermJobsRead}
	if rec := as(h, nil, "GET", "/api/v1/backups", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous %d", rec.Code)
	}
	if rec := as(h, []auth.Permission{auth.PermClusterRead, auth.PermClusterControl}, "GET", "/api/v1/backups", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("operator %d", rec.Code)
	}
	if rec := as(h, admin, "POST", "/api/v1/backups", map[string]string{"passphrase": "short"}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("short passphrase %d %s", rec.Code, rec.Body)
	}
	const pass = "a long enough passphrase"
	rec := as(h, admin, "POST", "/api/v1/backups", map[string]string{"passphrase": pass})
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"job_id":1`) {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	var list []clusterbackup.Entry
	rec = as(h, admin, "GET", "/api/v1/backups", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Status != "partial" {
		t.Fatalf("list %d %s", rec.Code, rec.Body)
	}
	id := list[0].ID
	if strings.Contains(rec.Body.String(), "passphrase") && strings.Contains(rec.Body.String(), `"passphrase":"`) {
		t.Fatal("the list serves a passphrase")
	}
	// download
	rec = as(h, admin, "GET", "/api/v1/backups/"+id+"/download", nil)
	if rec.Code != 200 || rec.Header().Get("X-Backup-SHA256") != list[0].SHA256 || int64(rec.Body.Len()) != list[0].Size {
		t.Fatalf("download %d", rec.Code)
	}
	file := rec.Body.Bytes()
	// inspect: wrong passphrase refused, right one answers
	if rec := as(h, admin, "POST", "/api/v1/backups/inspect", map[string]string{"id": id, "passphrase": "wrong one"}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong %d %s", rec.Code, rec.Body)
	}
	rec = as(h, admin, "POST", "/api/v1/backups/inspect", map[string]string{"id": id, "passphrase": pass})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"verified":true`) || strings.Contains(rec.Body.String(), `"passphrase":"`) {
		t.Fatalf("inspect %d %s", rec.Code, rec.Body)
	}
	// restore needs the confirmation word
	body := map[string]any{"passphrase": pass, "parts": []string{"core"}, "confirm": "restore"}
	if rec := as(h, admin, "POST", "/api/v1/backups/"+id+"/restore", body); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("confirm %d %s", rec.Code, rec.Body)
	}
	body["confirm"] = "RESTORE"
	if rec := as(h, admin, "POST", "/api/v1/backups/"+id+"/restore", body); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "not in this backup") {
		t.Fatalf("a part that is not in the file: %d %s", rec.Code, rec.Body)
	}
	// schedule
	rec = as(h, admin, "GET", "/api/v1/backups/schedule", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"keep":7`) {
		t.Fatalf("schedule %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, admin, "PUT", "/api/v1/backups/schedule", map[string]any{"enabled": true, "frequency": "daily", "time": "02:30", "weekday": 0, "keep": 3, "recipient": ""}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("schedule without a key %d %s", rec.Code, rec.Body)
	}
	// delete
	if rec := as(h, admin, "DELETE", "/api/v1/backups/"+id, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete %d", rec.Code)
	}
	if rec := as(h, admin, "GET", "/api/v1/backups/"+id+"/download", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("after delete %d", rec.Code)
	}
	// upload (larger than huma's default 1 MiB body limit), inspect the upload and import it
	rec = upload(h, admin, bytes.Repeat([]byte("x"), 3<<20))
	if rec.Code != http.StatusCreated {
		t.Fatalf("big upload %d %s", rec.Code, rec.Body)
	}
	rec = upload(h, admin, file)
	var up struct{ Upload string }
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &up) != nil || up.Upload == "" {
		t.Fatalf("upload %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, admin, "POST", "/api/v1/backups/inspect", map[string]string{"upload": up.Upload, "passphrase": pass}); rec.Code != 200 {
		t.Fatalf("inspect upload %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, admin, "POST", "/api/v1/backups/import", map[string]string{"upload": up.Upload, "passphrase": pass}); rec.Code != http.StatusCreated {
		t.Fatalf("import %d %s", rec.Code, rec.Body)
	}
	// every action is audited, and no entry holds the passphrase
	seen := map[string]bool{}
	for _, e := range *entries {
		seen[e.Action] = true
		if b, _ := json.Marshal(e); strings.Contains(string(b), pass) {
			t.Fatalf("audit entry %s holds the passphrase", e.Action)
		}
	}
	for _, a := range []string{"backup.create", "backup.download", "backup.inspect", "backup.delete", "backup.upload", "backup.import"} {
		if !seen[a] {
			t.Errorf("no audit entry %s (%v)", a, seen)
		}
	}
}

func upload(h http.Handler, perms []auth.Permission, b []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/v1/backups/upload", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/octet-stream")
	p := &auth.Principal{Username: "alice", Via: "token", Permissions: map[auth.Permission]bool{}}
	for _, x := range perms {
		p.Permissions[x] = true
	}
	req = req.WithContext(context.WithValue(req.Context(), principalKey, p))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestBackupsUnavailableWithoutService(t *testing.T) {
	s := NewServer(Deps{Config: appconfig.Defaults(), Log: slog.New(slog.DiscardHandler)})
	if rec := as(s.Handler(), []auth.Permission{auth.PermBackupFull}, "GET", "/api/v1/backups", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d", rec.Code)
	}
}
