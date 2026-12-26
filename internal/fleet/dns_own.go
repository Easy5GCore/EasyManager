package fleet

// EasyManager owns EasyDNS itself (not through the core).
//
// Two ways in. EasyDNS has no owner: the operator makes a local owner code on
// EasyDNS and EasyManager claims it like any product. The core owns EasyDNS:
// EasyManager (which owns the core) asks the core for a transfer
// (POST /owner/dns/transfer; the core asks EasyDNS with its own owner token),
// shows the certificate fingerprint EasyDNS presents, and, once the operator
// confirms that fingerprint, claims EasyDNS directly with the one-use code.
// EasyDNS then makes EasyManager the owner and the core a scoped delegate
// (the DNS plan, the appliances and telecom DNS); a release by EasyManager
// hands EasyDNS back to the core.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// Paths on the core and on EasyDNS.
const (
	PathCoreDNSTransfer = "/api/v1/owner/dns/transfer"
	PathCoreEasyDNS     = "/api/v1/easydns"
	// PathDNSOwnerRotate is EasyDNS's own path for the rotation.
	PathDNSOwnerRotate = "/api/v1/owner/token/rotate"
)

// OwnerDNSSecret is the secret store entry of the EasyDNS owner token.
const OwnerDNSSecret = "fleet.owner.dns.token"

// DNSTransfer is a transfer code the core asked EasyDNS for. The code stays
// in memory (one use, one hour) until the operator confirms the fingerprint
// and EasyManager claims with it; it is never returned.
type DNSTransfer struct {
	Fingerprint string    `json:"fingerprint" doc:"The EasyDNS node's HTTPS certificate fingerprint (SHA-256, colon-hex uppercase): check it against the node, then confirm it when you take ownership"`
	Address     string    `json:"address" doc:"The management address and port the code names" example:"192.0.2.53:8443"`
	Node        string    `json:"node" enum:"a,b" doc:"The EasyDNS node that made the code (the pair's active node)"`
	ExpiresAt   time.Time `json:"expires_at" doc:"The code expires then (one hour after the core asked); ask again after that"`
}

type pendingTransfer struct {
	DNSTransfer
	code string
}

