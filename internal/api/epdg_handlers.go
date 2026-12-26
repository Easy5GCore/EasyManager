package api

// The ePDG's management API through EasyManager: the console's ePDG pages
// call /api/v1/epdg/{node}/<path> and EasyManager forwards it to that node's
// easycore-epdg-api with the node's owner token (which never leaves it). Reads
// need cluster.read; every write (settings, services, backups, restore, HA,
// upgrade, certificates) needs cluster.control and is audited as epdg.call
// with the path and the node's status, never the body.

import (
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

const maxEpdgUpload = 600 << 20

func (s *Server) epdgProxy(w http.ResponseWriter, r *http.Request) {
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
	node := chi.URLParam(r, "node")
	path := "/api/v1/" + chi.URLParam(r, "*")
	if (node != "a" && node != "b") || !fleet.EpdgPathAllowed(r.Method, path) {
		writeProblem(w, problem(http.StatusNotFound, "cluster.epdg_path", "not an ePDG API call EasyManager forwards"))
		return
	}
	body := io.Reader(nil)
	if r.Method != http.MethodGet {
		r.Body = http.MaxBytesReader(w, r.Body, maxEpdgUpload)
		body = r.Body
	}
	resp, err := s.d.Fleet.EpdgStream(ctx, node, r.Method, path, r.URL.RawQuery, r.Header.Get("Content-Type"), body)
	if err != nil {
		if r.Method != http.MethodGet {
			s.auditWrite(ctx, audit.Entry{Action: "epdg.call", TargetType: "epdg-node", TargetID: node, Result: audit.ResultFailure, Error: err.Error(), Details: map[string]any{"method": r.Method, "path": path}})
		}
		e := s.ownErr(err)
		pd, ok := e.(*ProblemDetails)
		if !ok {
			pd = problem(http.StatusBadGateway, "cluster.epdg", e.Error())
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
		s.auditWrite(ctx, audit.Entry{Action: "epdg.call", TargetType: "epdg-node", TargetID: node, Result: res, Details: map[string]any{"method": r.Method, "path": path, "status": resp.StatusCode}})
	}
	status := resp.StatusCode
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		// the node refused EasyManager's token: that is not the browser's session
		writeProblem(w, problem(http.StatusBadGateway, "cluster.epdg_token", "the ePDG node refused EasyManager's owner token (rotated or released on the node?)"))
		return
	}
	for _, h := range []string{"Content-Type", "Content-Disposition", "Content-Length", "X-Backup-SHA256"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.Copy(w, resp.Body)
}
