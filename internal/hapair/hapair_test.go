package hapair

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/hajoin"
	"github.com/Easy5GCore/EasyManager/internal/hanet"
)

var a = netip.MustParseAddr

// The router sample is FRR 10.5.1's real output from another appliance with the
// addresses replaced by documentation ranges: this node's transit address is
// 198.51.100.229, the DR (the upstream router here) 203.0.113.201.
const (
	ownTransit = "198.51.100.229"
	upstream   = "203.0.113.201"
	svc        = "192.0.2.250"
)

// fakeHost is the world around one node: it logs everything in order.
type fakeHost struct {
	t      *testing.T
	root   string
	mu     sync.Mutex
	events []string
	// state the fakes keep
	settings   appconfig.Network
	netApplied []appconfig.Network
	kek        []byte
	kekWrites  int
	status     ha.Status
	fresh      bool
	statusFor  func() ha.Status
	routerJSON bool // vtysh answers with the sample
	foreign    bool // a router outside the pair announces the service /32
	// the peer
	peerHello    hajoin.HelloResponse
	peerErr      error
	peerBundle   *hajoin.Bundle
	peerProgress []Progress // answers, one per call; the last repeats
	peerCalls    int
	dataCalls    []string
	dataErr      map[string]error
}

func (h *fakeHost) log(s string) { h.mu.Lock(); h.events = append(h.events, s); h.mu.Unlock() }

func (h *fakeHost) idx(s string) int {
	for i, e := range h.events {
		if strings.Contains(e, s) {
			return i
		}
	}
	return -1
}

func (h *fakeHost) Run(_ context.Context, name string, args ...string) (string, error) {
	cmd := name + " " + strings.Join(args, " ")
	h.log(cmd)
	switch {
	case name == "systemctl" && len(args) > 0 && args[0] == "is-active":
		return "inactive\n", errors.New("exit status 3")
	case name == "vtysh" && strings.Contains(cmd, "router json"):
		if !h.routerJSON {
			return "", errors.New("vtysh: ospfd is not running")
		}
		b, _ := os.ReadFile("testdata/ospf-database-router.json")
		s := string(b)
		if h.foreign {
			s = strings.Replace(s, "198.51.100.229", "198.51.100.229", 1) // the sample's other routers hold their own stubs
		}
		return s, nil
	case name == "vtysh" && strings.Contains(cmd, "network json"):
		if !h.routerJSON {
			return "", errors.New("vtysh: ospfd is not running")
		}
		b, _ := os.ReadFile("testdata/ospf-database-network.json")
		return string(b), nil
	}
	return "", nil
}

type fakeData struct {
	h *fakeHost
}

func (d fakeData) call(n string) error {
	d.h.log("data " + n)
	d.h.dataCalls = append(d.h.dataCalls, n)
	return d.h.dataErr[n]
}
func (d fakeData) EnsureSecrets(context.Context) error {
	if err := d.call("ensure-secrets"); err != nil {
		return err
	}
	for _, n := range []string{hadb.SecretRepl, hadb.SecretAdmin} {
		p := filepath.Join(d.h.root, hadb.SecretPath(n))
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if _, err := os.Stat(p); err != nil {
			_ = os.WriteFile(p, []byte("pw-"+n+"\n"), 0o600)
		}
	}
	return nil
}
func (d fakeData) Install(context.Context) (bool, error)   { return true, d.call("install") }
func (d fakeData) ProvisionUsers(context.Context) error    { return d.call("provision") }
func (d fakeData) Promote(_ context.Context, f bool) error { return d.call("promote") }
func (d fakeData) Release(context.Context) error           { return d.call("release") }

type fakeKEK struct{ h *fakeHost }

func (k fakeKEK) Read(context.Context) ([]byte, error) {
	if k.h.kek == nil {
		return nil, errors.New("no key")
	}
	return slices.Clone(k.h.kek), nil
}
func (k fakeKEK) Write(_ context.Context, b []byte) error {
	k.h.log("kek write")
	k.h.kek = slices.Clone(b)
	k.h.kekWrites++
	return nil
}

type fakeNet struct{ h *fakeHost }

func (n fakeNet) Effective() (appconfig.Network, error) { return n.h.settings, nil }
func (n fakeNet) Apply(_ context.Context, s appconfig.Network) error {
	n.h.log("net apply")
	n.h.settings = s
	n.h.netApplied = append(n.h.netApplied, s)
	return nil
}

