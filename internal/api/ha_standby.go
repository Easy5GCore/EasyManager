package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/Easy5GCore/EasyManager/internal/hajoin"
)

// StandbyHandler is the API of the standby node. The standby's database is a
// read-only replica and its services belong to the active node, so it answers
// only what needs neither: /healthz, the role and the status of the pair (the
// web UI's standby page), the join progress the active node polls while this
// node is seeded, and the static UI. Everything else under /api/ and /p/
// answers 503 ha.standby with the other node's address, except Leave the pair
// with an API token (ha_standby_leave.go).
func (s *Server) StandbyHandler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.securityHeaders)
	r.Use(s.withClientIP)
	r.Use(s.requestLog)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok\n"))
	})
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	r.Get("/api/v1/ha/role", func(w http.ResponseWriter, _ *http.Request) {
		if s.d.HA == nil {
			writeJSON(w, http.StatusOK, HARole{Role: "single"})
			return
		}
		writeJSON(w, http.StatusOK, s.d.HA.role())
	})
	r.Get("/api/v1/ha/status", func(w http.ResponseWriter, _ *http.Request) {
		if s.d.HA == nil {
			writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "ha.unavailable", "high availability is not configured"))
			return
		}
		writeJSON(w, http.StatusOK, s.d.HA.view())
	})
	r.Get("/api/v1/ha/endpoint", func(w http.ResponseWriter, _ *http.Request) {
		if s.d.HA == nil {
			writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "ha.unavailable", "high availability is not configured"))
			return
		}
		writeJSON(w, http.StatusOK, s.d.HA.endpoint())
	})
	r.Post("/api/v1/ha/join/progress", func(w http.ResponseWriter, req *http.Request) {
		var in hajoin.ProgressRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4096)).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, problem(http.StatusBadRequest, "", err.Error()))
			return
		}
		out, err := s.haJoinProgress(in)
		if err != nil {
			var p *ProblemDetails
			code := http.StatusInternalServerError
			if errors.As(err, &p) {
				code = p.Status
			}
			writeJSON(w, code, err)
			return
		}
		writeJSON(w, http.StatusOK, out.Body)
	})
	s.standbyPeerAddress(routeFunc{r}, writeJSON)
	s.standbyLeave(routeFunc{r}, writeJSON)
	s.standbyUpgrade(r)
	standby := func(w http.ResponseWriter, _ *http.Request) {
		d := "this node is the standby of a pair: sign in on the active node"
		if s.d.HA != nil {
			if peer := s.d.HA.role().PeerManagement; peer != "" {
				d += " (" + peer + ")"
			}
		}
		w.Header().Set("Retry-After", "5")
		writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "ha.standby", d))
	}
	s.standbyOS(r, standby)
	r.HandleFunc("/api/*", standby)
	r.HandleFunc("/p/*", standby)
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/api/") {
			standby(w, req)
			return
		}
		s.staticHandler().ServeHTTP(w, req)
	})
	return r
}

// routeFunc adapts a chi router to the one-method router standbyLeave takes.
type routeFunc struct{ r chi.Router }

func (f routeFunc) Post(pattern string, h http.HandlerFunc) { f.r.Post(pattern, h) }
