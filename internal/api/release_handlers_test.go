package api

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/hostjob/hostjobtest"
	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
	"github.com/Easy5GCore/EasyManager/internal/relstore/relstoretest"
	"github.com/Easy5GCore/EasyManager/internal/selfupgrade"
)

func relServer(t *testing.T) (http.Handler, *Server, *[]audit.Entry) {
	t.Helper()
	dir := relTempDir(t)
	st := &relstore.Store{Root: dir + "/releases", KeysDir: dir + "/keys"}
	env := &selfupgrade.Env{StateDir: dir + "/upgrade", Releases: st.Root}
	svc := selfupgrade.NewService(env, hostjobtest.NewMemFS(), "/hostjobs", "1.0.0")
	s := NewServer(Deps{Config: appconfig.Defaults(), Releases: st, SelfUpgrade: svc, Log: slog.New(slog.DiscardHandler)})
	var entries []audit.Entry
	s.onAudit = func(e audit.Entry) { entries = append(entries, e) }
	return s.Handler(), s, &entries
}

func postRelease(h http.Handler, perms []auth.Permission, path string, tgz []byte, sha string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, bytes.NewReader(tgz))
	req.Header.Set("Content-Type", "application/gzip")
	if sha != "" {
		req.Header.Set("X-Release-SHA256", sha)
	}
	p := &auth.Principal{Username: "alice", Via: "token", Permissions: map[auth.Permission]bool{}}
	for _, x := range perms {
		p.Permissions[x] = true
	}
	req = req.WithContext(context.WithValue(req.Context(), principalKey, p))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestReleaseUploadListDeleteAndRefusals(t *testing.T) {
	h, _, entries := relServer(t)
	ctl := []auth.Permission{auth.PermClusterControl, auth.PermClusterRead}
	tgz, sha := relstoretest.Build(relstoretest.Spec{Product: "easyims", Version: "1.4.0"})
	if rec := postRelease(h, []auth.Permission{auth.PermClusterRead}, "/api/v1/releases", tgz, sha); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only uploaded: %d", rec.Code)
	}
	if rec := postRelease(h, ctl, "/api/v1/releases", tgz, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("an unsigned release without a pin: %d %s", rec.Code, rec.Body)
	}
	if rec := postRelease(h, ctl, "/api/v1/releases", tgz, strings.Repeat("0", 64)); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a wrong pin: %d %s", rec.Code, rec.Body)
	}
	if rec := postRelease(h, ctl, "/api/v1/releases?product=core", tgz, sha); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a release for another product: %d %s", rec.Code, rec.Body)
	}
	if rec := postRelease(h, ctl, "/api/v1/releases", tgz, sha); rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"id":"ims-1.4.0"`) {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	if rec := postRelease(h, ctl, "/api/v1/releases", tgz, sha); rec.Code != http.StatusConflict {
		t.Fatalf("again: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, ctl, "GET", "/api/v1/releases", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "ims-1.4.0") {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, ctl, "DELETE", "/api/v1/releases/ims-9.9.9", nil); rec.Code != 404 {
		t.Fatalf("delete unknown: %d", rec.Code)
	}
	if rec := as(h, ctl, "DELETE", "/api/v1/releases/ims-1.4.0", nil); rec.Code != 204 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	seen := map[string]bool{}
	for _, e := range *entries {
		seen[e.Action+"/"+string(e.Result)] = true
	}
	for _, a := range []string{"release.upload/", "release.upload/failure", "release.delete/"} {
		if !seen[a] {
			t.Errorf("no audit entry %s (%v)", a, seen)
		}
	}
}

func TestClusterUpgradeNeedsConfirmAndARelease(t *testing.T) {
	h, _, _ := relServer(t)
	ctl := []auth.Permission{auth.PermClusterControl, auth.PermClusterRead}
	body := map[string]any{"product": "ims", "release": "ims-1.4.0", "confirm": false}
	if rec := as(h, ctl, "POST", "/api/v1/cluster/upgrade", body); rec.Code != 422 || !strings.Contains(rec.Body.String(), "confirm") {
		t.Fatalf("no confirm: %d %s", rec.Code, rec.Body)
	}
	body["confirm"] = true
	if rec := as(h, ctl, "POST", "/api/v1/cluster/upgrade", body); rec.Code != 503 { // no cluster service in this rig
		t.Fatalf("no fleet: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, []auth.Permission{auth.PermClusterRead}, "POST", "/api/v1/cluster/upgrade", body); rec.Code != 403 {
		t.Fatalf("read-only: %d", rec.Code)
	}
}

func TestSystemUpgradeStartsTheHelperJob(t *testing.T) {
	h, s, _ := relServer(t)
	w := []auth.Permission{auth.PermSystemWrite, auth.PermSystemRead, auth.PermClusterControl}
	tgz, sha := relstoretest.Build(relstoretest.Spec{Product: "easymanager", Version: "1.1.0", Files: map[string]string{"install.sh": "#!/bin/sh\n"}})
	if rec := postRelease(h, w, "/api/v1/releases", tgz, sha); rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, w, "POST", "/api/v1/system/upgrade", map[string]any{"release": "manager-1.1.0", "confirm": false}); rec.Code != 422 {
		t.Fatalf("no confirm: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, w, "POST", "/api/v1/system/upgrade", map[string]any{"release": "manager-9.9.9", "confirm": true}); rec.Code != 404 {
		t.Fatalf("unknown: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, w, "POST", "/api/v1/system/upgrade", map[string]any{"release": "manager-1.1.0", "confirm": true, "safety_backup": true}); rec.Code != 202 {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if !s.d.SelfUpgrade.Running() {
		t.Fatal("the request was not queued for the helper")
	}
	if rec := as(h, w, "POST", "/api/v1/system/upgrade", map[string]any{"release": "manager-1.1.0", "confirm": true}); rec.Code != 409 {
		t.Fatalf("second: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, w, "GET", "/api/v1/system/upgrade", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"queued"`) {
		t.Fatalf("last: %d %s", rec.Code, rec.Body)
	}
}

