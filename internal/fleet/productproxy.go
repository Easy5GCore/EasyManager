package fleet

// The API forwarder for automation: after hand-over the products refuse writes from anyone but EasyManager, so the
// Claude skill and any other automation drive every product setting through EasyManager's own API
// (/api/v1/products/{core|ims|dns}[-a|-b]/api/v1/...), authenticated with an EasyManager API token (a service account).
// EasyManager forwards the call to the product node with its owner token over the node's pinned certificate. The console
// proxy (/p/...) cannot do this: it is for browser sessions and signs people in with the product's SSO.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// StandbyScopeError: the node is the pair's standby and the call is outside the operations a standby serves.
type StandbyScopeError struct{ Product, Node string }

func (e *StandbyScopeError) Error() string {
	return fmt.Sprintf("%s node %s is the standby: not an operation of a standby node's scope", productName(e.Product), strings.ToUpper(e.Node))
}

// ProductAPIPath normalises the path of the wildcard (with or without the product API's own /api/v1 prefix) and says
// whether EasyManager forwards the call: only below the product's /api/v1, never with an escape (.., %, ?, #, \, //,
// a control character) and never the owner endpoints, which EasyManager itself calls and nobody else may use to take
// the node away from it.
func ProductAPIPath(method, star string) (string, bool) {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return "", false
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(star, "/"), "api/v1/")
	if rest == "" || strings.HasPrefix(rest, "/") || strings.Contains(star, "..") || strings.Contains(star, "//") || strings.ContainsAny(rest, "?#\\%") {
		return "", false
	}
	for _, r := range rest {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	if rest == "owner" || strings.HasPrefix(rest, "owner/") {
		return "", false
	}
	return "/api/v1/" + rest, true
}

// ProductSensitiveRead says whether a GET needs the write permission: backups, secrets, accounts and tokens hold
// material a plain cluster.read must not reach through the owner token (a support bundle holds the configuration, a capture
// holds subscriber traffic).
func ProductSensitiveRead(path string) bool {
	rest := strings.TrimPrefix(path, "/api/v1/")
	for _, p := range []string{"backup", "backups", "secrets", "service-accounts", "users", "tokens", "audit", "support", "diag/captures"} {
		if rest == p || strings.HasPrefix(rest, p+"/") {
			return true
		}
	}
	return false
}

// ProductStream sends a request to a product node (seg: core, ims or dns, with -a or -b for a node; none: the pair's
// active node) with EasyManager's owner token for that product, and returns the raw response; the caller closes the
// body. Neither the request body nor the response is buffered. The node's status is returned as it is.
func (s *Service) ProductStream(ctx context.Context, seg, method, path, rawQuery, contentType string, contentLength int64, body io.Reader) (*http.Response, *ConsoleTarget, error) {
	return s.productStream(ctx, seg, method, path, rawQuery, contentType, contentLength, body, nil, 0, true)
}

// productStream is ProductStream with extra request headers (a release upload carries its sha256 and signature), a
// timeout (0: none) and scoped: refuse a standby node any call outside the standby scope (the API forwarder). The
// orchestrator itself passes false.
func (s *Service) productStream(ctx context.Context, seg, method, path, rawQuery, contentType string, contentLength int64, body io.Reader, hdr http.Header, timeout time.Duration, scoped bool) (*http.Response, *ConsoleTarget, error) {
	m := consoleSeg.FindStringSubmatch(seg)
	if m == nil {
		return nil, nil, &InputError{"unknown product: use core, ims or dns, with -a or -b for a node"}
	}
	product := m[1]
	s.mu.Lock()
	st := s.owners[product]
	var tok string
	if st != nil {
		tok = st.token
	}
	s.mu.Unlock()
	if st == nil {
		return nil, nil, &NotOwnedError{Product: product, Needs: product}
	}
	t, err := s.ConsoleTarget(ctx, seg)
	if err != nil {
		return nil, nil, err
	}
	if !t.Known || t.Base == "" || t.Pin == "" {
		return nil, t, &ReachError{fmt.Errorf("the address and certificate of %s node %s are not known yet", productName(product), strings.ToUpper(t.Node))}
	}
	if t.Standby && scoped {
		// A standby node serves only its own scope (standby_scope.go), with short operations.
		if !StandbyPathAllowed(method, path) {
			return nil, t, &StandbyScopeError{Product: product, Node: t.Node}
		}
	}
	hc, err := PinnedClient(t.Pin, timeout)
	if err != nil {
		return nil, t, &ReachError{err}
	}
	u := strings.TrimSuffix(t.Base, "/") + path
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, t, err
	}
	if body != nil && contentLength >= 0 {
		req.ContentLength = contentLength
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json, */*")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, t, &ReachError{scrubURLError(err)}
	}
	return resp, t, nil
}
