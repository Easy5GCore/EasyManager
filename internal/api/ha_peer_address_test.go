package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/hostjob/hostjobtest"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/oshost"
	"github.com/Easy5GCore/EasyManager/internal/peeraddr"
)

// peerAddrRig is node a of a pair (peer b: management 192.0.2.21, link 169.254.59.2) with the root job service.
func peerAddrRig(t *testing.T, standby bool) (http.Handler, *oshost.Service, *[]audit.Entry) {
	t.Helper()
	ctl := &fakeCtl{fresh: true, status: ha.Status{Node: "a", Role: ha.RoleActive}, role: hactl.Role{Paired: true, Node: "a", Role: "active"}}
	s, _ := haServer(t, ctl, pairedNode(t, t.TempDir()))
	clock := hostjobtest.NewClock(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	env := &oshost.Env{Sys: &memSys{files: map[string][]byte{}}, StateDir: t.TempDir(), Units: oshost.DefaultUnits(), Now: clock.Now}
	reg := hostjob.NewRegistry()
	oshost.Register(reg, env)
	svc := &oshost.Service{Env: env, Submitter: &hostjob.Submitter{Store: &hostjob.Store{FS: hostjobtest.NewMemFS(), Dir: "/j"}, Registry: reg, Clock: clock}}
	s.d.OS = svc
	var audits []audit.Entry
	s.onAudit = func(e audit.Entry) { audits = append(audits, e) }
	if standby {
		return s.StandbyHandler(), svc, &audits
	}
	return s.Handler(), svc, &audits
}

func postPeerAddr(h http.Handler, remote, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/v1/ha/peer-address", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remote
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestHAPeerAddress(t *testing.T) {
	for _, standby := range []bool{false, true} {
		name := map[bool]string{false: "active", true: "standby"}[standby]
		t.Run(name, func(t *testing.T) {
			h, svc, audits := peerAddrRig(t, standby)
			body := `{"node":"b","management":"192.0.2.99"}`

			// Only the other node's pair-link address may tell this node anything.
			for _, remote := range []string{"192.0.2.21:4000", "169.254.59.1:4000", "203.0.113.5:4000"} {
				if w := postPeerAddr(h, remote, body); w.Code != http.StatusForbidden {
					t.Errorf("from %s: %d %s", remote, w.Code, w.Body)
				}
			}
			if jobs, _ := svc.Submitter.List(); len(jobs) != 0 {
				t.Fatalf("a refused request queued %d jobs", len(jobs))
			}

			w := postPeerAddr(h, "169.254.59.2:4000", body)
			var res peeraddr.AnnouncementResult
			if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.State != "queued" || res.Job == "" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			jobs, _ := svc.Submitter.List()
			if len(jobs) != 1 || jobs[0].Request.Kind != oshost.KindPeerAddr || jobs[0].Request.ID != res.Job {
				t.Fatalf("jobs %+v", jobs)
			}
			var args oshost.PeerAddrArgs
			if json.Unmarshal(jobs[0].Request.Args, &args) != nil || args != (oshost.PeerAddrArgs{Node: "b", Management: "192.0.2.99"}) {
				t.Errorf("args %s", jobs[0].Request.Args)
			}
			if len(*audits) != 1 || (*audits)[0].Action != "ha.peer_address" || (*audits)[0].Actor.IP != "169.254.59.2" {
				t.Errorf("audit %+v", *audits)
			}

			// The peer sends it again (it did not hear the answer): the same job, not a second one.
			if w := postPeerAddr(h, "169.254.59.2:4000", body); w.Code != http.StatusAccepted {
				t.Errorf("repeat: %d %s", w.Code, w.Body)
			}
			if jobs, _ := svc.Submitter.List(); len(jobs) != 1 {
				t.Errorf("the repeat queued %d jobs", len(jobs))
			}

			// Bad requests from the right address.
			for what, b := range map[string]string{
				"node a is this node": `{"node":"a","management":"192.0.2.99"}`,
				"a name":              `{"node":"b","management":"peer.example"}`,
				"this node's own":     `{"node":"b","management":"192.0.2.20"}`,
			} {
				if w := postPeerAddr(h, "169.254.59.2:4000", b); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
					t.Errorf("%s: %d %s", what, w.Code, w.Body)
				}
			}
		})
	}
}

func TestHAPeerAddressAlreadyCurrent(t *testing.T) {
	h, svc, _ := peerAddrRig(t, false)
	w := postPeerAddr(h, "169.254.59.2:4000", `{"node":"b","management":"192.0.2.21"}`)
	var res peeraddr.AnnouncementResult
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.State != "current" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if jobs, _ := svc.Submitter.List(); len(jobs) != 0 {
		t.Errorf("a current address queued %d jobs", len(jobs))
	}
}

func TestHAPeerAddressOnASingleNode(t *testing.T) {
	s, _ := haServer(t, &fakeCtl{}, filepath.Join(t.TempDir(), "node.yaml"))
	s.d.OS = &oshost.Service{}
	if w := postPeerAddr(s.Handler(), "169.254.59.2:4000", `{"node":"b","management":"192.0.2.99"}`); w.Code != http.StatusConflict {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// While the other node has not taken the address, the HA page lists it as an alert; afterwards it is gone.
func TestHAStatusShowsThePendingPeerAddress(t *testing.T) {
	ctl := &fakeCtl{fresh: true, status: ha.Status{Node: "a", Role: ha.RoleActive}}
	s, h := haServer(t, ctl, pairedNode(t, t.TempDir()))
	state := t.TempDir()
	h.PeerAddressNote = func() string { return peeraddr.Note(state) }
	read := func() HAStatusView {
		var v HAStatusView
		if err := json.Unmarshal([]byte(mustJSON(t, h.view())), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	_ = s
	if a := read().Alerts; len(a) != 0 {
		t.Fatalf("alerts %v", a)
	}
	if err := peeraddr.Write(state, peeraddr.Pending{Management: "192.0.2.20", LastError: "connection refused"}); err != nil {
		t.Fatal(err)
	}
	a := read().Alerts
	if len(a) != 1 || !strings.Contains(a[0], "192.0.2.20") || !strings.Contains(a[0], "connection refused") {
		t.Fatalf("alerts %v", a)
	}
	_ = peeraddr.Clear(state)
	if a := read().Alerts; len(a) != 0 {
		t.Errorf("alerts after the peer took it: %v", a)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
