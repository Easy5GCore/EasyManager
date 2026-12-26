package fleet

import (
	"net/http"
	"testing"
)

// The OS settings every node offers (Batch 4) must pass EasyManager's three forwarders: the products' API forwarder
// (every pair node), the standby node scope and the ePDG's console path list.
func TestBatch4OSPathsAreForwarded(t *testing.T) {
	type c struct{ method, path string }
	var all = []c{
		{"GET", "/system/host"}, {"PUT", "/system/host"}, {"GET", "/system/time"}, {"PUT", "/system/time"}, {"POST", "/system/time/set"}, {"POST", "/system/time/sync"},
		{"GET", "/system/versions"}, {"GET", "/system/os-updates"}, {"POST", "/system/os-updates/apply"}, {"POST", "/system/os-updates/restart"},
		{"GET", "/system/os-updates/policy"}, {"PUT", "/system/os-updates/policy"}, {"POST", "/system/reboot"}, {"POST", "/system/shutdown"},
		{"GET", "/system/storage"}, {"POST", "/system/storage/grow"}, {"GET", "/system/swap"}, {"PUT", "/system/swap"}, {"GET", "/system/sysctl"}, {"PUT", "/system/sysctl"},
		{"GET", "/system/access"}, {"PUT", "/system/access"}, {"GET", "/system/firewall"}, {"PUT", "/system/firewall"},
		{"GET", "/system/network/management"}, {"PUT", "/system/network/management"},
		{"GET", "/system/hostjobs"}, {"GET", "/system/hostjobs/01ARZ3NDEKTSV4RRFFQ69G5FAV"}, {"POST", "/system/hostjobs/01ARZ3NDEKTSV4RRFFQ69G5FAV/confirm"},
		{"POST", "/system/hostjobs/01ARZ3NDEKTSV4RRFFQ69G5FAV/revert"}, {"GET", "/logs"}, {"GET", "/logs/destinations"}, {"PUT", "/logs/destinations"},
		{"GET", "/services"}, {"POST", "/services/chrony/restart"},
	}
	for _, x := range all {
		if p, ok := ProductAPIPath(x.method, x.path); !ok || p != "/api/v1"+x.path {
			t.Errorf("the products' forwarder refuses %s %s", x.method, x.path)
		}
		if !EpdgPathAllowed(x.method, "/api/v1"+x.path) {
			t.Errorf("the ePDG forwarder refuses %s %s", x.method, x.path)
		}
		if !StandbyPathAllowed(x.method, "/api/v1"+x.path) && x.path != "/system/time" && x.path != "/system/os-updates" {
			// the pre-Batch-4 entries are checked by the existing test; every new one must be in the standby scope
			if x.method != http.MethodGet || x.path != "/system/versions" {
				t.Errorf("the standby scope refuses %s %s", x.method, x.path)
			}
		}
	}
	// the owner calls stay closed
	if _, ok := ProductAPIPath("PUT", "/owner"); ok {
		t.Error("owner is forwarded")
	}
}
