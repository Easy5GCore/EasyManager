package centrallog

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

func TestNodesFromView(t *testing.T) {
	if nodesFromView(&fleet.View{Adopted: false}) != nil {
		t.Fatal("nodes without a cluster")
	}
	v := &fleet.View{Adopted: true,
		Pairs: []fleet.Pair{
			{Kind: "core", State: "ok", Nodes: []fleet.Node{
				{Letter: "a", Hostname: "EASYOPEN5GS-00101-A", Management: "192.0.2.10", Transit: "198.51.100.10", Loopback: "203.0.113.10", Role: "active"},
				{Letter: "b", Hostname: "EASYOPEN5GS-00101-B", Management: "192.0.2.11", Role: "standby"}}},
			// a single node
			{Kind: "ims", State: "ok", Nodes: []fleet.Node{{Letter: "a", Hostname: "EASYIMS-00101", Management: "192.0.2.20", Role: "single"}}},
			{Kind: "epdg", State: "ok", Nodes: []fleet.Node{
				{Letter: "a", Hostname: "EPDG-00101-A", Management: "192.0.2.40", Loopback: "203.0.113.40"},
				{Letter: "b", Hostname: "EPDG-00101-B", Management: "192.0.2.41"}}},
			{Kind: "dns", State: "absent"},
		},
		Ownership: []fleet.Ownership{
			{Product: "core", State: "owned"},
			{Product: "ims", State: "not_owned"},
			{Product: "epdg", State: "partly_owned", Nodes: []fleet.OwnedNode{{Letter: "a", Owned: true}, {Letter: "b"}}},
			{Product: "dns", State: "absent"},
		}}
	got := nodesFromView(v)
	if len(got) != 5 {
		t.Fatalf("%d nodes: %+v", len(got), got)
	}
	byID := map[string]Node{}
	for _, n := range got {
		byID[SourceID(n.Product, n.Letter)] = n
	}
	if n := byID["core-a"]; !n.Owned || n.Role != "active" || !slices.Equal(n.Addresses, []string{"192.0.2.10", "198.51.100.10", "203.0.113.10"}) {
		t.Fatalf("core-a: %+v", n)
	}
	if n := byID["core-b"]; !n.Owned || n.Role != "standby" {
		t.Fatalf("core-b: %+v", n)
	}
	if n := byID["ims-a"]; n.Owned || n.NotOwnedNote == "" {
		t.Fatalf("ims-a: %+v", n)
	}
	if !byID["epdg-a"].Owned || byID["epdg-b"].Owned || byID["epdg-b"].NotOwnedNote == "" {
		t.Fatalf("epdg: %+v %+v", byID["epdg-a"], byID["epdg-b"])
	}
}

type fakeFleetService struct {
	calls []string
	ship  oscfg.LogShip
}

func (f *fakeFleetService) View(context.Context) (*fleet.View, error) { return &fleet.View{}, nil }
func (f *fakeFleetService) ProductLogs(_ context.Context, product, letter, q string) (int, []byte, error) {
	f.calls = append(f.calls, "logs "+product+"-"+letter+"?"+q)
	return 200, []byte(`{}`), nil
}
func (f *fakeFleetService) EpdgCall(_ context.Context, letter, method, path string, in, out any) error {
	f.calls = append(f.calls, method+" "+letter+" "+path)
	switch method {
	case http.MethodGet:
		*(out.(*oscfg.LogShip)) = f.ship
	case http.MethodPut:
		f.ship = in.(oscfg.LogShip)
	}
	return nil
}

func TestFleetAdapter(t *testing.T) {
	f := &fakeFleetService{ship: oscfg.LogShip{Destinations: []oscfg.LogDestination{{Name: "siem", Host: "198.51.100.9", Port: 514, Proto: "udp"}}}}
	a := FromFleet(f)
	ctx := context.Background()
	l, err := a.EpdgLogShip(ctx, "b")
	if err != nil || len(l.Destinations) != 1 {
		t.Fatalf("%+v %v", l, err)
	}
	if err := a.PutEpdgLogShip(ctx, "b", oscfg.LogShip{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.ProductLogs(ctx, "dns", "a", "fn=system"); err != nil {
		t.Fatal(err)
	}
	want := []string{"GET b /api/v1/logs/destinations", "PUT b /api/v1/logs/destinations", "logs dns-a?fn=system"}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls %q", f.calls)
	}
	if !fleet.EpdgPathAllowed(http.MethodGet, epdgLogShipPath) || !fleet.EpdgPathAllowed(http.MethodPut, epdgLogShipPath) {
		t.Fatal("the ePDG log shipping path is not allowed")
	}
	if !fleet.StandbyPathAllowed(http.MethodGet, "/api/v1/logs") {
		t.Fatal("a standby's log is not in the standby scope")
	}
}
