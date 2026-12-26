package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/hostjob/hostjobtest"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/hostinfo"
	"github.com/Easy5GCore/EasyManager/internal/oshost"
)

// memSys is the host for the API tests: only the files matter here.
type memSys struct{ files map[string][]byte }

func (m *memSys) Read(p string) ([]byte, error) {
	if b, ok := m.files[p]; ok {
		return b, nil
	}
	return nil, os.ErrNotExist
}
func (m *memSys) Write(p string, d []byte, _ os.FileMode) error          { m.files[p] = d; return nil }
func (m *memSys) Remove(p string) error                                  { delete(m.files, p); return nil }
func (m *memSys) Rename(a, b string) error                               { m.files[b] = m.files[a]; return nil }
func (m *memSys) Size(p string) int64                                    { return int64(len(m.files[p])) }
func (m *memSys) Run(context.Context, string, ...string) ([]byte, error) { return nil, nil }

type osRig struct {
	t     *testing.T
	h     http.Handler
	svc   *oshost.Service
	clock *hostjobtest.Clock
	perms map[auth.Permission]bool
	local string
	state string
	fleet *fakeAnnouncer
}

func (f *fakeAnnouncer) AnnounceCallers(context.Context) error { f.calls++; return f.err }

type fakeAnnouncer struct {
	err   error
	calls int
}

func newOSRig(t *testing.T) *osRig {
	t.Helper()
	r := &osRig{t: t, perms: map[auth.Permission]bool{auth.PermSystemRead: true, auth.PermSystemWrite: true, auth.PermSystemPower: true}, local: "192.0.2.10:8443", state: t.TempDir()}
	r.clock = hostjobtest.NewClock(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	env := &oshost.Env{Sys: &memSys{files: map[string][]byte{}}, StateDir: r.state, ConfigPath: "/etc/easymanager/easymanager.yaml", Units: oshost.DefaultUnits(), Now: r.clock.Now}
	reg := hostjob.NewRegistry()
	oshost.Register(reg, env)
	r.svc = &oshost.Service{Env: env, Submitter: &hostjob.Submitter{Store: &hostjob.Store{FS: hostjobtest.NewMemFS(), Dir: "/j"}, Registry: reg, Clock: r.clock},
		Reader: func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no host") }}
	r.fleet = &fakeAnnouncer{}
	netExec := fakeExec(func(name string, args ...string) ([]byte, error) {
		if name == "ip" {
			return []byte("default via 192.0.2.1 dev ens18\n"), nil
		}
		return nil, errors.New("no host")
	})
	srv := &Server{d: Deps{OS: r.svc, Config: appconfig.Config{HTTP: appconfig.HTTP{Listen: "192.0.2.10:8443"}}, Now: r.clock.Now, Announcer: r.fleet, NetExec: netExec}}
	readHostOld := readHost
	t.Cleanup(func() { readHost = readHostOld })
	readHost = func() hostinfo.Info {
		return hostinfo.Info{Interfaces: []hostinfo.Interface{{Name: "ens18", Up: true, Addresses: []string{"192.0.2.10/24"}}}}
	}
	cr := chi.NewRouter()
	cr.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			ctx := context.WithValue(q.Context(), principalKey, &auth.Principal{Username: "admin", Permissions: r.perms})
			ctx = context.WithValue(ctx, requestInfoKey, requestInfo{local: &net.TCPAddr{IP: net.ParseIP(strings.Split(r.local, ":")[0]), Port: 8443}})
			next.ServeHTTP(w, q.WithContext(ctx))
		})
	})
	cr.Route("/api/v1", func(ar chi.Router) {
		srv.api = humachi.New(ar, huma.DefaultConfig("t", "1"))
		srv.registerOS()
	})
	r.h = cr
	return r
}

func (r *osRig) do(method, path string, body any) (int, []byte) {
	r.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, "/api/v1"+path, rd)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	return w.Code, w.Body.Bytes()
}

func TestOSOperationsAndPermissions(t *testing.T) {
	r := newOSRig(t)
	r.perms = map[auth.Permission]bool{auth.PermSystemRead: true}
	for _, c := range []struct {
		m, p string
		b    any
	}{
		{"PUT", "/system/host", map[string]any{"hostname": "a"}}, {"POST", "/system/time/sync", nil}, {"PUT", "/system/firewall", map[string]any{"mode": "off"}},
		{"PUT", "/system/access", map[string]any{"ssh": map[string]any{"password_auth": true, "root_login": "no"}, "users": []any{}}}, {"POST", "/system/os-updates/apply", nil},
		{"PUT", "/system/sysctl", map[string]any{"values": map[string]string{}}}, {"PUT", "/system/swap", map[string]any{"enabled": false}},
		{"PUT", "/logs/destinations", map[string]any{"destinations": []any{}}}, {"PUT", "/system/settings", map[string]any{}},
		{"PUT", "/system/network/management", map[string]any{"management": map[string]any{"interface": "ens18", "dhcp": true}}}, {"POST", "/services/chrony/restart", nil},
	} {
		if code, _ := r.do(c.m, c.p, c.b); code != http.StatusForbidden {
			t.Errorf("%s %s with system.read only: %d, want 403", c.m, c.p, code)
		}
	}
	// reboot and shutdown need system.power, which system.write does not give
	r.perms = map[auth.Permission]bool{auth.PermSystemRead: true, auth.PermSystemWrite: true}
	for _, p := range []string{"/system/reboot", "/system/shutdown"} {
		if code, _ := r.do("POST", p, map[string]any{}); code != http.StatusForbidden {
			t.Errorf("%s with system.write only: %d, want 403", p, code)
		}
	}
	r.perms = map[auth.Permission]bool{auth.PermSystemRead: true, auth.PermSystemWrite: true, auth.PermSystemPower: true}
	if code, b := r.do("POST", "/system/reboot", map[string]any{}); code != http.StatusAccepted {
		t.Errorf("reboot on a single node: %d %s", code, b)
	}
}

