package fleet

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// The standby node scope (design: api-coverage-audit section 2.6). A standby
// of a core, IMS or DNS pair serves no pages and no sessions, but it answers
// a defined set of the node API to its owner token. EasyManager's console
// calls it for a standby node's own pages (status, services, time, host name,
// reboot, TLS), where the active node's pages are the product's own UI.

// standbyScope are the operations the products serve on a standby (the same
// list in EasyOpen5GS, EasyIMS and EasyDNS: standbyScopeOps in their
// internal/api/standby_scope.go), as method and node API path.
var standbyScope = []struct {
	method string
	re     *regexp.Regexp
}{
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/versions$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/time$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/system/time$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/time/(sync|set)$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/timezones$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/system/host$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/reboot$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/os-updates$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/tls$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/system/tls$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/tls/issue$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/tls/ca\.pem$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/releases$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/releases$`)},
	{http.MethodDelete, regexp.MustCompile(`^/api/v1/system/releases/[A-Za-z0-9][A-Za-z0-9._+-]{0,99}$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/upgrade$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/upgrade$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/upgrade/rollback$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/services$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/services/[A-Za-z0-9@_.:-]{1,128}/action$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/services/[A-Za-z0-9@_.:-]{1,128}/logs$`)},
	// Batch 4: every OS setting of the node (api-coverage-audit section 2.3), the same names on every product.
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/host$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/os-updates/policy$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/system/os-updates/policy$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/os-updates/(apply|restart)$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/shutdown$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/storage$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/storage/grow$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/(swap|sysctl|access|firewall)$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/system/(swap|sysctl|access|firewall)$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/network$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/network/management$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/system/network/management$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/network/(apply|confirm|revert)$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/os-jobs(/[0-9A-Za-z]{26})?$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/os-jobs/[0-9A-Za-z]{26}/(confirm|revert|cancel)$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/logs$`)},
	// Batch 7c: the node's own active alerts, read by the cluster alert engine.
	{http.MethodGet, regexp.MustCompile(`^/api/v1/alerts/active$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/logs/destinations$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/logs/destinations$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/services/[A-Za-z0-9@_.:-]{1,128}/(start|stop|restart|enable|disable)$`)},
	// Batch 7a: the diagnostics and the support bundle of the node (the job files are the state, so a standby serves them).
	{http.MethodGet, regexp.MustCompile(`^/api/v1/diag$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/diag/(ping|traceroute|dig|port|dump|sockets|journal|capture)$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/diag/jobs(/[0-9A-Za-z]{26})?$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/diag/jobs/[0-9A-Za-z]{26}/cancel$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/diag/captures/[0-9A-Za-z]{26}$`)},
	{http.MethodDelete, regexp.MustCompile(`^/api/v1/diag/captures/[0-9A-Za-z]{26}$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/support/bundle$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/support/bundle/[0-9A-Za-z]{26}$`)},
	{http.MethodDelete, regexp.MustCompile(`^/api/v1/support/bundle/[0-9A-Za-z]{26}$`)},
	// Batch 7b: the rendered files and the overrides of the node, read only (the same on every product).
	{http.MethodGet, regexp.MustCompile(`^/api/v1/config/(rendered|rendered/file|overrides)$`)},
}

// StandbyPathAllowed reports whether a standby node serves method on path
// (a node API path with its /api/v1 prefix, no query).
func StandbyPathAllowed(method, path string) bool {
	if strings.Contains(path, "..") || strings.ContainsAny(path, "?#\\") {
		return false
	}
	for _, e := range standbyScope {
		if e.method == method && e.re.MatchString(path) {
			return true
		}
	}
	return false
}

// StandbyStream sends method on path to node letter (a or b) of product
// (core, ims or dns) with EasyManager's owner token for it, over the node's
// pinned certificate, and returns the raw response; the caller closes the
// body. The path must be in the standby scope. The status is the node's own.
func (s *Service) StandbyStream(ctx context.Context, product, letter, method, path, rawQuery, contentType string, body io.Reader) (*http.Response, error) {
	if !StandbyPathAllowed(method, path) {
		return nil, &InputError{"not an operation of a standby node's scope"}
	}
	seg := product + "-" + letter
	t, err := s.ConsoleTarget(ctx, seg)
	if err != nil {
		return nil, err
	}
	if !t.Known || t.Base == "" || t.Pin == "" {
		return nil, &ReachError{fmt.Errorf("the address and certificate of %s node %s are not known yet", productName(product), strings.ToUpper(letter))}
	}
	needs := s.consoleOwner(product)
	s.mu.Lock()
	st := s.owners[needs]
	var tok string
	if st != nil {
		tok = st.token
	}
	s.mu.Unlock()
	if st == nil || needs != product {
		// EasyDNS owned through the core has no token of its own for EasyManager.
		return nil, &NotOwnedError{Product: product, Needs: product}
	}
	cl, err := NewCore(t.Base, t.Pin, tok, 0)
	if err != nil {
		return nil, &InputError{err.Error()}
	}
	cl.HTTP.Timeout = 60 * time.Second
	u := cl.Base + path
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cl.Token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return nil, ownerCallError(productName(product), scrubURLError(err))
	}
	return resp, nil
}
