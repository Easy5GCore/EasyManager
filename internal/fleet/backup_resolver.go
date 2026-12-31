package fleet

// The unified cluster backup (internal/clusterbackup) calls each product with EasyManager's owner token: this file
// finds the node to call (a pair's active node; each ePDG node) and reads the cluster plan the backup records.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/clusterbackup"
)

// BackupPlan is the cluster as the backup manifest records it.
func (s *Service) BackupPlan(ctx context.Context) (clusterbackup.Plan, error) {
	v, err := s.View(ctx)
	if err != nil {
		return clusterbackup.Plan{}, err
	}
	if !v.Adopted || v.Cluster == nil {
		return clusterbackup.Plan{}, ErrNotAdopted
	}
	owned := map[string]bool{}
	for _, o := range v.Ownership {
		owned[o.Product] = o.State == OwnerStateOwned
	}
	p := clusterbackup.Plan{Name: v.Cluster.Name, Mode: v.Cluster.Mode,
		Manager: clusterbackup.PlanNode{Letter: "a", Hostname: v.Manager.Hostname, Management: v.Manager.Management, Transit: v.Manager.Transit, Loopback: v.Manager.Address, Version: v.Manager.Version}}
	for _, pr := range v.Pairs {
		if pr.State == "absent" && len(pr.Nodes) == 0 {
			continue
		}
		pp := clusterbackup.PlanPair{Kind: pr.Kind, Product: pr.Product, Name: pr.Name, Paired: pr.Paired, Active: pr.Active, Owned: owned[pr.Kind], Nodes: []clusterbackup.PlanNode{}}
		for _, n := range pr.Nodes {
			pp.Nodes = append(pp.Nodes, clusterbackup.PlanNode{Letter: n.Letter, Hostname: n.Hostname, Management: n.Management, Transit: n.Transit, Loopback: n.Loopback, Version: n.Version})
		}
		p.Pairs = append(p.Pairs, pp)
	}
	return p, nil
}

// BackupResolve implements clusterbackup.Resolver: kind is core, ims, dns (the pair's active node) or epdg-a, epdg-b.
// A product that is not part of the cluster or that EasyManager does not own is a clusterbackup.SkipError.
func (s *Service) BackupResolve(ctx context.Context, kind string) (clusterbackup.Client, clusterbackup.Target, error) {
	v, err := s.View(ctx)
	if err != nil {
		return nil, clusterbackup.Target{}, err
	}
	pairKind, letter := kind, ""
	if IsEpdgKey(kind) {
		pairKind, letter = cluster.KindEPDG, strings.TrimPrefix(kind, "epdg-")
	}
	if IsAgwKey(kind) {
		pairKind, letter = cluster.KindAGW, strings.TrimPrefix(kind, "agw-")
	}
	tgt := clusterbackup.Target{Product: productName(pairKind)}
	if kind == cluster.KindDNS || kind == cluster.KindCore || kind == cluster.KindIMS || IsEpdgKey(kind) || IsAgwKey(kind) {
		// valid
	} else {
		return nil, tgt, &InputError{"unknown backup part: " + kind}
	}
	var pair *Pair
	for i := range v.Pairs {
		if v.Pairs[i].Kind == pairKind && v.Pairs[i].State != "absent" && len(v.Pairs[i].Nodes) > 0 {
			pair = &v.Pairs[i]
		}
	}
	if pair == nil {
		return nil, tgt, clusterbackup.Skip("%s is not part of this cluster", tgt.Product)
	}
	if letter == "" {
		letter = pair.Active
		if letter == "" {
			letter = "a"
		}
	}
	tgt.Node = letter
	for _, n := range pair.Nodes {
		if n.Letter == letter {
			tgt.Hostname, tgt.Version = n.Hostname, n.Version
		}
	}
	if tgt.Hostname == "" {
		return nil, tgt, clusterbackup.Skip("%s node %s is not in the cluster", tgt.Product, strings.ToUpper(letter))
	}
	if IsAgwKey(kind) {
		st, err := s.agwNode(letter)
		if errors.Is(err, ErrAgwNodeNotOwned) {
			return nil, tgt, clusterbackup.Skip("EasyManager has not claimed the Wi-Fi gateway node %s: take ownership of it on Adopt and Own", strings.ToUpper(letter))
		}
		if err != nil {
			return nil, tgt, err
		}
		cl, err := st.client(0)
		if err != nil {
			return nil, tgt, &ReachError{err}
		}
		return &clusterbackup.HTTPClient{Base: cl.Base, Token: cl.Token, HTTP: cl.HTTP}, tgt, nil
	}
	if IsEpdgKey(kind) {
		st, err := s.epdgNode(letter)
		if errors.Is(err, ErrEpdgNodeNotOwned) {
			return nil, tgt, clusterbackup.Skip("EasyManager has not claimed the ePDG node %s: take ownership of it on Adopt and Own", strings.ToUpper(letter))
		}
		if err != nil {
			return nil, tgt, err
		}
		cl, err := st.client(0)
		if err != nil {
			return nil, tgt, &ReachError{err}
		}
		return &clusterbackup.HTTPClient{Base: cl.Base, Token: cl.Token, HTTP: cl.HTTP}, tgt, nil
	}
	s.mu.Lock()
	st := s.owners[kind]
	var tok string
	if st != nil {
		tok = st.token
	}
	s.mu.Unlock()
	if st == nil {
		if kind == cluster.KindDNS {
			return nil, tgt, clusterbackup.Skip("EasyManager does not own EasyDNS directly (the core still does): transfer it on Adopt and Own to include it")
		}
		return nil, tgt, clusterbackup.Skip("EasyManager does not own %s: take ownership of it on Adopt and Own", tgt.Product)
	}
	t, err := s.ConsoleTarget(ctx, kind+"-"+letter)
	if err != nil {
		return nil, tgt, err
	}
	if !t.Known || t.Base == "" || t.Pin == "" {
		return nil, tgt, clusterbackup.Skip("the address and certificate of %s node %s are not known yet", tgt.Product, strings.ToUpper(letter))
	}
	hc, err := PinnedClient(t.Pin, 0)
	if err != nil {
		return nil, tgt, fmt.Errorf("%s node %s: %w", tgt.Product, strings.ToUpper(letter), err)
	}
	return &clusterbackup.HTTPClient{Base: strings.TrimSuffix(t.Base, "/"), Token: tok, HTTP: hc}, tgt, nil
}

type backupResolver struct{ s *Service }

func (r backupResolver) Resolve(ctx context.Context, kind string) (clusterbackup.Client, clusterbackup.Target, error) {
	return r.s.BackupResolve(ctx, kind)
}

// BackupResolver is the Service as a clusterbackup.Resolver.
func (s *Service) BackupResolver() clusterbackup.Resolver { return backupResolver{s} }