func TestFirewallPutQueuesAConfirmJob(t *testing.T) {
	r := newOSRig(t)
	code, b := r.do("PUT", "/system/firewall", map[string]any{"mode": "scoped", "management_from": []string{"192.0.2.0/24"}})
	if code != http.StatusAccepted {
		t.Fatalf("%d %s", code, b)
	}
	var ref HostJobRef
	_ = json.Unmarshal(b, &ref)
	if !ref.ConfirmRequired || ref.ConfirmSeconds != 120 || ref.JobID == "" || ref.Kind != "os.firewall" {
		t.Errorf("ref %+v", ref)
	}
	if code, b := r.do("PUT", "/system/firewall", map[string]any{"mode": "scoped"}); code != http.StatusUnprocessableEntity {
		t.Errorf("a scoped firewall with no networks: %d %s", code, b)
	}
	if code, _ := r.do("PUT", "/system/sysctl", map[string]any{"values": map[string]string{"kernel.core_pattern": "x"}}); code != http.StatusUnprocessableEntity {
		t.Errorf("a refused sysctl key: %d", code)
	}
	if code, b := r.do("GET", "/system/hostjobs/"+ref.JobID, nil); code != 200 || !strings.Contains(string(b), `"queued"`) {
		t.Errorf("job view %d %s", code, b)
	}
}

// Re-addressing: the new address is announced BEFORE the job is queued; a refusal stops the change; the confirm is
// accepted only on the new address.
func TestManagementReaddressOrderAndConfirmAddress(t *testing.T) {
	r := newOSRig(t)
	body := map[string]any{"management": map[string]any{"interface": "ens18", "addresses": []string{"192.0.2.60/24"}, "gateway": "192.0.2.1"}}
	r.fleet.err = errors.New("these products did not accept EasyManager's new addresses: ims: 500")
	code, b := r.do("PUT", "/system/network/management", body)
	if code != http.StatusConflict || !strings.Contains(string(b), "nothing was changed") {
		t.Fatalf("a product refused: %d %s", code, b)
	}
	if all, _ := r.svc.Submitter.List(); len(all) != 0 {
		t.Fatalf("a job was queued although a product refused the new address")
	}
	if c := oshost.LoadCallers(r.state); len(c.Add) != 0 {
		t.Errorf("callers left behind: %+v", c)
	}
	r.fleet.err = nil
	code, b = r.do("PUT", "/system/network/management", body)
	if code != http.StatusAccepted {
		t.Fatalf("%d %s", code, b)
	}
	var ref HostJobRef
	_ = json.Unmarshal(b, &ref)
	if r.fleet.calls != 2 || len(ref.ConfirmOn) != 1 || ref.ConfirmOn[0] != "192.0.2.60" || !ref.ConfirmRequired {
		t.Errorf("announce calls %d, ref %+v", r.fleet.calls, ref)
	}
	// the job is "awaiting_confirm" (the root helper applied it)
	st := hostjob.State{ID: ref.JobID, Kind: "net.mgmt", Status: hostjob.AwaitingConfirm}
	dl := r.clock.Now().Add(120 * time.Second)
	st.ConfirmDeadline = &dl
	sb, _ := json.Marshal(st)
	_ = r.svc.Submitter.Store.FS.WriteFileAtomic("/j/"+ref.JobID+".state.json", sb, 0o644)
	r.local = "192.0.2.10:8443" // the confirm arrives on the OLD address
	if code, b := r.do("POST", "/system/hostjobs/"+ref.JobID+"/confirm", nil); code != http.StatusConflict || !strings.Contains(string(b), "192.0.2.60") {
		t.Errorf("a confirm on the old address: %d %s", code, b)
	}
	r.local = "192.0.2.60:8443"
	if code, b := r.do("POST", "/system/hostjobs/"+ref.JobID+"/confirm", nil); code != http.StatusAccepted {
		t.Errorf("a confirm on the new address: %d %s", code, b)
	}
	if c := oshost.LoadCallers(r.state); len(c.Remove) != 1 || c.Remove[0] != "192.0.2.10" {
		t.Errorf("the old address must leave the callers after the confirm: %+v", c)
	}
	// and after the deadline it is refused
	r.clock.Advance(3 * time.Minute)
	if code, _ := r.do("POST", "/system/hostjobs/"+ref.JobID+"/confirm", nil); code != http.StatusConflict {
		t.Errorf("an expired confirm: %d", code)
	}
}

type fakeExec func(name string, args ...string) ([]byte, error)

func (f fakeExec) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	return f(name, args...)
}