func TestStandbyTakesReleasesAndUpgradesByToken(t *testing.T) {
	_, s, _ := relServer(t)
	s.d.StandbyAuth = &fakeStandbyAuth{}
	h := s.StandbyHandler()
	tgz, sha := relstoretest.Build(relstoretest.Spec{Product: "easymanager", Version: "1.1.0"})
	do := func(method, path, tok string, body []byte, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	for _, p := range []string{"/api/v1/system/releases", "/api/v1/system/upgrade"} {
		if w := do("GET", p, "", nil, nil); w.Code != 401 {
			t.Fatalf("%s without a token: %d", p, w.Code)
		}
		if w := do("GET", p, "em_ro", nil, nil); w.Code != 403 {
			t.Fatalf("%s read-only: %d", p, w.Code)
		}
	}
	if w := do("POST", "/api/v1/system/releases", "em_good", tgz, map[string]string{"X-Release-SHA256": "00"}); w.Code != 422 {
		t.Fatalf("wrong pin: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/v1/system/releases", "em_good", tgz, map[string]string{"X-Release-SHA256": sha}); w.Code != 201 {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/v1/system/releases", "em_good", tgz, map[string]string{"X-Release-SHA256": sha}); w.Code != 409 {
		t.Fatalf("again: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/api/v1/system/releases", "em_good", nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "1.1.0") {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/v1/system/upgrade", "em_good", []byte(`{"version":"1.1.0","safety_backup":true}`), nil); w.Code != 202 || !strings.Contains(w.Body.String(), "job_id") {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/v1/system/upgrade", "em_good", []byte(`{"version":"1.1.0"}`), nil); w.Code != 409 {
		t.Fatalf("busy: %d %s", w.Code, w.Body)
	}
	_ = hostjob.Actor{}
}
