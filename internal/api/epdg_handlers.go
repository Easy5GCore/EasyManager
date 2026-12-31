package api

// The ePDG's management API through EasyManager: the console's ePDG pages
// call /api/v1/epdg/{node}/<path> and EasyManager forwards it to that node's
// easycore-epdg-api with the node's owner token (which never leaves it). Reads
// need cluster.read; every write (settings, services, backups, restore, HA,
// upgrade, certificates) needs cluster.control and is audited as epdg.call
// with the path and the node's status, never the body.

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

const maxEpdgUpload = 600 << 20

// epdgNodePath is the node API path of the wildcard: the console's pages write it with or without the node API's own
// /api/v1 prefix (epdgFetch(node, "/api/v1/status") and epdgFetch(node, "status")), and both mean the same call.
func epdgNodePath(star string) string {
	return "/api/v1/" + strings.TrimPrefix(star, "api/v1/")
}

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
	path := epdgNodePath(chi.URLParam(r, "*"))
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

// epdgLive answers the same JSON the websocket topics status:epdg-<what> carry (the page's first read, and its
// fallback poll while the socket is down). It reads the pair's active node and falls back to the other.
func (s *Server) epdgLive(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p == nil {
		writeProblem(w, problem(http.StatusUnauthorized, "", "authentication required"))
		return
	}
	if !p.Can(auth.PermClusterRead) {
		writeProblem(w, problem(http.StatusForbidden, "", "missing permission "+string(auth.PermClusterRead)))
		return
	}
	what := chi.URLParam(r, "what")
	if s.d.Fleet == nil || !fleet.EpdgLiveWhat(what) {
		writeProblem(w, problem(http.StatusNotFound, "cluster.epdg_live", "not an ePDG live view (clients, sessions, stats, health, buckets)"))
		return
	}
	v, err := s.epdgReader().Produce(r.Context(), what)
	if err != nil {
		e := s.ownErr(err)
		pd, ok := e.(*ProblemDetails)
		if !ok {
			pd = problem(http.StatusBadGateway, "cluster.epdg", e.Error())
		}
		writeProblem(w, pd)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// epdgReader is the one reader (it remembers which node answered last) shared by the REST view and the sockets.
func (s *Server) epdgReader() *fleet.EpdgReader {
	s.epdgOnce.Do(func() {
		s.epdgRd = &fleet.EpdgReader{C: s.d.Fleet, Control: s.d.Fleet.ControlActive, Calls24: s.d.Fleet.Calls24}
	})
	return s.epdgRd
}

// StartEpdgLive installs the ePDG live topics on the hub: polled at 2 s while subscribed.
func (s *Server) StartEpdgLive() {
	if s.d.Hub == nil || s.d.Fleet == nil {
		return
	}
	s.d.Hub.HandleTopics(fleet.TopicEpdgPrefix, fleet.LiveStarter(s.epdgReader(), fleet.EpdgLivePeriod))
}
