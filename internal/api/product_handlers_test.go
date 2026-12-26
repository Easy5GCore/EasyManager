package api

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

type fwdCall struct {
	seg, method, path, query, ctype string
	length                          int64
	body                            string
}

// fakeProducts is the three products' APIs behind the forwarder.
type fakeProducts struct {
	calls  []fwdCall
	status int
	reply  string
	err    error
	big    int // a response of this many bytes (streamed)
}

func (f *fakeProducts) ProductStream(_ context.Context, seg, method, path, query, ctype string, length int64, body io.Reader) (*http.Response, *fleet.ConsoleTarget, error) {
	c := fwdCall{seg: seg, method: method, path: path, query: query, ctype: ctype, length: length}
	if body != nil {
		b, _ := io.ReadAll(body)
		c.body = string(b)
	}
	f.calls = append(f.calls, c)
	if f.err != nil {
		return nil, nil, f.err
	}
	st := f.status
	if st == 0 {
		st = 200
	}
	var rd io.Reader = strings.NewReader(f.reply)
	if f.big > 0 {
		rd = io.LimitReader(zeros{}, int64(f.big))
	}
	h := http.Header{"Content-Type": {"application/json"}}
	return &http.Response{StatusCode: st, Header: h, Body: io.NopCloser(rd)}, &fleet.ConsoleTarget{Product: "core", Node: "a", Known: true}, nil
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func productsServer(f *fakeProducts) (http.Handler, *[]audit.Entry) {
	var entries []audit.Entry
	s := NewServer(Deps{Config: appconfig.Defaults(), Products: f, Log: slog.New(slog.DiscardHandler)})
	s.onAudit = func(e audit.Entry) { entries = append(entries, e) }
	return s.Handler(), &entries
}

func session(h http.Handler, perms []auth.Permission, method, path string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	p := &auth.Principal{Username: "alice", Via: "session", Permissions: map[auth.Permission]bool{}, CSRFToken: "csrf"}
	for _, x := range perms {
		p.Permissions[x] = true
	}
	req.Header.Set("X-CSRF-Token", "csrf")
	req = req.WithContext(context.WithValue(req.Context(), principalKey, p))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Reads need cluster.read; writes need cluster.control or products.write; reads of backups and secrets count as writes.
func TestProductForwarderPermissionMapping(t *testing.T) {
	f := &fakeProducts{reply: `{"ok":true}`}
	h, entries := productsServer(f)
	read := []auth.Permission{auth.PermClusterRead}
	for _, c := range []struct {
		name   string
		perms  []auth.Permission
		method string
		path   string
		want   int
	}{
		{"anonymous", nil, "GET", "/api/v1/products/core/api/v1/status", 401},
		{"read with cluster.read", read, "GET", "/api/v1/products/core/api/v1/status", 200},
		{"read without the prefix", read, "GET", "/api/v1/products/core-b/status", 200},
		{"read without any permission", []auth.Permission{auth.PermJobsRead}, "GET", "/api/v1/products/ims/api/v1/status", 403},
		{"write with cluster.read only", read, "PUT", "/api/v1/products/core/api/v1/settings", 403},
		{"write with cluster.control", []auth.Permission{auth.PermClusterControl}, "PUT", "/api/v1/products/dns/api/v1/zones", 200},
		{"write with products.write", []auth.Permission{auth.PermProductsWrite}, "POST", "/api/v1/products/ims/api/v1/subscribers", 200},
		{"delete with products.write", []auth.Permission{auth.PermProductsWrite}, "DELETE", "/api/v1/products/ims/api/v1/subscribers/1", 200},
		{"a backup read needs write", read, "GET", "/api/v1/products/core/api/v1/backups/full", 403},
		{"a backup read with products.write", []auth.Permission{auth.PermProductsWrite}, "GET", "/api/v1/products/core/api/v1/backups/full", 200},
		{"secrets read needs write", read, "GET", "/api/v1/products/core/api/v1/secrets/x", 403},
	} {
		var rec *httptest.ResponseRecorder
		if c.perms == nil {
			rec = as(h, nil, c.method, c.path, nil)
		} else {
			rec = as(h, c.perms, c.method, c.path, nil)
		}
		if rec.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.name, rec.Code, c.want, rec.Body)
		}
	}
	// the refused write is audited too
	var refused bool
	for _, e := range *entries {
		if e.Action == "product.call" && e.Result == audit.ResultFailure && strings.Contains(e.Error, "missing permission") {
			refused = true
		}
	}
	if !refused {
		t.Errorf("a refused write is audited: %+v", *entries)
	}
}

