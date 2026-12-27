package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/Easy5GCore/EasyCore-HA/diag"
	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/hostjob/hostjobtest"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/clusterdiag"
	"github.com/Easy5GCore/EasyManager/internal/diagenv"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// diagExec answers the programs the diagnostics run.
type diagExec struct{ out map[string]string }

func (d diagExec) Run(_ context.Context, argv []string, _ diag.ExecOpts) diag.ExecResult {
	if o, ok := d.out[argv[0]]; ok {
		if argv[0] == "tcpdump" {
			for i, a := range argv {
				if a == "-w" && i+1 < len(argv) {
					_ = os.WriteFile(argv[i+1], []byte("pcapdata"), 0o600)
				}
			}
		}
		return diag.ExecResult{Out: []byte(o)}
	}
	return diag.ExecResult{ExitCode: -1, Err: diag.ErrNoTool}
}

type diagRig struct {
	api    humatest.TestAPI
	s      *Server
	m      *diag.Manager
	audits []audit.Entry
}

func newDiagRig(t *testing.T, perms ...auth.Permission) *diagRig {
	t.Helper()
	r := &diagRig{}
	_, api := humatest.New(t)
	p := &auth.Principal{UserID: 1, Username: "pat", Permissions: map[auth.Permission]bool{}}
	for _, x := range perms {
		p.Permissions[x] = true
	}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { next(huma.WithValue(ctx, principalKey, p)) })
	d := t.TempDir()
	cfg := &diag.Config{Product: "easytest", JobsDir: filepath.Join(d, "hostjobs"), Dir: filepath.Join(d, "diag"), GID: -1, NoSystemFiles: true,
		Units: []string{"easytest-api.service"}, Redactor: diagenv.Redactor,
		Exec: diagExec{out: map[string]string{"ping": "3 received", "tcpdump": "", "journalctl": "x password=hunter2", "ip": "ok", "ss": "ok", "systemctl": "ok", "uname": "Linux"}}}
	if err := os.MkdirAll(cfg.JobsDir, 0o770); err != nil {
		t.Fatal(err)
	}
	if err := cfg.PrepareDirs(); err != nil {
		t.Fatal(err)
	}
	reg := hostjob.NewRegistry()
	if err := diag.Register(reg, cfg); err != nil {
		t.Fatal(err)
	}
	ex := &hostjob.Executor{Product: "easytest", Store: &hostjob.Store{FS: hostjob.OSFS{}, Dir: cfg.JobsDir}, Registry: reg,
		Systemd: hostjobtest.NewSystemd(hostjobtest.NewClock(time.Now())), Clock: hostjob.SystemClock{}, Command: []string{"/bin/true"}}
	r.m = &diag.Manager{Cfg: cfg, Kick: func(ctx context.Context, id string) error { return ex.Run(ctx, id) }}
	r.s = &Server{api: api, d: Deps{Log: slog.New(slog.DiscardHandler), Diag: r.m}}
	r.s.onAudit = func(e audit.Entry) { r.audits = append(r.audits, e) }
	r.s.registerDiag()
	r.api = api
	return r
}

// diagDo sends a request with any method; a body is JSON.
func diagDo(api humatest.TestAPI, method, path, body string) *httptest.ResponseRecorder {
	switch method {
	case "GET":
		return api.Get(path)
	case "DELETE":
		return api.Delete(path)
	}
	var v any
	if body != "" {
		_ = json.Unmarshal([]byte(body), &v)
	}
	return api.Post(path, v)
}

func TestDiagToolsNeedThePermission(t *testing.T) {
	r := newDiagRig(t, auth.PermSystemRead)
	for _, c := range [][3]string{{"POST", "/diag/ping", `{"host":"10.0.0.1"}`}, {"POST", "/diag/capture", `{"iface":"any"}`}, {"POST", "/support/bundle", `{}`},
		{"GET", "/diag", ""}, {"GET", "/diag/jobs", ""}} {
		if w := diagDo(r.api, c[0], c[1], c[2]); w.Code != http.StatusForbidden {
			t.Errorf("%s %s without diag.run: %d", c[0], c[1], w.Code)
		}
	}
}

func TestDiagPingAnswersAndIsAudited(t *testing.T) {
	r := newDiagRig(t, auth.PermDiagRun)
	w := diagDo(r.api, "POST", "/diag/ping", `{"host":"10.0.0.1","count":2}`)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var j DiagJob
	_ = json.Unmarshal(w.Body.Bytes(), &j)
	if j.State != "succeeded" || j.Kind != "diag.ping" || j.Result["output"] != "3 received" {
		t.Errorf("%+v", j)
	}
	if a := r.audits[len(r.audits)-1]; a.Action != "diag.ping" || a.TargetID != "10.0.0.1" || a.Result != audit.ResultSuccess || a.Details["job_id"] != j.JobID {
		t.Errorf("audit %+v", a)
	}
	// the job is listed and readable
	if w := diagDo(r.api, "GET", "/diag/jobs/"+j.JobID, ""); w.Code != 200 {
		t.Errorf("get: %d", w.Code)
	}
	var list []DiagJob
	w = diagDo(r.api, "GET", "/diag/jobs", "")
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 {
		t.Errorf("list %d", len(list))
	}
}

