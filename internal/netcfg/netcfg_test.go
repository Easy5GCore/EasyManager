package netcfg

import (
	"context"
	"errors"
	"flag"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func sample() appconfig.Network {
	return appconfig.Network{
		Mode:            appconfig.NetworkL3,
		Transit:         appconfig.NetworkTransit{Interface: "ens19", Address: "198.51.100.2/24", Gateway: "198.51.100.1", MTU: 1400},
		ServiceAddress:  "203.0.113.30/32",
		ServiceNetworks: []string{"203.0.113.0/25", "203.0.113.128/25"},
		OSPF:            appconfig.NetworkOSPF{Area: "0.0.0.0"},
	}
}

func TestRenderGolden(t *testing.T) {
	files := Render(sample(), "manager")
	if len(files) != 6 {
		t.Fatalf("%d files", len(files))
	}
	for _, f := range files {
		g := filepath.Join("testdata", strings.ReplaceAll(strings.TrimPrefix(f.Path, "/"), "/", "__"))
		if *update {
			if err := os.WriteFile(g, []byte(f.Content), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(g)
		if err != nil {
			t.Fatalf("%s: %v (go test ./internal/netcfg -update)", g, err)
		}
		if string(want) != f.Content {
			t.Errorf("%s differs from %s:\n%s", f.Path, g, f.Content)
		}
	}
}

func TestRenderRules(t *testing.T) {
	var all string
	for _, f := range Render(sample(), "manager") {
		all += f.Content
	}
	for _, want := range []string{
		"LinkLocalAddressing=no", "IPv6AcceptRA=no", "Table=200", "Priority=90", "Priority=91", "Priority=100",
		"From=203.0.113.30/32", "To=198.51.100.0/24", "ip ospf priority 0", "ip ospf network broadcast", "ip ospf mtu-ignore",
		"ip prefix-list SVC-NETS seq 5 permit 203.0.113.0/25 ge 32", "set src 203.0.113.30", "ospf router-id 198.51.100.2",
		"ManageForeignRoutes=no", "ip protocol ospf route-map OSPF-IMPORT",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(all, "0.0.0.0/0") || strings.Contains(all, "192.0.2.10") {
		t.Error("a default route or a management address is rendered")
	}
	m := sample()
	m.Transit.MTU = 0
	if got := Render(m, "x"); len(got) != 5 {
		t.Errorf("no MTU: %d files", len(got))
	}
	if Render(appconfig.Network{Mode: appconfig.NetworkManagementOnly}, "x") != nil {
		t.Error("management-only renders files")
	}
}

func TestValidate(t *testing.T) {
	mgmt := []string{"192.0.2.0/24"}
	cases := map[string]func(n *appconfig.Network){
		"mode":                    func(n *appconfig.Network) { n.Mode = "bridged" },
		"interface":               func(n *appconfig.Network) { n.Transit.Interface = "bad name!" },
		"transit.address":         func(n *appconfig.Network) { n.Transit.Address = "198.51.100.2" },
		"prefix length":           func(n *appconfig.Network) { n.Transit.Address = "198.51.100.2/31" },
		"gateway":                 func(n *appconfig.Network) { n.Transit.Gateway = "203.0.113.1" },
		"itself":                  func(n *appconfig.Network) { n.Transit.Gateway = "198.51.100.2" },
		"mtu":                     func(n *appconfig.Network) { n.Transit.MTU = 100 },
		"area":                    func(n *appconfig.Network) { n.OSPF.Area = "backbone" },
		"/32":                     func(n *appconfig.Network) { n.ServiceAddress = "203.0.113.0/24" },
		"inside the transit":      func(n *appconfig.Network) { n.ServiceAddress = "198.51.100.9/32" },
		"inside the management":   func(n *appconfig.Network) { n.ServiceAddress = "192.0.2.77/32" },
		"at least one":            func(n *appconfig.Network) { n.ServiceNetworks = nil },
		"never a default":         func(n *appconfig.Network) { n.ServiceNetworks = []string{"0.0.0.0/0"} },
		"overlaps the management": func(n *appconfig.Network) { n.ServiceNetworks = []string{"192.0.2.0/25"} },
		"overlaps the transit":    func(n *appconfig.Network) { n.ServiceNetworks = []string{"198.51.100.0/24"} },
		"twice":                   func(n *appconfig.Network) { n.ServiceNetworks = []string{"203.0.113.0/25", "203.0.113.5/25"} },
	}
	for want, mut := range cases {
		n := sample()
		mut(&n)
		err := n.Validate(mustPrefixes(mgmt))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", want, err)
		}
	}
	if err := sample().Validate(mustPrefixes(mgmt)); err != nil {
		t.Errorf("the sample is valid: %v", err)
	}
	if err := (appconfig.Network{}).Validate(nil); err != nil {
		t.Errorf("empty = management-only: %v", err)
	}
	b := sample()
	b.ServiceAddress = "203.0.113.30"
	if n := b.Normalized(); n.ServiceAddress != "203.0.113.30/32" {
		t.Errorf("a bare address is a /32: %q", n.ServiceAddress)
	}
}

// --- the helper with a fake host

type fakeClock struct {
	now time.Time
	mu  sync.Mutex
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) Sleep(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeExec struct {
	calls   []string
	failOn  string
	addrs   string
	routes  string
	vtysh   map[string]string
	timerUp bool
}

func (f *fakeExec) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if f.failOn != "" && strings.Contains(line, f.failOn) {
		return []byte("boom"), errors.New("exit 1")
	}
	switch {
	case line == "ip -j addr":
		return []byte(f.addrs), nil
	case line == "ip -j route show default":
		return []byte(f.routes), nil
	case name == "vtysh" && len(args) == 2:
		if v, ok := f.vtysh[args[1]]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("no vtysh")
	case name == "systemd-run":
		f.timerUp = true
	case name == "systemctl" && len(args) > 1 && args[0] == "stop":
		f.timerUp = false
	}
	return nil, nil
}

func (f *fakeExec) did(sub string) bool {
	for _, c := range f.calls {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

const hostAddrs = `[
 {"ifname":"lo","flags":["LOOPBACK","UP"],"operstate":"UNKNOWN","addr_info":[{"family":"inet","local":"127.0.0.1","prefixlen":8}]},
 {"ifname":"ens18","flags":["UP"],"operstate":"UP","mtu":1500,"addr_info":[{"family":"inet","local":"192.0.2.10","prefixlen":24}]},
 {"ifname":"ens19","flags":["UP"],"operstate":"UP","mtu":1500,"addr_info":[]}
]`

func newHelper(t *testing.T, n appconfig.Network) (*Helper, *fakeExec, *fakeClock) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"etc/frr", "etc/systemd/network"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "etc/frr/daemons"), []byte("bgpd=no\nospfd=no\nospf6d=no\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	ex := &fakeExec{addrs: hostAddrs, routes: `[{"dst":"default","dev":"ens18"}]`}
	ck := &fakeClock{now: time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)}
	cur := n
	h := &Helper{Root: root, Private: t.TempDir(), Store: NewStore(t.TempDir()), Exec: ex, Clock: ck, Hostname: "manager",
		Settings: func() (appconfig.Network, error) { return cur, nil }, Listen: "192.0.2.10:8443", Self: "/usr/bin/easymanagerctl", ConfigPath: "/etc/easymanager/easymanager.yaml"}
	return h, ex, ck
}

func TestApplyConfirm(t *testing.T) {
	h, ex, _ := newHelper(t, sample())
	res := h.Apply(context.Background(), "a1", ApplyOptions{})
	if !res.OK || res.Status != "pending_confirm" {
		t.Fatalf("apply: %+v", res)
	}
	if len(res.Changed) != 7 { // six rendered + daemons
		t.Errorf("changed = %v", res.Changed)
	}
	if b, _ := os.ReadFile(h.abs(FRRDaemons)); !strings.Contains(string(b), "ospfd=yes") || !strings.Contains(string(b), "bgpd=no") {
		t.Errorf("daemons = %q", b)
	}
	for _, c := range []string{"systemctl restart systemd-networkd", "networkctl reload", "networkctl reconfigure ens19 svc0", "ip link set dev ens19 mtu 1400", "vtysh -C -f", "systemctl restart frr", "systemctl enable -q frr", "systemd-run --quiet --unit=easymanager-network-revert --on-active=120s /usr/bin/easymanagerctl -config /etc/easymanager/easymanager.yaml network revert --auto --id a1"} {
		if !ex.did(c) {
			t.Errorf("missing call %q in %v", c, ex.calls)
		}
	}
	if ex.did("reload frr") {
		t.Error("FRR was reloaded")
	}
	st, _ := h.Store.State()
	if st.Pending == nil || st.Pending.ID != "a1" || !st.Pending.Deadline.Equal(time.Date(2026, 12, 26, 10, 2, 2, 0, time.UTC)) {
		// the clock moved 2 s for networkd's restart
		t.Errorf("pending = %+v", st.Pending)
	}
	if st.Applied {
		t.Error("applied before the confirm")
	}
	// A second apply is refused while one waits.
	if r := h.Apply(context.Background(), "a2", ApplyOptions{}); r.OK || !strings.Contains(r.Error, "waiting") {
		t.Errorf("second apply: %+v", r)
	}
	// The timer firing for another id does nothing.
	if r := h.Revert(context.Background(), "x", true, "other"); r.Status != "" {
		t.Errorf("stray timer reverted: %+v", r)
	}
	c := h.Confirm(context.Background(), "c1")
	if !c.OK || c.Status != "confirmed" || ex.timerUp {
		t.Fatalf("confirm: %+v timer=%v", c, ex.timerUp)
	}
	st, _ = h.Store.State()
	if st.Pending != nil || !st.Applied || st.Last.Status != "confirmed" {
		t.Errorf("state = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(h.Private, "applied.json")); err != nil {
		t.Error("applied.json:", err)
	}
	// The timer firing late finds nothing waiting.
	if r := h.Revert(context.Background(), "x", true, "a1"); r.Status != "" {
		t.Errorf("late timer reverted: %+v", r)
	}
	if r := h.Confirm(context.Background(), "c2"); r.OK {
		t.Error("a second confirm succeeded")
	}
	// Applying the same settings again changes nothing and restarts nothing.
	ex.calls = nil
	res = h.Apply(context.Background(), "a3", ApplyOptions{NoConfirm: true})
	if !res.OK || len(res.Changed) != 0 || ex.did("restart") || ex.did("systemd-run") {
		t.Errorf("idempotent apply: %+v calls %v", res, ex.calls)
	}
}

func TestAutoRevert(t *testing.T) {
	h, ex, _ := newHelper(t, sample())
	h.Settings = func() (appconfig.Network, error) { return sample(), nil }
	// a previous, hand-written FRR configuration must come back
	frr := h.abs(FRRConf)
	if err := os.WriteFile(frr, []byte("! mine\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if res := h.Apply(context.Background(), "a1", ApplyOptions{}); !res.OK || len(res.Kept) != 1 || res.Kept[0] != FRRConf {
		t.Fatalf("a hand-written frr.conf is kept: %+v", res)
	}
	if b, _ := os.ReadFile(frr); string(b) != "! mine\n" {
		t.Errorf("frr.conf = %q", b)
	}
	if _, err := os.Stat(frr + ".new"); err != nil {
		t.Error("no .new:", err)
	}
	r := h.Revert(context.Background(), "r1", true, "a1")
	if !r.OK || r.Status != "reverted" {
		t.Fatalf("revert: %+v", r)
	}
	for _, p := range []string{svc0Netdev, svc0Network, TransitNetwork("ens19"), KeepForeign} {
		if _, err := os.Stat(h.abs(p)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists after the revert", p)
		}
	}
	if b, _ := os.ReadFile(h.abs(FRRDaemons)); !strings.Contains(string(b), "ospfd=no") {
		t.Errorf("daemons not restored: %q", b)
	}
	if !ex.did("ip link del svc0") || ex.did("reload frr") {
		t.Errorf("calls %v", ex.calls)
	}
	st, _ := h.Store.State()
	if st.Pending != nil || st.Applied || st.Last.Status != "reverted" {
		t.Errorf("state = %+v", st)
	}
	if entries, _ := os.ReadDir(h.Private + "/base"); len(entries) != 0 {
		_ = entries // base copies of removed files are gone
		if _, err := os.Stat(h.base(TransitNetwork("ens19"))); err == nil {
			t.Error("base copy left")
		}
	}
}

func TestAdoptAndHandEdits(t *testing.T) {
	h, _, _ := newHelper(t, sample())
	frr := h.abs(FRRConf)
	_ = os.WriteFile(frr, []byte("! old\n"), 0o640)
	if r := h.Apply(context.Background(), "a1", ApplyOptions{Adopt: true, NoConfirm: true}); !r.OK || len(r.Kept) != 0 {
		t.Fatalf("%+v", r)
	}
	if b, _ := os.ReadFile(frr + ".pre-kit"); string(b) != "! old\n" {
		t.Errorf(".pre-kit = %q", b)
	}
	// A hand edit after the kit wrote it is kept.
	if err := os.WriteFile(frr, append([]byte("! tweak\n"), mustRead(t, frr)...), 0o640); err != nil {
		t.Fatal(err)
	}
	n := sample()
	n.OSPF.Area = "0.0.0.1"
	h.Settings = func() (appconfig.Network, error) { return n, nil }
	r := h.Apply(context.Background(), "a2", ApplyOptions{NoConfirm: true})
	if !r.OK || len(r.Kept) != 1 || r.Kept[0] != FRRConf {
		t.Fatalf("hand-edited frr.conf: %+v", r)
	}
	if !strings.Contains(mustRead(t, frr+".new"), "area 0.0.0.1") || !strings.HasPrefix(mustRead(t, frr), "! tweak") {
		t.Error("the live file is changed or .new is stale")
	}
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestApplyFailureRestores(t *testing.T) {
	h, ex, _ := newHelper(t, sample())
	ex.failOn = "vtysh -C"
	r := h.Apply(context.Background(), "a1", ApplyOptions{})
	if r.OK || r.Status != "failed" || !strings.Contains(r.Error, "does not parse") || !strings.Contains(r.Error, "restored") {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(h.abs(TransitNetwork("ens19"))); !errors.Is(err, os.ErrNotExist) {
		t.Error("the transit file stayed")
	}
	if st, _ := h.Store.State(); st.Pending != nil || ex.timerUp {
		t.Error("a revert was armed for a failed apply")
	}
	// the timer cannot be armed: the change is not left in place
	h2, ex2, _ := newHelper(t, sample())
	ex2.failOn = "systemd-run"
	if r := h2.Apply(context.Background(), "a1", ApplyOptions{}); r.OK {
		t.Fatalf("applied without a revert timer: %+v", r)
	}
	if _, err := os.Stat(h2.abs(FRRConf)); !errors.Is(err, os.ErrNotExist) {
		t.Error("frr.conf stayed")
	}
}

func TestApplyRefusals(t *testing.T) {
	n := sample()
	n.Transit.Interface = "ens18"
	n.Transit.Address = "198.51.100.2/24"
	h, _, _ := newHelper(t, n)
	if r := h.Apply(context.Background(), "a", ApplyOptions{}); r.OK || !strings.Contains(r.Error, "management") {
		t.Errorf("management NIC as transit: %+v", r)
	}
	n = sample()
	n.Transit.Interface = "ens99"
	h, _, _ = newHelper(t, n)
	if r := h.Apply(context.Background(), "a", ApplyOptions{}); r.OK || !strings.Contains(r.Error, "not an interface") {
		t.Errorf("missing NIC: %+v", r)
	}
	n = sample()
	n.ServiceAddress = "192.0.2.50/32"
	h, _, _ = newHelper(t, n)
	if r := h.Apply(context.Background(), "a", ApplyOptions{}); r.OK || !strings.Contains(r.Error, "management network") {
		t.Errorf("service inside management: %+v", r)
	}
}

func TestManagementOnlyRemovesOurFiles(t *testing.T) {
	h, ex, _ := newHelper(t, sample())
	if r := h.Apply(context.Background(), "a1", ApplyOptions{NoConfirm: true}); !r.OK {
		t.Fatal(r)
	}
	h.Settings = func() (appconfig.Network, error) { return appconfig.Network{}, nil }
	ex.calls = nil
	r := h.Apply(context.Background(), "a2", ApplyOptions{NoConfirm: true})
	if !r.OK || len(r.Changed) != 6 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(h.abs(FRRConf)); !errors.Is(err, os.ErrNotExist) {
		t.Error("frr.conf stayed")
	}
}

func TestProcessRequests(t *testing.T) {
	h, _, ck := newHelper(t, sample())
	rq, err := h.Store.Submit(ActionApply, "alice", ck.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Store.Submit(ActionConfirm, "alice", ck.Now()); !errors.Is(err, ErrBusy) {
		t.Errorf("a second request: %v", err)
	}
	r, err := h.Process(context.Background())
	if err != nil || r == nil || r.ID != rq.ID || r.Status != "pending_confirm" {
		t.Fatalf("%+v %v", r, err)
	}
	if h.Store.Waiting() {
		t.Error("the request file stays")
	}
	if _, err := h.Store.Submit(ActionConfirm, "alice", ck.Now()); err != nil {
		t.Fatal(err)
	}
	if r, _ := h.Process(context.Background()); r == nil || r.Status != "confirmed" {
		t.Errorf("%+v", r)
	}
	if _, err := h.Store.Submit(ActionRevert, "alice", ck.Now()); err != nil {
		t.Fatal(err)
	}
	if r, _ := h.Process(context.Background()); r == nil || r.Status != "reverted" {
		t.Errorf("manual revert: %+v", r)
	}
	if r, _ := h.Process(context.Background()); r != nil {
		t.Error("nothing waits")
	}
}

func TestStoreOverlay(t *testing.T) {
	s := NewStore(t.TempDir())
	cfg := appconfig.Defaults()
	n, err := s.Effective(cfg)
	if err != nil || n.Mode != appconfig.NetworkManagementOnly {
		t.Fatalf("%+v %v", n, err)
	}
	if err := s.Save(sample()); err != nil {
		t.Fatal(err)
	}
	n, _ = s.Effective(cfg)
	if n.Mode != appconfig.NetworkL3 || n.ServiceAddress != "203.0.113.30/32" {
		t.Errorf("%+v", n)
	}
	// a symlink is not followed
	if err := os.Remove(s.settingsPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", s.settingsPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Effective(cfg); err == nil {
		t.Error("followed a symlink")
	}
}

const ospfNeighbors = `{"neighbors":{"192.0.2.1":[{"priority":1,"nbrState":"Full/DR","converged":"Full","ifaceAddress":"198.51.100.1","ifaceName":"ens19:198.51.100.2"}],"192.0.2.2":[{"nbrState":"2-Way/DROther","ifaceAddress":"198.51.100.3","ifaceName":"ens19:198.51.100.2"}]}}`
const ospfRoutes = `{"203.0.113.31/32":[{"prefix":"203.0.113.31/32","protocol":"ospf","installed":true,"nexthops":[{"ip":"198.51.100.1","interfaceName":"ens19","active":true}]}],"192.0.2.0/24":[{"installed":false,"nexthops":[]}]}`

func TestCollect(t *testing.T) {
	ex := &fakeExec{vtysh: map[string]string{
		"show ip ospf interface json": `{"interfaces":{"ens19":{},"svc0":{}}}`,
		"show ip ospf neighbor json":  ospfNeighbors,
		"show ip route ospf json":     ospfRoutes,
	}, addrs: `[
 {"ifname":"ens19","flags":["UP"],"operstate":"UP","mtu":1400,"addr_info":[{"family":"inet","local":"198.51.100.2","prefixlen":24}]},
 {"ifname":"svc0","flags":["UP"],"operstate":"UNKNOWN","addr_info":[{"family":"inet","local":"203.0.113.30","prefixlen":32}]}]`}
	st := Collect(context.Background(), ex, sample(), time.Unix(0, 0))
	if !st.TransitUp || st.TransitAddresses[0] != "198.51.100.2/24" || !st.ServiceOnHost || !st.ServiceAnnounced || !st.OSPFRunning || len(st.Errors) != 0 {
		t.Fatalf("%+v", st)
	}
	if len(st.Neighbors) != 2 || !st.Neighbors[0].Full || st.Neighbors[0].Role != "DR" || st.Neighbors[0].Interface != "ens19" || st.Neighbors[1].Full || st.Neighbors[1].State != "2-Way" {
		t.Errorf("neighbors = %+v", st.Neighbors)
	}
	if len(st.Routes) != 2 || st.Routes[0].Prefix != "192.0.2.0/24" || st.Routes[1].Nexthop != "198.51.100.1" || !st.Routes[1].Installed {
		t.Errorf("routes = %+v", st.Routes)
	}
	// vtysh not reachable: said, not fatal
	ex.vtysh = nil
	st = Collect(context.Background(), ex, sample(), time.Unix(0, 0))
	if st.OSPFRunning || st.ServiceAnnounced || len(st.Errors) == 0 || !st.TransitUp {
		t.Errorf("%+v", st)
	}
	if st := Collect(context.Background(), ex, appconfig.Network{}, time.Unix(0, 0)); st.Mode != appconfig.NetworkManagementOnly || len(st.Errors) != 0 {
		t.Errorf("%+v", st)
	}
}

func mustPrefixes(s []string) []netip.Prefix {
	var o []netip.Prefix
	for _, x := range s {
		o = append(o, netip.MustParsePrefix(x))
	}
	return o
}

// haNode is node a (or b) of the documentation pair.
func haNode(id hanode.ID, active bool, cost int) *HA {
	a := hanode.Node{ID: hanode.A, Hostname: "manager-a", Management: netip.MustParseAddr("192.0.2.20"), Transit: netip.MustParseAddr("198.51.100.2"),
		Loopback: netip.MustParseAddr("203.0.113.31"), Link: netip.MustParseAddr("169.254.59.1")}
	b := hanode.Node{ID: hanode.B, Hostname: "manager-b", Management: netip.MustParseAddr("192.0.2.21"), Transit: netip.MustParseAddr("198.51.100.3"),
		Loopback: netip.MustParseAddr("203.0.113.32"), Link: netip.MustParseAddr("169.254.59.2")}
	const keyA, keyB = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB="
	a.Peer = hanode.Peer{ID: hanode.B, Hostname: b.Hostname, Management: b.Management, Transit: b.Transit, Loopback: b.Loopback, Link: b.Link, WireGuardKey: keyB}
	b.Peer = hanode.Peer{ID: hanode.A, Hostname: a.Hostname, Management: a.Management, Transit: a.Transit, Loopback: a.Loopback, Link: a.Link, WireGuardKey: keyA}
	n := a
	if id == hanode.B {
		n = b
	}
	return &HA{Node: n, Active: active, Cost: cost}
}

// An HA node renders its own transit address and loopback, the pair link, no
// service /32 in a persistent file and the role's OSPF cost; the golden files
// are the reference (go test ./internal/netcfg -update rewrites them).
func TestRenderHAGolden(t *testing.T) {
	for _, c := range []struct {
		name string
		ha   *HA
	}{
		{"node-a-active", haNode(hanode.A, true, 59999)},
		{"node-b-standby", haNode(hanode.B, false, 0)},
	} {
		files := RenderHA(sample(), "manager", c.ha)
		if len(files) < 9 {
			t.Fatalf("%s: %d files", c.name, len(files))
		}
		dir := filepath.Join("testdata", "ha", c.name)
		for _, f := range files {
			g := filepath.Join(dir, strings.ReplaceAll(strings.TrimPrefix(f.Path, "/"), "/", "__"))
			if *update {
				_ = os.MkdirAll(dir, 0o755)
				if err := os.WriteFile(g, []byte(f.Content), 0o644); err != nil {
					t.Fatal(err)
				}
				continue
			}
			want, err := os.ReadFile(g)
			if err != nil {
				t.Fatalf("%s: %v (go test ./internal/netcfg -update)", g, err)
			}
			if string(want) != f.Content {
				t.Errorf("%s: %s differs from %s:\n%s", c.name, f.Path, g, f.Content)
			}
		}
	}
}

// The floating service /32 is never in an HA node's persistent files, a node's
// own addresses are its own, the standby announces at the standby cost and the
// active node at its term's cost, and the peer's addresses never appear.
func TestRenderHARules(t *testing.T) {
	cat := func(files []File) string {
		var s string
		for _, f := range files {
			s += "# " + f.Path + "\n" + f.Content
		}
		return s
	}
	act := cat(RenderHA(sample(), "manager", haNode(hanode.A, true, 59999)))
	stb := cat(RenderHA(sample(), "manager", haNode(hanode.B, false, 0)))
	for name, s := range map[string]string{"active": act, "standby": stb} {
		if strings.Contains(s, "Address=203.0.113.30") {
			t.Errorf("%s: the floating service address is in a persistent file", name)
		}
		if !strings.Contains(s, "ip ospf area 0.0.0.0\n ip ospf cost") {
			t.Errorf("%s: no cost on svc0", name)
		}
		if !strings.Contains(s, "set src 203.0.113.3") {
			t.Errorf("%s: set src is not a node loopback", name)
		}
	}
	if !strings.Contains(act, "ip ospf cost 59999") || !strings.Contains(stb, "ip ospf cost 65535") {
		t.Error("the role's cost is not rendered")
	}
	if !strings.Contains(act, "Address=198.51.100.2/24") || !strings.Contains(stb, "Address=198.51.100.3/24") {
		t.Error("the node's own transit address")
	}
	if !strings.Contains(act, "ospf router-id 198.51.100.2") || !strings.Contains(stb, "ospf router-id 198.51.100.3") {
		t.Error("router id is the node's transit address")
	}
	// The peer's addresses are only in the pair link's own files (its endpoint and allowed IP).
	var nonLink []File
	for _, f := range RenderHA(sample(), "manager", haNode(hanode.A, true, 59999)) {
		if !strings.Contains(f.Path, "-ha0.") && !strings.Contains(f.Path, "/10-ha0.") {
			nonLink = append(nonLink, f)
		}
	}
	if o := cat(nonLink); strings.Contains(o, "198.51.100.3") || strings.Contains(o, "203.0.113.32") {
		t.Error("node a renders an address of node b outside the pair link")
	}
	// Every file passes the module's own checks for this node.
	for _, c := range []*HA{haNode(hanode.A, true, 59999), haNode(hanode.B, false, 0)} {
		for _, f := range RenderHA(sample(), "manager", c) {
			switch {
			case isFRR(f.Path):
				if err := c.Node.CheckFRR(f.Content); err != nil {
					t.Errorf("%s: %v", f.Path, err)
				}
			case isNetworkd(f.Path):
				if err := c.Node.CheckNetFile(f.Path, f.Content); err != nil {
					t.Errorf("%s: %v", f.Path, err)
				}
			}
		}
	}
	// A single node with no loopback keeps today's files.
	if got := len(Render(sample(), "manager")); got != 6 {
		t.Errorf("single node: %d files", got)
	}
}

// OSPF authentication and timers on the transit interface: the golden file is the reference, a plain network renders
// none of it (the other golden files do not change).
func TestRenderOSPFAuthAndTimersGolden(t *testing.T) {
	n := sample()
	n.OSPF.AuthKey, n.OSPF.Hello, n.OSPF.Dead, n.OSPF.Cost = "s3cret-key", 2, 8, 20
	var frr string
	for _, f := range Render(n, "manager") {
		if f.Path == FRRConf {
			frr = f.Content
		}
	}
	g := filepath.Join("testdata", "ospf_auth_timers__etc__frr__frr.conf")
	if *update {
		if err := os.WriteFile(g, []byte(frr), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(g)
	if err != nil {
		t.Fatalf("%v (go test ./internal/netcfg -update)", err)
	}
	if string(want) != frr {
		t.Errorf("differs from %s:\n%s", g, frr)
	}
	if n2 := sample(); n2.OSPF.AuthKey != "" || strings.Contains(frr, "message-digest") == false {
		t.Error("the sample must have no key and the golden must carry it")
	}
}

func TestOSPFOptionsValidateAndMask(t *testing.T) {
	n := sample()
	n.OSPF.AuthKey = "k"
	if m := n.WithMaskedKey(); m.OSPF.AuthKey != appconfig.OSPFKeyMask || n.OSPF.AuthKey != "k" {
		t.Errorf("mask %q, original %q", m.OSPF.AuthKey, n.OSPF.AuthKey)
	}
	masked := sample()
	masked.OSPF.AuthKey = appconfig.OSPFKeyMask
	if k := masked.KeepKey(n); k.OSPF.AuthKey != "k" {
		t.Errorf("the mask must keep the saved key, got %q", k.OSPF.AuthKey)
	}
	for name, mod := range map[string]func(*appconfig.Network){
		"key with a space": func(n *appconfig.Network) { n.OSPF.AuthKey = "a b" },
		"key too long":     func(n *appconfig.Network) { n.OSPF.AuthKey = "12345678901234567" },
		"dead below hello": func(n *appconfig.Network) { n.OSPF.Hello, n.OSPF.Dead = 10, 5 },
		"cost too big":     func(n *appconfig.Network) { n.OSPF.Cost = 70000 },
	} {
		x := sample()
		mod(&x)
		if x.Validate(nil) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
