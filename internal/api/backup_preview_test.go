package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/clusterbackup"
)

// coreOnly resolves the core to a fake product and skips the rest.
type coreOnly struct{ c clusterbackup.Client }

func (r coreOnly) Resolve(_ context.Context, kind string) (clusterbackup.Client, clusterbackup.Target, error) {
	if kind == clusterbackup.KindCore {
		return r.c, clusterbackup.Target{Product: "EasyOpen5GS", Node: "a", Hostname: "CORE-A", Version: "v1.4.0"}, nil
	}
	return nil, clusterbackup.Target{}, clusterbackup.Skip("not part of this test")
}

func fakeCore(t *testing.T) (*httptest.Server, *[]string, *[]string) {
	var mu sync.Mutex
	var paths, dropped []string
	mux := http.NewServeMux()
	out := func(w http.ResponseWriter, c int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(c)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /api/v1/backups/full", func(w http.ResponseWriter, r *http.Request) { out(w, 202, map[string]any{"job_id": 7}) })
	mux.HandleFunc("GET /api/v1/jobs/7", func(w http.ResponseWriter, r *http.Request) {
		out(w, 200, map[string]any{"status": "succeeded", "result": map[string]any{"name": "f.age"}})
	})
	mux.HandleFunc("GET /api/v1/backups/full/f.age/download", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "PRODUCT") })
	mux.HandleFunc("DELETE /api/v1/backups/full/f.age", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("POST /api/v1/backups/full/inspect", func(w http.ResponseWriter, r *http.Request) {
		out(w, 200, map[string]any{"stage": "st1", "version": "v1.4.0", "manifest": map[string]any{"format_version": 3}})
	})
	mux.HandleFunc("POST /api/v1/backups/full/upload", func(w http.ResponseWriter, r *http.Request) { out(w, 200, map[string]any{"id": "u1"}) })
	mux.HandleFunc("DELETE /api/v1/backups/full/inspect/{stage}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		dropped = append(dropped, r.PathValue("stage"))
		mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /api/v1/backups/full/inspect/{stage}/items", func(w http.ResponseWriter, r *http.Request) {
		out(w, 200, map[string]any{"items": []map[string]any{{"id": "f:/etc/open5gs/amf.yaml", "group": "files", "kind": "file", "name": "/etc/open5gs/amf.yaml", "status": "changed", "diffable": true, "summary": "1 line differs"}}})
	})
	mux.HandleFunc("GET /api/v1/backups/full/inspect/{stage}/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.EscapedPath())
		mu.Unlock()
		out(w, 200, map[string]any{"id": r.PathValue("id"), "name": "amf.yaml", "language": "yaml", "current": "a: 1\n", "backup": "a: 2\n"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &paths, &dropped
}

func TestBackupPreviewEndpoints(t *testing.T) {
	clusterbackup.WorkFactor = 10
	srv, paths, dropped := fakeCore(t)
	svc, err := clusterbackup.New(clusterbackup.Deps{Dir: t.TempDir() + "/b", Resolver: coreOnly{&clusterbackup.HTTPClient{Base: srv.URL, Token: "t", HTTP: http.DefaultClient}}, Jobs: &inlineJobs{},
		Version: "v0.0.0-test", Poller: clusterbackup.Poller{Every: time.Millisecond},
		Now:    func() time.Time { return time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC) },
		Plan:   func(context.Context) (clusterbackup.Plan, error) { return clusterbackup.Plan{Name: "TEST-00101"}, nil },
		DumpDB: func(_ context.Context, w io.Writer) error { _, err := io.WriteString(w, "-- dump"); return err }})
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(Deps{Config: appconfig.Defaults(), Backups: svc, Log: slog.New(slog.DiscardHandler)})
	svc.SetAudit(s.BackupAudit())
	h := s.Handler()
	admin := []auth.Permission{auth.PermBackupFull}
	const pass = "a long enough passphrase"
	if rec := as(h, admin, "POST", "/api/v1/backups", map[string]string{"passphrase": pass}); rec.Code != http.StatusAccepted {
		t.Fatalf("backup %d %s", rec.Code, rec.Body)
	}
	list, _ := svc.List()
	// permissions
	if rec := as(h, []auth.Permission{auth.PermJobsRead}, "POST", "/api/v1/backups/preview", map[string]string{"id": list[0].ID, "passphrase": pass}); rec.Code != http.StatusForbidden {
		t.Fatalf("no permission %d", rec.Code)
	}
	if rec := as(h, admin, "POST", "/api/v1/backups/preview", map[string]string{"id": list[0].ID, "passphrase": "wrong"}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong passphrase %d %s", rec.Code, rec.Body)
	}
	rec := as(h, admin, "POST", "/api/v1/backups/preview", map[string]any{"id": list[0].ID, "passphrase": pass, "parts": []string{"core"}})
	var st struct {
		Preview string `json:"preview"`
		JobID   int    `json:"job_id"`
	}
	if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &st) != nil || st.Preview == "" {
		t.Fatalf("start %d %s", rec.Code, rec.Body)
	}
	rec = as(h, admin, "GET", "/api/v1/backups/preview/"+st.Preview, nil)
	var res clusterbackup.PreviewResult
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &res) != nil || len(res.Parts) != 1 || res.Parts[0].Counts.Changed != 1 {
		t.Fatalf("get %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), `"passphrase"`) {
		t.Fatal("the preview serves a passphrase")
	}
	// the id with slashes goes through escaped, both ways
	rec = as(h, admin, "GET", "/api/v1/backups/preview/"+st.Preview+"/parts/core/items/f:%2Fetc%2Fopen5gs%2Famf.yaml", nil)
	var d clusterbackup.ItemDiff
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &d) != nil || d.Current != "a: 1\n" || d.ID != "f:/etc/open5gs/amf.yaml" {
		t.Fatalf("item %d %s", rec.Code, rec.Body)
	}
	if len(*paths) != 1 || !strings.HasSuffix((*paths)[0], "/items/f:%2Fetc%2Fopen5gs%2Famf.yaml") {
		t.Fatalf("product path %v", *paths)
	}
	if rec := as(h, admin, "GET", "/api/v1/backups/preview/"+st.Preview+"/parts/core/items/f:%2Fetc%2Fpasswd", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("an unlisted item %d", rec.Code)
	}
	if rec := as(h, admin, "DELETE", "/api/v1/backups/preview/"+st.Preview, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete %d", rec.Code)
	}
	if len(*dropped) == 0 || (*dropped)[len(*dropped)-1] != "st1" {
		t.Fatalf("stage not dropped: %v", *dropped)
	}
	if rec := as(h, admin, "GET", "/api/v1/backups/preview/"+st.Preview, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("after delete %d", rec.Code)
	}
}
