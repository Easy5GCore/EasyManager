package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
)

type fakeStandbyAuth struct{ calls int }

func (f *fakeStandbyAuth) VerifyStandbyToken(_ context.Context, tok, _ string) (*auth.Principal, error) {
	f.calls++
	switch tok {
	case "em_good":
		return &auth.Principal{UserID: 3, Username: "skill", Via: "token", Permissions: map[auth.Permission]bool{auth.PermSystemWrite: true}}, nil
	case "em_ro":
		return &auth.Principal{UserID: 4, Username: "viewer", Via: "token", Permissions: map[auth.Permission]bool{auth.PermSystemRead: true}}, nil
	case "em_slow":
		return nil, auth.ErrRateLimited
	}
	return nil, &auth.TokenError{Reason: "invalid"}
}

func leaveStandbyRig(t *testing.T, role string) (http.Handler, *Server, *[]audit.Entry) {
	t.Helper()
	ctl := &fakeCtl{fresh: true, status: ha.Status{Node: "b", Role: ha.Role(role)}, role: hactl.Role{Paired: true, Node: "b", Role: role, PeerManagement: "192.0.2.20"}}
	s, _ := haServer(t, ctl, pairedNode(t, t.TempDir()))
	s.d.StandbyAuth = &fakeStandbyAuth{}
	var audits []audit.Entry
	s.onAudit = func(e audit.Entry) { audits = append(audits, e) }
	return s.StandbyHandler(), s, &audits
}

func postLeave(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/v1/ha/leave", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// A standby leaves the pair with an API token that holds system.write (M-08).
func TestStandbyLeaveByToken(t *testing.T) {
	h, s, audits := leaveStandbyRig(t, "standby")
	const ok = `{"confirm":"LEAVE"}`
	for name, tc := range map[string]struct {
		token, body string
		code        int
	}{
		"no token":        {"", ok, 401},
		"unknown token":   {"em_nope", ok, 401},
		"read-only token": {"em_ro", ok, 403},
		"rate limited":    {"em_slow", ok, 429},
		"no confirmation": {"em_good", `{"confirm":"yes"}`, 422},
		"unknown field":   {"em_good", `{"confirm":"LEAVE","x":1}`, 400},
	} {
		if w := postLeave(h, tc.token, tc.body); w.Code != tc.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if _, err := os.Stat(s.d.HA.Exchange.RequestPath()); err == nil {
		t.Fatal("a refused request reached the helper")
	}
	w := postLeave(h, "em_good", `{"confirm":"LEAVE","force":true}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("leave: %d %s", w.Code, w.Body)
	}
	b, err := os.ReadFile(s.d.HA.Exchange.RequestPath())
	if err != nil || !strings.Contains(string(b), `"action":"leave"`) || !strings.Contains(string(b), `"force":true`) || !strings.Contains(string(b), `"by":"skill"`) {
		t.Fatalf("request: %v %s", err, b)
	}
	// A second one while the first waits for the helper is busy.
	if w := postLeave(h, "em_good", ok); w.Code != http.StatusConflict {
		t.Errorf("second: %d", w.Code)
	}
	var got []string
	for _, e := range *audits {
		got = append(got, e.Action+"/"+e.Result)
	}
	want := "ha.leave.auth_failed/denied,ha.leave.auth_failed/denied,ha.leave/success,ha.leave/failure"
	if strings.Join(got, ",") != want {
		t.Errorf("audits %v", got)
	}
	sp, err := os.ReadFile(audit.SpoolPath(s.d.Config.StateDir))
	if err != nil || strings.Count(string(sp), "\n") != len(got) || strings.Contains(string(sp), "em_good") {
		t.Errorf("spool: %v %s", err, sp)
	}
}

// The active node never leaves through the standby route.
func TestStandbyLeaveRefusedOnActive(t *testing.T) {
	h, _, _ := leaveStandbyRig(t, "active")
	if w := postLeave(h, "em_good", `{"confirm":"LEAVE"}`); w.Code != http.StatusConflict {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// POST /ha/reseed asks the controller (M-09).
func TestHAReseed(t *testing.T) {
	ctl := &fakeCtl{fresh: true, accepted: true, reason: "the standby archives its data and asks for a re-seed",
		role: hactl.Role{Paired: true, Node: "a", Role: "active"}, status: ha.Status{Node: "a", Role: ha.RoleActive}}
	s, _ := haServer(t, ctl, pairedNode(t, t.TempDir()))
	var audits []audit.Entry
	s.onAudit = func(e audit.Entry) { audits = append(audits, e) }
	h := s.Handler()
	if rec := as(h, []auth.Permission{auth.PermSystemRead}, "POST", "/api/v1/ha/reseed", nil); rec.Code != http.StatusForbidden || ctl.reseeded != 0 {
		t.Fatalf("read-only: %d", rec.Code)
	}
	if rec := as(h, []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/reseed", nil); rec.Code != 200 || ctl.reseeded != 1 || !strings.Contains(rec.Body.String(), "re-seed") {
		t.Fatalf("reseed: %d %s", rec.Code, rec.Body)
	}
	ctl.accepted, ctl.reason = false, "the standby is not attached"
	if rec := as(h, []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/reseed", nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "ha.reseed_refused") {
		t.Fatalf("refused: %d %s", rec.Code, rec.Body)
	}
	if len(audits) != 2 || audits[0].Action != "ha.reseed" || audits[0].Result != audit.ResultSuccess || audits[1].Result != audit.ResultFailure {
		t.Errorf("audits %+v", audits)
	}
	// A single node has nothing to reseed.
	s2, _ := haServer(t, &fakeCtl{}, t.TempDir()+"/node.yaml")
	if rec := as(s2.Handler(), []auth.Permission{auth.PermSystemWrite}, "POST", "/api/v1/ha/reseed", nil); rec.Code != http.StatusConflict {
		t.Errorf("single: %d %s", rec.Code, rec.Body)
	}
}
