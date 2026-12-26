package main

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/Easy5GCore/EasyCore-HA/hactl"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
	"github.com/Easy5GCore/EasyManager/internal/hapair"
	"github.com/Easy5GCore/EasyManager/internal/netcfg"
)

// In l3 mode the owner record carries the transit address and service /32 from
// the network section (the GUI's saved settings win over the file); explicit
// owner.* values win over both; management-only has none.
func TestOwnerAddresses(t *testing.T) {
	cfg := appconfig.Defaults()
	st := netcfg.NewStore(t.TempDir())
	if tr, ad := ownerAddresses(cfg, st); tr != "" || ad != "" {
		t.Errorf("management-only: %q %q", tr, ad)
	}
	cfg.Network = appconfig.Network{Mode: appconfig.NetworkL3,
		Transit:         appconfig.NetworkTransit{Interface: "ens19", Address: "198.51.100.2/24", Gateway: "198.51.100.1"},
		ServiceAddress:  "203.0.113.30/32",
		ServiceNetworks: []string{"203.0.113.0/24"}}
	if tr, ad := ownerAddresses(cfg, st); tr != "198.51.100.2" || ad != "203.0.113.30" {
		t.Errorf("l3: %q %q", tr, ad)
	}
	saved := cfg.Network
	saved.Transit.Address = "198.51.100.5/24"
	if err := st.Save(saved); err != nil {
		t.Fatal(err)
	}
	if tr, _ := ownerAddresses(cfg, st); tr != "198.51.100.5" {
		t.Errorf("saved settings: %q", tr)
	}
	cfg.Owner.Address = "203.0.113.99"
	if _, ad := ownerAddresses(cfg, st); ad != "203.0.113.99" {
		t.Errorf("explicit owner.address: %q", ad)
	}
}

// GET /cluster's manager block carries the same transit address and service
// /32 the owner record does, so EasyManager's own diagram card shows them.
func TestManagerViewCarriesOwnerAddresses(t *testing.T) {
	cfg := appconfig.Defaults()
	st := netcfg.NewStore(t.TempDir())
	base := fleet.Manager{Hostname: "manager", Management: "192.0.2.5", Version: "test"}
	if m := managerView(base, cfg, st, nil)(); m.Transit != "" || m.Address != "" || m.Management != "192.0.2.5" {
		t.Errorf("management-only: %+v", m)
	}
	cfg.Network = appconfig.Network{Mode: appconfig.NetworkL3,
		Transit:         appconfig.NetworkTransit{Interface: "ens19", Address: "198.51.100.2/24", Gateway: "198.51.100.1"},
		ServiceAddress:  "203.0.113.30/32",
		ServiceNetworks: []string{"203.0.113.0/24"}}
	if m := managerView(base, cfg, st, nil)(); m.Transit != "198.51.100.2" || m.Address != "203.0.113.30" {
		t.Errorf("l3: %+v", m)
	}
}

// On a node of a pair the owner record lists both API nodes with their pins,
// the floating /32 as its address, and every address the token may be used
// from: both nodes' management, transit and loopback, and the service /32.
// A single node's identity is unchanged.
func TestWithPairIdentity(t *testing.T) {
	dir := t.TempDir()
	cfg := appconfig.Defaults()
	cfg.StateDir = dir
	cfg.HTTP.Listen = "192.0.2.20:8443"
	if err := os.MkdirAll(filepath.Join(dir, "ha"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, hapair.PeerPinFile), []byte("PE:ER\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.HTTP.Insecure = true // no pin refresh over the (absent) pair link
	base := func() fleet.Identity {
		return fleet.Identity{Name: "manager-a", Version: "v1", WebURL: "http://192.0.2.20:8443", APIURL: "http://192.0.2.20:8443", Pin: "SE:LF",
			Callers: []string{"192.0.2.20"}, Management: "192.0.2.20", Transit: "198.51.100.2", Address: "203.0.113.30"}
	}
	oldFile := nodeFile
	defer func() { nodeFile = oldFile }()

	nodeFile = filepath.Join(dir, "none.yaml")
	id := withPair(base, cfg, hactl.Control{})()
	if len(id.Nodes) != 0 || len(id.Callers) != 1 {
		t.Fatalf("a single node changed: %+v", id)
	}

	_, pubA, _ := hapair.NewWireGuardKey()
	_, pubB, _ := hapair.NewWireGuardKey()
	a := hapair.Identity{ID: "a", Hostname: "manager-a", Management: netip.MustParseAddr("192.0.2.20"), Transit: netip.MustParseAddr("198.51.100.2"),
		Loopback: netip.MustParseAddr("203.0.113.31"), Link: netip.MustParseAddr("169.254.59.1"), WireGuardKey: pubA}
	b := hapair.Identity{ID: "b", Hostname: "manager-b", Management: netip.MustParseAddr("192.0.2.21"), Transit: netip.MustParseAddr("198.51.100.3"),
		Loopback: netip.MustParseAddr("203.0.113.32"), Link: netip.MustParseAddr("169.254.59.2"), WireGuardKey: pubB}
	for _, self := range []struct {
		own, peer hapair.Identity
		first     string
	}{{a, b, "manager-a"}, {b, a, "manager-a"}} {
		n := hapair.Node(self.own, self.peer)
		n.UpstreamRID = netip.MustParseAddr("198.51.100.1")
		raw, err := yaml.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		nodeFile = filepath.Join(dir, "node-"+self.own.ID+".yaml")
		if err := os.WriteFile(nodeFile, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		id := withPair(base, cfg, hactl.Control{})()
		for _, want := range []string{"192.0.2.20", "192.0.2.21", "198.51.100.2", "198.51.100.3", "203.0.113.31", "203.0.113.32", "203.0.113.30"} {
			if !slices.Contains(id.Callers, want) {
				t.Errorf("node %s: callers %v lack %s", self.own.ID, id.Callers, want)
			}
		}
		if len(id.Nodes) != 2 || id.Nodes[0].Name != "manager-a" || id.Nodes[1].Name != "manager-b" || id.Nodes[0].URL != "http://192.0.2.20:8443" || id.Nodes[1].URL != "http://192.0.2.21:8443" {
			t.Errorf("node %s: nodes %+v", self.own.ID, id.Nodes)
		}
		own, peer := 0, 1
		if self.own.ID == "b" {
			own, peer = 1, 0
		}
		if id.Nodes[own].Pin != "SE:LF" || id.Nodes[peer].Pin != "PE:ER" {
			t.Errorf("node %s: pins %+v", self.own.ID, id.Nodes)
		}
		if id.Address != "203.0.113.30" {
			t.Errorf("the service /32 is the address: %q", id.Address)
		}
	}
}
