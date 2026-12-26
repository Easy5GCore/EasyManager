package api

import (
	"net/http"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/auth"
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
