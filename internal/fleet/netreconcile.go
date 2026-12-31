package fleet

// EasyManager tracks the cluster's UE address pools and keeps every owned
// product that must route to them in step with the packet core. The core
// plan's data networks (DNNs) are the single source of truth: EM reads their
// subnets and reconciles each owned pool-routing product's network model so it
// accepts (and routes to) every current pool.
//
// Why this exists: a product learns the core's UE pools over BGP, but only
// accepts the pools its network model names. Those were set once, by hand, at
// setup; adding a data network to the core (e.g. a Wi-Fi pool) did not reach
// the products, so their BGP import dropped the new pool and replies to those
// phones had no route back. EM now closes that gap for the whole cluster.
//
// The reconcile is ADDITIVE and matches each product's own mechanism:
//   - EasyDNS names its pools in a per-neighbour custom import accept list;
//     EM adds any missing pool to every custom-preset neighbour's accept.
//   - EasyIMS routes its pools with ue_pool routes (and a ue-pools import
//     preset that follows them); EM adds any missing pool as a ue_pool route,
//     copying the gateway/interface of the pools already there.
// EM never removes an entry it did not add, so an operator's own edits stand.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// netReconcileEvery is how often EM re-checks every owned product even when the
// core's pools have not changed (a product may have been restored, or an
// operator may have narrowed its import by hand).
const netReconcileEvery = 2 * time.Minute

// uePool is one of the core plan's data-network address pools.
type uePool struct {
	Name    string
	Purpose string
	CIDR    string // canonical (masked) CIDR, e.g. 10.48.0.0/24
}

