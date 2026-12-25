package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRPFor(t *testing.T) {
	names := []string{"ims.example.net", "*.lab.example.net", "localhost", "easymanager-dev"}
	cases := []struct {
		host   string
		tls    bool
		wantID string
		origin string
	}{
		{"ims.example.net:8443", true, "ims.example.net", "https://ims.example.net:8443"},
		{"IMS.Example.NET:8443", true, "ims.example.net", "https://ims.example.net:8443"},
		{"ims.example.net", true, "ims.example.net", "https://ims.example.net"},
		{"box1.lab.example.net:8443", true, "box1.lab.example.net", "https://box1.lab.example.net:8443"},
		{"a.box1.lab.example.net:8443", true, "", ""}, // wildcard covers one label only
		{"lab.example.net:8443", true, "", ""},
		{"localhost:8443", true, "localhost", "https://localhost:8443"},
		{"192.0.2.220:8443", true, "", ""},
		{"[2001:db8::1]:8443", true, "", ""},
		{"other.example.net:8443", true, "", ""},
		{"ims.example.net:8443", false, "", ""},
		{"", true, "", ""},
		{"easymanager-dev:8443", true, "", ""}, // single label: not a valid passkey host name
	}
	for _, c := range cases {
		rp, here := rpFor(c.host, c.tls, names)
		if rp.ID != c.wantID || rp.Origin != c.origin {
			t.Errorf("%q tls=%v: got %+v, want id %q origin %q", c.host, c.tls, rp, c.wantID, c.origin)
		}
		if here.Available != (c.wantID != "") {
			t.Errorf("%q: available=%v reason=%q", c.host, here.Available, here.Reason)
		}
		if !here.Available && here.Reason == "" {
			t.Errorf("%q: unavailable without a reason", c.host)
		}
	}
	if _, here := rpFor("x:1", true, nil); here.Names == nil {
		t.Error("names must be [] not null")
	}
	_, here := rpFor("192.0.2.220:8443", true, names)
	if want := []string{"ims.example.net", "*.lab.example.net", "localhost"}; strings.Join(here.Names, ",") != strings.Join(want, ",") {
		t.Errorf("usable names = %v, want %v", here.Names, want)
	}
}

func TestEnrolAllowed(t *testing.T) {
	allowed := []string{"GET /api/v1/auth/me", "POST /api/v1/auth/logout", "POST /api/v1/auth/passkeys/options",
		"POST /api/v1/auth/passkeys", "POST /api/v1/auth/totp/confirm", "GET /api/v1/auth/security", "POST /api/v1/auth/login/totp"}
	denied := []string{"GET /api/v1/users", "POST /api/v1/auth/passkeys/3/delete", "PUT /api/v1/auth/policy", "GET /api/v1/ws",
		"POST /api/v1/auth/totp/disable", "GET /grafana/", "POST /api/v1/ims/deploy"}
	for _, mp := range allowed {
		m, p, _ := strings.Cut(mp, " ")
		if !enrolAllowed(httptest.NewRequest(m, p, nil)) {
			t.Errorf("%s should be allowed during enrolment", mp)
		}
	}
	for _, mp := range denied {
		m, p, _ := strings.Cut(mp, " ")
		if enrolAllowed(httptest.NewRequest(m, p, nil)) {
			t.Errorf("%s should be refused during enrolment", mp)
		}
	}
}
