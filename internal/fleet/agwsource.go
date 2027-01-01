package fleet

// Giving the Wi-Fi gateway the packet core as its cluster-diagram source.
// The gateway's own web UI draws the whole stack by reading the core's
// GET /ha/cluster (internal/coresource on the node); to do that it needs the
// core's node addresses, their certificate pins, and a read-only (ha.read)
// token. EasyManager already owns the core, so it mints that token and hands
// the gateway everything, once, at Add Product. Without this the gateway's
// diagram shows its own pair and the rest Not Known (still correct, just not
// the whole stack).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// clusterReaderSA is the core service account EasyManager makes for the
// gateways' read-only cluster reads.
const clusterReaderSA = "easyagw-cluster-reader"

// RefreshAgwClusterSource gives every owned gateway node the core as its
// cluster source again (a fresh read-only token and the core's current
// addresses and pins): after Add Product without the core, or when the core's
// token or certificates have changed.
func (s *Service) RefreshAgwClusterSource(ctx context.Context) error {
	letters := s.AgwOwnedNodes()
	if len(letters) == 0 {
		return &InputError{"EasyManager owns no Wi-Fi gateway node"}
	}
	return s.provisionClusterSource(ctx, letters, func(string) {})
}

// provisionClusterSource gives each gateway node the core as its cluster
// source. It is best effort in one way only: when EasyManager does not own
// the core (nothing to read from), it is skipped, not failed.
func (s *Service) provisionClusterSource(ctx context.Context, letters []string, detail func(string)) error {
	detail("Read the core's nodes")
	var nodes peerNodes
	if err := s.CoreCall(ctx, http.MethodGet, PathOwnerNodes, nil, &nodes); err != nil {
		if errors.Is(err, ErrNotAdopted) {
			detail("the packet core is not owned by EasyManager: the gateway's diagram shows its own pair only")
			return nil
		}
		return fmt.Errorf("reading the core's nodes: %w", err)
	}
	var addrs, fps []string
	for _, n := range nodes.Nodes {
		if n.URL != "" {
			if u, err := url.Parse(n.URL); err == nil && u.Host != "" {
				addrs = append(addrs, u.Host)
			}
		}
		if fp, err := NormFingerprint(n.Fingerprint); err == nil && fp != "" {
			fps = append(fps, fp)
		}
	}
	if len(addrs) == 0 {
		return errors.New("the core listed no node addresses to read its cluster model from")
	}

	detail("Make a read-only token on the core")
	token, err := s.coreReadToken(ctx)
	if err != nil {
		return err
	}

	body := map[string]any{"addresses": addrs, "fingerprints": fps, "token": token}
	for _, l := range letters {
		detail("Give node " + up(l) + " the core as its cluster source")
		if err := s.AgwCall(ctx, l, http.MethodPut, "/api/v1/cluster/source", body, nil); err != nil {
			return fmt.Errorf("node %s: %w", up(l), err)
		}
	}
	return nil
}

// coreReadToken ensures the read-only service account on the core and issues
// a fresh ha.read token for it.
func (s *Service) coreReadToken(ctx context.Context) (string, error) {
	id, err := s.ensureClusterReaderSA(ctx)
	if err != nil {
		return "", err
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := s.CoreCall(ctx, http.MethodPost, fmt.Sprintf("/api/v1/service-accounts/%d/tokens", id),
		map[string]any{"name": "easyagw-cluster", "permissions": []string{"ha.read"}}, &tok); err != nil {
		return "", fmt.Errorf("making the read-only token on the core: %w", err)
	}
	if tok.Token == "" {
		return "", errors.New("the core returned no token")
	}
	return tok.Token, nil
}

// ensureClusterReaderSA returns the id of the core's read-only service
// account, creating it when it is not there yet.
func (s *Service) ensureClusterReaderSA(ctx context.Context) (uint64, error) {
	var acct struct {
		ID uint64 `json:"id"`
	}
	err := s.CoreCall(ctx, http.MethodPost, "/api/v1/service-accounts",
		map[string]any{"name": clusterReaderSA, "description": "EasyAGW cluster-diagram reader (set by EasyManager)", "roles": []string{"automation-readonly"}}, &acct)
	if err == nil {
		return acct.ID, nil
	}
	var ce *CoreError
	if errors.As(err, &ce) && ce.Status == http.StatusConflict {
		return s.coreSAIDByName(ctx, clusterReaderSA)
	}
	return 0, fmt.Errorf("making the read-only account on the core: %w", err)
}

func (s *Service) coreSAIDByName(ctx context.Context, name string) (uint64, error) {
	var list []struct {
		ID   uint64 `json:"id"`
		Name string `json:"name"`
	}
	if err := s.CoreCall(ctx, http.MethodGet, "/api/v1/service-accounts", nil, &list); err != nil {
		return 0, fmt.Errorf("listing the core's service accounts: %w", err)
	}
	for _, a := range list {
		if a.Name == name {
			return a.ID, nil
		}
	}
	return 0, fmt.Errorf("the core has no %q service account", name)
}