// A token and a session are both accepted (the token is what automation uses); the forwarded call carries the method,
// the path below the product's /api/v1, the query, the content type and the body, which is not buffered into a
// different length.
func TestProductForwarderTokenAndSessionForwardTheCall(t *testing.T) {
	f := &fakeProducts{reply: `{"created":1}`, status: 201}
	h, entries := productsServer(f)
	perms := []auth.Permission{auth.PermProductsWrite}
	rec := as(h, perms, "POST", "/api/v1/products/core-b/api/v1/subscribers?dry_run=1", map[string]string{"imsi": "001010000000001"})
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"created":1`) || rec.Header().Get("X-Easy-Product-Node") != "core-a" {
		t.Fatalf("token: %d %s %v", rec.Code, rec.Body, rec.Header())
	}
	c := f.calls[0]
	if c.seg != "core-b" || c.method != "POST" || c.path != "/api/v1/subscribers" || c.query != "dry_run=1" || c.ctype != "application/json" ||
		!strings.Contains(c.body, "001010000000001") || c.length != int64(len(c.body)) {
		t.Fatalf("forwarded %+v", c)
	}
	rec = session(h, perms, "PUT", "/api/v1/products/dns/api/v1/zones/x", `{"a":1}`)
	if rec.Code != 201 || f.calls[1].seg != "dns" || f.calls[1].body != `{"a":1}` {
		t.Fatalf("session: %d %s %+v", rec.Code, rec.Body, f.calls)
	}
	// who, what, product, path: in the audit, never the body
	var got []audit.Entry
	for _, e := range *entries {
		if e.Action == "product.call" {
			got = append(got, e)
		}
	}
	if len(got) != 2 {
		t.Fatalf("%d audit entries: %+v", len(got), *entries)
	}
	e := got[0]
	if e.Result != audit.ResultSuccess || e.TargetType != "product" || e.TargetID != "core-b" ||
		e.Details["method"] != "POST" || e.Details["path"] != "/api/v1/subscribers" || e.Details["status"] != 201 || e.Details["node"] != "core-a" {
		t.Errorf("audit entry %+v", e)
	}
	for _, e := range got {
		for _, v := range e.Details {
			if s, ok := v.(string); ok && strings.Contains(s, "001010000000001") {
				t.Errorf("the body is in the audit entry: %+v", e)
			}
		}
	}
	// reads are not audited
	n := len(*entries)
	as(h, []auth.Permission{auth.PermClusterRead}, "GET", "/api/v1/products/core/api/v1/status", nil)
	if len(*entries) != n {
		t.Error("a plain read is audited")
	}
	// a failing product answer is a failure entry with its status
	f.status = 409
	as(h, perms, "POST", "/api/v1/products/core/api/v1/core/deploy", map[string]string{})
	if last := (*entries)[len(*entries)-1]; last.Result != audit.ResultFailure || last.Details["status"] != 409 {
		t.Errorf("a refused call: %+v", last)
	}
}

// Anything not under the product's /api/v1, an escape, the owner endpoints and an upgrade are refused before a call is made.
func TestProductForwarderRefusesEscapes(t *testing.T) {
	f := &fakeProducts{}
	h, _ := productsServer(f)
	perms := []auth.Permission{auth.PermClusterRead, auth.PermClusterControl}
	for _, p := range []string{
		"/api/v1/products/core/api/v1/../v1/owner",
		"/api/v1/products/core/../../etc/passwd",
		"/api/v1/products/core/api/v1/owner",
		"/api/v1/products/core/api/v1/owner/sso",
		"/api/v1/products/core/owner/release",
		"/api/v1/products/core/api/v1/%2e%2e/owner",
		"/api/v1/products/core/api/v1//owner",
		"/api/v1/products/core/api/v1/a%5cb",
		"/api/v1/products/core/",
	} {
		rec := as(h, perms, "POST", p, nil)
		if rec.Code != 404 && rec.Code != 301 && rec.Code != 405 {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
	if rec := as(h, perms, "TRACE", "/api/v1/products/core/api/v1/status", nil); rec.Code == 200 {
		t.Errorf("TRACE: %d", rec.Code)
	}
	if len(f.calls) != 0 {
		t.Fatalf("a refused path reached a product: %+v", f.calls)
	}
	// unit: the path rules
	for in, want := range map[string]string{"api/v1/status": "/api/v1/status", "status": "/api/v1/status", "/status": "/api/v1/status", "api/v1/a/b?c": ""} {
		if got, ok := fleet.ProductAPIPath("GET", in); got != want || ok != (want != "") {
			t.Errorf("%q -> %q %v", in, got, ok)
		}
	}
}

// Product refusals and errors reach the caller as they are, or as a clear problem; nothing is buffered whole.
func TestProductForwarderAnswersAndStreams(t *testing.T) {
	f := &fakeProducts{err: &fleet.NotOwnedError{Product: "dns", Needs: "dns"}}
	h, _ := productsServer(f)
	perms := []auth.Permission{auth.PermClusterRead}
	rec := as(h, perms, "GET", "/api/v1/products/dns/api/v1/zones", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "cluster.product_not_owned") {
		t.Errorf("not owned: %d %s", rec.Code, rec.Body)
	}
	f.err = nil
	f.status = 401
	rec = as(h, perms, "GET", "/api/v1/products/core/api/v1/status", nil)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "cluster.product_token") {
		t.Errorf("a refused owner token is not the caller's 401: %d %s", rec.Code, rec.Body)
	}
	f.status, f.big = 200, 20<<20
	rec = as(h, perms, "GET", "/api/v1/products/core/api/v1/status", nil)
	if rec.Code != 200 || rec.Body.Len() != 20<<20 {
		t.Errorf("a large answer is passed on whole: %d %d", rec.Code, rec.Body.Len())
	}
	// a large upload reaches the product with its own length
	f.big = 0
	big := bytes.Repeat([]byte("x"), 8<<20)
	req := httptest.NewRequest("POST", "/api/v1/products/core/api/v1/backups/full/upload", bytes.NewReader(big))
	p := &auth.Principal{Username: "bot", Via: "token", Permissions: map[auth.Permission]bool{auth.PermProductsWrite: true}}
	req = req.WithContext(context.WithValue(req.Context(), principalKey, p))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if c := f.calls[len(f.calls)-1]; rec.Code != 200 || c.length != int64(len(big)) || len(c.body) != len(big) {
		t.Errorf("upload: %d %d %d", rec.Code, c.length, len(c.body))
	}
}