func TestDiagRefusesBadInput(t *testing.T) {
	r := newDiagRig(t, auth.PermDiagRun)
	for _, tc := range []struct{ path, body string }{
		{"/diag/ping", `{"host":"-f"}`},
		{"/diag/ping", `{"host":"a;b"}`},
		{"/diag/ping", `{"host":"h","count":500}`},
		{"/diag/ping", `{"host":"h","argv":["x"]}`},
		{"/diag/capture", `{"iface":"any","filter":"port 80; reboot"}`},
		{"/diag/capture", `{"iface":"-w"}`},
		{"/diag/journal", `{"unit":"sshd.service"}`},
		{"/diag/dig", `{"name":"x.org","type":"AXFR"}`},
	} {
		if w := diagDo(r.api, "POST", tc.path, tc.body); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
			t.Errorf("%s %s: %d", tc.path, tc.body, w.Code)
		}
	}
	if len(r.m.Cfg.Units) != 1 {
		t.Fatal("unit list changed")
	}
}

func TestDiagJournalIsRedacted(t *testing.T) {
	r := newDiagRig(t, auth.PermDiagRun)
	w := diagDo(r.api, "POST", "/diag/journal", `{"unit":"easytest-api.service"}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), "hunter2") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestDiagCaptureAndBundleDownloadAndDelete(t *testing.T) {
	r := newDiagRig(t, auth.PermDiagRun)
	for _, tc := range []struct{ start, body, dl, kind string }{
		{"/diag/capture", `{"iface":"eth0","filter":"udp port 5060"}`, "/diag/captures/", "diag.capture"},
		{"/support/bundle", `{"no_journal":true,"note":"case 1"}`, "/support/bundle/", "support.bundle"},
	} {
		w := diagDo(r.api, "POST", tc.start, tc.body)
		if w.Code != http.StatusOK && w.Code != http.StatusAccepted {
			t.Fatalf("%s: %d %s", tc.start, w.Code, w.Body)
		}
		var j DiagJob
		_ = json.Unmarshal(w.Body.Bytes(), &j)
		if j.Kind != tc.kind {
			t.Fatalf("%+v", j)
		}
		if j, err := r.m.Wait(context.Background(), j.JobID, 10*time.Millisecond); err != nil || j.State.Status != hostjob.Succeeded {
			t.Fatalf("%v %+v", err, j.State)
		}
		d := diagDo(r.api, "GET", tc.dl+j.JobID, "")
		if d.Code != 200 || d.Body.Len() == 0 {
			t.Fatalf("download %s: %d", tc.dl, d.Code)
		}
		if a := r.audits[len(r.audits)-1]; !strings.HasSuffix(a.Action, ".download") || a.TargetID != j.JobID {
			t.Errorf("download audit %+v", a)
		}
		// the wrong route for the kind is a 404
		other := "/diag/captures/"
		if tc.dl == other {
			other = "/support/bundle/"
		}
		if w := diagDo(r.api, "GET", other+j.JobID, ""); w.Code != http.StatusNotFound {
			t.Errorf("cross download: %d", w.Code)
		}
		del := diagDo(r.api, "DELETE", tc.dl+j.JobID, "")
		if del.Code != http.StatusAccepted && del.Code != http.StatusOK {
			t.Fatalf("delete: %d %s", del.Code, del.Body)
		}
		if d := diagDo(r.api, "GET", tc.dl+j.JobID, ""); d.Code != http.StatusNotFound {
			t.Errorf("after delete: %d", d.Code)
		}
	}
}

func TestDiagOneCaptureAtATime(t *testing.T) {
	r := newDiagRig(t, auth.PermDiagRun)
	r.m.Kick = nil // the first stays queued
	if w := diagDo(r.api, "POST", "/diag/capture", `{"iface":"any"}`); w.Code != http.StatusAccepted {
		t.Fatalf("first: %d %s", w.Code, w.Body)
	}
	if w := diagDo(r.api, "POST", "/diag/capture", `{"iface":"eth0"}`); w.Code != http.StatusConflict {
		t.Errorf("second: %d", w.Code)
	}
}

func TestDiagStandbyScopeCoversTheOperations(t *testing.T) {
	id := "01HZZZZZZZZZZZZZZZZZZZZZZZ"[:26]
	for _, c := range [][2]string{{"GET", "/api/v1/diag"}, {"POST", "/api/v1/diag/ping"}, {"POST", "/api/v1/diag/traceroute"}, {"POST", "/api/v1/diag/dig"},
		{"POST", "/api/v1/diag/port"}, {"POST", "/api/v1/diag/dump"}, {"POST", "/api/v1/diag/sockets"}, {"POST", "/api/v1/diag/journal"}, {"POST", "/api/v1/diag/capture"},
		{"GET", "/api/v1/diag/jobs"}, {"GET", "/api/v1/diag/jobs/" + id}, {"POST", "/api/v1/diag/jobs/" + id + "/cancel"},
		{"GET", "/api/v1/diag/captures/" + id}, {"DELETE", "/api/v1/diag/captures/" + id}, {"POST", "/api/v1/support/bundle"},
		{"GET", "/api/v1/support/bundle/" + id}, {"DELETE", "/api/v1/support/bundle/" + id}} {
		if !fleet.StandbyPathAllowed(c[0], c[1]) {
			t.Errorf("%s %s is not in the standby scope", c[0], c[1])
		}
	}
	if fleet.StandbyPathAllowed("POST", "/api/v1/diag/jobs") || fleet.StandbyPathAllowed("PUT", "/api/v1/diag/ping") {
		t.Error("the scope is wider than the operations")
	}
	// a capture and a bundle are sensitive reads through the forwarder
	for _, p := range []string{"/api/v1/diag/captures/" + id, "/api/v1/support/bundle/" + id} {
		if !fleet.ProductSensitiveRead(p) {
			t.Errorf("%s is not a sensitive read", p)
		}
	}
	if fleet.ProductSensitiveRead("/api/v1/diag/jobs") {
		t.Error("job reads are plain reads")
	}
}

func TestDiagUnavailableWithoutAManager(t *testing.T) {
	r := newDiagRig(t, auth.PermDiagRun)
	r.s.d.Diag = nil
	if w := diagDo(r.api, "GET", "/diag", ""); w.Code != http.StatusServiceUnavailable {
		t.Errorf("%d", w.Code)
	}
}

type clusterStubNode struct{}

func (clusterStubNode) Start(context.Context, clusterdiag.Args) (string, error) { return "J1", nil }
func (clusterStubNode) State(context.Context, string) (string, string, error) {
	return "succeeded", "", nil
}
func (clusterStubNode) Fetch(context.Context, string) (string, io.ReadCloser, error) {
	return "b.tar.gz", io.NopCloser(strings.NewReader("DATA")), nil
}
func (clusterStubNode) Delete(context.Context, string) error { return nil }

type clusterSyncJobs struct{}

func (clusterSyncJobs) Start(ctx context.Context, spec jobs.Spec) (uint64, error) {
	for _, st := range spec.Steps {
		if err := st.Do(&jobs.StepContext{Context: ctx, Values: map[string]any{}, Detail: func(string) {}}); err != nil {
			var soft *jobs.SoftError
			if !errors.As(err, &soft) {
				return 0, err
			}
		}
	}
	return 5, nil
}

func TestClusterSupportBundleEndpoints(t *testing.T) {
	r := newDiagRig(t, auth.PermDiagRun)
	svc, err := clusterdiag.New(clusterdiag.Deps{Dir: t.TempDir(), Jobs: clusterSyncJobs{}, Poll: time.Millisecond,
		Nodes: func(context.Context) ([]clusterdiag.Candidate, error) {
			return []clusterdiag.Candidate{{Key: "manager", Title: "EasyManager", Node: clusterStubNode{}}, {Key: "dns-a", Title: "EasyDNS Node A", Skip: "not owned"}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	r.s.d.ClusterDiag = svc
	r.s.registerClusterDiag()
	w := diagDo(r.api, "POST", "/diag/cluster-bundle", `{"note":"t"}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	var st ClusterBundleStarted
	_ = json.Unmarshal(w.Body.Bytes(), &st)
	var l []ClusterBundle
	_ = json.Unmarshal(diagDo(r.api, "GET", "/diag/cluster-bundles", "").Body.Bytes(), &l)
	if len(l) != 1 || l[0].ID != st.ID || l[0].Status != "partial" || len(l[0].Parts) != 2 {
		t.Fatalf("list %+v", l)
	}
	if d := diagDo(r.api, "GET", "/diag/cluster-bundles/"+st.ID, ""); d.Code != 200 || d.Body.Len() == 0 {
		t.Fatalf("download %d", d.Code)
	}
	if a := r.audits[len(r.audits)-1]; a.Action != "support.cluster_bundle.download" {
		t.Errorf("audit %+v", a)
	}
	if d := diagDo(r.api, "DELETE", "/diag/cluster-bundles/"+st.ID, ""); d.Code != http.StatusNoContent {
		t.Fatalf("delete %d", d.Code)
	}
	if d := diagDo(r.api, "GET", "/diag/cluster-bundles/"+st.ID, ""); d.Code != http.StatusNotFound {
		t.Errorf("after delete %d", d.Code)
	}
	nop := newDiagRig(t, auth.PermSystemRead)
	nop.s.registerClusterDiag()
	if w := diagDo(nop.api, "POST", "/diag/cluster-bundle", `{}`); w.Code != http.StatusForbidden {
		t.Errorf("without diag.run: %d", w.Code)
	}
}
