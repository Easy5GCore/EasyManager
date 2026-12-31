// Package fleet is the cluster EasyManager holds: one Easy5GCore cluster
// (the packet core, IMS, ePDG and EasyDNS pairs), stored as a model
// (clusters, pairs, nodes) and kept live by reading the packet core's
// cluster view (GET /api/v1/ha/cluster) every few seconds.
//
// In this phase a cluster is ADOPTED read-only: EasyManager connects to the
// core over TLS, the user confirms the core's certificate (trust on first
// use: its SHA-256 fingerprint is pinned for every later call), and
// EasyManager reads the cluster through the core with an API token it keeps
// encrypted in its secret store. Only GET calls reach the core; nothing in
// the cluster changes. Owning it (configuring and controlling it from
// EasyManager) comes in later phases.
package fleet

import (
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// Owner states of a cluster.
const (
	// OwnerAdopted is a cluster read through its core, changed nowhere.
	OwnerAdopted = "adopted"
)

// Modes of a cluster's networking.
const (
	ModeL3 = "l3"
	ModeL2 = "l2"
)

// View is the cluster EasyManager holds: the stored model, the last live
// view read from the core, and EasyManager's own node.
type View struct {
	Adopted bool       `json:"adopted" doc:"A cluster is adopted; false: none yet (adopt one: POST /cluster/adopt)"`
	Cluster *Cluster   `json:"cluster,omitempty" required:"false" doc:"The adopted cluster; absent when none is"`
	Pairs   []Pair     `json:"pairs" doc:"The stored pairs, always in this order when adopted: core, ims, epdg, dns (one entry per kind, also when it is not set up); empty when none is adopted"`
	Live    Live       `json:"live" doc:"The last live view read from the core"`
	Manager Manager    `json:"manager" doc:"EasyManager's own node: a single node, never part of a pair"`
	Core    CoreAccess `json:"core" doc:"The packet core's two nodes as EasyManager reaches them, and which one it reads from"`
	// Ownership is one entry per pair, in the order core, ims, epdg, dns.
	Ownership []Ownership `json:"ownership" doc:"Per pair, in the order core, ims, epdg, dns: owned (EasyManager holds the product's owner token), not owned, or through the core (EasyDNS is owned by the core, the ePDG is controlled through it)"`
}

// CoreAccess is how EasyManager reaches the packet core: its two nodes, each
// with an API URL and a pinned certificate, and the one it reads and
// switches through now.
type CoreAccess struct {
	Nodes   []CoreEndpoint `json:"nodes" doc:"The core nodes EasyManager can address: the adopted one, then the other when the cluster view names it"`
	Reading string         `json:"reading" enum:",a,b" doc:"The core node EasyManager reads from and switches through now (a or b); empty when not known yet"`
	Waiting bool           `json:"waiting" doc:"The other core node's certificate is not confirmed yet: until it is, EasyManager cannot move to it when the adopted node fails or is the standby"`
}

// CoreEndpoint is one core node's API as EasyManager uses it.
type CoreEndpoint struct {
	Letter      string `json:"letter" enum:",a,b" doc:"The core node (a or b); empty when the cluster view does not match its address to a node"`
	Hostname    string `json:"hostname" doc:"Its host name, as the core reports it"`
	URL         string `json:"url" example:"https://192.0.2.10:8443" doc:"Its API base URL"`
	Adopted     bool   `json:"adopted" doc:"The node the cluster was adopted from (its certificate was confirmed at adoption)"`
	Pinned      bool   `json:"pinned" doc:"Its certificate is pinned: EasyManager talks to it"`
	Fingerprint string `json:"fingerprint" doc:"The pinned SHA-256 fingerprint; empty until confirmed"`
	Reading     bool   `json:"reading" doc:"EasyManager reads from and switches through this node now"`
	Role        string `json:"role" doc:"Its role in the last view: active, standby..."`
}

// Cluster is the stored cluster.
type Cluster struct {
	ID          uint64     `json:"id"`
	Name        string     `json:"name" example:"EASYOPEN5GS-00101" doc:"The cluster's name (by default the core pair's name)"`
	Mode        string     `json:"mode" enum:"l3,l2" doc:"l3: the nodes route over a transit network (OSPF, BGP); l2: they share the RAN's networks"`
	CreatedAt   time.Time  `json:"created_at"`
	AdoptedAt   *time.Time `json:"adopted_at,omitempty" required:"false"`
	AdoptedFrom string     `json:"adopted_from" example:"https://192.0.2.10:8443" doc:"The packet core's API URL the cluster was adopted from and is read through"`
	OwnerState  string     `json:"owner_state" enum:"adopted" doc:"adopted: read through the core; per product, see the ownership list (owned products are changed with their owner token)"`
	// CoreFingerprint is the pinned certificate of the core's API.
	CoreFingerprint string `json:"core_fingerprint" example:"3F:9A:...:C2" doc:"The SHA-256 fingerprint of the adopted core node's TLS certificate, pinned at adoption: every call to it checks it"`
}

// Pair is one stored pair (or single node).
type Pair struct {
	Kind      string    `json:"kind" enum:"core,ims,epdg,dns,agw" doc:"core: the packet core (EasyOpen5GS); ims: EasyIMS; epdg: the ePDG (EasyCore-ePDG); dns: EasyDNS; agw: the Wi-Fi gateway (EasyAGW)"`
	Product   string    `json:"product" example:"EasyOpen5GS"`
	Name      string    `json:"name" doc:"The pair's name (its first node's host name); empty when unknown"`
	State     string    `json:"state" enum:"ok,degraded,down,unknown,absent" doc:"As the core last reported it: ok, degraded, down, unknown (the core could not read it), absent (not part of this cluster)"`
	Paired    bool      `json:"paired" doc:"Two nodes; false: a single node"`
	Active    string    `json:"active" enum:",a,b" doc:"The node that serves now; empty when none is known"`
	Degraded  bool      `json:"degraded"`
	Nodes     []Node    `json:"nodes" doc:"The nodes, a first"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Node is one stored node.
type Node struct {
	Letter     string     `json:"letter" enum:"a,b" doc:"The node: a or b (a single node is a)"`
	Hostname   string     `json:"hostname" example:"EASYOPEN5GS-00101-B" doc:"Its host name (VM names carry the PLMN; the second node ends in -B)"`
	Management string     `json:"management" example:"192.0.2.11" doc:"Its management address (web UI and API)"`
	Transit    string     `json:"transit" example:"198.51.100.11" doc:"Its address on the OSPF transit network (L3)"`
	Loopback   string     `json:"loopback" example:"203.0.113.31" doc:"Its own loopback /32 (the core and EasyIMS: the BGP loopback; EasyDNS: its name server address)"`
	Link       string     `json:"link" doc:"Its address inside the pair link (WireGuard ha0)"`
	Version    string     `json:"version" doc:"The product version it runs, as the core last read it"`
	Role       string     `json:"role" doc:"active, standby, promoting, demoting, fault, single or unknown"`
	APIURL     string     `json:"api_url" example:"https://192.0.2.11:8443" doc:"Its product API's base URL: the adoption URL for the core node it was adopted from, otherwise the product's default port on its management address"`
	CertPin    string     `json:"cert_pin" doc:"The pinned SHA-256 fingerprint of its API certificate; empty until EasyManager has confirmed it (only the core node it adopted from, in this phase)"`
	LastSeen   *time.Time `json:"last_seen,omitempty" required:"false" doc:"When it was last heard (by its peer or the core), as the core reported it"`
}

// Live is the last live view read from the core.
type Live struct {
	Model           *cluster.Model `json:"model,omitempty" required:"false" doc:"The core's cluster view (easycore.cluster/v1) as last read, each pair's switch path as the core reports it (whether the core can switch the pair over); absent until a first read succeeds"`
	PolledAt        *time.Time     `json:"polled_at,omitempty" required:"false" doc:"When the core was last asked"`
	OK              bool           `json:"ok" doc:"The last read succeeded"`
	Error           string         `json:"error,omitempty" required:"false" doc:"Why the last read failed"`
	Failures        int            `json:"failures" doc:"Reads failed in a row"`
	IntervalSeconds int            `json:"interval_seconds" doc:"How often the core is read"`
}

// Manager is EasyManager's own node.
type Manager struct {
	Hostname   string `json:"hostname"`
	Management string `json:"management" doc:"The address its web UI and API listen on"`
	Transit    string `json:"transit,omitempty" required:"false" doc:"Its address on the OSPF transit network, as it tells the products (owner.transit, else the L3 network's transit address); empty in management-only mode"`
	Address    string `json:"address,omitempty" required:"false" doc:"Its service /32, as it tells the products (owner.address, else the L3 network's service address); empty in management-only mode"`
	Version    string `json:"version"`
	// StartedAt is when this process started (not served: Uptime is).
	StartedAt     time.Time  `json:"-"`
	UptimeSeconds int64      `json:"uptime_seconds" doc:"How long EasyManager has been running"`
	DBOK          bool       `json:"db_ok" doc:"EasyManager's database answers"`
	LastPollOK    bool       `json:"last_poll_ok" doc:"The last read of the core succeeded (false also before the first one or without a cluster)"`
	LastPollAt    *time.Time `json:"last_poll_at,omitempty" required:"false" doc:"When the core was last read"`
	// Nodes are the two nodes of an EasyManager pair, a then b, with the live roles (empty on a single node).
	Nodes []ManagerNode `json:"nodes,omitempty" required:"false" doc:"The two nodes of an EasyManager pair, a then b, with their live roles and health from the pair's controller; absent on a single node"`
}

// ManagerNode is one node of an EasyManager pair as the cluster diagrams draw
// it (the shape of the cluster model's manager.nodes).
type ManagerNode struct {
	ID         string     `json:"id" enum:"a,b" doc:"The node's letter: a or b"`
	Name       string     `json:"name" doc:"The node's host name"`
	Role       string     `json:"role" enum:"active,standby,unknown" doc:"The node's role in the pair now (unknown: not heard)"`
	Management string     `json:"management,omitempty" required:"false" doc:"The node's management address"`
	Transit    string     `json:"transit,omitempty" required:"false" doc:"The node's address on the transit network"`
	Loopback   string     `json:"loopback,omitempty" required:"false" doc:"The node's own loopback /32"`
	Health     string     `json:"health" enum:"ok,failing,unknown" doc:"ok: the node is heard; failing: lost; unknown: not known"`
	URL        string     `json:"url,omitempty" required:"false" doc:"The node's web UI and API"`
	LastHeard  *time.Time `json:"last_heard,omitempty" required:"false" doc:"When the pair controller last heard this node"`
}

// Certificate is the core's TLS certificate as EasyManager saw it.
type Certificate struct {
	Fingerprint string    `json:"fingerprint" example:"3F:9A:...:C2" doc:"SHA-256 of the leaf certificate (DER): compare it with the one the core shows (System > Certificate) before confirming"`
	Subject     string    `json:"subject"`
	Issuer      string    `json:"issuer"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	DNSNames    []string  `json:"dns_names"`
	IPs         []string  `json:"ips"`
	SelfSigned  bool      `json:"self_signed" doc:"Issued by itself (the subject is its issuer)"`
}

// cleanModel gives the core's model its empty lists. Each pair's switch
// path stays the core's own: EasyManager switches through the core, so
// whether the core can reach the pair is what decides.
func cleanModel(m *cluster.Model) {
	m.NormalizeBGP()
	for i := range m.Pairs {
		m.Pairs[i].Normalize()
	}
}
