package fleet

// Ownership (P3): EasyManager claims the packet core and EasyIMS with the
// owner codes they show (EasyCore-HA ownerclaim), keeps each owner token in
// the secret store, tells each product who its owner is (PUT /owner), opens
// a product's web UI for a signed-in user through a one-time SSO URL
// (POST /owner/sso), and rotates or forgets the token. EasyDNS is claimed
// like the others (dns_own.go: by a local owner code, or by a transfer the
// core makes); until it is, it shows as owned through the core. The ePDG is
// claimed per node with each node's own code (epdg.go); until a node is, it
// is reached through the core. The contract is
// docs/design/architecture.md section 8.1.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// Secret store entries of the owner tokens.
const (
	OwnerCoreSecret = "fleet.owner.core.token"
	OwnerIMSSecret  = "fleet.owner.ims.token"
	// OwnerEpdgASecret and OwnerEpdgBSecret: each ePDG node is claimed with its own code and holds its own owner token.
	OwnerEpdgASecret = "fleet.owner.epdg-a.token"
	OwnerEpdgBSecret = "fleet.owner.epdg-b.token"
	// OwnerAgwASecret and OwnerAgwBSecret: each Wi-Fi gateway node is claimed with its own code, like the ePDG.
	OwnerAgwASecret = "fleet.owner.agw-a.token"
	OwnerAgwBSecret = "fleet.owner.agw-b.token"
	instanceSecret  = "fleet.instance_id"
)

// The node side's paths (under its API base).
const (
	PathOwner        = "/api/v1/owner"
	PathOwnerRotate  = "/api/v1/owner/rotate"
	PathOwnerSSO     = "/api/v1/owner/sso"
	PathOwnerRelease = "/api/v1/owner/release"
)

// Ownership states.
const (
	OwnerStateOwned       = "owned"
	OwnerStateNotOwned    = "not_owned"
	OwnerStateThroughCore = "through_core"
	OwnerStatePartly      = "partly_owned"
	OwnerStateAbsent      = "absent"
)

// Errors the API maps to its answers.
var (
	// ErrOwned: the product is owned already.
	ErrOwned = errors.New("EasyManager owns this product already: release it first to claim it again")
	// ErrNotOwned: the product is not owned by EasyManager.
	ErrNotOwned = errors.New("EasyManager does not own this product")
)

// OwnerRefused is a node that answered the claim or an owner call with an
// error (a wrong or used code, a refused token).
type OwnerRefused struct {
	Product string
	Status  int
	Code    string
	Msg     string
	// Claim: the refusal came with the claim (a wrong, used or expired code), not with a call made with the owner token.
	Claim bool
}

func (e *OwnerRefused) Error() string { return e.Msg }

// Ownership is one product's ownership as EasyManager sees it.
type Ownership struct {
	Product     string     `json:"product" enum:"core,ims,epdg,dns,agw" doc:"The pair: core (the packet core), ims (EasyIMS), epdg (the ePDG), dns (EasyDNS) or agw (the Wi-Fi gateway, EasyAGW)"`
	State       string     `json:"state" enum:"owned,partly_owned,not_owned,through_core,absent" doc:"owned: EasyManager holds the product's owner token (the ePDG and the Wi-Fi gateway: of each node); partly_owned: the ePDG or the Wi-Fi gateway, one node of two claimed; not_owned: it does not (adopted read-only, or standalone); through_core: EasyDNS is owned by the core, and an ePDG EasyManager has not claimed is reached through the core; absent: the pair is not part of the cluster"`
	Label       string     `json:"label" example:"Owned Through the Core" doc:"The state in the words the UI shows: Owned, Partly Owned (the ePDG), Not Owned, Owned Through the Core (EasyDNS), Through Core (the ePDG) or Not Set Up"`
	Since       *time.Time `json:"since,omitempty" required:"false" doc:"When EasyManager claimed the product (owned)"`
	TokenPrefix string     `json:"token_prefix,omitempty" required:"false" doc:"The owner token's prefix as the product reports it; never the token"`
	Node        string     `json:"node,omitempty" required:"false" doc:"The node's API URL the owner code named (owned)"`
	RecordOK    bool       `json:"record_ok" doc:"The product accepted EasyManager's owner record (name, version, URL, nodes with pins, caller addresses) as it is now"`
	RecordAt    *time.Time `json:"record_at,omitempty" required:"false" doc:"When the product last accepted the record"`
	RecordError string     `json:"record_error,omitempty" required:"false" doc:"Why the last attempt to send the record failed; EasyManager retries at every poll"`
	// Nodes: the ePDG's (and the Wi-Fi gateway's) two nodes, each claimed on its own.
	Nodes    []OwnedNode `json:"nodes,omitempty" required:"false" doc:"The ePDG and the Wi-Fi gateway only: each node's claim (their nodes are claimed with their own owner codes)"`
	PeerNote string      `json:"peer_note,omitempty" required:"false" doc:"A mismatch between the pin EasyManager confirmed for the pair's second node and the one the product lists; the confirmed pin is kept"`
}

// OwnedNode is one claimed node of the ePDG pair.
type OwnedNode struct {
	Letter      string     `json:"letter" enum:"a,b"`
	Owned       bool       `json:"owned"`
	Node        string     `json:"node,omitempty" required:"false" doc:"The node's API URL"`
	TokenPrefix string     `json:"token_prefix,omitempty" required:"false"`
	Since       *time.Time `json:"since,omitempty" required:"false"`
	RecordOK    bool       `json:"record_ok"`
	RecordError string     `json:"record_error,omitempty" required:"false"`
}

// EpdgSpec is the ePDG kit's owner claim (EasyCore-ePDG's easycore-epdg-api): the same protocol as the core and EasyIMS,
// with its own code prefix. It must match mgmt.Spec in EasyCore-ePDG.
var EpdgSpec = ownerclaim.Spec{
	Product:    "easycore-epdg",
	CodePrefix: "eepdg-owner1:",
	Name:       "EasyCore-ePDG",
	PathHello:  "/api/v1/owner/claim/hello",
	PathClaim:  "/api/v1/owner/claim",
	NoCodeHint: " (run `easycore-epdg-api owner-code` as root on the node)",
}

