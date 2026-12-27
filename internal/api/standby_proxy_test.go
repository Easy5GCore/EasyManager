package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

func TestStandbyProxyPermissions(t *testing.T) {
	s, _ := haServer(t, &fakeCtl{}, t.TempDir()+"/node.yaml")
	h := s.Handler()
	if rec := as(h, nil, "GET", "/api/v1/standby/core/b/api/v1/system", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous: %d", rec.Code)
	}
	if rec := as(h, []auth.Permission{auth.PermClusterRead}, "POST", "/api/v1/standby/core/b/api/v1/system/reboot", nil); rec.Code != http.StatusForbidden {
		t.Errorf("write with read: %d", rec.Code)
	}
	// Permitted, but no cluster service on this server.
	if rec := as(h, []auth.Permission{auth.PermClusterRead}, "GET", "/api/v1/standby/core/b/api/v1/system", nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("no fleet: %d %s", rec.Code, rec.Body)
	}
}

// The unified forwarder: /products/{product}-{node}/... reaches an active node, a standby (the fleet picks the standby
// scope and the owner token) and refuses what it must; /standby/... is an alias with the same permissions and audit.
func TestUnifiedForwarderRouting(t *testing.T) {
	f := &fakeProducts{reply: `{}`}
	h, entries := productsServer(f)
	read := []auth.Permission{auth.PermClusterRead}
	write := []auth.Permission{auth.PermProductsWrite}

	// an active node (core-a) and a standby (core-b) through the same path form
	for _, p := range []string{"/api/v1/products/core-a/api/v1/status", "/api/v1/products/core-b/api/v1/system"} {
		if rec := as(h, read, "GET", p, nil); rec.Code != 200 {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
	if len(f.calls) != 2 || f.calls[0].seg != "core-a" || f.calls[1].seg != "core-b" {
		t.Fatalf("calls %+v", f.calls)
	}

	// a standby asked for something outside its scope: 404 cluster.standby_path
	f.err = &fleet.StandbyScopeError{Product: "core", Node: "b"}
	rec := as(h, read, "GET", "/api/v1/products/core-b/api/v1/subscribers", nil)
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), "cluster.standby_path") {
		t.Errorf("standby out of scope: %d %s", rec.Code, rec.Body)
	}
	// an unknown node: refused by the fleet as invalid input, never a 200
	f.err = &fleet.InputError{Msg: "unknown product: use core, ims or dns, with -a or -b for a node"}
	if rec = as(h, read, "GET", "/api/v1/products/core-c/api/v1/status", nil); rec.Code != 422 {
		t.Errorf("unknown node: %d %s", rec.Code, rec.Body)
	}
	f.err = nil

	// an owner endpoint is refused before any call, standby or not
	n := len(f.calls)
	for _, p := range []string{"/api/v1/products/core-b/api/v1/owner/sso", "/api/v1/products/core-a/api/v1/owner", "/api/v1/standby/core/b/api/v1/owner"} {
		if rec = as(h, []auth.Permission{auth.PermClusterControl}, "POST", p, nil); rec.Code != 404 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	if len(f.calls) != n {
		t.Fatalf("an owner endpoint reached a node: %+v", f.calls[n:])
	}

	// a sensitive read (support bundle, captures) needs a write permission, on a standby too
	for _, p := range []string{
		"/api/v1/products/core-b/api/v1/support/bundle/01HZZZZZZZZZZZZZZZZZZZZZZZ",
		"/api/v1/products/ims-b/api/v1/diag/captures/01HZZZZZZZZZZZZZZZZZZZZZZZ",
		"/api/v1/standby/core/b/api/v1/support/bundle/01HZZZZZZZZZZZZZZZZZZZZZZZ",
	} {
		if rec = as(h, read, "GET", p, nil); rec.Code != 403 {
			t.Errorf("%s with cluster.read: %d", p, rec.Code)
		}
		if rec = as(h, write, "GET", p, nil); rec.Code != 200 {
			t.Errorf("%s with products.write: %d %s", p, rec.Code, rec.Body)
		}
	}

	// the alias: out of the standby scope is 404, in scope is forwarded as the node's segment, audited as product.call
	n = len(f.calls)
	if rec = as(h, write, "GET", "/api/v1/standby/core/b/api/v1/subscribers", nil); rec.Code != 404 || !strings.Contains(rec.Body.String(), "cluster.standby_path") {
		t.Errorf("alias out of scope: %d %s", rec.Code, rec.Body)
	}
	if rec = as(h, read, "POST", "/api/v1/standby/core/b/api/v1/system/reboot", nil); rec.Code != 403 {
		t.Errorf("alias write with read: %d", rec.Code)
	}
	if rec = as(h, []auth.Permission{auth.PermClusterControl}, "POST", "/api/v1/standby/ims/a/api/v1/system/reboot", nil); rec.Code != 200 {
		t.Errorf("alias write: %d %s", rec.Code, rec.Body)
	}
	if rec = as(h, read, "GET", "/api/v1/standby/foo/b/api/v1/system", nil); rec.Code != 404 {
		t.Errorf("alias unknown product: %d", rec.Code)
	}
	if len(f.calls) != n+1 || f.calls[n].seg != "ims-a" || f.calls[n].path != "/api/v1/system/reboot" {
		t.Fatalf("alias calls %+v", f.calls[n:])
	}
	last := (*entries)[len(*entries)-1]
	if last.Action != "product.call" || last.TargetID != "ims-a" || last.Details["path"] != "/api/v1/system/reboot" {
		t.Errorf("alias audit %+v", last)
	}
}