// dnsTransferReply is the core's answer (internal/easydns TransferResult).
type dnsTransferReply struct {
	Code        string    `json:"code"`
	Fingerprint string    `json:"fingerprint"`
	Address     string    `json:"address"`
	Node        string    `json:"node"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// TransferDNS asks the core, with its owner token, for EasyDNS's transfer
// code. It needs the core owned. The code is kept in memory; the fingerprint
// is returned for the operator to check.
func (s *Service) TransferDNS(ctx context.Context) (*DNSTransfer, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	core := s.owners[cluster.KindCore]
	_, dnsOwned := s.owners[cluster.KindDNS]
	s.mu.Unlock()
	if dnsOwned {
		return nil, ErrOwned
	}
	if core == nil {
		return nil, &NotOwnedError{Product: cluster.KindDNS, Needs: cluster.KindCore}
	}
	var r dnsTransferReply
	if err := s.coreCall(ctx, core, http.MethodPost, PathCoreDNSTransfer, nil, &r); err != nil {
		return nil, err
	}
	fp, err := NormFingerprint(r.Fingerprint)
	if err != nil || r.Code == "" {
		return nil, &ReachError{errors.New("the core answered the EasyDNS transfer without a usable code and fingerprint")}
	}
	if _, err := ownerclaim.EasyDNS.ParseCode(r.Code); err != nil {
		return nil, &ReachError{fmt.Errorf("the core answered an EasyDNS transfer code that is not one: %w", err)}
	}
	p := &pendingTransfer{DNSTransfer: DNSTransfer{Fingerprint: fp, Address: r.Address, Node: r.Node, ExpiresAt: r.ExpiresAt}, code: r.Code}
	s.mu.Lock()
	s.dnsPending = p
	s.mu.Unlock()
	return &p.DNSTransfer, nil
}

// takePending is the transfer code to claim with, once the operator confirmed
// the fingerprint it names.
func (s *Service) takePending(fingerprint string) (string, error) {
	fp, err := NormFingerprint(fingerprint)
	if err != nil {
		return "", &InputError{"confirm the EasyDNS certificate fingerprint EasyManager showed (64 hex digits), or paste an EasyDNS owner code"}
	}
	s.mu.Lock()
	p := s.dnsPending
	s.mu.Unlock()
	switch {
	case p == nil:
		return "", &InputError{"no EasyDNS transfer is open: ask the core for a transfer code first, or paste an owner code made on EasyDNS"}
	case !s.o.Now().Before(p.ExpiresAt):
		return "", &InputError{"the EasyDNS transfer code expired: ask the core for a new one"}
	case p.Fingerprint != fp:
		return "", &InputError{"the fingerprint does not match the one the EasyDNS node presents (" + p.Fingerprint + "): nothing was claimed"}
	}
	return p.code, nil
}

func (s *Service) clearPending() {
	s.mu.Lock()
	s.dnsPending = nil
	s.mu.Unlock()
}

// dnsRecord is EasyManager's record as EasyDNS takes it (its PUT /owner has
// no web URL, management, transit or address fields).
type dnsRecord struct {
	Name            string                 `json:"name"`
	Product         string                 `json:"product"`
	Version         string                 `json:"version"`
	Nodes           []ownerclaim.OwnerNode `json:"nodes"`
	CallerAddresses []string               `json:"caller_addresses"`
}

func (r OwnerRecord) forDNS() dnsRecord {
	return dnsRecord{Name: r.Name, Product: r.Product, Version: r.Version, Nodes: r.Nodes, CallerAddresses: r.CallerAddresses}
}

// dnsNodes is GET /easydns on the core (the nodes as the core claimed them).
type dnsNodes struct {
	Nodes []struct {
		Node        string `json:"node"`
		Management  string `json:"management"`
		Port        int    `json:"port"`
		Fingerprint string `json:"fingerprint"`
	} `json:"nodes"`
}

// learnDNSNodes learns both EasyDNS nodes' addresses and certificate pins
// from the core that claimed them (GET /easydns with the core's owner
// token): EasyManager owns EasyDNS directly but only the claimed node's pin
// is in its owner code. A node is accepted only at one of the DNS pair's own
// addresses.
func (s *Service) learnDNSNodes(ctx context.Context) error {
	s.mu.Lock()
	core := s.owners[cluster.KindCore]
	dns := s.owners[cluster.KindDNS]
	s.mu.Unlock()
	if core == nil || dns == nil {
		return nil
	}
	var r dnsNodes
	if err := s.coreCall(ctx, core, http.MethodGet, PathCoreEasyDNS, nil, &r); err != nil {
		return err
	}
	cu, _ := url.Parse(dns.nodeURL)
	for _, n := range r.Nodes {
		if (n.Node != "a" && n.Node != "b") || n.Management == "" || n.Port == 0 {
			continue
		}
		base, err := s.vouchedBase(ctx, cluster.KindDNS, dns, "https://"+net.JoinHostPort(n.Management, strconv.Itoa(n.Port)))
		if err != nil {
			s.o.Log.Warn("cluster: an EasyDNS node the core listed was refused", "err", err)
			continue
		}
		fp, err := NormFingerprint(n.Fingerprint)
		if err != nil {
			continue
		}
		bu, _ := url.Parse(base)
		if cu != nil && bu.Host == cu.Host {
			if fp != dns.nodePin {
				s.notePeer(cluster.KindDNS, n.Node, "The core lists "+fp+" for the node EasyManager claimed, which presents "+dns.nodePin+"; EasyManager keeps the pin from the owner code.")
			}
			continue
		}
		s.mu.Lock()
		s.learned[cluster.KindDNS+"-"+n.Node] = learnedNode{base, fp}
		s.mu.Unlock()
	}
	return nil
}

// dnsNodeFor is the base and pin of an EasyDNS node (the claimed one, or one
// the core vouched for), "" when not known.
func (s *Service) dnsNodeFor(st *ownState, pair *Pair, letter string) (base, pin string, ok bool) {
	if claimedLetter(pair, st) == letter {
		return st.nodeURL, st.nodePin, true
	}
	s.mu.Lock()
	l, found := s.learned[cluster.KindDNS+"-"+letter]
	s.mu.Unlock()
	if found {
		return l.base, l.pin, true
	}
	return "", "", false
}
