package hanet

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
)

var (
	service = netip.MustParseAddr("203.0.113.30")
	svcPfx  = netip.MustParsePrefix("203.0.113.30/32")
)

func testNode() hanode.Node {
	a := netip.MustParseAddr
	return hanode.Node{ID: hanode.B, Hostname: "b", Management: a("192.0.2.21"), Transit: a("198.51.100.229"), Loopback: a("203.0.113.32"), Link: a("169.254.59.2"),
		Peer: hanode.Peer{ID: hanode.A, Hostname: "a", Management: a("192.0.2.20"), Transit: a("198.51.100.2"), Loopback: a("203.0.113.31"), Link: a("169.254.59.1")}}
}

// host is a fake host: it records what is done to it, in order, and keeps the
// address svc0 holds in step with the drop-in networkd would read.
type host struct {
	t      *testing.T
	paths  Paths
	events []string
	guard  string
	out    map[string]string
	// mariadb and frr answer is-active
	dbDown, frrDown bool
	// vtysh refuses
	vtyshFails bool
	// own floating stubs reported by vtysh during a kill, for so many reads
	stubReads int
	// a stray copy of the service address on another interface
	stray map[string][]netip.Prefix
}

func newHost(t *testing.T) (*host, *Net) {
	t.Helper()
	dir := t.TempDir()
	h := &host{t: t, out: map[string]string{}, stray: map[string][]netip.Prefix{}}
	h.paths = Paths{Marker: filepath.Join(dir, "run", "active"), DropinDir: filepath.Join(dir, "net"), Applied: filepath.Join(dir, "run", "applied.json"),
		GuardFile: filepath.Join(dir, "run", "guard.nft")}
	n := New(testNode(), service, WithRunner(h), WithPaths(h.paths), WithLogger(slog.New(slog.DiscardHandler)),
		WithSettle(50*time.Millisecond), WithAddrs(h.addrs), WithAllAddrs(h.allAddrs))
	return h, n
}

// addrs is what svc0 holds: the service /32 while the drop-in exists.
func (h *host) addrs(iface string) ([]netip.Addr, error) {
	if iface != Link {
		return nil, errors.New("no such link")
	}
	if _, err := os.Stat(DropinPath(h.paths.DropinDir)); err == nil {
		return []netip.Addr{service}, nil
	}
	return nil, nil
}

func (h *host) allAddrs() (map[string][]netip.Prefix, error) {
	out := map[string][]netip.Prefix{}
	for k, v := range h.stray {
		out[k] = slices.Clone(v)
	}
	if a, _ := h.addrs(Link); len(a) > 0 {
		out[Link] = append(out[Link], svcPfx)
	}
	return out, nil
}

func (h *host) Run(_ context.Context, name string, args ...string) (string, error) {
	cmd := name + " " + strings.Join(args, " ")
	h.events = append(h.events, cmd)
	switch {
	case name == "systemctl" && args[0] == "is-active":
		if (args[1] == "mariadb.service" && h.dbDown) || (args[1] == "frr.service" && h.frrDown) {
			return "inactive\n", errors.New("exit status 3")
		}
		return "active\n", nil
	case name == vtysh && h.vtyshFails && strings.Contains(cmd, "configure terminal"):
		return "", errors.New("vtysh: ospfd is not running")
	case name == "nft" && args[0] == "-f":
		b, err := os.ReadFile(args[1])
		if err != nil {
			return "", err
		}
		if strings.Contains(string(b), "chain egress") {
			h.guard = string(b)
		} else {
			h.guard = ""
		}
		return "", nil
	case name == "nft" && args[0] == "list":
		if h.guard == "" {
			return "Error: No such file or directory", errors.New("exit status 1")
		}
		return h.guard, nil
	case name == "ip" && slices.Contains(args, "del"):
		iface := args[len(args)-1]
		p := netip.MustParsePrefix(args[3])
		h.stray[iface] = slices.DeleteFunc(h.stray[iface], func(q netip.Prefix) bool { return q == p })
		return "", nil
	case cmd == "vtysh -c show ip ospf database router self-originate json":
		if h.stubReads > 0 {
			h.stubReads--
			return `{"routerLinkStates":{"areas":{"0.0.0.0":[{"advertisingRouter":"198.51.100.229","routerLinks":{"link0":{"linkType":"Stub Network","networkAddress":"203.0.113.30","networkMask":"255.255.255.255","tos0Metric":59998}}}]}}}`, nil
		}
		return `{"routerLinkStates":{"areas":{"0.0.0.0":[{"advertisingRouter":"198.51.100.229","routerLinks":{}}]}}}`, nil
	case h.out[cmd] != "":
		return h.out[cmd], nil
	}
	return "", nil
}

