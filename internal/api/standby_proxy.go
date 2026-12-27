package api

// /api/v1/standby/{product}/{node}/<node API path> is a thin alias of the one product forwarder
// (product_handlers.go: /products/{product}-{node}/...), kept because the web console and the guides use it. It adds
// one rule: the path must be in the standby node scope (fleet.StandbyPathAllowed), whichever role the node has now.
// Permissions, the sensitive-path rules, audit (product.call) and error mapping are the forwarder's.

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

func (s *Server) standbyProxy(w http.ResponseWriter, r *http.Request) {
	product, node, star := chi.URLParam(r, "product"), chi.URLParam(r, "node"), chi.URLParam(r, "*")
	path := "/api/v1/" + strings.TrimPrefix(star, "api/v1/")
	if (product != "core" && product != "ims" && product != "dns") || (node != "a" && node != "b") || !fleet.StandbyPathAllowed(r.Method, path) {
		if principalFrom(r.Context()) == nil {
			writeProblem(w, problem(http.StatusUnauthorized, "", "authentication required"))
			return
		}
		writeProblem(w, problem(http.StatusNotFound, "cluster.standby_path", "not an operation of a standby node's scope"))
		return
	}
	s.forwardProduct(w, r, product+"-"+node, star)
}
