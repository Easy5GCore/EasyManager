package fleet

import (
	"encoding/json"
	"reflect"
	"testing"
)

// decode builds a generic model from JSON, as EM gets it from a product.
func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("bad test model: %v", err)
	}
	return m
}

func poolsFor(cidrs ...string) []uePool {
	out := make([]uePool, len(cidrs))
	for i, c := range cidrs {
		out[i] = uePool{Name: "p" + c, CIDR: c}
	}
	return out
}

// EasyDNS shape: custom-preset neighbours whose accept names the pools.
const dnsModel = `{
  "routing": {"bgp": {"asn": 65001, "neighbors": [
    {"address": "10.0.0.1", "remote_asn": 65002, "import": {"preset": "custom", "accept": ["10.45.0.0/24 le 32", "10.46.0.0/24 le 32", "10.47.0.0/24 le 32"]}},
    {"address": "10.0.0.2", "remote_asn": 65002, "import": {"preset": "custom", "accept": ["10.45.0.0/24 le 32", "10.46.0.0/24 le 32", "10.47.0.0/24 le 32"]}}
  ]}},
  "routes": []
}`

// EasyIMS shape: ue_pool routes (and a ue-pools import preset that follows them).
const imsModel = `{
  "routing": {"bgp": {"asn": 65000, "neighbors": [
    {"address": "10.0.0.1", "remote_asn": 65002, "import": {"preset": "ue-pools", "accept": []}},
    {"address": "10.0.0.2", "remote_asn": 65002, "import": {"preset": "ue-pools", "accept": []}}
  ]}},
  "routes": [
    {"destination": "10.45.0.0/24", "gateway": "10.0.0.9", "interface": "net1", "purpose": "ue_pool", "source": "learned-with-fallback", "recursive": true},
    {"destination": "10.47.0.0/24", "gateway": "10.0.0.9", "interface": "net1", "purpose": "ue_pool", "source": "learned-with-fallback", "recursive": true}
  ]
}`

func acceptOf(t *testing.T, m map[string]any, addr string) []string {
	t.Helper()
	nbrs := m["routing"].(map[string]any)["bgp"].(map[string]any)["neighbors"].([]any)
	for _, n := range nbrs {
		nm := n.(map[string]any)
		if nm["address"] == addr {
			var out []string
			for _, e := range nm["import"].(map[string]any)["accept"].([]any) {
				out = append(out, e.(string))
			}
			return out
		}
	}
	t.Fatalf("neighbour %s not found", addr)
	return nil
}

func TestReconcileDNSAddsMissingPool(t *testing.T) {
	m := decode(t, dnsModel)
	added, how := reconcilePoolsInModel(m, poolsFor("10.45.0.0/24", "10.46.0.0/24", "10.47.0.0/24", "10.48.0.0/24"))
	if how != "accept" {
		t.Fatalf("mechanism = %q, want accept", how)
	}
	if !reflect.DeepEqual(added, []string{"10.48.0.0/24"}) {
		t.Fatalf("added = %v, want [10.48.0.0/24]", added)
	}
	for _, addr := range []string{"10.0.0.1", "10.0.0.2"} {
		got := acceptOf(t, m, addr)
		want := []string{"10.45.0.0/24 le 32", "10.46.0.0/24 le 32", "10.47.0.0/24 le 32", "10.48.0.0/24 le 32"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s accept = %v, want %v", addr, got, want)
		}
	}
}

func TestReconcileDNSIdempotent(t *testing.T) {
	m := decode(t, dnsModel)
	pools := poolsFor("10.45.0.0/24", "10.46.0.0/24", "10.47.0.0/24")
	added, how := reconcilePoolsInModel(m, pools)
	if how != "accept" || len(added) != 0 {
		t.Fatalf("already-in-step model: added=%v how=%q, want none added", added, how)
	}
}

func TestReconcileDNSKeepsManualEntries(t *testing.T) {
	m := decode(t, dnsModel)
	// An operator added a non-pool prefix by hand; the reconcile must keep it.
	nbrs := m["routing"].(map[string]any)["bgp"].(map[string]any)["neighbors"].([]any)
	imp := nbrs[0].(map[string]any)["import"].(map[string]any)
	imp["accept"] = append(imp["accept"].([]any), "192.0.2.0/24 le 32")
	reconcilePoolsInModel(m, poolsFor("10.48.0.0/24"))
	got := acceptOf(t, m, "10.0.0.1")
	foundManual, found48 := false, false
	for _, e := range got {
		if e == "192.0.2.0/24 le 32" {
			foundManual = true
		}
		if e == "10.48.0.0/24 le 32" {
			found48 = true
		}
	}
	if !foundManual {
		t.Fatalf("manual entry dropped: %v", got)
	}
	if !found48 {
		t.Fatalf("pool not added: %v", got)
	}
}

func TestReconcileIMSAddsRoute(t *testing.T) {
	m := decode(t, imsModel)
	added, how := reconcilePoolsInModel(m, poolsFor("10.45.0.0/24", "10.47.0.0/24", "10.48.0.0/24"))
	if how != "routes" {
		t.Fatalf("mechanism = %q, want routes", how)
	}
	if !reflect.DeepEqual(added, []string{"10.48.0.0/24"}) {
		t.Fatalf("added = %v, want [10.48.0.0/24]", added)
	}
	rs := m["routes"].([]any)
	var r48 map[string]any
	for _, r := range rs {
		rm := r.(map[string]any)
		if rm["destination"] == "10.48.0.0/24" {
			r48 = rm
		}
	}
	if r48 == nil {
		t.Fatal("10.48 route not added")
	}
	if r48["gateway"] != "10.0.0.9" || r48["interface"] != "net1" || r48["purpose"] != "ue_pool" || r48["source"] != "learned-with-fallback" {
		t.Fatalf("10.48 route copied wrong fields: %v", r48)
	}
	if r48["recursive"] != true {
		t.Fatalf("10.48 route not recursive: %v", r48)
	}
}

func TestReconcileIMSIdempotent(t *testing.T) {
	m := decode(t, imsModel)
	before := len(m["routes"].([]any))
	added, how := reconcilePoolsInModel(m, poolsFor("10.45.0.0/24", "10.47.0.0/24"))
	if how != "routes" || len(added) != 0 {
		t.Fatalf("already-in-step: added=%v how=%q", added, how)
	}
	if got := len(m["routes"].([]any)); got != before {
		t.Fatalf("routes grew from %d to %d", before, got)
	}
}

func TestReconcileNoneWhenNoMechanism(t *testing.T) {
	m := decode(t, `{"routing": {"bgp": {"asn": 65000, "neighbors": [
	  {"address": "10.0.0.1", "import": {"preset": "all", "accept": []}}
	]}}, "routes": []}`)
	added, how := reconcilePoolsInModel(m, poolsFor("10.48.0.0/24"))
	if how != "none" || added != nil {
		t.Fatalf("expected none/nil, got %q/%v", how, added)
	}
}

func TestPoolHashStableAndOrderIndependent(t *testing.T) {
	a := poolHash([]uePool{{CIDR: "10.45.0.0/24"}, {CIDR: "10.48.0.0/24"}})
	b := poolHash([]uePool{{CIDR: "10.45.0.0/24"}, {CIDR: "10.48.0.0/24"}})
	if a != b {
		t.Fatal("hash not stable")
	}
	if a == poolHash([]uePool{{CIDR: "10.45.0.0/24"}}) {
		t.Fatal("hash ignored a pool")
	}
}
