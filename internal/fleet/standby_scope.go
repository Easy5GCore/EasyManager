package fleet

import (
	"context"
	"errors"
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
	// The MMTel Server component of an IMS node (EasyIMS standbyScopeOps): EasyManager upgrades the standby node first.
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/mmtel(/tags)?$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/mmtel/(upgrade|rollback)$`)},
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
	// Cluster metrics (the core only): the metric alert rules read the node's Prometheus; the ePDG and manager hosts' exporters are pushed to both core nodes.
	{http.MethodGet, regexp.MustCompile(`^/api/v1/observability/(query|hosts)$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/observability/hosts/[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)},
	{http.MethodDelete, regexp.MustCompile(`^/api/v1/observability/hosts/[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)},
	// The node's own node-exporter text (EasyIMS, EasyDNS): fed to the core's Prometheus beside the ePDG and manager hosts.
	{http.MethodGet, regexp.MustCompile(`^/api/v1/metrics/node$`)},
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
	resp, _, err := s.productStream(ctx, product+"-"+letter, method, path, rawQuery, contentType, -1, body, nil, 60*time.Second, true)
	if err != nil {
		var ss *StandbyScopeError
		if errors.As(err, &ss) {
			return nil, &InputError{ss.Error()}
		}
		return nil, err
	}
	return resp, nil
}
