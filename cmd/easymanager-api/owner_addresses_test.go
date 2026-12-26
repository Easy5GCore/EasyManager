package main

import (
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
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
	if m := managerView(base, cfg, st)(); m.Transit != "" || m.Address != "" || m.Management != "192.0.2.5" {
		t.Errorf("management-only: %+v", m)
	}
	cfg.Network = appconfig.Network{Mode: appconfig.NetworkL3,
		Transit:         appconfig.NetworkTransit{Interface: "ens19", Address: "198.51.100.2/24", Gateway: "198.51.100.1"},
		ServiceAddress:  "203.0.113.30/32",
		ServiceNetworks: []string{"203.0.113.0/24"}}
	if m := managerView(base, cfg, st)(); m.Transit != "198.51.100.2" || m.Address != "203.0.113.30" {
		t.Errorf("l3: %+v", m)
	}
}