type fakePeer struct{ h *fakeHost }

func (p fakePeer) Hello(context.Context) (hajoin.HelloResponse, error) {
	return p.h.peerHello, p.h.peerErr
}
func (p fakePeer) HelloAccept(_ context.Context, b hajoin.Bundle) (hajoin.HelloResponse, error) {
	p.h.log("peer accept")
	p.h.peerBundle = &b
	return p.h.peerHello, p.h.peerErr
}
func (p fakePeer) Progress(_ context.Context, out any) error {
	p.h.peerCalls++
	i := min(p.h.peerCalls-1, len(p.h.peerProgress)-1)
	b, _ := json.Marshal(p.h.peerProgress[i])
	return json.Unmarshal(b, out)
}

type memSink struct{ last Progress }

func (m *memSink) Put(p Progress) { m.last = p }

func l3() appconfig.Network {
	return appconfig.Network{Mode: appconfig.NetworkL3,
		Transit:         appconfig.NetworkTransit{Interface: "ens19", Address: ownTransit + "/24", Gateway: "198.51.100.1"},
		ServiceAddress:  svc + "/32",
		ServiceNetworks: []string{"192.0.2.0/24"}, OSPF: appconfig.NetworkOSPF{Area: "0.0.0.0"}}
}

func newEnv(t *testing.T) (*Env, *fakeHost, *memSink) {
	t.Helper()
	h := &fakeHost{t: t, root: t.TempDir(), settings: l3(), routerJSON: true, kek: []byte(strings.Repeat("ab", 32)), fresh: true,
		status: ha.Status{Role: ha.RoleActive, Term: 1}, dataErr: map[string]error{},
		peerHello:    hajoin.HelloResponse{Hostname: "manager-b", Version: "v1.0.0", PublicKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="},
		peerProgress: []Progress{{State: StateRunning, Steps: []StepState{{Name: "Database for the pair", State: StateRunning}}}, {State: StateDone}}}
	sink := &memSink{}
	clock := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	e := &Env{Root: h.root, Run: h, Now: func() time.Time { clock = clock.Add(time.Millisecond); return clock },
		Sleep: func(context.Context, time.Duration) {
			// A second passes: the active node seeds the joining node.
			p := filepath.Join(h.root, ha.StateFile)
			if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), `"unseeded": true`) {
				_ = os.WriteFile(p, []byte(`{"term":0,"last_active":false}`), 0o600)
			}
		},
		Data: func(hanode.Node) DataSetup { return fakeData{h} }, KEK: fakeKEK{h}, Net: fakeNet{h},
		Peer: func(string, string) PeerClient { return fakePeer{h} },
		LocalAddrs: func() ([]netip.Addr, error) {
			return []netip.Addr{a("192.0.2.20"), a(ownTransit), a("192.0.2.21")}, nil
		},
		LinkAddrs: func(string) ([]netip.Addr, error) {
			return []netip.Addr{a("192.0.2.251"), a("192.0.2.252"), a("203.0.113.31"), a("169.254.59.1"), a("169.254.59.2"), a("203.0.113.32"), a(svc)}, nil
		},
		Status:  func() (ha.Status, bool, error) { return h.statusFor2(), h.fresh, nil },
		GroupID: func(string) (int, error) { return os.Getgid(), nil },
		Chown:   func(string, int, int) error { return nil },
		Version: "v1.0.0", Sink: sink, ControllerWait: time.Second, SeedWait: time.Minute, LinkWait: time.Second, PeerWait: time.Minute}
	return e, h, sink
}

func (h *fakeHost) statusFor2() ha.Status {
	if h.statusFor != nil {
		return h.statusFor()
	}
	return h.status
}

func pairInput() PairInput {
	return PairInput{
		Own:      Identity{ID: "a", Hostname: "manager-a", Management: a("192.0.2.20"), Transit: a(ownTransit), Loopback: a("192.0.2.251"), Link: a("169.254.59.1")},
		Peer:     Identity{ID: "b", Management: a("192.0.2.21"), Transit: a("198.51.100.230"), Loopback: a("192.0.2.252"), Link: a("169.254.59.2")},
		PeerBase: "https://192.0.2.21:8443", Code: "ABCDE-FGHIJ-KLMNO-PQRST", Upstream: a(upstream), WebPort: 8443}
}

