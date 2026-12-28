package main

import (
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// The ePDG nodes send to EasyManager's management address; without one (listening on every address), to the web
// address's host, then the service or transit address.
func TestAdvertiseAddress(t *testing.T) {
	for _, c := range []struct {
		id   fleet.Identity
		want string
	}{
		{fleet.Identity{Management: "192.0.2.5", WebURL: "https://em.example.net:8443", Address: "203.0.113.5"}, "192.0.2.5"},
		{fleet.Identity{WebURL: "https://em.example.net:8443", Address: "203.0.113.5"}, "em.example.net"},
		{fleet.Identity{WebURL: "https://[2001:db8::5]:8443"}, "2001:db8::5"},
		{fleet.Identity{Address: "203.0.113.5", Transit: "198.51.100.5"}, "203.0.113.5"},
		{fleet.Identity{Transit: "198.51.100.5"}, "198.51.100.5"},
	} {
		if got := advertiseAddress(c.id); got != c.want {
			t.Errorf("%+v: %q, want %q", c.id, got, c.want)
		}
	}
}

// The pair letter comes from the pair view's node with this host's name.
func TestSelfNode(t *testing.T) {
	self := selfNode(func() fleet.Manager {
		return fleet.Manager{Hostname: "EASYMANAGER-B", Nodes: []fleet.ManagerNode{{ID: "a", Name: "EASYMANAGER-A"}, {ID: "b", Name: "easymanager-b"}}}
	})
	if h, n := self(); h != "EASYMANAGER-B" || n != "b" {
		t.Fatalf("%s %s", h, n)
	}
	single := selfNode(func() fleet.Manager { return fleet.Manager{Hostname: "EASYMANAGER"} })
	if h, n := single(); h != "EASYMANAGER" || n != "" {
		t.Fatalf("single: %s %s", h, n)
	}
}
