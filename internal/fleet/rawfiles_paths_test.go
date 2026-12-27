package fleet

import (
	"net/http"
	"testing"
)

// Batch 7b: the raw views are forwarded read only on a product node, and the ePDG's files calls pass its forwarder.
func TestRawViewPaths(t *testing.T) {
	for _, p := range []string{"/api/v1/config/rendered", "/api/v1/config/rendered/file", "/api/v1/config/overrides"} {
		if !StandbyPathAllowed(http.MethodGet, p) {
			t.Errorf("GET %s is not in the standby scope", p)
		}
		if StandbyPathAllowed(http.MethodPut, p) || StandbyPathAllowed(http.MethodPost, p) {
			t.Errorf("%s is writable", p)
		}
	}
	for _, c := range []struct{ m, p string }{
		{http.MethodGet, "/api/v1/files"},
		{http.MethodGet, "/api/v1/files/opt/epdg/compose.yml"},
		{http.MethodPut, "/api/v1/files/opt/epdg/compose.yml"},
		{http.MethodPost, "/api/v1/settings/kept/opt/epdg/compose.yml"},
	} {
		if !EpdgPathAllowed(c.m, c.p) {
			t.Errorf("%s %s is not forwarded to the ePDG", c.m, c.p)
		}
	}
	if EpdgPathAllowed(http.MethodGet, "/api/v1/files/../owner") {
		t.Error("traversal allowed")
	}
}
