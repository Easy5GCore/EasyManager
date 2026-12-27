package api

// The API forwarder for automation (the Claude skill, scripts): GET/POST/PUT/PATCH/DELETE
// /api/v1/products/{core|ims|dns}[-a|-b]/api/v1/<product API path> is forwarded to that product node with EasyManager's
// owner token over the node's pinned certificate. It takes an EasyManager API token (a service account) or a session.
// Reads need cluster.read; writes need cluster.control or products.write; reads of backups, secrets, accounts and
// tokens count as writes. Every write is audited as product.call (who, product, node, method, path, status; never a
// body). Only paths below the product's /api/v1 are forwarded, never its owner endpoints. Request and response bodies
// stream (a backup or an upload is never held whole). A standby node is reached the same way: the path must then be in
// the standby scope (fleet.StandbyPathAllowed). /api/v1/standby/{product}/{node}/... is an alias (standby_proxy.go). The ePDG nodes have their own forwarder, /api/v1/epdg/{a|b}/....

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

const maxProductUpload = 4 << 30

// ProductForwarder sends a call to a product node with EasyManager's owner token (fleet.Service).
type ProductForwarder interface {
	ProductStream(ctx context.Context, seg, method, path, rawQuery, contentType string, contentLength int64, body io.Reader) (*http.Response, *fleet.ConsoleTarget, error)
}

func (s *Server) productForwarder() ProductForwarder {
	if s.d.Products != nil {
		return s.d.Products
	}
	if s.d.Fleet != nil {
		return s.d.Fleet
	}
	return nil
}

func (s *Server) productProxy(w http.ResponseWriter, r *http.Request) {
	s.forwardProduct(w, r, chi.URLParam(r, "product"), chi.URLParam(r, "*"))
}

// forwardProduct is the one forwarder behind /products/{seg}/... and the /standby/{product}/{node}/... alias: seg is the
// product with an optional -a or -b, star the product API path. A node that is the pair's standby is reached through the
// standby scope with the same owner token (fleet.ProductStream picks that by itself).
func (s *Server) forwardProduct(w http.ResponseWriter, r *http.Request, seg, star string) {
	ctx := r.Context()
	p := principalFrom(ctx)
	if p == nil {
		writeProblem(w, problem(http.StatusUnauthorized, "", "authentication required"))
		return
	}
	path, ok := fleet.ProductAPIPath(r.Method, star)
	if !ok {
		writeProblem(w, problem(http.StatusNotFound, "cluster.product_path", "not a product API call EasyManager forwards: the path must be below the product's /api/v1 (and not its owner endpoints)"))
		return
	}
	if r.Header.Get("Upgrade") != "" {
		writeProblem(w, problem(http.StatusBadRequest, "cluster.product_upgrade", "websocket upgrades are not forwarded"))
		return
	}
	write := r.Method != http.MethodGet && r.Method != http.MethodHead
	if !write && fleet.ProductSensitiveRead(path) {
		write = true
	}
	need := "cluster.read"
	allowed := p.Can(auth.PermClusterRead)
	if write {
		need = "cluster.control or products.write"
		allowed = p.Can(auth.PermClusterControl) || p.Can(auth.PermProductsWrite)
	}
	details := map[string]any{"method": r.Method, "path": path, "product": seg}
	if !allowed {
		if write {
			s.auditWrite(ctx, audit.Entry{Action: "product.call", TargetType: "product", TargetID: seg, Result: audit.ResultFailure, Error: "missing permission " + need, Details: details})
		}
		writeProblem(w, problem(http.StatusForbidden, "", "missing permission "+need))
		return
	}
	fw := s.productForwarder()
	if fw == nil {
		writeProblem(w, problem(http.StatusServiceUnavailable, "", "the cluster service is not running"))
		return
	}
	var body io.Reader
	var length int64 = -1
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, maxProductUpload)
		body, length = r.Body, r.ContentLength
	}
	resp, t, err := fw.ProductStream(ctx, seg, r.Method, path, r.URL.RawQuery, r.Header.Get("Content-Type"), length, body)
	if err != nil {
		if write {
			s.auditWrite(ctx, audit.Entry{Action: "product.call", TargetType: "product", TargetID: seg, Result: audit.ResultFailure, Error: err.Error(), Details: details})
		}
		var ss *fleet.StandbyScopeError
		if errors.As(err, &ss) {
			writeProblem(w, problem(http.StatusNotFound, "cluster.standby_path", err.Error()))
			return
		}
		var no *fleet.NotOwnedError
		if errors.As(err, &no) {
			writeProblem(w, problem(http.StatusConflict, "cluster.product_not_owned", err.Error()))
			return
		}
		e := s.ownErr(err)
		pd, ok := e.(*ProblemDetails)
		if !ok {
			pd = problem(http.StatusBadGateway, "cluster.product", e.Error())
		}
		writeProblem(w, pd)
		return
	}
	defer resp.Body.Close()
	if t != nil {
		details["node"] = t.Product + "-" + t.Node
	}
	details["status"] = resp.StatusCode
	if write {
		res := audit.ResultSuccess
		if resp.StatusCode >= 400 {
			res = audit.ResultFailure
		}
		s.auditWrite(ctx, audit.Entry{Action: "product.call", TargetType: "product", TargetID: seg, Result: res, Details: details})
	}
	if resp.StatusCode == http.StatusUnauthorized {
		// the node refused EasyManager's owner token: that is not the caller's token
		writeProblem(w, problem(http.StatusBadGateway, "cluster.product_token", "the product node refused EasyManager's owner token (rotated or released on the node?)"))
		return
	}
	for _, h := range []string{"Content-Type", "Content-Disposition", "Content-Length", "ETag", "X-Backup-SHA256"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	if t != nil {
		w.Header().Set("X-Easy-Product-Node", t.Product+"-"+t.Node)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}