func read(t *testing.T, h *fakeHost, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.root, p))
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	return string(b)
}

func exists(h *fakeHost, p string) bool {
	_, err := os.Stat(filepath.Join(h.root, p))
	return err == nil
}

// Pairing converts the live single node: the service /32 is under /run before
// the network is rewritten, MariaDB is prepared before the controller resumes
// as active, and the new node gets its bundle last, with its own addresses.
func TestPair(t *testing.T) {
	e, h, sink := newEnv(t)
	if err := e.Pair(t.Context(), pairInput()); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(sink.last.Log, "\n"))
	}
	if sink.last.State != StateDone || len(sink.last.Steps) != len(PairSteps) {
		t.Fatalf("progress %+v", sink.last)
	}
	for i, s := range sink.last.Steps {
		if s.State != StateDone || s.Name != PairSteps[i] {
			t.Errorf("step %d: %+v", i, s)
		}
	}
	// Order: drop-in and marker, then the network, then the database, then the controller, then the bundle.
	order := []string{"ha.conf", "net apply", "data install", "data promote", "systemctl start easymanager-ha.service", "peer accept"}
	_ = order
	if !(h.idx("net apply") > 0 && h.idx("data ensure-secrets") > h.idx("net apply") && h.idx("systemctl start easymanager-ha") > h.idx("data promote") && h.idx("peer accept") > h.idx("systemctl start easymanager-ha")) {
		t.Fatalf("order: %v", h.events)
	}
	if !exists(h, hanet.DropinPath(hanode.NetworkDropinDir)) || !exists(h, hanode.ActiveMarker) {
		t.Fatal("the service /32 is not under /run")
	}
	if d := read(t, h, hanet.DropinPath(hanode.NetworkDropinDir)); !strings.Contains(d, "Address=192.0.2.250/32") {
		t.Fatalf("drop-in %s", d)
	}
	n, err := hanode.Load(filepath.Join(h.root, hanode.Path))
	if err != nil || n.ID != hanode.A || n.Peer.Management != a("192.0.2.21") || n.Peer.WireGuardKey != h.peerHello.PublicKey || n.UpstreamRID != a(upstream) || n.Loopback != a("192.0.2.251") {
		t.Fatalf("node.yaml %+v %v", n, err)
	}
	if len(strings.TrimSpace(read(t, h, ha.PairKeyFile))) != 64 {
		t.Fatal("pair key")
	}
	// Node a's settings carry its loopback; the applied network is single-node-compatible config.
	if len(h.netApplied) != 1 || h.netApplied[0].Loopback != "192.0.2.251/32" || h.netApplied[0].Transit.Address != ownTransit+"/24" {
		t.Fatalf("applied %+v", h.netApplied)
	}
	s, _ := ha.ReadState(filepath.Join(h.root, ha.StateFile))
	if s.Term != 1 || !s.LastActive || s.Unseeded {
		t.Fatalf("state %+v", s)
	}
	// The bundle: the pair key, the KEK, the passwords, node b's own network.
	b := h.peerBundle
	if b == nil {
		t.Fatal("no bundle sent")
	}
	if b.PairKey != strings.TrimSpace(read(t, h, ha.PairKeyFile)) || b.KEK != strings.Repeat("ab", 32) || b.ReplPassword != "pw-"+hadb.SecretRepl || b.AdminPassword != "pw-"+hadb.SecretAdmin {
		t.Fatalf("bundle secrets %+v", b)
	}
	if b.Network.Transit.Address != "198.51.100.230/24" || b.Network.Loopback != "192.0.2.252/32" || b.Network.ServiceAddress != svc+"/32" {
		t.Fatalf("node b's network %+v", b.Network)
	}
	if b.A.WireGuardKey == "" || b.A.WireGuardKey == b.B.WireGuardKey || b.B.Hostname != "manager-b" || b.UpstreamRID != upstream {
		t.Fatalf("identities %+v %+v", b.A, b.B)
	}
	if err := b.Validate(); err != nil {
		t.Fatalf("the bundle must be valid: %v", err)
	}
	// No secret in the log.
	for _, l := range sink.last.Log {
		for _, bad := range []string{b.PairKey, b.KEK, b.AdminPassword, "PRIVATE"} {
			if strings.Contains(l, bad) {
				t.Fatalf("a secret in the log: %q", l)
			}
		}
	}
	// A re-run finds everything done and ends the same way.
	h.peerCalls = 0
	if err := e.Pair(t.Context(), pairInput()); err != nil {
		t.Fatalf("re-run: %v", err)
	}
}

func TestPairRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		mut  func(*fakeHost, *PairInput)
		want string
	}{
		"management only":          {func(h *fakeHost, _ *PairInput) { h.settings.Mode = appconfig.NetworkManagementOnly }, "L3"},
		"peer outside the transit": {func(_ *fakeHost, in *PairInput) { in.Peer.Transit = a("198.51.101.5") }, "same one"},
		"loopback is the service":  {func(_ *fakeHost, in *PairInput) { in.Peer.Loopback = a(svc) }, "service /32"},
		"wrong node":               {func(_ *fakeHost, in *PairInput) { in.Own.Management = a("192.0.2.99") }, "not on this host"},
		"wrong code":               {func(h *fakeHost, _ *PairInput) { h.peerErr = hajoin.ErrProof }, "does not match"},
		"other version":            {func(h *fakeHost, _ *PairInput) { h.peerHello.Version = "v0.9" }, "same version"},
		"no ospf":                  {func(h *fakeHost, _ *PairInput) { h.routerJSON = false }, "OSPF database"},
		"upstream unreachable":     {func(_ *fakeHost, in *PairInput) { in.Upstream = a("203.0.113.77") }, "does not reach"},
		"upstream is a pair node":  {func(_ *fakeHost, in *PairInput) { in.Upstream = in.Peer.Transit }, "not one of the pair"},
		"new node fails": {func(h *fakeHost, _ *PairInput) {
			h.peerProgress = []Progress{{State: StateFailed, Error: "MariaDB did not start"}}
		}, "MariaDB did not start"},
	} {
		t.Run(name, func(t *testing.T) {
			e, h, sink := newEnv(t)
			in := pairInput()
			c.mut(h, &in)
			err := e.Pair(t.Context(), in)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			if sink.last.State != StateFailed {
				t.Fatalf("progress %+v", sink.last)
			}
			// Nothing is changed before the checks pass.
			if c.want != "MariaDB did not start" && (exists(h, hanode.Path) || len(h.netApplied) > 0 || h.idx("data ") >= 0) {
				t.Fatalf("something changed: %v", h.events)
			}
		})
	}
}

func TestPreflight(t *testing.T) {
	e, h, _ := newEnv(t)
	checks := e.Preflight(t.Context(), pairInput())
	for _, c := range checks {
		if !c.OK {
			t.Errorf("%+v", c)
		}
	}
	if len(checks) < 6 || exists(h, hanode.Path) {
		t.Fatalf("checks %d, changed: %v", len(checks), h.events)
	}
	h.peerHello.Version = "v0.9"
	var bad []string
	for _, c := range e.Preflight(t.Context(), pairInput()) {
		if !c.OK {
			bad = append(bad, c.Name)
		}
	}
	if !slices.Equal(bad, []string{"Same version"}) {
		t.Fatalf("failing: %v", bad)
	}
}

func joinBundle() (hajoin.Bundle, string) {
	priv, pub, _ := NewWireGuardKey()
	_, pubA, _ := NewWireGuardKey()
	n := l3()
	n.Transit.Address = "198.51.100.230/24"
	n.Loopback = "192.0.2.252/32"
	return hajoin.Bundle{Created: time.Now(), PairKey: strings.Repeat("cd", 32), KEK: strings.Repeat("ef", 32), ReplPassword: "r", AdminPassword: "p",
		A:           hajoin.Identity{ID: "a", Hostname: "manager-a", Management: "192.0.2.20", Transit: ownTransit, Loopback: "192.0.2.251", Link: "169.254.59.1", WireGuardKey: pubA},
		B:           hajoin.Identity{ID: "b", Hostname: "manager-b", Management: "192.0.2.21", Transit: "198.51.100.230", Loopback: "192.0.2.252", Link: "169.254.59.2", WireGuardKey: pub},
		UpstreamRID: upstream, Network: n, WebPort: 8443}, priv
}

