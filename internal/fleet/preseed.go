package fleet

// Claim at birth (owner preseed). A node EasyManager is about to create has no
// certificate and nobody to read an owner code to. EasyManager makes the
// one-time secret S itself and keeps it sealed under its KEK; the node's seed
// carries only a verifier of S (EasyCore-HA ownerclaim's preseed mode) and a
// hash of the setup token. On its first start the node turns the preseed into
// its owner offer, bound to the certificate it just made, and shreds the file.
// EasyManager then claims with S: the hello reply authenticates the node's
// certificate fingerprint, so the pin is learnt without being known in
// advance. It claims when the node calls back (ClaimPreseeded) or when the
// poller (WatchPreseeds) finds the node answering.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// ViaPreseed is OwnRequest.Via for a claim with the node's preseed.
const ViaPreseed = "preseed"

const (
	preseedSecretPrefix = "fleet.preseed."
	// DefaultNodePort is the port a node's API serves on when the address names none.
	DefaultNodePort = "8443"
	// preseedPoll is how often the poller looks for nodes that came up.
	preseedPoll = 3 * time.Second
	// preseedRetry is how long a refused claim waits before the next try.
	preseedRetry = 15 * time.Second
	// The states of a pending preseed.
	PreseedPending = "pending"
	PreseedExpired = "expired"
)

// ErrNoPreseed: there is no pending preseed for the product.
var ErrNoPreseed = errors.New("no owner preseed is pending for this product: make one first (POST /cluster/preseeds)")

// PreseedRequest asks for the preseed of a node about to be created.
type PreseedRequest struct {
	// Product is core, ims, dns, epdg or agw (the last two with Node).
	Product string
	Node    string
	// Address is where the node will serve its API: an IP or host name, with
	// a port (default 8443), or a full https URL.
	Address   string
	CreatedBy uint64
}

// Preseed is a pending claim at birth (never its secret).
type Preseed struct {
	Product   string     `json:"product" enum:"core,ims,dns,epdg-a,epdg-b,agw-a,agw-b" doc:"The node to be claimed (an ePDG node is epdg-a or epdg-b, a Wi-Fi gateway node agw-a or agw-b)"`
	URL       string     `json:"url" doc:"The API address EasyManager claims the node at, https://host:port"`
	CreatedAt time.Time  `json:"created_at"`
	NotAfter  time.Time  `json:"not_after" doc:"The preseed expires then (two hours at most); the node refuses it after, and EasyManager stops trying"`
	State     string     `json:"state" enum:"pending,expired"`
	LastError string     `json:"last_error,omitempty" required:"false" doc:"Why the last claim attempt failed (the node is not up yet is not an error)"`
	LastTry   *time.Time `json:"last_try,omitempty" required:"false"`
}

// SeedAnswers is what goes into the node's installer answer file
// (install.sh --answers): the setup token's hash and the owner preseed.
type SeedAnswers struct {
	SetupTokenSHA256 string             `json:"setup_token_sha256" doc:"SHA-256 of the setup token EasyManager keeps: POST /setup/admin accepts it on the new node"`
	OwnerPreseed     ownerclaim.Preseed `json:"owner_preseed" doc:"The owner preseed: the verifier of EasyManager's one-time secret, never the secret"`
}

// Seed is the answer to MakePreseed.
type Seed struct {
	Preseed Preseed
	Answers SeedAnswers
}

func preseedKey(req PreseedRequest) (string, error) {
	switch req.Product {
	case cluster.KindCore, cluster.KindIMS, cluster.KindDNS:
		if req.Node != "" {
			return "", &InputError{"node is only for the ePDG and the Wi-Fi gateway"}
		}
		return req.Product, nil
	case cluster.KindEPDG:
		if req.Node != "a" && req.Node != "b" {
			return "", &InputError{"an ePDG node is claimed on its own: say which node the preseed is for (a or b)"}
		}
		return EpdgKey(req.Node), nil
	case cluster.KindAGW:
		if req.Node != "a" && req.Node != "b" {
			return "", &InputError{"a Wi-Fi gateway node is claimed on its own: say which node the preseed is for (a or b)"}
		}
		return AgwKey(req.Node), nil
	}
	return "", &InputError{fmt.Sprintf("product %q has no owner preseed: pick core, ims, dns, epdg or agw", req.Product)}
}

