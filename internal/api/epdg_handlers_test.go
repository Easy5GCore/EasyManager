package api

import "testing"

func TestEpdgNodePathAcceptsBothSpellings(t *testing.T) {
	for in, want := range map[string]string{
		"api/v1/status": "/api/v1/status", "status": "/api/v1/status", "settings/epdg": "/api/v1/settings/epdg",
		"api/v1/epdg/clients/001010000000001/diag": "/api/v1/epdg/clients/001010000000001/diag", "epdg/metrics": "/api/v1/epdg/metrics",
	} {
		if got := epdgNodePath(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}
