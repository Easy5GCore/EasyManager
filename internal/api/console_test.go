package api

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// /p/ is mounted behind the session check, and EasyManager's own pages may
// frame only same-origin content.
func TestConsoleIsMountedBehindTheSession(t *testing.T) {
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), Console: NewConsole(&fleet.Service{}, slog.New(slog.DiscardHandler))}}
	h := s.handler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/p/core/page", nil)
	req.Header.Set("Accept", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("without a session: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Error("EasyManager's own CSP was put on a proxied path")
	}
	// A bearer token is not a browser session.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/p/core/page", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no cookie: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("UI headers: %q %q", csp, rec.Header().Get("X-Frame-Options"))
	}
}