// EpdgKey is the owner key of an ePDG node ("epdg-a", "epdg-b").
func EpdgKey(letter string) string { return "epdg-" + letter }

// IsEpdgKey reports an ePDG owner key.
func IsEpdgKey(k string) bool { return k == "epdg-a" || k == "epdg-b" }

// AgwSpec is the Wi-Fi gateway kit's owner claim (EasyAGW's easyagw-api): the ePDG's protocol with its own code
// prefix. It must match mgmt.Spec in EasyAGW.
var AgwSpec = ownerclaim.Spec{
	Product:    "easyagw",
	CodePrefix: "eagw-owner1:",
	Name:       "EasyAGW",
	PathHello:  "/api/v1/owner/claim/hello",
	PathClaim:  "/api/v1/owner/claim",
	NoCodeHint: " (run `easyagw-api owner-code` as root on the node)",
}

// AgwKey is the owner key of a Wi-Fi gateway node ("agw-a", "agw-b").
func AgwKey(letter string) string { return "agw-" + letter }

// IsAgwKey reports a Wi-Fi gateway owner key.
func IsAgwKey(k string) bool { return k == "agw-a" || k == "agw-b" }

// isNodeKey reports the owner key of a product claimed node by node (the ePDG and the Wi-Fi gateway): each node holds
// its own owner token, and there is no pair-wide owner endpoint to follow.
func isNodeKey(k string) bool { return IsEpdgKey(k) || IsAgwKey(k) }

// pairOf is the pair a owner key belongs to.
func pairOf(k string) string {
	switch {
	case IsEpdgKey(k):
		return cluster.KindEPDG
	case IsAgwKey(k):
		return cluster.KindAGW
	}
	return k
}

// Identity is what EasyManager tells a product about itself.
type Identity struct {
	Name    string // EasyManager's host name
	Version string
	WebURL  string   // its web UI, https://host:port
	APIURL  string   // its API base (the same listener)
	Pin     string   // the SHA-256 fingerprint of its certificate ("" over plain HTTP)
	Callers []string // the addresses it calls products from (the owner token works only from them)
	// Management, Transit and Address: its management address, transit
	// address and service /32, for its card in the products' cluster diagrams.
	Management string
	Transit    string
	Address    string
	// Nodes are the API nodes of a pair (both, with their pins); empty: this one.
	Nodes []IdentityNode
}

// IdentityNode is one node of a pair as the products are told about it.
type IdentityNode struct {
	Name, URL, Pin string
	// Role (active or standby, "" when not known), the node's addresses and
	// its health (ok or failing, "" when not known) for the products'
	// diagrams.
	Role, Management, Transit, Loopback, Health string
}

// RecordNode is one node in the owner record (PUT /owner nodes[]): the pin the
// products check EasyManager's API with (name, url, fingerprint), and for a
// pair its role, addresses and health at the time the record was sent. The
// products show the roles only while the record is fresh (ResendEvery).
type RecordNode struct {
	ownerclaim.OwnerNode
	Role       string `json:"role,omitempty"`
	Management string `json:"management,omitempty"`
	Transit    string `json:"transit,omitempty"`
	Loopback   string `json:"loopback,omitempty"`
	Health     string `json:"health,omitempty"`
}

// ResendEvery is how often the record is re-sent when nothing changed: a
// product treats a record older than three of these as stale (roles and
// health unknown).
const ResendEvery = 30 * time.Second

// OwnerRecord is the body of PUT /owner: EasyManager's record at the product.
type OwnerRecord struct {
	Name            string       `json:"name"`
	Product         string       `json:"product"`
	Version         string       `json:"version"`
	URL             string       `json:"url"`
	Nodes           []RecordNode `json:"nodes"`
	CallerAddresses []string     `json:"caller_addresses"`
	Management      string       `json:"management,omitempty"`
	Transit         string       `json:"transit,omitempty"`
	Address         string       `json:"address,omitempty"`
}

func (id Identity) record() OwnerRecord {
	n := []RecordNode{}
	switch {
	case len(id.Nodes) > 0:
		for _, x := range id.Nodes {
			n = append(n, RecordNode{OwnerNode: ownerclaim.OwnerNode{Name: x.Name, URL: x.URL, Fingerprint: x.Pin},
				Role: x.Role, Management: x.Management, Transit: x.Transit, Loopback: x.Loopback, Health: x.Health})
		}
	case id.APIURL != "":
		n = append(n, RecordNode{OwnerNode: ownerclaim.OwnerNode{Name: id.Name, URL: id.APIURL, Fingerprint: id.Pin}})
	}
	c := id.Callers
	if c == nil {
		c = []string{}
	}
	return OwnerRecord{Name: id.Name, Product: "easymanager", Version: id.Version, URL: id.WebURL, Nodes: n, CallerAddresses: c, Management: id.Management, Transit: id.Transit, Address: id.Address}
}