func (h *host) did(cmd string) int {
	n := 0
	for _, e := range h.events {
		if strings.Contains(e, cmd) {
			n++
		}
	}
	return n
}

func (h *host) index(cmd string) int {
	for i, e := range h.events {
		if strings.Contains(e, cmd) {
			return i
		}
	}
	return -1
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func gated(t *testing.T) (context.Context, func()) {
	t.Helper()
	return ha.NewToken(t.Context())
}

// Activate sets the cost first, then puts the address on svc0, and the marker
// comes last; calling it again changes nothing on the host but the cost.
func TestActivateOrderAndIdempotent(t *testing.T) {
	h, n := newHost(t)
	ctx, done := gated(t)
	defer done()
	if err := n.Activate(ctx, 59999); err != nil {
		t.Fatal(err)
	}
	cost := h.index("ip ospf cost 59999")
	reload := h.index("networkctl reload")
	if cost < 0 || reload < 0 || cost > reload {
		t.Fatalf("the cost is set before the address: %v", h.events)
	}
	if h.index("networkctl reconfigure svc0") < reload {
		t.Fatalf("svc0 is reconfigured after the reload: %v", h.events)
	}
	if !exists(h.paths.Marker) {
		t.Fatal("no active marker")
	}
	b, _ := os.ReadFile(DropinPath(h.paths.DropinDir))
	if string(b) != DropinContent(service) || !strings.Contains(string(b), "Address=203.0.113.30/32") {
		t.Fatalf("drop-in %q", b)
	}
	if a, ok := hanode.ReadApplied(h.paths.Applied); !ok || !a.Active || a.Cost != 59999 {
		t.Fatalf("applied %+v", a)
	}
	h.events = nil
	if err := n.Activate(ctx, 59998); err != nil {
		t.Fatal(err)
	}
	if h.did("networkctl") != 0 || h.did("ip ospf cost 59998") != 1 {
		t.Fatalf("the reconcile only corrects the cost: %v", h.events)
	}
	if err := n.Activate(ctx, 0); err == nil {
		t.Fatal("a cost of 0 is not an active node's")
	}
}

// Standby, Release and Kill each leave a node with no marker, no floating
// address, the standby cost recorded, and the guard on (the guard first).
func TestGivingTheServiceUp(t *testing.T) {
	for name, give := range map[string]func(*Net, context.Context) error{
		"standby": func(n *Net, ctx context.Context) error { return n.Standby(ctx, ha.RoleStandby) },
		"release": func(n *Net, ctx context.Context) error { return n.Release(ctx) },
		"kill":    func(n *Net, ctx context.Context) error { return n.Kill(ctx) },
	} {
		t.Run(name, func(t *testing.T) {
			h, n := newHost(t)
			ctx, done := gated(t)
			defer done()
			if err := n.Activate(ctx, 59999); err != nil {
				t.Fatal(err)
			}
			if name == "kill" {
				h.stubReads = 2
				h.stray["ens19"] = []netip.Prefix{svcPfx} // a leaked copy
			}
			h.events = nil
			if err := give(n, ctx); err != nil {
				t.Fatal(err)
			}
			if exists(h.paths.Marker) || exists(DropinPath(h.paths.DropinDir)) {
				t.Fatal("marker or drop-in left")
			}
			if a, ok := hanode.ReadApplied(h.paths.Applied); !ok || a.Active || a.Cost != ha.CostStandby {
				t.Fatalf("applied %+v", a)
			}
			if !strings.Contains(h.guard, "ip saddr @floating") || !strings.Contains(h.guard, "203.0.113.30") {
				t.Fatalf("guard %q", h.guard)
			}
			if h.index("nft -f") > 1 {
				t.Fatalf("the guard goes on first: %v", h.events)
			}
			if name == "kill" && len(h.stray["ens19"]) != 0 {
				t.Fatal("the leaked address was not deleted")
			}
			if name != "kill" && h.did("ip ospf cost 65535") != 1 {
				t.Fatalf("standby cost: %v", h.events)
			}
		})
	}
	_, n := newHost(t)
	if err := n.Standby(t.Context(), ha.RoleActive); err == nil {
		t.Fatal("active is not a standby role")
	}
}

// An abandoned action changes nothing more: every step goes through the gate.
func TestAbandonedActionStops(t *testing.T) {
	h, n := newHost(t)
	ctx, done := gated(t)
	done() // the controller abandoned the action
	if err := n.Activate(ctx, 59999); !errors.Is(err, ha.ErrAbandoned) {
		t.Fatalf("got %v", err)
	}
	if exists(h.paths.Marker) || len(h.events) != 0 {
		t.Fatalf("something changed: %v", h.events)
	}
}

// A standby with FRR down still gives the address up; the cost failure is only
// logged (nothing is announced without the address).
func TestStandbyWithFRRDown(t *testing.T) {
	h, n := newHost(t)
	ctx, done := gated(t)
	defer done()
	h.vtyshFails = true
	if err := n.Standby(ctx, ha.RoleFault); err != nil {
		t.Fatal(err)
	}
	if exists(DropinPath(h.paths.DropinDir)) {
		t.Fatal("drop-in left")
	}
}

func TestHealth(t *testing.T) {
	h, n := newHost(t)
	probeErr := error(nil)
	n.probe = func(context.Context) error { return probeErr }
	now := time.Unix(1000, 0)
	n.now = func() time.Time { return now }
	ctx := t.Context()
	// Active and fine, the guard off.
	hh, _ := n.Health(ctx, ha.RoleActive, 10*time.Second)
	if !hh.OK || hh.Guard != "off" || len(hh.Invariants) != 0 {
		t.Fatalf("active: %+v", hh)
	}
	// The API stops answering: failing only after the window.
	probeErr = errors.New("connection refused")
	hh, _ = n.Health(ctx, ha.RoleActive, 10*time.Second)
	if hh.OK || len(hh.Failing) != 0 || !strings.Contains(hh.Detail, "API") {
		t.Fatalf("within the window: %+v", hh)
	}
	now = now.Add(11 * time.Second)
	hh, _ = n.Health(ctx, ha.RoleActive, 10*time.Second)
	if !slices.Equal(hh.Failing, []string{"api"}) {
		t.Fatalf("after the window: %+v", hh)
	}
	probeErr = nil
	hh, _ = n.Health(ctx, ha.RoleActive, 10*time.Second)
	if !hh.OK || len(hh.Failing) != 0 {
		t.Fatalf("recovered: %+v", hh)
	}
	// MariaDB down on the active node.
	h.dbDown = true
	now = now.Add(time.Minute)
	n.Health(ctx, ha.RoleActive, 10*time.Second)
	now = now.Add(11 * time.Second)
	hh, _ = n.Health(ctx, ha.RoleActive, 10*time.Second)
	if !slices.Equal(hh.Failing, []string{"database"}) {
		t.Fatalf("database: %+v", hh)
	}
	h.dbDown = false
	// A standby is ready when MariaDB and FRR run; the guard must be on.
	hh, _ = n.Health(ctx, ha.RoleStandby, 10*time.Second)
	if !hh.OK || len(hh.Invariants) != 1 || !strings.Contains(hh.Invariants[0], "guard is off on a node that does not hold") {
		t.Fatalf("standby without the guard: %+v", hh)
	}
	h.frrDown = true
	hh, _ = n.Health(ctx, ha.RoleStandby, 10*time.Second)
	if hh.OK || !strings.Contains(hh.Detail, "FRR") || len(hh.Failing) != 0 {
		t.Fatalf("standby, FRR down: %+v", hh)
	}
	// Graceful restart under router ospf is an invariant failure.
	h.frrDown = false
	h.out["vtysh -c show running-config"] = "router ospf\n ospf router-id 198.51.100.229\n graceful-restart\nexit\n"
	hh, _ = n.Health(ctx, ha.RoleStandby, 10*time.Second)
	if !slices.ContainsFunc(hh.Invariants, func(s string) bool { return strings.Contains(s, "graceful-restart") }) {
		t.Fatalf("invariants %v", hh.Invariants)
	}
}

func TestGuardScript(t *testing.T) {
	on := GuardScript(true, []string{"203.0.113.30"})
	if !strings.Contains(on, "elements = { 203.0.113.30 }") || !strings.Contains(on, "oifname != \"lo\" ip saddr @floating") {
		t.Fatalf("on: %s", on)
	}
	if off := GuardScript(false, nil); strings.Contains(off, "chain") || !strings.Contains(off, "delete table inet "+GuardTable) {
		t.Fatalf("off: %s", off)
	}
}

func TestGracefulRestartOn(t *testing.T) {
	if GracefulRestartOn("router ospf\n ospf router-id 1.1.1.1\nexit\nrouter bgp 1\n graceful-restart\nexit\n") {
		t.Error("graceful-restart under bgp is not ospf's")
	}
	if !GracefulRestartOn("router ospf\n graceful-restart\nexit\n") {
		t.Error("graceful-restart under ospf")
	}
}

// failing is the host, except that one command fails.
type failing struct {
	h    *host
	fail string
}

func (f failing) Run(ctx context.Context, name string, args ...string) (string, error) {
	if name+" "+strings.Join(args, " ") == f.fail {
		return "", errors.New("vtysh: ospfd is not running")
	}
	return f.h.Run(ctx, name, args...)
}
