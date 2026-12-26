package fleet

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
)

// Re-addressing EasyManager: the new address reaches every owned node (three fake nodes) BEFORE the address moves, and a
// node that refuses the record stops the change.
func TestAnnounceCallersReachesEveryOwnedNode(t *testing.T) {
	ver := "v0.3.0"
	s := ownService(t, &ver)
	ctx := context.Background()
	now := time.Now()
	s.o.Now = func() time.Time { return now }
	var mu sync.Mutex
	callers := []string{"192.0.2.50"}
	base := s.o.Identity
	s.o.Identity = func() Identity {
		id := base()
		mu.Lock()
		defer mu.Unlock()
		id.Callers = slices.Clone(callers)
		return id
	}
	core := newOwnedNode(t, ownerclaim.EasyOpen5GS, true)
	adoptNode(t, s, core)
	ims := newOwnedNode(t, ownerclaim.EasyIMS, false)
	epdg := newOwnedNode(t, EpdgSpec, false)
	if _, err := s.Own(ctx, OwnRequest{Product: "ims", Code: ims.code()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Own(ctx, OwnRequest{Product: "epdg", Node: "a", Code: epdg.code()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Own(ctx, OwnRequest{Product: "core", Code: core.code()}); err != nil {
		t.Fatal(err)
	}
	nodes := map[string]*ownedNode{"core": core, "ims": ims, "epdg": epdg}

	mu.Lock()
	callers = append(callers, "192.0.2.60")
	mu.Unlock()
	if err := s.AnnounceCallers(ctx); err != nil {
		t.Fatal(err)
	}
	for name, n := range nodes {
		if !slices.Contains(n.lastPut().CallerAddresses, "192.0.2.60") || !slices.Contains(n.lastPut().CallerAddresses, "192.0.2.50") {
			t.Errorf("%s has callers %v: the new address must be added next to the old one", name, n.lastPut().CallerAddresses)
		}
	}

	// one node refuses: the change must not go on
	mu.Lock()
	callers = append(callers, "192.0.2.61")
	mu.Unlock()
	ims.mu.Lock()
	ims.putStatus = 500
	ims.mu.Unlock()
	err := s.AnnounceCallers(ctx)
	if err == nil || !strings.Contains(err.Error(), "ims") {
		t.Fatalf("a node that refused the record must stop the change, naming it: %v", err)
	}
}

func TestAnnounceCallersWithNothingOwned(t *testing.T) {
	ver := "v0.3.0"
	s := ownService(t, &ver)
	if err := s.AnnounceCallers(context.Background()); err != nil {
		t.Fatal(err)
	}
}
