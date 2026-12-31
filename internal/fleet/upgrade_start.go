package fleet

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/jobs"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
)

// ErrUpgradeNotConfirmed: the caller did not confirm the warning.
var ErrUpgradeNotConfirmed = errors.New("confirm must be true")

// UpgradeRequest asks for the release-push upgrade (or rollback) of one product.
type UpgradeRequest struct {
	Product string
	Release *relstore.Release
	// Store holds the release's tarball to push.
	Store    *relstore.Store
	Rollback bool
	// MaxSessions and MaxCalls: above zero, refuse (before and just before the switch) while the live load is higher.
	MaxSessions, MaxCalls int64
	// Nodes: the product's nodes. Nil for the core, IMS, DNS and the ePDG (the Service reaches them); EasyManager's own
	// pair brings its own.
	Nodes UpgradeNodes
	By    uint64
}

// UpgradeNeeds is the warning the caller must confirm for a product: what the upgrade does to the service.
type UpgradeNeeds struct {
	Single  bool   `json:"single" doc:"One node by design: it is upgraded in place and the product is down meanwhile"`
	Warning string `json:"warning" doc:"What the upgrade does to the live service; the caller confirms it"`
	Load    Load   `json:"load"`
}

// StartUpgrade starts the upgrade job and returns its id. One upgrade or rollback runs at a time.
func (s *Service) StartUpgrade(ctx context.Context, in UpgradeRequest) (uint64, error) {
	if in.Release == nil {
		return 0, &InputError{"give a release from the release store"}
	}
	if in.Product != in.Release.Product {
		return 0, &InputError{fmt.Sprintf("release %s is for %s, not %s", in.Release.ID, in.Release.Product, in.Product)}
	}
	if in.Product == relstore.KindEPDG {
		if in.Rollback {
			return 0, &InputError{"the ePDG rolls back by upgrading to the older release bundle (or a ref): upgrade to the release you want"}
		}
		return s.StartEpdgUpgrade(ctx, EpdgUpgradeRequest{Release: in.Release, Store: in.Store, By: in.By})
	}
	nodes := in.Nodes
	switch in.Product {
	case cluster.KindCore, cluster.KindIMS, cluster.KindDNS:
		s.mu.Lock()
		st := s.owners[in.Product]
		s.mu.Unlock()
		if st == nil {
			return 0, &NotOwnedError{Product: in.Product, Needs: in.Product}
		}
		if in.Store == nil {
			return 0, errors.New("no release store")
		}
		nodes = s.ProductNodes(in.Product, in.Store)
	case relstore.KindManager:
		if nodes == nil {
			return 0, errors.New("EasyManager's own nodes are not available")
		}
	default:
		return 0, &InputError{"the product is core, ims, dns, epdg or manager"}
	}
	if len(nodes.Letters()) == 0 {
		return 0, &InputError{pname(in.Product) + " has no node EasyManager knows: adopt the cluster first"}
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.upgradeRunning(ctx) != 0 {
		return 0, ErrUpgradeRunning
	}
	u := NewClusterUpgrade(in.Product, in.Release, nodes)
	u.Rollback, u.MaxSessions, u.MaxCalls = in.Rollback, in.MaxSessions, in.MaxCalls
	verb := "Upgrade"
	if in.Rollback {
		verb = "Roll back"
	}
	title := fmt.Sprintf("%s %s to %s", verb, pname(in.Product), in.Release.Version)
	if in.Rollback {
		title = fmt.Sprintf("Roll back %s from %s", pname(in.Product), in.Release.Version)
	}
	if len(nodes.Letters()) == 1 {
		title += " (single node, in place)"
	}
	id, err := s.o.Jobs.Start(ctx, jobs.Spec{Kind: "cluster.upgrade", Title: title, CreatedBy: in.By, Trigger: "Upgrades page",
		Input: map[string]any{"product": in.Product, "release": in.Release.ID, "rollback": in.Rollback, "max_sessions": in.MaxSessions, "max_calls": in.MaxCalls},
		Steps: u.Steps(), Result: func(*jobs.StepContext) any { return map[string]any{"product": in.Product, "release": in.Release.ID} }})
	if err != nil {
		return 0, err
	}
	s.upgradeMu.Lock()
	s.upgradeJob = id
	s.upgradeMu.Unlock()
	return id, nil
}

// UpgradeRunning is the id of the upgrade job that has not ended (0: none).
func (s *Service) UpgradeRunning(ctx context.Context) uint64 { return s.upgradeRunning(ctx) }

// UpgradeNode is one node in the Upgrades view.
type UpgradeNode struct {
	Node    string `json:"node" enum:"a,b"`
	Role    string `json:"role,omitempty" required:"false"`
	Version string `json:"version,omitempty" required:"false" doc:"The installed release (the ePDG: the kit commit)"`
	Error   string `json:"error,omitempty" required:"false" doc:"Why the node could not be read"`
}

// UpgradeProduct is one product in the Upgrades view.
type UpgradeProduct struct {
	Product  string        `json:"product" enum:"core,ims,dns,epdg,agw,manager"`
	Name     string        `json:"name"`
	Owned    bool          `json:"owned" doc:"EasyManager holds the product's owner token (every node, for the ePDG): it can upgrade it"`
	Single   bool          `json:"single"`
	Nodes    []UpgradeNode `json:"nodes"`
	Load     Load          `json:"load" doc:"The live service now, from the Overview: the quiet-moment check reads it"`
	Warning  string        `json:"warning" doc:"What the upgrade does to the live service; confirm it"`
	Releases []string      `json:"releases" doc:"Ids of the stored releases, newest first"`
}

// UpgradeView reads every product's nodes and what the store holds for them.
func (s *Service) UpgradeView(ctx context.Context, store *relstore.Store) ([]UpgradeProduct, error) {
	_, pairs, err := loadModel(ctx, s.o.DB)
	if err != nil {
		return nil, err
	}
	ents, err := store.List("")
	if err != nil {
		return nil, err
	}
	rel := map[string][]string{}
	for _, e := range ents {
		rel[e.Product] = append(rel[e.Product], e.ID)
	}
	ov := s.ServiceOverview(ctx)
	var out []UpgradeProduct
	for _, kind := range []string{cluster.KindCore, cluster.KindIMS, cluster.KindDNS, cluster.KindEPDG} {
		p := UpgradeProduct{Product: kind, Name: pname(kind), Nodes: []UpgradeNode{}, Releases: orEmpty(rel[kind])}
		pair := findPair(pairs, kind)
		if pair == nil || pair.State == "absent" {
			continue
		}
		p.Single = !pair.Paired && len(pair.Nodes) == 1
		if kind == cluster.KindEPDG {
			p.Name = "ePDG"
			p.Owned = len(s.EpdgOwnedNodes()) == epdgExpected(pairs)
			u := &EpdgUpgrade{API: s}
			for _, n := range s.EpdgOwnedNodes() {
				nd := UpgradeNode{Node: n}
				if st, err := u.status(ctx, n); err != nil {
					nd.Error = err.Error()
				} else {
					nd.Role, nd.Version = st.Role, short(st.Kit.Commit)
				}
				p.Nodes = append(p.Nodes, nd)
			}
			p.Warning = upgradeWarning(kind, p.Single)
			out = append(out, p)
			continue
		}
		s.mu.Lock()
		p.Owned = s.owners[kind] != nil
		s.mu.Unlock()
		pn := &productNodes{s: s, kind: kind}
		if p.Owned {
			for _, n := range pn.Letters() {
				nd := UpgradeNode{Node: n}
				if st, err := pn.State(ctx, n, ""); err != nil {
					nd.Error = err.Error()
				} else {
					nd.Role, nd.Version = st.Role, st.Version
				}
				p.Nodes = append(p.Nodes, nd)
			}
		}
		p.Load = loadFromOverview(kind, ov)
		p.Warning = upgradeWarning(kind, p.Single)
		out = append(out, p)
	}
	// The Wi-Fi gateway: listed with its nodes' kits; it is upgraded by ref on its own Upgrade page (no release bundle).
	if owned := s.AgwOwnedNodes(); len(owned) > 0 {
		p := UpgradeProduct{Product: cluster.KindAGW, Name: "Wi-Fi Gateway", Nodes: []UpgradeNode{}, Releases: []string{}, Owned: true, Single: len(owned) == 1}
		for _, n := range owned {
			nd := UpgradeNode{Node: n}
			var st agwStatus
			if err := s.AgwCall(ctx, n, http.MethodGet, "/api/v1/status", nil, &st); err != nil {
				nd.Error = err.Error()
			} else {
				nd.Role, nd.Version = st.Role, firstNonEmpty(st.Kit.Describe, short(st.Kit.Commit))
			}
			p.Nodes = append(p.Nodes, nd)
		}
		p.Warning = "The Wi-Fi gateway is upgraded by kit ref on its own Upgrade page (Wi-Fi Gateway, System, Upgrade): the standby node first, then Make Active"
		out = append(out, p)
	}
	return out, nil
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func upgradeWarning(kind string, single bool) string {
	switch {
	case single:
		return pname(kind) + " is one node by design: it is upgraded in place and its service is down during the upgrade"
	case kind == cluster.KindEPDG:
		return "The switchover drops the Wi-Fi Calling tunnels, which reconnect"
	case kind == cluster.KindCore:
		return "The switchover re-attaches every UE: data sessions drop for a few seconds and calls in progress end"
	case kind == cluster.KindIMS:
		return "The switchover drops the IMS registrations and calls in progress; phones register again"
	case kind == cluster.KindDNS:
		return "The switchover moves the name server addresses to the other node; queries are answered again within seconds"
	}
	return "The service is interrupted during the switchover"
}

// UpgradeWarning is the text the Upgrades page and the confirm refer to.
func UpgradeWarning(kind string, single bool) string { return upgradeWarning(kind, single) }