// NetReconcileState is the last reconcile of one product, for the Cluster page.
type NetReconcileState struct {
	Product   string    `json:"product"`
	At        time.Time `json:"at"`
	Mechanism string    `json:"mechanism" enum:"routes,accept,none" doc:"How the product tracks pools: routes (ue_pool routes, EasyIMS), accept (custom import accept list, EasyDNS) or none (EM could not tell)"`
	Pools     []string  `json:"pools" doc:"The core's current UE pools EM keeps the product accepting"`
	Added     []string  `json:"added" doc:"What the last pass added (empty: already in step)"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
}

// coreUEPools reads the core plan's data-network pools (the plan in force when
// there is one, else the draft). Nil without an adopted, deployed core.
func (s *Service) coreUEPools(ctx context.Context) ([]uePool, error) {
	var st struct {
		Site    map[string]any `json:"site"`
		Applied map[string]any `json:"applied"`
	}
	if err := s.CoreCall(ctx, http.MethodGet, "/api/v1/core/site", nil, &st); err != nil {
		return nil, err
	}
	site := st.Applied
	if site == nil {
		site = st.Site
	}
	if site == nil {
		return nil, nil
	}
	dnns, _ := site["dnns"].([]any)
	var out []uePool
	seen := map[string]bool{}
	for _, d := range dnns {
		m, ok := d.(map[string]any)
		if !ok {
			continue
		}
		cidr, _ := m["subnet"].(string)
		p, err := netip.ParsePrefix(cidr)
		if err != nil {
			continue
		}
		c := p.Masked().String()
		if seen[c] {
			continue
		}
		seen[c] = true
		name, _ := m["name"].(string)
		purpose, _ := m["purpose"].(string)
		out = append(out, uePool{Name: name, Purpose: purpose, CIDR: c})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CIDR < out[j].CIDR })
	return out, nil
}

// poolHash identifies a set of pools, so a change wakes the reconcile.
func poolHash(pools []uePool) string {
	h := sha256.New()
	for _, p := range pools {
		fmt.Fprintf(h, "%s\n", p.CIDR)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// kickNetReconcile forces the next poll to reconcile the pools at once (after a
// product is newly claimed, so a new product does not wait the full period).
func (s *Service) kickNetReconcile() {
	s.mu.Lock()
	s.netReconcileAt = time.Time{}
	s.netPoolHash = ""
	s.mu.Unlock()
	s.PollSoon()
}

// NetReconcileStates is the last reconcile of each pool-routing product (the
// Cluster page shows them). A copy; safe to read.
func (s *Service) NetReconcileStates() []NetReconcileState {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []NetReconcileState
	for _, st := range s.netLast {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Product < out[j].Product })
	return out
}

// reconcileNetwork keeps the owned pool-routing products tracking the core's UE
// pools. It is called from every poll but does real work only when the pools
// changed or netReconcileEvery has passed, and never during a switchover.
func (s *Service) reconcileNetwork(ctx context.Context) {
	s.mu.Lock()
	fast := s.o.Now().Before(s.fastUntil)
	lastHash := s.netPoolHash
	lastAt := s.netReconcileAt
	var products []*ownState
	for _, o := range s.owners {
		if o.product == cluster.KindDNS || o.product == cluster.KindIMS {
			products = append(products, o)
		}
	}
	s.mu.Unlock()
	if fast || len(products) == 0 || ctx.Err() != nil {
		return
	}

	pools, err := s.coreUEPools(ctx)
	if err != nil {
		if !errors.Is(err, ErrNotAdopted) {
			s.o.Log.Warn("cluster: reading the core's UE pools for the network reconcile failed", "err", err)
		}
		return
	}
	if len(pools) == 0 {
		return
	}
	ph := poolHash(pools)
	due := ph != lastHash || lastAt.IsZero() || s.o.Now().Sub(lastAt) >= netReconcileEvery
	if !due {
		return
	}

	s.netMu.Lock()
	defer s.netMu.Unlock()
	for _, st := range products {
		if ctx.Err() != nil {
			return
		}
		s.reconcileProductPools(ctx, st, pools)
	}
	s.mu.Lock()
	s.netPoolHash = ph
	s.netReconcileAt = s.o.Now()
	s.mu.Unlock()
}

// reconcileProductPools brings one product's network model into step with the
// pools and records the result. It reads the model, adds whatever pool it
// lacks (its own way), previews, applies and confirms. Nothing is applied when
// the model is already in step or the preview reports a problem.
func (s *Service) reconcileProductPools(ctx context.Context, st *ownState, pools []uePool) {
	res := &NetReconcileState{Product: st.product, At: s.o.Now().UTC(), Added: []string{}}
	res.Pools = make([]string, len(pools))
	for i, p := range pools {
		res.Pools[i] = p.CIDR
	}
	defer func() {
		s.mu.Lock()
		if s.netLast == nil {
			s.netLast = map[string]*NetReconcileState{}
		}
		s.netLast[st.product] = res
		s.mu.Unlock()
	}()

	cl, err := s.ownerClient(ctx, st, s.o.Timeout)
	if err != nil {
		res.Error = err.Error()
		return
	}
	model, err := cl.GetNetworkModel(ctx)
	if err != nil {
		res.Error = fmt.Sprintf("reading the network model: %v", err)
		return
	}
	added, how := reconcilePoolsInModel(model, pools)
	res.Mechanism = how
	if how == "none" {
		res.OK = true
		res.Error = "EasyManager could not tell how this product tracks UE pools (no ue_pool routes and no custom import neighbours): left unchanged"
		return
	}
	if len(added) == 0 {
		res.OK = true
		return
	}

	pv, err := cl.PreviewNetworkModel(ctx, model)
	if err != nil {
		res.Error = fmt.Sprintf("previewing the pool change: %v", err)
		return
	}
	if len(pv.Problems) > 0 {
		res.Error = fmt.Sprintf("the product's preview reported %d problem(s); not applied", len(pv.Problems))
		return
	}
	if len(pv.Routing.Delta.Add) == 0 && len(pv.Routing.Delta.Delete) == 0 {
		// The model changed but FRR did not: nothing to apply.
		res.OK = true
		return
	}
	tx, err := cl.ApplyNetworkModel(ctx, model, true, st.product == cluster.KindDNS)
	if err != nil {
		res.Error = fmt.Sprintf("applying the pool change: %v", err)
		return
	}
	if err := cl.ConfirmNetworkTx(ctx, tx.ID); err != nil {
		res.Error = fmt.Sprintf("confirming the pool change (it will revert): %v", err)
		return
	}
	res.OK = true
	res.Added = added
	s.o.Log.Info("cluster: added UE pools to a product's network", "product", st.product, "how", how, "pools", strings.Join(added, ", "))
}

// reconcilePoolsInModel adds every pool the model lacks, by the product's own
// mechanism, and returns what it added and which mechanism it used:
//   - "routes": the model routes its pools with ue_pool routes (EasyIMS).
//   - "accept": the model names its pools in custom import accept lists (EasyDNS).
//   - "none":   neither was found; the model is left unchanged.
// m is mutated in place.
func reconcilePoolsInModel(m map[string]any, pools []uePool) (added []string, how string) {
	if hasUEPoolRoutes(m) {
		return addIMSPoolRoutes(m, pools), "routes"
	}
	if hasCustomImportNeighbour(m) {
		return addDNSPoolsToAccept(m, pools), "accept"
	}
	return nil, "none"
}

// prefixOfEntry parses the prefix at the start of an import entry such as
// "10.45.0.0/24 le 32" or "10.45.0.0/24".
func prefixOfEntry(s string) (netip.Prefix, bool) {
	f := strings.Fields(strings.TrimSpace(s))
	if len(f) == 0 {
		return netip.Prefix{}, false
	}
	p, err := netip.ParsePrefix(f[0])
	if err != nil {
		return netip.Prefix{}, false
	}
	return p.Masked(), true
}

// mapAt returns m[k] as a map, creating helpers to walk the generic model.
func mapAt(m map[string]any, k string) (map[string]any, bool) {
	v, ok := m[k].(map[string]any)
	return v, ok
}

// routesOf returns the model's routes slice and whether it is present.
func routesOf(m map[string]any) ([]any, bool) {
	r, ok := m["routes"].([]any)
	return r, ok
}

func hasUEPoolRoutes(m map[string]any) bool {
	rs, _ := routesOf(m)
	for _, r := range rs {
		if rm, ok := r.(map[string]any); ok {
			if p, _ := rm["purpose"].(string); p == "ue_pool" {
				return true
			}
		}
	}
	return false
}

// coreNeighbours returns the BGP neighbours whose import preset is "custom"
// (the pool-accept neighbours a core announces its UE pools to).
func customImportNeighbours(m map[string]any) []map[string]any {
	routing, ok := mapAt(m, "routing")
	if !ok {
		return nil
	}
	bgp, ok := mapAt(routing, "bgp")
	if !ok {
		return nil
	}
	nbrs, ok := bgp["neighbors"].([]any)
	if !ok {
		return nil
	}
	var out []map[string]any
	for _, n := range nbrs {
		nm, ok := n.(map[string]any)
		if !ok {
			continue
		}
		imp, ok := mapAt(nm, "import")
		if !ok {
			continue
		}
		if p, _ := imp["preset"].(string); p == "custom" {
			out = append(out, nm)
		}
	}
	return out
}

func hasCustomImportNeighbour(m map[string]any) bool {
	return len(customImportNeighbours(m)) > 0
}

// addDNSPoolsToAccept adds every missing pool to each custom-preset neighbour's
// import.accept as "<cidr> le 32". Returns the pools added (once, deduplicated).
func addDNSPoolsToAccept(m map[string]any, pools []uePool) []string {
	addedSet := map[string]bool{}
	for _, nm := range customImportNeighbours(m) {
		imp, _ := mapAt(nm, "import")
		cur, _ := imp["accept"].([]any)
		have := map[string]bool{}
		for _, e := range cur {
			if s, ok := e.(string); ok {
				if p, ok := prefixOfEntry(s); ok {
					have[p.String()] = true
				}
			}
		}
		for _, pool := range pools {
			if have[pool.CIDR] {
				continue
			}
			pfx := netip.MustParsePrefix(pool.CIDR)
			entry := fmt.Sprintf("%s le %d", pool.CIDR, pfx.Addr().BitLen())
			cur = append(cur, entry)
			have[pool.CIDR] = true
			addedSet[pool.CIDR] = true
		}
		imp["accept"] = cur
	}
	return sortedKeys(addedSet)
}

// addIMSPoolRoutes adds a ue_pool route for every pool the model does not route
// yet, copying the gateway and interface of an existing ue_pool route (the
// next hop toward the core's UPF). Without one to copy, nothing is added.
func addIMSPoolRoutes(m map[string]any, pools []uePool) []string {
	rs, _ := routesOf(m)
	have := map[string]bool{}
	var tmpl map[string]any
	for _, r := range rs {
		rm, ok := r.(map[string]any)
		if !ok {
			continue
		}
		if p, _ := rm["purpose"].(string); p != "ue_pool" {
			continue
		}
		if dst, _ := rm["destination"].(string); dst != "" {
			if pfx, err := netip.ParsePrefix(dst); err == nil {
				have[pfx.Masked().String()] = true
			}
		}
		if tmpl == nil {
			tmpl = rm
		}
	}
	if tmpl == nil {
		return nil // no existing ue_pool route: cannot infer the next hop
	}
	gw, _ := tmpl["gateway"].(string)
	iface, _ := tmpl["interface"].(string)
	var added []string
	for _, pool := range pools {
		if have[pool.CIDR] {
			continue
		}
		name := pool.Name
		if name == "" {
			name = pool.Purpose
		}
		rs = append(rs, map[string]any{
			"destination": pool.CIDR,
			"gateway":     gw,
			"interface":   iface,
			"description":  strings.TrimSpace(fmt.Sprintf("UE pool %s (EasyOpen5GS pair, via UPF %s)", name, gw)),
			"purpose":     "ue_pool",
			"source":      "learned-with-fallback",
			"recursive":   true,
		})
		have[pool.CIDR] = true
		added = append(added, pool.CIDR)
	}
	m["routes"] = rs
	sort.Strings(added)
	return added
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- product network API client (EasyDNS and EasyIMS share it) ----

const (
	pathNetwork        = "/api/v1/network"
	pathNetworkPreview = "/api/v1/network/preview"
	pathNetworkApply   = "/api/v1/network/apply"
)

// GetNetworkModel reads a product's network model (the "model" of GET /network).
func (c *Core) GetNetworkModel(ctx context.Context) (map[string]any, error) {
	var resp map[string]any
	if err := c.do(ctx, http.MethodGet, pathNetwork, nil, &resp, maxModel, "network.read"); err != nil {
		return nil, err
	}
	model, _ := resp["model"].(map[string]any)
	if model == nil {
		return nil, errors.New("the product's network answer had no model")
	}
	return model, nil
}

// netPreview is the part of POST /network/preview EM reads.
type netPreview struct {
	Problems []any `json:"problems"`
	Routing  struct {
		SyntaxOK bool `json:"syntax_ok"`
		Delta    struct {
			Add    []string `json:"add"`
			Delete []string `json:"delete"`
		} `json:"delta"`
	} `json:"routing"`
}

// PreviewNetworkModel validates a model and reports the file/FRR changes
// (POST /network/preview; the body is the model itself).
func (c *Core) PreviewNetworkModel(ctx context.Context, model map[string]any) (*netPreview, error) {
	var pv netPreview
	if err := c.do(ctx, http.MethodPost, pathNetworkPreview, model, &pv, maxModel, "network.write"); err != nil {
		return nil, err
	}
	return &pv, nil
}

// netTx is the part of POST /network/apply EM reads.
type netTx struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// ApplyNetworkModel applies a model; it reverts unless confirmed before the
// deadline. forPair applies it to both nodes at once where the product takes it
// (EasyDNS); EasyIMS has no such field and the standby follows by replication.
func (c *Core) ApplyNetworkModel(ctx context.Context, model map[string]any, acknowledge, forPair bool) (*netTx, error) {
	body := map[string]any{"model": model, "acknowledge": acknowledge, "timeout_sec": 120}
	if forPair {
		body["for_pair"] = true
	}
	var tx netTx
	if err := c.do(ctx, http.MethodPost, pathNetworkApply, body, &tx, maxModel, "network.write"); err != nil {
		return nil, err
	}
	if tx.ID == "" {
		return nil, errors.New("the product applied the network change without a transaction id")
	}
	return &tx, nil
}

// ConfirmNetworkTx keeps an applied change (POST /network/transactions/{id}/confirm).
func (c *Core) ConfirmNetworkTx(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, pathNetwork+"/transactions/"+id+"/confirm", map[string]any{}, nil, 1<<20, "network.write")
}
