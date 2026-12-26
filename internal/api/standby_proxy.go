package api

// A standby node's own pages through EasyManager. A standby of a core, IMS or
// DNS pair serves no sessions, so the console cannot show the product's UI
// for it; it calls /api/v1/standby/{product}/{node}/<node API path> and
// EasyManager forwards the operations of the standby node scope (see
// fleet.StandbyPathAllowed) to that node with the product's owner token.
// Reads need cluster.read; every write (time, host name, TLS, a service
// restart, reboot) needs cluster.control and is audited as standby.call with
// the path and the node's status, never the body.

import (
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

const maxStandbyBody = 1 << 20

func (s *Server) standbyProxy(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := principalFrom(ctx)
	if p == nil {
		writeProblem(w, problem(http.StatusUnauthorized, "", "authentication required"))
		return
	}
	perm := auth.PermClusterRead
	if r.Method != http.MethodGet {
		perm = auth.PermClusterControl
	}
	if !p.Can(perm) {
		writeProblem(w, problem(http.StatusForbidden, "", "missing permission "+string(perm)))
		return
	}
	if s.d.Fleet == nil {
		writeProblem(w, problem(http.StatusServiceUnavailable, "", "the cluster service is not running"))
		return
	}
	product, node := chi.URLParam(r, "product"), chi.URLParam(r, "node")
	path := "/api/v1/" + strings.TrimPrefix(chi.URLParam(r, "*"), "api/v1/")
	if (product != "core" && product != "ims" && product != "dns") || (node != "a" && node != "b") || !fleet.StandbyPathAllowed(r.Method, path) {
		writeProblem(w, problem(http.StatusNotFound, "cluster.standby_path", "not an operation of a standby node's scope"))
		return
	}
	var body io.Reader
	if r.Method != http.MethodGet {
		r.Body = http.MaxBytesReader(w, r.Body, maxStandbyBody)
		body = r.Body
	}
	target := product + "-" + node
	resp, err := s.d.Fleet.StandbyStream(ctx, product, node, r.Method, path, r.URL.RawQuery, r.Header.Get("Content-Type"), body)
	if err != nil {
		if r.Method != http.MethodGet {
			s.auditWrite(ctx, audit.Entry{Action: "standby.call", TargetType: "node", TargetID: target, Result: audit.ResultFailure, Error: err.Error(), Details: map[string]any{"method": r.Method, "path": path}})
		}
		e := s.ownErr(err)
		pd, ok := e.(*ProblemDetails)
		if !ok {
			pd = problem(http.StatusBadGateway, "cluster.standby", e.Error())
		}
		writeProblem(w, pd)
		return
	}
	defer resp.Body.Close()
	if r.Method != http.MethodGet {
		res := audit.ResultSuccess
		if resp.StatusCode >= 400 {
			res = audit.ResultFailure
		}
		s.auditWrite(ctx, audit.Entry{Action: "standby.call", TargetType: "node", TargetID: target, Result: res, Details: map[string]any{"method": r.Method, "path": path, "status": resp.StatusCode}})
	}
	status := resp.StatusCode
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		if resp.Header.Get("Content-Type") != "" && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/problem+json") {
			// The node's own refusal of the token (standby.not_owner, source_not_allowed...): it is not the browser's session.
			writeProblem(w, problem(http.StatusBadGateway, "cluster.standby_token", "the "+product+" node refused EasyManager's owner token (rotated, released, or EasyManager's address is not in the owner record?)"))
			return
		}
	}
	for _, h := range []string{"Content-Type", "Content-Disposition", "Content-Length"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.Copy(w, resp.Body)
}