// normNodeURL turns an address into https://host:port (port 8443 when none).
func normNodeURL(addr string) (string, error) {
	a := strings.TrimSpace(addr)
	if a == "" {
		return "", &InputError{"address: say where the node will serve its API (IP address, or IP:port)"}
	}
	if !strings.Contains(a, "://") {
		if h, p, err := net.SplitHostPort(a); err == nil && h != "" && p != "" {
			a = "https://" + net.JoinHostPort(h, p)
		} else {
			a = "https://" + a
		}
	}
	n, err := NormCoreURL(a)
	if err != nil {
		return "", &InputError{strings.Replace(err.Error(), "the core URL", "the node's address", 1)}
	}
	u, err := url.Parse(n)
	if err != nil {
		return "", &InputError{err.Error()}
	}
	if u.Port() == "" {
		n = "https://" + net.JoinHostPort(u.Hostname(), DefaultNodePort)
	}
	return n, nil
}

func secretRef(key string) string { return preseedSecretPrefix + key + ".secret" }
func setupRef(key string) string  { return preseedSecretPrefix + key + ".setup" }

// MakePreseed makes the preseed of a node about to be created: it keeps the
// one-time secret and the setup token sealed and returns what the seed carries.
// A pending preseed of the product is replaced.
func (s *Service) MakePreseed(ctx context.Context, req PreseedRequest) (*Seed, error) {
	key, err := preseedKey(req)
	if err != nil {
		return nil, err
	}
	base, err := normNodeURL(req.Address)
	if err != nil {
		return nil, err
	}
	spec, _, err := ownerSpec(key)
	if err != nil {
		return nil, err
	}
	id := s.identity()
	if len(id.Callers) == 0 {
		return nil, &InputError{"EasyManager does not know the addresses it calls the products from: the preseed must name them (the node refuses a claim from anywhere else)"}
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	_, owned := s.owners[key]
	s.mu.Unlock()
	if owned {
		return nil, ErrOwned
	}
	secret := ownerclaim.NewSecret()
	now := s.o.Now().UTC()
	pre, err := spec.NewPreseed(secret, ownerclaim.PreseedInfo{
		Manager:         ownerclaim.PreseedManager{Name: id.Name, URL: id.WebURL},
		CallerAddresses: id.Callers}, now, 0)
	if err != nil {
		return nil, err
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	if _, err := s.o.Secrets.Put(ctx, secretRef(key), base64.StdEncoding.EncodeToString(secret), "The one-time secret of the owner preseed of "+key+" (claim at birth)"); err != nil {
		return nil, err
	}
	if _, err := s.o.Secrets.Put(ctx, setupRef(key), token, "The setup token of the new "+key+" node (its hash is in the seed)"); err != nil {
		_ = s.o.Secrets.Delete(context.WithoutCancel(ctx), secretRef(key))
		return nil, err
	}
	if _, err := s.o.DB.ExecContext(ctx, `REPLACE INTO preseeds (product, node_url, created_at, not_after, state, last_error, last_try) VALUES (?,?,?,?,?,?,NULL)`,
		key, base, now, pre.NotAfter, PreseedPending, ""); err != nil {
		_ = s.o.Secrets.Delete(context.WithoutCancel(ctx), secretRef(key))
		_ = s.o.Secrets.Delete(context.WithoutCancel(ctx), setupRef(key))
		return nil, err
	}
	return &Seed{
		Preseed: Preseed{Product: key, URL: base, CreatedAt: now, NotAfter: pre.NotAfter, State: PreseedPending},
		Answers: SeedAnswers{SetupTokenSHA256: hex.EncodeToString(sum[:]), OwnerPreseed: pre},
	}, nil
}

// pending is a preseed with its secret.
type pendingPreseed struct {
	Preseed
	secret []byte
}

func (s *Service) listPreseeds(ctx context.Context) ([]Preseed, error) {
	rows, err := s.o.DB.QueryContext(ctx, `SELECT product, node_url, created_at, not_after, state, last_error, last_try FROM preseeds ORDER BY product`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Preseed{}
	for rows.Next() {
		var p Preseed
		var lt sql.NullTime
		if err := rows.Scan(&p.Product, &p.URL, &p.CreatedAt, &p.NotAfter, &p.State, &p.LastError, &lt); err != nil {
			return nil, err
		}
		if lt.Valid {
			t := lt.Time
			p.LastTry = &t
		}
		if p.State == PreseedPending && !s.o.Now().Before(p.NotAfter) {
			p.State = PreseedExpired
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Preseeds lists the pending claims at birth (and the expired ones, until dropped).
func (s *Service) Preseeds(ctx context.Context) ([]Preseed, error) { return s.listPreseeds(ctx) }

func (s *Service) loadPreseed(ctx context.Context, key string) (*pendingPreseed, error) {
	all, err := s.listPreseeds(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if p.Product != key {
			continue
		}
		if p.State != PreseedPending {
			return nil, &InputError{"the owner preseed of " + key + " has expired: make a new one and a new seed"}
		}
		b, err := s.o.Secrets.Get(ctx, secretRef(key))
		if err != nil {
			return nil, fmt.Errorf("the owner preseed's secret: %w", err)
		}
		sec, err := base64.StdEncoding.DecodeString(b)
		if err != nil {
			return nil, err
		}
		return &pendingPreseed{Preseed: p, secret: sec}, nil
	}
	return nil, ErrNoPreseed
}

// DropPreseed forgets a pending preseed: its secret and its setup token.
func (s *Service) DropPreseed(ctx context.Context, product, node string) error {
	key, err := preseedKey(PreseedRequest{Product: product, Node: node})
	if err != nil {
		return err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	res, err := s.o.DB.ExecContext(ctx, `DELETE FROM preseeds WHERE product = ?`, key)
	if err != nil {
		return err
	}
	_ = s.o.Secrets.Delete(ctx, secretRef(key))
	_ = s.o.Secrets.Delete(ctx, setupRef(key))
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoPreseed
	}
	return nil
}

// PreseedSetupToken is the setup token the node's seed carries the hash of
// (POST /setup/admin on the new node takes it).
func (s *Service) PreseedSetupToken(ctx context.Context, product, node string) (string, error) {
	key, err := preseedKey(PreseedRequest{Product: product, Node: node})
	if err != nil {
		return "", err
	}
	return s.o.Secrets.Get(ctx, setupRef(key))
}

// ForgetSetupToken deletes the kept setup token (the first administrator exists).
func (s *Service) ForgetSetupToken(ctx context.Context, product, node string) error {
	key, err := preseedKey(PreseedRequest{Product: product, Node: node})
	if err != nil {
		return err
	}
	return s.o.Secrets.Delete(ctx, setupRef(key))
}

// notePreseed records the outcome of a claim attempt.
func (s *Service) notePreseed(ctx context.Context, key string, err error) {
	msg := ""
	if err != nil {
		msg = truncate(err.Error(), 250)
	}
	_, _ = s.o.DB.ExecContext(ctx, `UPDATE preseeds SET last_error = ?, last_try = ? WHERE product = ?`, msg, s.o.Now().UTC(), key)
}

// finishPreseed ends a preseed whose claim succeeded: the secret is not
// needed any more (the setup token stays until the first administrator exists).
func (s *Service) finishPreseed(ctx context.Context, key string) {
	_, _ = s.o.DB.ExecContext(ctx, `DELETE FROM preseeds WHERE product = ?`, key)
	_ = s.o.Secrets.Delete(ctx, secretRef(key))
}

// ClaimPreseeded claims a node with its preseed now: the node called back,
// or the operator asks. It is Own with Via preseed.
func (s *Service) ClaimPreseeded(ctx context.Context, product, node string, createdBy uint64) (*OwnResult, error) {
	return s.Own(ctx, OwnRequest{Product: product, Node: node, Via: ViaPreseed, CreatedBy: createdBy})
}

// WatchPreseeds claims every pending preseed whose node answers, and ends
// the expired ones. A node that is not up yet is not an error; a refusal is
// shown on the preseed and tried again later.
func (s *Service) WatchPreseeds(ctx context.Context) {
	t := time.NewTicker(preseedPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.pollPreseeds(ctx)
	}
}

func (s *Service) pollPreseeds(ctx context.Context) {
	all, err := s.listPreseeds(ctx)
	if err != nil || len(all) == 0 {
		return
	}
	for _, p := range all {
		if ctx.Err() != nil {
			return
		}
		if p.State != PreseedPending {
			// Expired: the secret is useless and must not outlive the preseed.
			_ = s.o.Secrets.Delete(ctx, secretRef(p.Product))
			continue
		}
		if p.LastTry != nil && s.o.Now().Sub(*p.LastTry) < preseedRetry && p.LastError != "" {
			continue
		}
		host, port, err := net.SplitHostPort(strings.TrimPrefix(p.URL, "https://"))
		if err != nil {
			continue
		}
		c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(host, port))
		if err != nil {
			continue // not up yet
		}
		_ = c.Close()
		node, product := "", p.Product
		switch {
		case IsEpdgKey(p.Product):
			node, product = strings.TrimPrefix(p.Product, "epdg-"), cluster.KindEPDG
		case IsAgwKey(p.Product):
			node, product = strings.TrimPrefix(p.Product, "agw-"), cluster.KindAGW
		}
		if _, err := s.ClaimPreseeded(ctx, product, node, 0); err != nil {
			s.o.Log.Warn("claim at birth", "product", p.Product, "err", err)
		}
	}
}
