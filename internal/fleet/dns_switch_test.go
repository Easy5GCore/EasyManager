package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// fakeDNSNode is an EasyDNS node: POST /api/v1/ha/cluster/switchover with the owner token (the active node answers; a
// standby answers 503).
type fakeDNSNode struct {
	mu      sync.Mutex
	standby bool
	status  int // 0: accepted
	bodies  []map[string]any
	auth    []string
}

func dnsNode(t *testing.T, n *fakeDNSNode) (string, string) {
	t.Helper()
	srv := otherServer(t)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		defer n.mu.Unlock()
		if r.Method != "POST" || r.URL.Path != "/api/v1/ha/cluster/switchover" {
			w.WriteHeader(404)
			return
		}
		if n.standby {
			w.WriteHeader(503)
			_, _ = io.WriteString(w, `{"code":"ha.standby","detail":"standby"}`)
			return
		}
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		n.bodies = append(n.bodies, b)
		n.auth = append(n.auth, r.Header.Get("Authorization"))
		if n.status != 0 {
			w.WriteHeader(n.status)
			_, _ = io.WriteString(w, `{"code":"ha.cluster_switchover","detail":"Node B has not caught up"}`)
			return
		}
		_, _ = io.WriteString(w, `{"accepted":true,"reason":"started"}`)
	})
	return srv.URL, Fingerprint(srv.Certificate().Raw)
}

// Once EasyManager owns EasyDNS, Make Active on the dns pair goes straight to the active EasyDNS node with the owner
// token (never through the core), with EasyManager named as the origin.
func TestDNSSwitchoverIsDirectWhenEasyManagerOwnsEasyDNS(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	f := newFakeCore(t)
	adopt(t, s, f)
	a, b := &fakeDNSNode{}, &fakeDNSNode{standby: true}
	ua, pa := dnsNode(t, a)
	ub, pb := dnsNode(t, b)
	s.mu.Lock()
	s.owners["dns"] = &ownState{product: "dns", token: "edns_tok", nodeURL: ua, nodePin: pa}
	s.learned["dns-a"] = learnedNode{base: ua, pin: pa}
	s.learned["dns-b"] = learnedNode{base: ub, pin: pb}
	s.mu.Unlock()
	before := f.requests.Load()

	out, err := s.Switchover(ctx, "dns", "b")
	if err != nil || !out.Accepted || out.Via != "EasyDNS node a" {
		t.Fatalf("switchover: %+v %v", out, err)
	}
	if len(a.bodies) != 1 || a.auth[0] != "Bearer edns_tok" || a.bodies[0]["pair"] != "dns" || a.bodies[0]["node"] != "b" {
		t.Fatalf("the active node got %+v %v", a.bodies, a.auth)
	}
	if o, _ := a.bodies[0]["origin"].(map[string]any); o["product"] != "EasyManager" {
		t.Errorf("origin %+v", a.bodies[0]["origin"])
	}
	if got := f.requests.Load(); got != before {
		t.Errorf("the core was asked %d times: the owner switches EasyDNS itself", got-before)
	}
	// the node that is active already: nothing is sent
	out, err = s.Switchover(ctx, "dns", "a")
	if err != nil || !out.Accepted || !strings.Contains(out.Reason, "already") || len(a.bodies) != 1 {
		t.Fatalf("already active: %+v %v", out, err)
	}
	// the pair's refusal comes back as the error EasyManager's API turns into accepted false
	a.mu.Lock()
	a.status = 409
	a.mu.Unlock()
	_, err = s.Switchover(ctx, "dns", "b")
	var ce *CoreError
	if !errors.As(err, &ce) || ce.Status != 409 || !strings.Contains(ce.Detail, "not caught up") {
		t.Fatalf("refusal: %v", err)
	}
	// the view says node b is active (after a switchover): the request goes to b
	a.mu.Lock()
	a.status, a.standby = 0, true
	a.mu.Unlock()
	b.mu.Lock()
	b.standby = false
	b.mu.Unlock()
	if out, err = s.Switchover(ctx, "dns", "b"); err != nil || !out.Accepted || out.Via != "EasyDNS node b" || len(b.bodies) != 1 {
		t.Fatalf("the standby answers 503, the other node is tried: %+v %v", out, err)
	}
}

// EasyManager does not own EasyDNS: the core (which does) is asked, as before.
func TestDNSSwitchoverThroughTheCoreWhenNotOwned(t *testing.T) {
	s, _ := newService(t)
	f := newFakeCore(t)
	adopt(t, s, f)
	if _, handled, _ := s.dnsSwitchover(context.Background(), "b"); handled {
		t.Fatal("not owned: the core's path is used")
	}
	if _, err := s.Switchover(context.Background(), "dns", "b"); err != nil {
		t.Fatalf("through the core: %v", err)
	}
	f.mu.Lock()
	n := len(f.methods)
	f.mu.Unlock()
	if n == 0 {
		t.Error("the core was not asked")
	}
}
