package fleet

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/url"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// TokenSecret is the secret store entry of the core's API token.
const TokenSecret = "fleet.core.token"

// adoption is what the poller needs of the stored cluster.
type adoption struct {
	clusterID uint64
	coreURL   string
	pin       string
	tokenRef  string
	// altURL and altPin are the other core node's API and its pinned
	// certificate (both empty until the cluster view names the node; the
	// pin until the user confirms its certificate).
	altURL string
	altPin string
}

// endpoint is one core node's API: its URL and pinned certificate.
type endpoint struct{ url, pin string }

// endpoints lists the core nodes' endpoints: the adopted one, then the
// other (when it is known).
func (a *adoption) endpoints() []endpoint {
	eps := []endpoint{{a.coreURL, a.pin}}
	if a.altURL != "" {
		eps = append(eps, endpoint{a.altURL, a.altPin})
	}
	return eps
}

func loadAdoption(ctx context.Context, db *sql.DB) (*adoption, error) {
	var a adoption
	err := db.QueryRowContext(ctx, `SELECT id, core_url, core_pin, core_token_ref, core_alt_url, core_alt_pin FROM clusters ORDER BY id LIMIT 1`).
		Scan(&a.clusterID, &a.coreURL, &a.pin, &a.tokenRef, &a.altURL, &a.altPin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// loadModel reads the stored cluster with its pairs and nodes (nil when
// none is adopted).
func loadModel(ctx context.Context, db *sql.DB) (*Cluster, []Pair, error) {
	var c Cluster
	var adopted sql.NullTime
	err := db.QueryRowContext(ctx, `SELECT id, name, mode, created_at, adopted_at, adopted_from, owner_state, core_pin
		FROM clusters ORDER BY id LIMIT 1`).Scan(&c.ID, &c.Name, &c.Mode, &c.CreatedAt, &adopted, &c.AdoptedFrom, &c.OwnerState, &c.CoreFingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, []Pair{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if adopted.Valid {
		t := adopted.Time
		c.AdoptedAt = &t
	}
	rows, err := db.QueryContext(ctx, `SELECT id, kind, product, name, state, paired, active, degraded, updated_at
		FROM pairs WHERE cluster_id = ?`, c.ID)
	if err != nil {
		return nil, nil, err
	}
	byID := map[uint64]*Pair{}
	byKind := map[string]*Pair{}
	for rows.Next() {
		var id uint64
		p := &Pair{Nodes: []Node{}}
		if err := rows.Scan(&id, &p.Kind, &p.Product, &p.Name, &p.State, &p.Paired, &p.Active, &p.Degraded, &p.UpdatedAt); err != nil {
			rows.Close()
			return nil, nil, err
		}
		byID[id], byKind[p.Kind] = p, p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	nrows, err := db.QueryContext(ctx, `SELECT n.pair_id, n.letter, n.hostname, n.mgmt_address, n.transit_address, n.loopback_address,
		n.link_address, n.version, n.role, n.api_url, n.cert_pin, n.last_seen
		FROM nodes n JOIN pairs p ON p.id = n.pair_id WHERE p.cluster_id = ? ORDER BY n.pair_id, n.letter`, c.ID)
	if err != nil {
		return nil, nil, err
	}
	defer nrows.Close()
	for nrows.Next() {
		var pid uint64
		var n Node
		var seen sql.NullTime
		if err := nrows.Scan(&pid, &n.Letter, &n.Hostname, &n.Management, &n.Transit, &n.Loopback, &n.Link, &n.Version, &n.Role,
			&n.APIURL, &n.CertPin, &seen); err != nil {
			return nil, nil, err
		}
		if seen.Valid {
			t := seen.Time
			n.LastSeen = &t
		}
		if p := byID[pid]; p != nil {
			p.Nodes = append(p.Nodes, n)
		}
	}
	if err := nrows.Err(); err != nil {
		return nil, nil, err
	}
	out := make([]Pair, 0, len(cluster.Kinds))
	for _, k := range cluster.Kinds {
		if p := byKind[k]; p != nil {
			out = append(out, *p)
		}
	}
	return &c, out, nil
}

// insertCluster adds the cluster row.
func insertCluster(ctx context.Context, tx *sql.Tx, c Cluster, coreURL, pin, altURL, tokenRef string) (uint64, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO clusters (name, mode, created_at, adopted_at, adopted_from, owner_state, core_url, core_pin, core_alt_url, core_token_ref)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.Name, c.Mode, c.CreatedAt, c.AdoptedAt, c.AdoptedFrom, c.OwnerState, coreURL, pin, altURL, tokenRef)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	// The site's addressing plan: an empty stub until clusters are deployed
	// from EasyManager.
	if _, err := tx.ExecContext(ctx, `INSERT INTO site (cluster_id, plan) VALUES (?, '{}')`, id); err != nil {
		return 0, err
	}
	return uint64(id), nil
}

// syncModel writes the core's view of every pair and node into the stored
// model: pairs are kept one per kind (absent when the core lists none),
// nodes the core no longer lists are dropped, except while the core
// cannot read a pair at all (state unknown, no nodes), so a passing
// outage does not erase what is known.
func syncModel(ctx context.Context, tx *sql.Tx, clusterID uint64, m *cluster.Model, eps []endpoint, now time.Time) error {
	byKind := map[string]cluster.Pair{}
	for _, p := range m.Pairs {
		byKind[p.Kind] = p
	}
	for _, k := range cluster.Kinds {
		p, ok := byKind[k]
		if !ok {
			p = cluster.Absent(k, cluster.Products[k])
		}
		if p.Product == "" {
			p.Product = cluster.Products[k]
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pairs (cluster_id, kind, product, name, state, paired, active, degraded, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE product = VALUES(product), name = VALUES(name), state = VALUES(state), paired = VALUES(paired),
				active = VALUES(active), degraded = VALUES(degraded), updated_at = VALUES(updated_at)`,
			clusterID, k, p.Product, p.Name, p.State, p.Paired, p.Active, p.Degraded, now); err != nil {
			return err
		}
		var pairID uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM pairs WHERE cluster_id = ? AND kind = ?`, clusterID, k).Scan(&pairID); err != nil {
			return err
		}
		if p.State == "unknown" && len(p.Nodes) == 0 {
			continue
		}
		keep := []any{pairID}
		q := `DELETE FROM nodes WHERE pair_id = ?`
		for _, n := range p.Nodes {
			apiURL, certPin := nodeAPI(k, n.Management, eps)
			var seen *time.Time
			switch {
			case n.LastHeard != nil && !n.LastHeard.IsZero():
				t := *n.LastHeard
				seen = &t
			case n.Answering != nil && *n.Answering:
				t := now
				seen = &t
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO nodes (pair_id, letter, hostname, mgmt_address, transit_address, loopback_address,
					link_address, version, role, api_url, cert_pin, last_seen, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON DUPLICATE KEY UPDATE hostname = VALUES(hostname), mgmt_address = VALUES(mgmt_address),
					transit_address = VALUES(transit_address), loopback_address = VALUES(loopback_address),
					link_address = VALUES(link_address), version = IF(VALUES(version) = '', version, VALUES(version)),
					role = VALUES(role), api_url = VALUES(api_url), cert_pin = VALUES(cert_pin),
					last_seen = COALESCE(VALUES(last_seen), last_seen), updated_at = VALUES(updated_at)`,
				pairID, n.ID, n.Hostname, n.Management, n.Transit, n.Loopback, n.Link, n.Version, n.Role, apiURL, certPin, seen, now); err != nil {
				return err
			}
			if len(keep) == 1 {
				q += ` AND letter NOT IN (?`
			} else {
				q += `, ?`
			}
			keep = append(keep, n.ID)
		}
		if len(keep) > 1 {
			q += `)`
		}
		if _, err := tx.ExecContext(ctx, q, keep...); err != nil {
			return err
		}
	}
	return nil
}

// Default API ports of the products, on a node's management address.
var defaultAPI = map[string]struct {
	scheme string
	port   string
}{
	cluster.KindCore: {"https", "8443"},
	cluster.KindIMS:  {"https", "8443"},
	cluster.KindDNS:  {"https", "8443"},
	// The ePDG nodes' API is their EasyCore-HA controller's role port.
	cluster.KindEPDG: {"http", "7846"},
}

// nodeAPI is a node's API base URL and pinned certificate: for a core node
// the endpoint (adopted one or the other node) on its address, with its pin;
// otherwise the product's default port on the management address, not
// pinned yet.
func nodeAPI(kind, mgmt string, eps []endpoint) (string, string) {
	if mgmt == "" {
		return "", ""
	}
	if kind == cluster.KindCore {
		for _, ep := range eps {
			if u, err := url.Parse(ep.url); err == nil && sameHost(u.Hostname(), mgmt) {
				return ep.url, ep.pin
			}
		}
	}
	d, ok := defaultAPI[kind]
	if !ok {
		return "", ""
	}
	return d.scheme + "://" + net.JoinHostPort(mgmt, d.port), ""
}

// altFromModel is the API URL of the core's other node: the adoption URL's
// port on the management address of the one core node the adoption URL does
// not name (empty when the pair has no second node, or the adoption URL
// names neither, as a floating address or a host name does).
func altFromModel(coreURL string, m *cluster.Model) string {
	u, err := url.Parse(coreURL)
	if err != nil || m == nil {
		return ""
	}
	var other []string
	named := false
	for _, p := range m.Pairs {
		if p.Kind != cluster.KindCore {
			continue
		}
		for _, n := range p.Nodes {
			switch {
			case n.Management == "":
			case sameHost(u.Hostname(), n.Management):
				named = true
			default:
				other = append(other, n.Management)
			}
		}
	}
	if !named || len(other) != 1 {
		return ""
	}
	return "https://" + net.JoinHostPort(other[0], portOf(u))
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	return "443"
}

func sameHost(a, b string) bool {
	ia, ib := net.ParseIP(a), net.ParseIP(b)
	if ia != nil && ib != nil {
		return ia.Equal(ib)
	}
	return a == b
}

// countNodes is the model's pairs set up and nodes listed.
func countNodes(m *cluster.Model) (pairs, nodes int) {
	for _, p := range m.Pairs {
		if p.State != "absent" {
			pairs++
		}
		nodes += len(p.Nodes)
	}
	return pairs, nodes
}

// modeOf is l3 when any node has a transit address.
func modeOf(m *cluster.Model) string {
	for _, p := range m.Pairs {
		for _, n := range p.Nodes {
			if n.Transit != "" {
				return ModeL3
			}
		}
	}
	return ModeL2
}
