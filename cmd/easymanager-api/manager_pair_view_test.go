package main

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/Easy5GCore/EasyCore-HA/ha"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
	"github.com/Easy5GCore/EasyManager/internal/hapair"
	"github.com/Easy5GCore/EasyManager/internal/netcfg"
)

type fakeStatus struct {
	st    ha.Status
	fresh bool
	err   error
}

func (f *fakeStatus) ReadStatus() (ha.Status, bool, error) { return f.st, f.fresh, f.err }

// pairNodeFile writes node identity of node own (a or b) of a pair and points nodeFile at it.
func pairNodeFile(t *testing.T, own string) {
	t.Helper()
	dir := t.TempDir()
	_, pubA, _ := hapair.NewWireGuardKey()
	_, pubB, _ := hapair.NewWireGuardKey()
	a := hapair.Identity{ID: "a", Hostname: "manager-a", Management: netip.MustParseAddr("192.0.2.20"), Transit: netip.MustParseAddr("198.51.100.2"),
		Loopback: netip.MustParseAddr("203.0.113.31"), Link: netip.MustParseAddr("169.254.59.1"), WireGuardKey: pubA}
	b := hapair.Identity{ID: "b", Hostname: "manager-b", Management: netip.MustParseAddr("192.0.2.21"), Transit: netip.MustParseAddr("198.51.100.3"),
		Loopback: netip.MustParseAddr("203.0.113.32"), Link: netip.MustParseAddr("169.254.59.2"), WireGuardKey: pubB}
	n := hapair.Node(a, b)
	if own == "b" {
		n = hapair.Node(b, a)
	}
	raw, err := yaml.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	old := nodeFile
	t.Cleanup(func() { nodeFile = old })
	nodeFile = filepath.Join(dir, "node.yaml")
	if err := os.WriteFile(nodeFile, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// managerView fills the pair's nodes from the node identity and the HA
// controller's live status: a then b, role, health, last heard; none on a
// single node; unknown when the status is not fresh or the peer is lost.
func TestManagerViewPairNodesFromHAStatus(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.StateDir = t.TempDir()
	cfg.HTTP.Listen = "192.0.2.20:8443"
	st := netcfg.NewStore(cfg.StateDir)
	base := fleet.Manager{Hostname: "manager-a", Management: "192.0.2.20", Version: "v1"}
	heard := time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)

	// A single node: no nodes.
	old := nodeFile
	nodeFile = filepath.Join(t.TempDir(), "none.yaml")
	if m := managerView(base, cfg, st, pairView(cfg, &fakeStatus{}))(); len(m.Nodes) != 0 {
		t.Fatalf("a single node has no pair nodes: %+v", m.Nodes)
	}
	nodeFile = old

	pairNodeFile(t, "a")
	fake := &fakeStatus{fresh: true, st: ha.Status{Node: "a", Role: ha.RoleActive, Updated: heard,
		Peer: ha.PeerView{Node: "b", Role: ha.RoleStandby, SeenLink: heard.Add(-time.Second), SeenMgmt: heard}}}
	m := managerView(base, cfg, st, pairView(cfg, fake))()
	if len(m.Nodes) != 2 || m.Nodes[0].ID != "a" || m.Nodes[1].ID != "b" {
		t.Fatalf("nodes: %+v", m.Nodes)
	}
	a, b := m.Nodes[0], m.Nodes[1]
	if a.Role != "active" || a.Health != "ok" || b.Role != "standby" || b.Health != "ok" || a.Name != "manager-a" ||
		a.Management != "192.0.2.20" || b.Transit != "198.51.100.3" || b.Loopback != "203.0.113.32" || a.URL != "https://192.0.2.20:8443" ||
		b.LastHeard == nil || !b.LastHeard.Equal(heard) || a.LastHeard == nil {
		t.Fatalf("a=%+v b=%+v", a, b)
	}

	// After a switchover seen from node b (now active): the roles follow, a then b order is kept.
	pairNodeFile(t, "b")
	fake.st.Node, fake.st.Role, fake.st.Peer.Node, fake.st.Peer.Role = "b", ha.RoleActive, "a", ha.RoleStandby
	m = managerView(base, cfg, st, pairView(cfg, fake))()
	if m.Nodes[0].ID != "a" || m.Nodes[0].Role != "standby" || m.Nodes[1].Role != "active" {
		t.Fatalf("from b: %+v", m.Nodes)
	}

	// The peer is lost: its role is unknown and it is failing.
	fake.st.Peer.Lost = true
	m = managerView(base, cfg, st, pairView(cfg, fake))()
	if m.Nodes[0].Role != "unknown" || m.Nodes[0].Health != "failing" || m.Nodes[1].Role != "active" {
		t.Fatalf("peer lost: %+v", m.Nodes)
	}

	// No fresh status (the controller is down): everything unknown, never a guessed role.
	for _, f := range []*fakeStatus{{fresh: false}, {err: errors.New("no status")}} {
		m = managerView(base, cfg, st, pairView(cfg, f))()
		if len(m.Nodes) != 2 || m.Nodes[0].Role != "unknown" || m.Nodes[1].Role != "unknown" || m.Nodes[0].Health != "unknown" {
			t.Fatalf("no status: %+v", m.Nodes)
		}
	}
}

// The identity (what the products are told) carries the same roles.
func TestWithPairIdentityCarriesRoles(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.StateDir = t.TempDir()
	cfg.HTTP.Listen = "192.0.2.20:8443"
	cfg.HTTP.Insecure = true
	pairNodeFile(t, "a")
	fake := &fakeStatus{fresh: true, st: ha.Status{Node: "a", Role: ha.RoleActive, Peer: ha.PeerView{Node: "b", Role: ha.RoleStandby}}}
	base := func() fleet.Identity { return fleet.Identity{Name: "manager-a", Callers: []string{"192.0.2.20"}} }
	id := withPair(base, cfg, fake)()
	if len(id.Nodes) != 2 || id.Nodes[0].Role != "active" || id.Nodes[1].Role != "standby" || id.Nodes[1].Health != "ok" || id.Nodes[1].Transit != "198.51.100.3" {
		t.Fatalf("identity nodes: %+v", id.Nodes)
	}
	fake.st.Role, fake.st.Peer.Role = ha.RoleStandby, ha.RoleActive
	id = withPair(base, cfg, fake)()
	if id.Nodes[0].Role != "standby" || id.Nodes[1].Role != "active" {
		t.Fatalf("after a switchover: %+v", id.Nodes)
	}
	fake.fresh = false
	id = withPair(base, cfg, fake)()
	if id.Nodes[0].Role != "" || id.Nodes[1].Role != "" {
		t.Fatalf("not fresh: roles are not told: %+v", id.Nodes)
	}
}
