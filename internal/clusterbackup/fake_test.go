package clusterbackup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

func init() { WorkFactor = 10 }

// recorder is the order products were restored in and what they were given.
type recorder struct {
	mu     sync.Mutex
	order  []string
	passes map[string]string
}

func (r *recorder) add(kind, pass string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.order = append(r.order, kind)
	if r.passes == nil {
		r.passes = map[string]string{}
	}
	r.passes[kind] = pass
}

// fakeFull is a core/IMS/DNS node's backup API.
type fakeFull struct {
	kind, hostname, version string
	rec                     *recorder
	mu                      sync.Mutex
	stored                  map[string][]byte
	pass                    map[string]string
	uploads                 map[string][]byte
	polls                   int
	deleted                 []string
	items                   []Item
	noItems                 bool
	stagesDropped           []string
	itemPaths               []string
	srv                     *httptest.Server
}

func newFakeFull(t *testing.T, kind, hostname, version string, rec *recorder) *fakeFull {
	f := &fakeFull{kind: kind, hostname: hostname, version: version, rec: rec, stored: map[string][]byte{}, pass: map[string]string{}, uploads: map[string][]byte{}}
	mux := http.NewServeMux()
	jsonOut := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /api/v1/backups/full", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Passphrase string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if len(in.Passphrase) < 12 {
			jsonOut(w, http.StatusUnprocessableEntity, map[string]string{"detail": "short passphrase"})
			return
		}
		name := "full-" + kind + ".age"
		data := []byte("PRODUCT-BACKUP:" + kind + ":" + in.Passphrase)
		f.mu.Lock()
		f.stored[name], f.pass[name] = data, in.Passphrase
		f.mu.Unlock()
		jsonOut(w, 202, map[string]any{"job_id": 7})
	})
	mux.HandleFunc("GET /api/v1/jobs/7", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.polls++
		n := f.polls
		f.mu.Unlock()
		name := "full-" + kind + ".age"
		if n < 2 {
			jsonOut(w, 200, map[string]any{"status": "running"})
			return
		}
		sum := sha256.Sum256(f.stored[name])
		jsonOut(w, 200, map[string]any{"status": "succeeded", "finished_at": time.Now(), "result": map[string]any{"name": name, "sha256": hex.EncodeToString(sum[:]), "size": len(f.stored[name])}})
	})
	mux.HandleFunc("GET /api/v1/backups/full/{name}/download", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		b, ok := f.stored[r.PathValue("name")]
		f.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	})
	mux.HandleFunc("DELETE /api/v1/backups/full/{name}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		delete(f.stored, r.PathValue("name"))
		f.deleted = append(f.deleted, r.PathValue("name"))
		f.mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/v1/backups/full/inspect", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Name, Upload, Passphrase string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		var data []byte
		if in.Name != "" {
			data = f.stored[in.Name]
		} else {
			data = f.uploads[in.Upload]
		}
		f.mu.Unlock()
		if !strings.HasSuffix(string(data), in.Passphrase) || in.Passphrase == "" {
			jsonOut(w, http.StatusUnprocessableEntity, map[string]string{"detail": "wrong passphrase"})
			return
		}
		jsonOut(w, 200, map[string]any{"stage": "stage-" + kind, "version": version, "manifest": map[string]any{"format_version": 3, "easyfake_version": version}})
	})
	mux.HandleFunc("DELETE /api/v1/backups/full/inspect/{stage}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.stagesDropped = append(f.stagesDropped, r.PathValue("stage"))
		f.mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /api/v1/backups/full/inspect/{stage}/items", func(w http.ResponseWriter, r *http.Request) {
		if f.noItems {
			http.NotFound(w, r)
			return
		}
		jsonOut(w, 200, map[string]any{"stage": r.PathValue("stage"), "items": f.items})
	})
	mux.HandleFunc("GET /api/v1/backups/full/inspect/{stage}/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.itemPaths = append(f.itemPaths, r.URL.EscapedPath())
		f.mu.Unlock()
		jsonOut(w, 200, ItemDiff{ID: r.PathValue("id"), Name: "n", Language: "yaml", Current: "a: 1\n", Backup: "a: 2\n"})
	})
	mux.HandleFunc("POST /api/v1/backups/full/upload", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.uploads["up-"+kind] = b
		f.mu.Unlock()
		jsonOut(w, 200, map[string]any{"id": "up-" + kind, "size": len(b)})
	})
	mux.HandleFunc("POST /api/v1/backups/full/restore", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Stage, Passphrase string
			ConfirmHostname   string `json:"confirm_hostname"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.ConfirmHostname != hostname {
			jsonOut(w, http.StatusUnprocessableEntity, map[string]string{"detail": "host name does not match"})
			return
		}
		rec.add(kind, in.Passphrase)
		jsonOut(w, 202, map[string]any{"id": "r1", "token": "tok-" + kind})
	})
	mux.HandleFunc("GET /api/v1/backups/restore/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Restore-Token") != "tok-"+kind {
			http.NotFound(w, r)
			return
		}
		f.mu.Lock()
		f.polls++
		n := f.polls
		f.mu.Unlock()
		st := "running"
		if n%2 == 0 {
			st = "done"
		}
		jsonOut(w, 200, map[string]any{"state": st, "warnings": []string{"restart pending"}})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// fakeEpdg is one ePDG node's management API.
type fakeEpdg struct {
	node    string
	rec     *recorder
	srv     *httptest.Server
	old     bool // an older kit: no inspect
	pass    string
	dropped []string
	mu      sync.Mutex
}

func newFakeEpdg(t *testing.T, node string, rec *recorder) *fakeEpdg {
	f := &fakeEpdg{node: node, rec: rec}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/backups/full", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Passphrase string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		data := []byte("EPDG-BACKUP:" + node + ":" + in.Passphrase)
		sum := sha256.Sum256(data)
		w.Header().Set("X-Backup-SHA256", hex.EncodeToString(sum[:]))
		_, _ = w.Write(data)
	})
	mux.HandleFunc("POST /api/v1/restore", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		fl, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "no file", http.StatusUnprocessableEntity)
			return
		}
		b, _ := io.ReadAll(fl)
		rec.add("epdg-"+r.FormValue("node"), r.FormValue("passphrase"))
		if !strings.HasPrefix(string(b), "EPDG-BACKUP:") {
			http.Error(w, "bad", http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(202)
		_, _ = fmt.Fprint(w, `{"job_id":"j1"}`)
	})
	mux.HandleFunc("POST /api/v1/backups/inspect", func(w http.ResponseWriter, r *http.Request) {
		if f.old {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		f.mu.Lock()
		f.pass = r.FormValue("passphrase")
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"stage":"estage-%s","expires":"2026-12-26T01:30:00Z"}`, node)
	})
	mux.HandleFunc("GET /api/v1/backups/inspect/{stage}/items", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"items":[{"id":"f:/etc/epdg/site.env","group":"files","kind":"file","name":"/etc/epdg/site.env","status":"changed","diffable":true,"summary":"1 line differs"},{"id":"f:/etc/x","group":"files","kind":"file","name":"/etc/x","status":"unchanged","diffable":true,"summary":""}]}`)
	})
	mux.HandleFunc("GET /api/v1/backups/inspect/{stage}/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":%q,"name":"site.env","language":"shell","current":"A=1\n","backup":"A=2\n","masked":false,"truncated":false}`, r.PathValue("id"))
	})
	mux.HandleFunc("DELETE /api/v1/backups/inspect/{stage}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.dropped = append(f.dropped, r.PathValue("stage"))
		f.mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /api/v1/jobs/j1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"j1","state":"done"}`)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// fakeResolver gives each kind a client of a fake server, or a skip.
type fakeResolver struct {
	clients map[string]*HTTPClient
	targets map[string]Target
	skip    map[string]string
	fail    map[string]error
}

func (r *fakeResolver) Resolve(_ context.Context, kind string) (Client, Target, error) {
	if s, ok := r.skip[kind]; ok {
		return nil, Target{Product: productOf(kind)}, Skip("%s", s)
	}
	if err, ok := r.fail[kind]; ok {
		return nil, r.targets[kind], err
	}
	if r.clients[kind] == nil {
		// a part the test does not set up (the Wi-Fi gateway in the older tests): not part of the cluster
		return nil, Target{Product: productOf(kind)}, Skip("%s is not part of this cluster", productOf(kind))
	}
	return r.clients[kind], r.targets[kind], nil
}

// syncRunner runs a job's steps in order, at once, with compensation of completed steps on a failure.
type syncRunner struct {
	mu   sync.Mutex
	next uint64
	Runs []*syncRun
}

type syncRun struct {
	Spec    jobs.Spec
	Details map[string][]string
	Status  map[string]string // a step's own end state (failed, skipped) when it ended softly
	Err     error
	Failed  string
}

func (s *syncRunner) Start(ctx context.Context, spec jobs.Spec) (uint64, error) {
	s.mu.Lock()
	s.next++
	id := s.next
	run := &syncRun{Spec: spec, Details: map[string][]string{}, Status: map[string]string{}}
	s.Runs = append(s.Runs, run)
	s.mu.Unlock()
	var done []jobs.Step
	for _, st := range spec.Steps {
		sc := &jobs.StepContext{Context: ctx, JobID: id, Values: map[string]any{}, Log: nil}
		name := st.Name
		sc.Detail = func(m string) { run.Details[name] = append(run.Details[name], m) }
		if err := st.Do(sc); err != nil {
			var soft *jobs.SoftError
			if errors.As(err, &soft) {
				run.Status[name] = soft.Status
				done = append(done, st)
				continue
			}
			run.Err, run.Failed = err, st.Name
			for i := len(done) - 1; i >= 0; i-- {
				if done[i].Undo != nil {
					_ = done[i].Undo(sc)
				}
			}
			return id, nil
		}
		done = append(done, st)
	}
	return id, nil
}

func testPlan(epdgActive string) Plan {
	return Plan{Name: "TEST-00101", Mode: "l3", Pairs: []PlanPair{
		{Kind: "core", Product: "EasyOpen5GS", Paired: true, Active: "a", Nodes: []PlanNode{{Letter: "a", Hostname: "CORE-A", Version: "v1.4.0"}, {Letter: "b", Hostname: "CORE-B", Version: "v1.4.0"}}},
		{Kind: "ims", Product: "EasyIMS", Paired: true, Active: "a", Nodes: []PlanNode{{Letter: "a", Hostname: "IMS-A", Version: "v1.4.0"}}},
		{Kind: "epdg", Product: "EasyCore-ePDG", Paired: true, Active: epdgActive, Nodes: []PlanNode{{Letter: "a", Hostname: "EPDG-A", Version: "v0.9.0"}, {Letter: "b", Hostname: "EPDG-B", Version: "v0.9.0"}}},
		{Kind: "dns", Product: "EasyDNS", Paired: true, Active: "a", Nodes: []PlanNode{{Letter: "a", Hostname: "DNS-A", Version: "v0.3.0"}}},
	}}
}

type env struct {
	t     *testing.T
	svc   *Service
	rec   *recorder
	runs  *syncRunner
	res   *fakeResolver
	full  map[string]*fakeFull
	epdg  map[string]*fakeEpdg
	audit []string
	clock time.Time
	plan  Plan
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, rec: &recorder{}, runs: &syncRunner{}, full: map[string]*fakeFull{}, epdg: map[string]*fakeEpdg{}, clock: time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC), plan: testPlan("a")}
	hc := http.DefaultClient
	e.res = &fakeResolver{clients: map[string]*HTTPClient{}, targets: map[string]Target{}, skip: map[string]string{}, fail: map[string]error{}}
	for _, k := range []string{KindCore, KindIMS, KindDNS} {
		host := map[string]string{KindCore: "CORE-A", KindIMS: "IMS-A", KindDNS: "DNS-A"}[k]
		ver := map[string]string{KindCore: "v1.4.0", KindIMS: "v1.4.0", KindDNS: "v0.3.0"}[k]
		f := newFakeFull(t, k, host, ver, e.rec)
		e.full[k] = f
		e.res.clients[k] = &HTTPClient{Base: f.srv.URL, Token: "owner-token-" + k, HTTP: hc}
		e.res.targets[k] = Target{Product: productOf(k), Node: "a", Hostname: host, Version: ver}
	}
	for _, n := range []string{"a", "b"} {
		k := "epdg-" + n
		f := newFakeEpdg(t, n, e.rec)
		e.epdg[k] = f
		e.res.clients[k] = &HTTPClient{Base: f.srv.URL, Token: "owner-token-" + k, HTTP: hc}
		e.res.targets[k] = Target{Product: "EasyCore-ePDG", Node: n, Hostname: "EPDG-" + strings.ToUpper(n), Version: "v0.9.0"}
	}
	svc, err := New(Deps{Dir: t.TempDir() + "/backups", Resolver: e.res, Jobs: e.runs, Version: "v0.5.0", Poller: Poller{Every: time.Millisecond, Timeout: 10 * time.Second},
		Now:    func() time.Time { return e.clock },
		Plan:   func(context.Context) (Plan, error) { return e.plan, nil },
		DumpDB: func(_ context.Context, w io.Writer) error { _, err := io.WriteString(w, "-- fake dump\n"); return err },
		Audit: func(_ context.Context, action, target, result, errText string, d map[string]any) {
			b, _ := json.Marshal(d)
			e.audit = append(e.audit, action+" "+target+" "+result+" "+errText+" "+string(b))
		}})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	return e
}

func (e *env) backup(pass string) *syncRun {
	e.t.Helper()
	if _, err := e.svc.Create(context.Background(), Request{Passphrase: pass, CreatedBy: "alice"}); err != nil {
		e.t.Fatal(err)
	}
	r := e.runs.Runs[len(e.runs.Runs)-1]
	if r.Err != nil {
		e.t.Fatalf("backup job failed at %q: %v", r.Failed, r.Err)
	}
	return r
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }
