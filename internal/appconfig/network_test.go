package appconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNetworkSectionLoads(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.yaml")
	y := "network:\n  mode: l3\n  transit: {interface: ens19, address: 198.51.100.2/24, gateway: 198.51.100.1, mtu: 0}\n" +
		"  service_address: 203.0.113.30\n  service_networks: [203.0.113.0/24]\n"
	if err := os.WriteFile(p, []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	n := c.Network.Normalized()
	if n.ServiceAddress != "203.0.113.30/32" || n.OSPF.Area != "0.0.0.0" || n.TransitIP() != "198.51.100.2" || n.ServiceIP() != "203.0.113.30" {
		t.Errorf("%+v", n)
	}
	// a bad section stops the load
	if err := os.WriteFile(p, []byte("network:\n  mode: l3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "network.transit") {
		t.Errorf("err = %v", err)
	}
	// the default is management-only
	if d := Defaults(); d.Network.Mode != NetworkManagementOnly || d.Validate() != nil {
		t.Errorf("%+v", d.Network)
	}
}

func TestServiceIntervalMinimum(t *testing.T) {
	c := Defaults()
	if c.Fleet.ServiceInterval != 3*time.Second || c.Validate() != nil {
		t.Fatalf("default %s: %v", c.Fleet.ServiceInterval, c.Validate())
	}
	c.Fleet.ServiceInterval = time.Second
	if c.Validate() == nil {
		t.Error("1s is below the minimum of 2s")
	}
}