// Joining writes the node's identity and the pair's secrets first, brings the
// pair link up before the database, starts the controller unseeded, waits for
// the seed and removes the stale setup token.
func TestJoin(t *testing.T) {
	e, h, sink := newEnv(t)
	h.kek = []byte(strings.Repeat("00", 32)) // this node's own key, from its install
	b, priv := joinBundle()
	e.LocalAddrs = func() ([]netip.Addr, error) { return []netip.Addr{a("192.0.2.21")}, nil }
	h.status = ha.Status{Role: ha.RoleStandby}
	os.MkdirAll(filepath.Dir(filepath.Join(h.root, SetupTokenFile)), 0o755)
	os.WriteFile(filepath.Join(h.root, SetupTokenFile), []byte("tok\n"), 0o600)
	if err := e.Join(t.Context(), JoinInput{Bundle: b, WireGuardPrivate: priv}); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(sink.last.Log, "\n"))
	}
	if sink.last.State != StateDone || len(sink.last.Steps) != len(JoinSteps) {
		t.Fatalf("progress %+v", sink.last)
	}
	n, err := hanode.Load(filepath.Join(h.root, hanode.Path))
	if err != nil || n.ID != hanode.B || n.Peer.ID != hanode.A || n.Link != a("169.254.59.2") || n.Peer.WireGuardKey != b.A.WireGuardKey {
		t.Fatalf("node.yaml %+v %v", n, err)
	}
	if strings.TrimSpace(read(t, h, ha.PairKeyFile)) != b.PairKey || strings.TrimSpace(read(t, h, hadb.SecretPath(hadb.SecretRepl))) != "r" {
		t.Fatal("pair secrets")
	}
	if string(h.kek) != b.KEK || h.kekWrites != 1 {
		t.Fatalf("the pair's key-encryption key is not sealed: %d", h.kekWrites)
	}
	if len(h.netApplied) != 1 || h.netApplied[0].Transit.Address != "198.51.100.230/24" || h.netApplied[0].Loopback != "192.0.2.252/32" {
		t.Fatalf("network %+v", h.netApplied)
	}
	if !(h.idx("net apply") < h.idx("data install") && h.idx("data install") < h.idx("systemctl start easymanager-ha.service") && h.idx("systemctl start") < h.idx("systemctl restart easymanager-api.service")) {
		t.Fatalf("order: %v", h.events)
	}
	if h.idx("data promote") >= 0 {
		t.Fatal("a joining node is never promoted")
	}
	s, _ := ha.ReadState(filepath.Join(h.root, ha.StateFile))
	if s.Unseeded {
		t.Fatal("still unseeded")
	}
	if exists(h, SetupTokenFile) {
		t.Fatal("the stale setup token stays")
	}
}

func TestJoinRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		mut  func(*fakeHost, *JoinInput)
		want string
	}{
		"another key":   {func(_ *fakeHost, in *JoinInput) { in.WireGuardPrivate, _, _ = NewWireGuardKey() }, "pair-link key"},
		"bad bundle":    {func(_ *fakeHost, in *JoinInput) { in.Bundle.PairKey = "x" }, "pair_key"},
		"not this host": {func(_ *fakeHost, in *JoinInput) { in.Bundle.B.Management = "192.0.2.77" }, "not on this host"},
		"never seeded":  {func(h *fakeHost, _ *JoinInput) {}, "gave up"},
	} {
		t.Run(name, func(t *testing.T) {
			e, h, _ := newEnv(t)
			e.LocalAddrs = func() ([]netip.Addr, error) { return []netip.Addr{a("192.0.2.21")}, nil }
			e.Sleep = func(context.Context, time.Duration) {}
			e.SeedWait = 0
			if name == "never seeded" {
				e.SeedWait = time.Millisecond
				n := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
				e.Now = func() time.Time { n = n.Add(time.Minute); return n }
				h.status = ha.Status{Role: ha.RoleStandby, Peer: ha.PeerView{Lost: true}}
			}
			b, priv := joinBundle()
			in := JoinInput{Bundle: b, WireGuardPrivate: priv}
			c.mut(h, &in)
			h.status.Role = ha.RoleStandby
			err := e.Join(t.Context(), in)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
	// A node of another pair is refused.
	e, h, _ := newEnv(t)
	e.LocalAddrs = func() ([]netip.Addr, error) { return []netip.Addr{a("192.0.2.21")}, nil }
	b, priv := joinBundle()
	other := b
	other.A.Hostname = "elsewhere"
	h.status.Role = ha.RoleStandby
	if err := e.Join(t.Context(), JoinInput{Bundle: other, WireGuardPrivate: priv}); err != nil {
		t.Fatal(err)
	}
	if err := e.Join(t.Context(), JoinInput{Bundle: b, WireGuardPrivate: priv}); err == nil || !strings.Contains(err.Error(), "belongs to a pair already") {
		t.Fatalf("a node of another pair: %v", err)
	}
}

// Leaving removes the identity and the keys, gives the database back its
// single-node settings and renders the network without node.yaml (so svc0
// holds the service /32 again); it refuses while the peer is heard.
func TestLeave(t *testing.T) {
	e, h, sink := newEnv(t)
	if err := e.Pair(t.Context(), pairInput()); err != nil {
		t.Fatal(err)
	}
	h.status = ha.Status{Role: ha.RoleActive, Peer: ha.PeerView{Role: ha.RoleStandby}}
	if err := e.Leave(t.Context(), LeaveInput{}); err == nil || !strings.Contains(err.Error(), "still heard") {
		t.Fatalf("leaving with the peer up: %v", err)
	}
	if !exists(h, hanode.Path) {
		t.Fatal("refused, yet the identity is gone")
	}
	h.status.Peer.Lost = true
	h.netApplied = nil
	if err := e.Leave(t.Context(), LeaveInput{}); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(sink.last.Log, "\n"))
	}
	for _, p := range []string{hanode.Path, ha.PairKeyFile, ha.StateFile, hanode.WireGuardKeyFile, hanode.ActiveMarker, hanet.DropinPath(hanode.NetworkDropinDir)} {
		if exists(h, p) {
			t.Errorf("%s is still there", p)
		}
	}
	if h.idx("data release") < 0 || h.idx("systemctl disable --now easymanager-ha.service") < 0 || len(h.netApplied) != 1 {
		t.Fatalf("events %v", h.events)
	}
	if h.idx("systemctl disable") > h.idx("data release") {
		t.Fatal("the controller stops before the database is released")
	}
	// A node that is not paired.
	if err := e.Leave(t.Context(), LeaveInput{}); err == nil || !strings.Contains(err.Error(), "not part of a pair") {
		t.Fatalf("leaving twice: %v", err)
	}
}

func TestExchangeAndProcess(t *testing.T) {
	x := Exchange{Dir: t.TempDir()}
	now := time.Now()
	rq, err := x.Submit(Request{Action: ActionLeave, By: "alice"}, now)
	if err != nil || rq.ID == "" {
		t.Fatal(err)
	}
	if _, err := x.Submit(Request{Action: ActionLeave}, now); !errors.Is(err, ErrBusy) {
		t.Fatalf("second submit: %v", err)
	}
	if !x.Waiting() {
		t.Fatal("not waiting")
	}
	got, err := x.Take()
	if err != nil || got == nil || got.Action != ActionLeave || got.By != "alice" || x.Waiting() {
		t.Fatalf("take %+v %v", got, err)
	}
	// A running progress also blocks a new request.
	FileSink{Path: x.ProgressPath()}.Put(Progress{ID: "x", State: StateRunning, Updated: now})
	if _, err := x.Submit(Request{Action: ActionLeave}, now); !errors.Is(err, ErrBusy) {
		t.Fatalf("while running: %v", err)
	}
	if _, err := x.Submit(Request{Action: ActionLeave}, now.Add(time.Hour)); err != nil {
		t.Fatalf("a stale progress must not block: %v", err)
	}
	// A bad pair form fails with its progress, no step runs.
	x2 := Exchange{Dir: t.TempDir()}
	if _, err := x2.Submit(Request{Action: ActionPair, Pair: &PairRequest{PeerAddress: "nope"}}, now); err != nil {
		t.Fatal(err)
	}
	e, _, _ := newEnv(t)
	if err := Process(t.Context(), x2, e); err == nil || !strings.Contains(err.Error(), "not an IPv4 address") {
		t.Fatalf("process: %v", err)
	}
	if p, ok, _ := x2.Progress(); !ok || p.State != StateFailed {
		t.Fatalf("progress %+v", p)
	}
	if err := Process(t.Context(), x2, e); err != nil {
		t.Fatalf("nothing waits: %v", err)
	}
}