func (r OwnerRecord) hash() string {
	b, _ := json.Marshal(r)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// ownState is one claimed product held in memory (the token included).
type ownState struct {
	product, tokenRef, prefix, account, nodeURL, nodePin string
	token                                                string
	claimed                                              time.Time
	recordHash, recordErr                                string
	recordAt                                             *time.Time
	lastTry                                              time.Time
}

func ownerSpec(product string) (ownerclaim.Spec, string, error) {
	switch product {
	case cluster.KindCore:
		return ownerclaim.EasyOpen5GS, OwnerCoreSecret, nil
	case cluster.KindIMS:
		return ownerclaim.EasyIMS, OwnerIMSSecret, nil
	case cluster.KindDNS:
		return ownerclaim.EasyDNS, OwnerDNSSecret, nil
	case "epdg-a":
		return EpdgSpec, OwnerEpdgASecret, nil
	case "epdg-b":
		return EpdgSpec, OwnerEpdgBSecret, nil
	case "agw-a":
		return AgwSpec, OwnerAgwASecret, nil
	case "agw-b":
		return AgwSpec, OwnerAgwBSecret, nil
	}
	return ownerclaim.Spec{}, "", &InputError{fmt.Sprintf("product %q cannot be owned directly: pick core, ims, dns, epdg or agw (the last two with their node a or b)", product)}
}

func (s *Service) identity() Identity {
	if s.o.Identity != nil {
		return s.o.Identity()
	}
	m := s.o.Manager()
	return Identity{Name: m.Hostname, Version: m.Version}
}

// instanceID is EasyManager's stable instance ID (made once, kept in the
// secret store).
func (s *Service) instanceID(ctx context.Context) (string, error) {
	if v, err := s.o.Secrets.Get(ctx, instanceSecret); err == nil && v != "" {
		return v, nil
	}
	id := "em-" + hex.EncodeToString(ownerclaim.NewSecret())
	if _, err := s.o.Secrets.Put(ctx, instanceSecret, id, "EasyManager's instance ID in the owner records of the products"); err != nil {
		return "", err
	}
	return id, nil
}

func loadOwners(ctx context.Context, db *sql.DB) ([]*ownState, error) {
	rows, err := db.QueryContext(ctx, `SELECT product, token_ref, token_prefix, account, node_url, node_pin, claimed_at, record_hash, record_at, record_error FROM ownerships`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ownState
	for rows.Next() {
		var o ownState
		var at sql.NullTime
		if err := rows.Scan(&o.product, &o.tokenRef, &o.prefix, &o.account, &o.nodeURL, &o.nodePin, &o.claimed, &o.recordHash, &at, &o.recordErr); err != nil {
			return nil, err
		}
		if at.Valid {
			t := at.Time
			o.recordAt = &t
		}
		out = append(out, &o)
	}
	return out, rows.Err()
}

// loadOwnersAndTokens reads the owner rows and their tokens (at start).
func (s *Service) loadOwnersAndTokens(ctx context.Context) error {
	rows, err := loadOwners(ctx, s.o.DB)
	if err != nil {
		return err
	}
	m := map[string]*ownState{}
	for _, o := range rows {
		tok, err := s.o.Secrets.Get(ctx, o.tokenRef)
		if err != nil {
			return fmt.Errorf("the %s owner token (secret %s): %w", o.product, o.tokenRef, err)
		}
		o.token = tok
		m[o.product] = o
	}
	s.mu.Lock()
	s.owners = m
	s.mu.Unlock()
	return nil
}

func (o *ownState) save(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `REPLACE INTO ownerships (product, token_ref, token_prefix, account, node_url, node_pin, claimed_at, record_hash, record_at, record_error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, o.product, o.tokenRef, o.prefix, o.account, o.nodeURL, o.nodePin, o.claimed, o.recordHash, o.recordAt, truncate(o.recordErr, 250))
	return err
}

// Ownerships lists the four pairs' ownership.
func (s *Service) ownershipsLocked(pairs []Pair) []Ownership {
	out := make([]Ownership, 0, len(cluster.Kinds))
	present := map[string]bool{}
	for _, p := range pairs {
		present[p.Kind] = p.State != "absent"
	}
	for _, k := range cluster.Kinds {
		o := Ownership{Product: k}
		switch k {
		case cluster.KindDNS:
			if st := s.owners[k]; st != nil {
				c := st.claimed
				o.State, o.Label, o.Since, o.TokenPrefix, o.Node = OwnerStateOwned, "Owned", &c, st.prefix, st.nodeURL
				o.RecordOK, o.RecordAt, o.RecordError = st.recordErr == "" && st.recordHash != "", st.recordAt, st.recordErr
				o.PeerNote = strings.TrimSpace(s.peerNotes[k+"-a"] + " " + s.peerNotes[k+"-b"])
			} else {
				o.State, o.Label = OwnerStateThroughCore, "Owned Through the Core"
			}
		case cluster.KindEPDG:
			s.epdgOwnershipLocked(&o, epdgExpected(pairs))
		case cluster.KindAGW:
			s.agwOwnershipLocked(&o, agwExpected(pairs))
		default:
			if st := s.owners[k]; st != nil {
				c := st.claimed
				o.State, o.Label, o.Since, o.TokenPrefix, o.Node = OwnerStateOwned, "Owned", &c, st.prefix, st.nodeURL
				o.RecordOK, o.RecordAt, o.RecordError = st.recordErr == "" && st.recordHash != "", st.recordAt, st.recordErr
				o.PeerNote = strings.TrimSpace(s.peerNotes[k+"-a"] + " " + s.peerNotes[k+"-b"])
			} else {
				o.State, o.Label = OwnerStateNotOwned, "Not Owned"
			}
		}
		if !present[k] && o.State != OwnerStateOwned && o.State != OwnerStatePartly {
			o.State, o.Label = OwnerStateAbsent, "Not Set Up"
		}
		out = append(out, o)
	}
	return out
}

// OwnRequest takes ownership of one product with its owner code.
type OwnRequest struct {
	Product string
	// Node: the ePDG's or the Wi-Fi gateway's node (a or b) the code belongs to; each of their nodes is claimed with its own code.
	Node string
	// Code is the owner code. EasyDNS only: empty means the transfer the
	// core made (TransferDNS), claimed once Fingerprint, the one the
	// operator was shown, matches.
	Code        string
	Fingerprint string
	// Via is "preseed" to claim a node EasyManager prepared with MakePreseed
	// (claim at birth: no code; the node's fingerprint comes back
	// authenticated), or "" for an owner code.
	Via       string
	CreatedBy uint64
}

// OwnResult is a claim that ran.
type OwnResult struct {
	JobID       uint64
	Ownership   Ownership
	TokenInUse  bool // the core: the owner token replaced the adoption token
	RecordError string
}

const claimTimeout = 20 * time.Second

func ownTrigger(preseeded bool) string {
	if preseeded {
		return "Claim at birth"
	}
	return "Adopt and Own page"
}

func claimStepName(preseeded bool) string {
	if preseeded {
		return "Claim the new node with its owner preseed"
	}
	return "Claim the node with its owner code"
}

func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// Own claims a product with its owner code, as a job (cluster.own): it
// claims, stores the owner token, sends EasyManager's record and, for the
// core, switches to the owner token and deletes the adoption token. A claim
// is not undone when a later step fails: the product is owned from the
// claim on, and the poller sends the record again.
func (s *Service) Own(ctx context.Context, in OwnRequest) (*OwnResult, error) {
	pair := in.Product
	if in.Product == cluster.KindEPDG {
		if in.Node != "a" && in.Node != "b" {
			return nil, &InputError{"the ePDG is claimed one node at a time: say which node the code belongs to (a or b)"}
		}
		in.Product = EpdgKey(in.Node)
	}
	if in.Product == cluster.KindAGW {
		if in.Node != "a" && in.Node != "b" {
			return nil, &InputError{"the Wi-Fi gateway is claimed one node at a time: say which node the code belongs to (a or b)"}
		}
		in.Product = AgwKey(in.Node)
	}
	spec, ref, err := ownerSpec(in.Product)
	if err != nil {
		return nil, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	a, err := loadAdoption(ctx, s.o.DB)
	if err != nil {
		return nil, err
	}
	if a == nil && !isNodeKey(in.Product) && in.Via != ViaPreseed {
		return nil, ErrNotAdopted
	}
	s.mu.Lock()
	_, owned := s.owners[in.Product]
	s.mu.Unlock()
	if owned {
		return nil, ErrOwned
	}
	var (
		cl                           *ownerclaim.Client
		ownerCode, nodeBase, nodePin string
		preseeded                    bool
	)
	if in.Via == ViaPreseed {
		pre, err := s.loadPreseed(ctx, in.Product)
		if err != nil {
			return nil, err
		}
		if cl, err = spec.NewPreseedClient(pre.secret, pre.URL, claimTimeout); err != nil {
			return nil, &InputError{err.Error()}
		}
		ownerCode, nodeBase, preseeded = base64.StdEncoding.EncodeToString(pre.secret), pre.URL, true
	} else {
		ownerCode = in.Code
		if in.Product == cluster.KindDNS && strings.TrimSpace(ownerCode) == "" {
			if ownerCode, err = s.takePending(in.Fingerprint); err != nil {
				return nil, err
			}
		}
		if cl, err = spec.NewClient(ownerCode, claimTimeout); err != nil {
			return nil, &InputError{err.Error()}
		}
		code := cl.Claimer.Code()
		nodeBase, nodePin = code.Base(), code.Fingerprint
	}
	inst, err := s.instanceID(ctx)
	if err != nil {
		return nil, err
	}
	id := s.identity()
	rec := id.record()
	plain := make([]ownerclaim.OwnerNode, 0, len(rec.Nodes))
	for _, n := range rec.Nodes {
		plain = append(plain, n.OwnerNode)
	}
	ownerIn := ownerclaim.Owner{InstanceID: inst, Name: id.Name, Product: "easymanager", Version: id.Version, Nodes: plain, CallerAddresses: rec.CallerAddresses}
	coreIn := ownerclaim.CoreInfo{InstanceID: inst, Name: id.Name, Product: "easymanager", Version: id.Version}
	res := &OwnResult{}
	var st *ownState
	spec2 := jobs.Spec{
		Kind: "cluster.own", Title: "Take ownership of " + spec.Name + " at " + nodeBase, CreatedBy: in.CreatedBy, Trigger: ownTrigger(preseeded),
		Input: map[string]any{"product": in.Product, "node": nodeBase, "fingerprint": nodePin, "via": orStr(in.Via, "code")},
		Steps: []jobs.Step{
			{Name: claimStepName(preseeded), Do: func(sc *jobs.StepContext) error {
				sc.Log.Secret("the owner code", ownerCode)
				if preseeded {
					sc.Log.Infof("POST %s%s and %s: the node's certificate fingerprint comes back inside the hello reply's MAC", nodeBase, spec.PathHello, spec.PathClaim)
				} else {
					sc.Log.Infof("POST %s%s and %s, pinned to %s", nodeBase, spec.PathHello, spec.PathClaim, nodePin)
				}
				r, err := cl.Claim(sc, coreIn, ownerIn)
				if err != nil {
					err = s.claimError(spec, err)
					if preseeded {
						s.notePreseed(context.WithoutCancel(sc), in.Product, err)
					}
					return err
				}
				if preseeded {
					// The authenticated fingerprint is the pin from now on.
					if nodePin, err = ownerclaim.NormFingerprint(r.Node.Fingerprint); err != nil {
						return fmt.Errorf("the node's claim answer names no usable certificate fingerprint: %w", err)
					}
				}
				sc.Log.Secret("the owner token", r.Token)
				tok := r.Token
				st = &ownState{product: in.Product, tokenRef: ref, prefix: r.TokenPrefix, account: r.Account, nodeURL: nodeBase, nodePin: nodePin,
					token: tok, claimed: s.o.Now().UTC()}
				if _, err := s.o.Secrets.Put(sc, ref, tok, "The owner token of the "+spec.Name+" node EasyManager claimed"); err != nil {
					return fmt.Errorf("the claim succeeded but the owner token could not be stored (make a new owner code on the node, release it there and claim again): %w", err)
				}
				if err := st.save(sc, s.o.DB); err != nil {
					_ = s.o.Secrets.Delete(context.WithoutCancel(sc), ref)
					return fmt.Errorf("the claim succeeded but the ownership could not be stored (release the node there and claim again): %w", err)
				}
				s.mu.Lock()
				s.owners[in.Product] = st
				s.mu.Unlock()
				sc.Detail(fmt.Sprintf("Owner: %s, Account: %s, Token: %s_... (stored encrypted)", spec.Name, orDash(r.Account), r.TokenPrefix))
				return nil
			}},
			{Name: "Send EasyManager's record to the product", Do: func(sc *jobs.StepContext) error {
				if err := s.putRecord(sc, st, id); err != nil {
					res.RecordError = err.Error()
					sc.Log.Warn("the record was not accepted yet: " + err.Error())
					sc.Detail("The product has not accepted the record yet; EasyManager sends it again at every poll: " + err.Error())
					return nil
				}
				sc.Detail("Record: Accepted (name, version, URL, node and pin, caller addresses)")
				return nil
			}},
			{Name: "Learn the pair's other node", Do: func(sc *jobs.StepContext) error {
				if IsEpdgKey(in.Product) {
					sc.Detail("Each ePDG node is claimed with its own owner code: nothing to learn")
					return nil
				}
				if IsAgwKey(in.Product) {
					sc.Detail("Each Wi-Fi gateway node is claimed with its own owner code: nothing to learn")
					return nil
				}
				refresh := s.refreshPeers
				if in.Product == cluster.KindDNS {
					// EasyDNS lists no nodes: the core that claimed them does.
					refresh = func(ctx context.Context, _ *ownState) error { return s.learnDNSNodes(ctx) }
				}
				if err := refresh(sc, st); err != nil {
					sc.Detail("The product's node list is not available yet; EasyManager asks again when it opens a node it does not know: " + err.Error())
					return nil
				}
				if s.pairIsSingle(sc, in.Product) {
					sc.Detail("The node and its certificate pin are known")
					return nil
				}
				sc.Detail("Both nodes of the pair and their certificate pins are known")
				return nil
			}},
			{Name: "Use the owner token from now on", Do: func(sc *jobs.StepContext) error {
				if in.Product != cluster.KindCore {
					sc.Detail("Every call to " + productName(in.Product) + " uses the owner token")
					return nil
				}
				if a == nil {
					sc.Detail("No cluster is adopted yet: the owner token is used when it is")
					return nil
				}
				if err := s.switchCoreToOwner(sc, a, st); err != nil {
					sc.Detail("The adoption token stays in use until the owner token reads the cluster: " + err.Error())
					return nil
				}
				res.TokenInUse = true
				sc.Detail("The core is read with the owner token; the adoption token is deleted")
				return nil
			}},
		},
		Result: func(*jobs.StepContext) any { return map[string]any{"product": in.Product, "token_prefix": st.prefix} },
	}
	j, err := s.o.Jobs.Run(ctx, spec2)
	if j != nil {
		res.JobID = j.ID
	}
	if err != nil {
		return res, err
	}
	if in.Product == cluster.KindDNS {
		s.clearPending()
	}
	if preseeded {
		s.finishPreseed(context.WithoutCancel(ctx), in.Product)
	}
	res.Ownership = s.ownershipOf(ctx, pair)
	if in.Product == cluster.KindDNS || in.Product == cluster.KindIMS {
		// A newly-owned pool-routing product reconciles its UE pools at once,
		// rather than waiting the full reconcile period.
		s.kickNetReconcile()
	}
	s.publish()
	return res, nil
}

func (s *Service) ownershipOf(ctx context.Context, product string) Ownership {
	_, pairs, _ := loadModel(ctx, s.o.DB)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.ownershipsLocked(pairs) {
		if o.Product == product {
			return o
		}
	}
	return Ownership{Product: product}
}

// claimError words a failed claim.
func (s *Service) claimError(spec ownerclaim.Spec, err error) error {
	var pe *ownerclaim.PeerError
	switch {
	case spec.IsFingerprintError(err):
		return &ReachError{spec.FingerprintError()}
	case errors.As(err, &pe):
		return &OwnerRefused{Claim: true, Product: spec.Name, Status: pe.Status, Code: pe.Code, Msg: spec.Err(&ownerclaim.Error{Code: pe.Code, Status: pe.Status, Msg: pe.Error()}).Msg}
	}
	var oe *ownerclaim.Error
	if errors.As(err, &oe) {
		return &OwnerRefused{Claim: true, Product: spec.Name, Status: oe.Status, Code: oe.Code, Msg: spec.Err(oe).Msg}
	}
	return &ReachError{err}
}

// ownerClient is a pinned client of the claimed node with the owner token.
func (o *ownState) client(timeout time.Duration) (*Core, error) {
	return NewCore(o.nodeURL, o.nodePin, o.token, timeout)
}

// ownerClient is a pinned client with the owner token of the product's ACTIVE
// node. The claimed node is fixed at claim time, but a standby serves only its
// standby scope (not PUT /owner), so after a switchover an owner call must go
// to the node that is active now; both nodes of a pair share the owner token.
// A single node, an ePDG node (claimed per node) and a pair whose active node
// is not known (yet) use the claimed node.
func (s *Service) ownerClient(ctx context.Context, st *ownState, timeout time.Duration) (*Core, error) {
	if !isNodeKey(st.product) && s.o.DB != nil {
		if base, pin, ok := s.activeNodeOf(ctx, st); ok {
			s.mu.Lock()
			tok := st.token
			s.mu.Unlock()
			return NewCore(base, pin, tok, timeout)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return st.client(timeout)
}

// activeNodeOf is the address and pin of the product's active node when it
// is known and is not the claimed node.
func (s *Service) activeNodeOf(ctx context.Context, st *ownState) (base, pin string, ok bool) {
	_, pairs, err := loadModel(ctx, s.o.DB)
	if err != nil {
		return "", "", false
	}
	pair := findPair(pairs, st.product)
	if pair == nil || !pair.Paired || pair.Active == "" || claimedLetter(pair, st) == pair.Active {
		return "", "", false
	}
	t := &ConsoleTarget{Product: st.product, Node: pair.Active}
	s.fillTarget(t, pair, st)
	if !t.Known && st.product == cluster.KindDNS {
		_ = s.learnDNSNodes(ctx)
		s.fillTarget(t, pair, st)
	} else if !t.Known && st.product != cluster.KindDNS && !isNodeKey(st.product) {
		// After a restart nothing is learned: ask the claimed node (it may be
		// the standby) for its pair, at most every peerRefreshEvery.
		s.peerRefresh(ctx, st)
		s.fillTarget(t, pair, st)
	}
	if !t.Known || t.Base == "" || t.Pin == "" {
		return "", "", false
	}
	return t.Base, t.Pin, true
}

// ownerCall maps an answer of a product's owner endpoint.
func ownerCallError(name string, err error) error {
	var ce *CoreError
	if errors.As(err, &ce) {
		return &OwnerRefused{Product: name, Status: ce.Status, Code: ce.Code, Msg: fmt.Sprintf("%s answered %d%s", name, ce.Status, detailSuffix(ce.Detail))}
	}
	if errors.Is(err, ErrFingerprint) {
		return &ReachError{errors.New("the " + name + " node presented another TLS certificate than the one in its owner code: its certificate was renewed? Release the product on the node and claim it again with a new code")}
	}
	return &ReachError{err}
}

func productName(product string) string {
	switch product {
	case cluster.KindCore:
		return "EasyOpen5GS"
	case cluster.KindDNS:
		return "EasyDNS"
	}
	if IsEpdgKey(product) {
		return "EasyCore-ePDG"
	}
	if IsAgwKey(product) || product == cluster.KindAGW {
		return "EasyAGW"
	}
	return "EasyIMS"
}

// putRecord sends EasyManager's record (PUT /owner) and stores the outcome.
func (s *Service) putRecord(ctx context.Context, st *ownState, id Identity) error {
	rec := id.record()
	err := s.sendRecord(ctx, st, rec)
	s.mu.Lock()
	st.lastTry = s.o.Now()
	if err != nil {
		st.recordErr = err.Error()
	} else {
		now := s.o.Now().UTC()
		st.recordErr, st.recordHash, st.recordAt = "", rec.hash(), &now
	}
	cp := *st
	s.mu.Unlock()
	if serr := cp.save(context.WithoutCancel(ctx), s.o.DB); serr != nil {
		s.o.Log.Error("cluster: storing the owner record state", "product", st.product, "err", serr)
	}
	return err
}

func (s *Service) sendRecord(ctx context.Context, st *ownState, rec OwnerRecord) error {
	cl, err := s.ownerClient(ctx, st, s.o.Timeout)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	var body any = rec
	if st.product == cluster.KindDNS {
		body = rec.forDNS()
	}
	if err := cl.do(cctx, http.MethodPut, PathOwner, body, nil, 1<<20, "the owner token"); err != nil {
		return ownerCallError(productName(st.product), err)
	}
	return nil
}

// switchCoreToOwner makes the core's owner token the one EasyManager reads
// with, once it reads the cluster, and deletes the adoption token.
func (s *Service) switchCoreToOwner(ctx context.Context, a *adoption, st *ownState) error {
	s.mu.Lock()
	cl, err := NewCore(a.coreURL, a.pin, st.token, s.o.Timeout)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	if _, err := cl.Cluster(cctx); err != nil {
		return err
	}
	old := a.tokenRef
	if _, err := s.o.DB.ExecContext(ctx, `UPDATE clusters SET core_token_ref = ? WHERE id = ?`, st.tokenRef, a.clusterID); err != nil {
		return err
	}
	s.mu.Lock()
	a.tokenRef = st.tokenRef
	if s.cur != nil && s.cur.clusterID == a.clusterID {
		s.cur.tokenRef = st.tokenRef
	}
	s.token, s.clients = st.token, map[string]*Core{}
	s.mu.Unlock()
	if old != "" && old != st.tokenRef {
		if err := s.o.Secrets.Delete(ctx, old); err != nil {
			return fmt.Errorf("deleting the adoption token: %w", err)
		}
	}
	return nil
}

// syncOwners keeps the owner records current (a new version or address, a
// record the product did not accept) and finishes a core token switch that
// did not work at the claim. Called from every poll.
func (s *Service) syncOwners(ctx context.Context) {
	s.mu.Lock()
	var todo []*ownState
	for _, o := range s.owners {
		todo = append(todo, o)
	}
	a := s.cur
	s.mu.Unlock()
	if len(todo) == 0 {
		return
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	id := s.identity()
	want := id.record().hash()
	for _, st := range todo {
		s.mu.Lock()
		stale := st.recordHash != want || st.recordErr != "" || st.recordAt == nil || s.o.Now().Sub(*st.recordAt) >= ResendEvery
		wait := st.recordErr != "" && s.o.Now().Sub(st.lastTry) < retryRecord // only a failed record waits: a change goes out at once
		s.mu.Unlock()
		if stale && !wait && ctx.Err() == nil {
			if err := s.putRecord(ctx, st, id); err != nil {
				s.o.Log.Warn("cluster: sending the owner record failed", "product", st.product, "err", err)
			} else {
				s.o.Log.Info("cluster: owner record accepted", "product", st.product)
			}
		}
		if st.product == cluster.KindCore && a != nil {
			s.mu.Lock()
			pending := a.tokenRef != st.tokenRef
			s.mu.Unlock()
			if pending {
				if err := s.switchCoreToOwner(ctx, a, st); err != nil {
					s.o.Log.Warn("cluster: the core's owner token does not read the cluster yet", "err", err)
				}
			}
		}
	}
}

// WatchRecord re-sends the owner records within seconds of a change that
// matters to the products' diagrams (a node's role or health, an address): it
// compares the record with what each product holds every 2 s and syncs when
// they differ (the poll only comes every few seconds, and not at all when
// the core cannot be read).
func (s *Service) WatchRecord(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		n := len(s.owners)
		s.mu.Unlock()
		if n == 0 {
			continue
		}
		want := s.identity().record().hash()
		s.mu.Lock()
		differs := false
		for _, st := range s.owners {
			if st.recordHash != want {
				differs = true
			}
		}
		s.mu.Unlock()
		if differs {
			s.syncOwners(ctx)
		}
	}
}

// retryRecord is how long a failed record waits before the next attempt.
const retryRecord = 30 * time.Second

// tokenReply is the answer of POST /owner/rotate.
type tokenReply struct {
	Token       string `json:"token"`
	TokenPrefix string `json:"token_prefix"`
}

// Rotate asks the product for a new owner token and uses it at once.
func (s *Service) Rotate(ctx context.Context, product string) (*Ownership, error) {
	if _, _, err := ownerSpec(product); err != nil {
		return nil, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	st := s.owners[product]
	s.mu.Unlock()
	if st == nil {
		return nil, ErrNotOwned
	}
	cl, err := s.ownerClient(ctx, st, s.o.Timeout)
	if err != nil {
		return nil, &InputError{err.Error()}
	}
	var r tokenReply
	rotatePath := PathOwnerRotate
	if product == cluster.KindDNS {
		rotatePath = PathDNSOwnerRotate
	}
	if err := cl.do(ctx, http.MethodPost, rotatePath, map[string]any{}, &r, 1<<20, "the owner token"); err != nil {
		return nil, ownerCallError(productName(product), err)
	}
	if r.Token == "" {
		return nil, &ReachError{errors.New(productName(product) + " answered the rotation without a token")}
	}
	if _, err := s.o.Secrets.Put(ctx, st.tokenRef, r.Token, "The owner token of the "+productName(product)+" node EasyManager claimed"); err != nil {
		return nil, fmt.Errorf("the product issued a new owner token but it could not be stored: %w", err)
	}
	s.mu.Lock()
	st.token, st.prefix = r.Token, r.TokenPrefix
	if product == cluster.KindCore {
		s.token, s.clients = r.Token, map[string]*Core{}
	}
	cp := *st
	s.mu.Unlock()
	if err := cp.save(ctx, s.o.DB); err != nil {
		return nil, err
	}
	s.publish()
	o := s.ownershipOf(ctx, pairOf(product))
	return &o, nil
}

// ReleaseResult is what Release did.
type ReleaseResult struct {
	Product string
	// OnNode: the product accepted an owner-initiated release (the contract
	// makes release a local-admin action, so this is the exception).
	OnNode bool
	Note   string
}

// Release makes EasyManager forget a product's owner token. Release is a
// local-admin action on the product; when the product also accepts the
// owner's own release call, it is made first.
func (s *Service) Release(ctx context.Context, product string) (*ReleaseResult, error) {
	if _, _, err := ownerSpec(product); err != nil {
		return nil, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	st := s.owners[product]
	s.mu.Unlock()
	if st == nil {
		return nil, ErrNotOwned
	}
	name := productName(product)
	res := &ReleaseResult{Product: product}
	s.runBeforeRelease(ctx, product)
	cl, err := s.ownerClient(ctx, st, s.o.Timeout)
	if err == nil {
		cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
		err = cl.do(cctx, http.MethodPost, PathOwnerRelease, nil, nil, 1<<20, "the owner token")
		cancel()
		res.OnNode = err == nil
	}
	if _, err := s.o.DB.ExecContext(ctx, `DELETE FROM ownerships WHERE product = ?`, product); err != nil {
		return nil, err
	}
	if err := s.o.Secrets.Delete(ctx, st.tokenRef); err != nil {
		return nil, err
	}
	s.mu.Lock()
	delete(s.owners, product)
	if product == cluster.KindCore && s.cur != nil && s.cur.tokenRef == st.tokenRef {
		s.token, s.clients = "", map[string]*Core{}
	}
	s.mu.Unlock()
	s.unlearn(ctx, product, "")
	switch {
	case res.OnNode && product == cluster.KindDNS:
		res.Note = "EasyDNS accepted the release. If the core owned it before EasyManager took it over, the core owns it again (its delegate became the owner, with the token it kept); otherwise EasyDNS is standalone. Its configuration is intact."
	case res.OnNode:
		res.Note = name + " accepted the release: it is standalone again with its configuration intact."
	case IsEpdgKey(product):
		res.Note = "EasyManager forgot the owner token. The ePDG node is released on the node: run easycore-epdg-api owner-release as root there (or any kit script with --release-owner)."
	case IsAgwKey(product):
		res.Note = "EasyManager forgot the owner token. The Wi-Fi gateway node is released on the node: run easyagw-api owner-release as root there (or deploy/install.sh --release-owner)."
	case product == cluster.KindDNS:
		res.Note = "EasyManager forgot the owner token, but EasyDNS did not accept the release: release it on EasyDNS's Integrations > Owner page, or run easydnsctl owner release on the node. Until then EasyDNS still names EasyManager as its owner."
	case product == cluster.KindCore:
		res.Note = "EasyManager forgot the owner token. Release is a local-admin action: press Release on the core's Administration > Owner page. The core can no longer be read until you forget this cluster and adopt it again with a read-only token."
	default:
		res.Note = "EasyManager forgot the owner token. Release is a local-admin action: press Release on " + name + "'s Administration > Owner page."
	}
	s.publish()
	return res, nil
}

// OpenRequest opens a product's web UI for a signed-in user.
type OpenRequest struct {
	Product     string
	Node        string // a or b; empty: the product's active node
	ReturnTo    string
	User        string
	DisplayName string
	Roles       []string // the user's EasyManager roles (mapped to admin, operator or viewer)
}

// OpenResult is the URL to open.
type OpenResult struct {
	URL string
	// SSO: a one-time sign-in URL from the product's owner endpoint; false: the product's plain address (not owned, or not a product EasyManager owns).
	SSO     bool
	Product string
	Node    string
	Note    string
}

// ProductRole maps EasyManager's roles to the product's: admin, operator or viewer.
func ProductRole(roles []string) string {
	best := "viewer"
	for _, r := range roles {
		switch r {
		case "admin":
			return "admin"
		case "operator":
			best = "operator"
		}
	}
	return best
}

// SafeReturnTo accepts a path on the product (no scheme, no host).
func SafeReturnTo(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/", nil
	}
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\\r\n") || strings.Contains(p, "://") {
		return "", &InputError{"return_to is a path on the product, such as /system"}
	}
	return p, nil
}

type ssoReply struct {
	URL string `json:"url"`
}

// Open returns the URL that opens the product: a one-time SSO sign-in for
// an owned product, or its plain address.
func (s *Service) Open(ctx context.Context, in OpenRequest) (*OpenResult, error) {
	if !validKind(in.Product) {
		return nil, &InputError{fmt.Sprintf("product %q: core, ims, epdg, dns or agw", in.Product)}
	}
	if in.Node != "" && in.Node != "a" && in.Node != "b" {
		return nil, &InputError{"node is a or b"}
	}
	rt, err := SafeReturnTo(in.ReturnTo)
	if err != nil {
		return nil, err
	}
	c, pairs, err := loadModel(ctx, s.o.DB)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, ErrNotAdopted
	}
	var plain, letter string
	for _, p := range pairs {
		if p.Kind != in.Product {
			continue
		}
		pick := in.Node
		if pick == "" {
			pick = p.Active
		}
		for _, n := range p.Nodes {
			if n.Letter == pick || (pick == "" && plain == "") {
				plain, letter = n.APIURL, n.Letter
			}
		}
	}
	if plain != "" {
		if u, err := url.Parse(plain); err == nil && u.Path != "" {
			u.Path = ""
			plain = u.String()
		}
	}
	s.mu.Lock()
	st := s.owners[in.Product]
	s.mu.Unlock()
	out := &OpenResult{URL: plain, Product: in.Product, Node: letter}
	if st == nil {
		if plain == "" {
			return nil, &InputError{"EasyManager does not know this product's address yet"}
		}
		out.Note = "EasyManager does not own this product: the link opens its own sign-in page."
		return out, nil
	}
	if in.User == "" {
		return nil, &InputError{"the signed-in user is required"}
	}
	// The node to ask: the requested one when its certificate is pinned, else
	// the claimed one (both nodes of a pair share the owner record).
	base, pin := st.nodeURL, st.nodePin
	if in.Product == cluster.KindCore && in.Node != "" {
		if ep, ok := s.coreEndpoint(in.Node); ok {
			base, pin = ep.url, ep.pin
		}
	}
	if in.Product == cluster.KindDNS {
		// The pair's active node (or the one asked for): the claimed node, or
		// one the core named.
		pick := in.Node
		if pick == "" {
			pick = letter
		}
		if pick != "" {
			pair := findPair(pairs, cluster.KindDNS)
			if b, p, ok := s.dnsNodeFor(st, pair, pick); ok {
				base, pin = b, p
			} else if err := s.learnDNSNodes(ctx); err == nil {
				if b, p, ok := s.dnsNodeFor(st, pair, pick); ok {
					base, pin = b, p
				}
			}
		}
	}
	s.mu.Lock()
	tok := st.token
	s.mu.Unlock()
	cl, err := NewCore(base, pin, tok, s.o.Timeout)
	if err != nil {
		return nil, &InputError{err.Error()}
	}
	body := map[string]string{"user": in.User, "display_name": in.DisplayName, "role": ProductRole(in.Roles), "return_to": rt}
	var r ssoReply
	cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	if err := cl.do(cctx, http.MethodPost, PathOwnerSSO, body, &r, 1<<20, "the owner token"); err != nil {
		return nil, ownerCallError(productName(in.Product), err)
	}
	if r.URL == "" {
		return nil, &ReachError{errors.New(productName(in.Product) + " answered the sign-in request without a URL")}
	}
	u, err := url.Parse(r.URL)
	if err != nil {
		return nil, &ReachError{fmt.Errorf("%s answered an unusable sign-in URL: %w", productName(in.Product), err)}
	}
	if !u.IsAbs() {
		b, _ := url.Parse(base)
		u = b.ResolveReference(u)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, &ReachError{errors.New(productName(in.Product) + " answered a sign-in URL that is not http(s)")}
	}
	out.URL, out.SSO, out.Note = u.String(), true, "A one-time sign-in link: it works once, for about a minute."
	return out, nil
}

// coreEndpoint is the pinned endpoint of a core node letter.
func (s *Service) coreEndpoint(letter string) (endpoint, bool) {
	s.mu.Lock()
	a := s.cur
	var eps []endpoint
	if a != nil {
		eps = a.endpoints()
	}
	s.mu.Unlock()
	if a == nil {
		return endpoint{}, false
	}
	_, pairs, err := loadModel(context.Background(), s.o.DB)
	if err != nil {
		return endpoint{}, false
	}
	for _, p := range pairs {
		if p.Kind != cluster.KindCore {
			continue
		}
		for _, n := range p.Nodes {
			if n.Letter != letter {
				continue
			}
			for _, ep := range eps {
				if u, err := url.Parse(ep.url); err == nil && ep.pin != "" && sameHost(u.Hostname(), n.Management) {
					return ep, true
				}
			}
		}
	}
	return endpoint{}, false
}

// pairIsSingle: the product's pair is one node by design (not paired, one node listed).
func (s *Service) pairIsSingle(ctx context.Context, kind string) bool {
	_, pairs, err := loadModel(ctx, s.o.DB)
	if err != nil {
		return false
	}
	p := findPair(pairs, kind)
	return p != nil && !p.Paired && len(p.Nodes) == 1
}
