package api

// The standby node's OS settings (the node scope of the API coverage plan §2.6): everything under /system (host, time,
// os-updates, reboot, shutdown, storage, swap, sysctl, access, firewall, network/management, settings, hostjobs),
// /services and /logs, by API token. The standby's database is a read-only replica, so there are no sessions and no
// writes there: the same operations as on the active node (registerOS) run on a second router with the token's
// principal, the settings live in files, the jobs are the root helper's files, and the audit goes to the spool file the
// active node imports. Everything else stays 503 ha.standby.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyManager/internal/version"
)

func (s *Server) standbyOS(r chi.Router, fallback http.HandlerFunc) {
	if s.d.OS == nil {
		return
	}
	inner := chi.NewRouter()
	inner.Route("/api/v1", func(ar chi.Router) {
		cfg := huma.DefaultConfig("EasyManager standby node scope", version.Version)
		cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath = "", "", ""
		sub := &Server{d: s.d, onAudit: s.standbyLeaveAudit}
		sub.d.Audit = nil // no database writes on a standby: standbyLeaveAudit spools
		sub.api = humachi.New(ar, cfg)
		sub.registerOS()
		sub.registerDiag()
	})
	inner.NotFound(fallback)
	h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		p := s.standbyToken(w, req, "system.node_scope", "")
		if p == nil {
			return
		}
		inner.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), principalKey, p)))
	})
	for _, pat := range []string{"/api/v1/system/*", "/api/v1/services", "/api/v1/services/*", "/api/v1/logs", "/api/v1/logs/*", "/api/v1/diag", "/api/v1/diag/*", "/api/v1/support/*"} {
		r.Handle(pat, h)
	}
}
