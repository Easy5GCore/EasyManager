// Package cluster is EasyManager's copy of the core's easycore.cluster/v1
// model: every high-availability pair of the stack (the packet core,
// EasyIMS, the ePDG, EasyDNS and the Wi-Fi gateway EasyAGW), each in the same shape, so one diagram
// draws any pair the same way. The packet core builds it and serves it in
// its GET /api/v1/ha/cluster; EasyManager reads it from there (internal/fleet)
// and serves it on in its own GET /api/v1/cluster. The types and their JSON
// must stay identical to the core's (internal/cluster/cluster.go there).
package cluster

import "time"

// Schema names the model's version.
const Schema = "easycore.cluster/v1"

// Pair kinds, in the order the model lists them.
const (
	KindCore = "core"
	KindIMS  = "ims"
	KindEPDG = "epdg"
	KindDNS  = "dns"
	// KindAGW is the Wi-Fi gateway (EasyAGW: Hotspot 2.0 / trusted WLAN, RADIUS to STa and S2a), an active/standby pair.
	KindAGW = "agw"
)

// Kinds is every pair kind, in the model's order.
var Kinds = []string{KindCore, KindIMS, KindEPDG, KindDNS, KindAGW}

// Products are the products' names, by pair kind.
var Products = map[string]string{KindCore: "EasyOpen5GS", KindIMS: "EasyIMS", KindEPDG: "EasyCore-ePDG", KindDNS: "EasyDNS", KindAGW: "EasyAGW"}

// Model is the whole cluster as one core node sees it.
type Model struct {
	SchemaID string `json:"schema" example:"easycore.cluster/v1" doc:"The model's version"`
	// At is when the reporting node built the model.
	At time.Time `json:"at" doc:"When the reporting core node built the model"`
	// Reporter is the core node that built it.
	Reporter string `json:"reporter" example:"a" doc:"The core node that built the model: a or b; empty on a single core"`
	Pairs    []Pair `json:"pairs" doc:"Every pair of the stack, always in this order: core, ims, epdg, dns, agw (one entry per kind, also when it is not set up; an older core leaves agw out)"`
	// BGP is every BGP session of the core nodes with the other pairs'
	// nodes (empty, never nil, once Normalized).
	BGP []BGPSession `json:"bgp" required:"false" doc:"Every BGP session of the core nodes with the other pairs' nodes (each core node with each node of a pair that takes the UE pools, loopback to loopback), as each core node's FRR reads it; empty when there are none (an older core leaves it out)"`
	// Manager is the cluster's EasyManager, as the core reports it (absent
	// when none owns the core); passed through to the diagram.
	Manager *Manager `json:"manager,omitempty" required:"false" doc:"The cluster's EasyManager, present while it owns the core (from its owner record and its last call): the diagram draws it as one node on the management and transit tubes"`
}

// Manager is the cluster's EasyManager as the core reports it.
type Manager struct {
	Name       string     `json:"name" doc:"EasyManager's display name"`
	Version    string     `json:"version,omitempty" required:"false"`
	Management string     `json:"management,omitempty" required:"false" doc:"Its management address"`
	Transit    string     `json:"transit,omitempty" required:"false" doc:"Its transit address"`
	Address    string     `json:"address,omitempty" required:"false" doc:"Its service /32"`
	URL        string     `json:"url,omitempty" required:"false" doc:"Where to open EasyManager"`
	Health     string     `json:"health" enum:"ok,failing,unknown" doc:"ok: the owner token was used in the last 2 minutes; unknown: longer ago; failing: more than 10 minutes ago"`
	SeenAt     *time.Time `json:"seen_at" nullable:"true" doc:"When EasyManager last called with its owner token"`
	// Nodes are the manager's nodes when it runs as an active/standby pair (two, a then b); empty for the single VM.
	Nodes []ManagerNode `json:"nodes,omitempty" required:"false" doc:"EasyManager's nodes when it runs as an active/standby pair (two entries, a then b; the Address above is then the floating service /32, held by the active node); absent for a single EasyManager. The core knows each node's name, URL and where it reaches it, not its role (role is unknown there); EasyManager fills the role in its own view"`
}

// NormalizeBGP gives the sessions their empty form.
func (m *Model) NormalizeBGP() {
	if m.BGP == nil {
		m.BGP = []BGPSession{}
	}
}

// BGPEnd is one end of a BGP session.
type BGPEnd struct {
	Pair string `json:"pair" enum:"core,ims,epdg,dns,agw" doc:"The pair's kind"`
	Node string `json:"node" enum:"a,b" doc:"The pair's node"`
}

// BGPSession is one BGP session from a core node to another pair's node.
type BGPSession struct {
	From    BGPEnd `json:"from" doc:"The core node"`
	To      BGPEnd `json:"to" doc:"The other pair's node"`
	Address string `json:"address,omitempty" required:"false" doc:"The neighbor address the core node peers with (the other node's loopback)"`
	State   string `json:"state" doc:"FRR's state: Established, Active, Connect, OpenSent, OpenConfirm or Idle"`
	// UpSince is when the session came up (nil when it is not Established).
	UpSince          *time.Time `json:"up_since,omitempty" required:"false" doc:"When the session came up; absent when it is not Established"`
	PrefixesSent     *int       `json:"prefixes_sent,omitempty" required:"false" doc:"Prefixes the core node announces (the UE pools on the active core node)"`
	PrefixesReceived *int       `json:"prefixes_received,omitempty" required:"false" doc:"Prefixes the other node announces to the core node"`
}

// Pair is one product's pair (or single node).
type Pair struct {
	Kind    string `json:"kind" enum:"core,ims,epdg,dns,agw" doc:"core: the packet core (EasyOpen5GS); ims: EasyIMS; epdg: the ePDG (EasyCore-ePDG); dns: EasyDNS; agw: the Wi-Fi gateway (EasyAGW)"`
	Product string `json:"product" example:"EasyDNS" doc:"The product's name"`
	Name    string `json:"name,omitempty" required:"false" doc:"The pair's name (its first node's host name); empty when unknown"`
	// State says how much of the entry is known.
	State string `json:"state" enum:"ok,degraded,down,unknown,absent" doc:"ok: every node answers and the pair is healthy; degraded: it serves but a node or the pair's health is not right; down: no node answers; unknown: the core could not read it; absent: not part of this stack (not linked, owned or configured)"`
	// Paired: two nodes; false for a single node.
	Paired bool `json:"paired" doc:"Two nodes form a pair; false: a single node (nodes then lists one)"`
	// Active is the node that serves now.
	Active string `json:"active,omitempty" required:"false" enum:",a,b" doc:"The node that serves now (holds the floating addresses); empty when none is known"`
	// Degraded is the pair's own verdict when it gives one.
	Degraded bool   `json:"degraded" doc:"The pair reports itself degraded (the standby does not serve the version in force, a node is lost...)"`
	Reason   string `json:"reason,omitempty" required:"false" doc:"Why the pair is degraded, down or unknown, in words"`
	// Floating are the service addresses the active node holds.
	Floating []Address `json:"floating" doc:"The floating service addresses the active node announces"`
	Nodes    []Node    `json:"nodes" doc:"The nodes, a first"`
	Health   *Health   `json:"health,omitempty" required:"false" doc:"The pair's own links as it reports them; absent when it does not"`
	// Source and At say where and when the entry was read.
	Source string     `json:"source" enum:"local,link,owner,poll,none" doc:"local: this core's own HA controller; link: the peer's link heartbeat; owner: the EasyDNS API (the core owns EasyDNS); poll: the nodes' public role endpoints; none: nothing to read"`
	At     *time.Time `json:"at,omitempty" required:"false" doc:"When the entry's data was read"`
	// Switch says whether the host serving the model can switch the pair
	// over (every product sets its own: the path is the host's).
	Switch Switch `json:"switch" doc:"Whether the host serving this model can switch the pair over now (POST /ha/cluster/switchover with this pair's kind); each product sets it for its own path"`
	// Epdg is the ePDG pair's bucket state (EasyManager adds it from the nodes' management API; the core's own model never carries it).
	Epdg *EpdgState `json:"epdg,omitempty" required:"false" doc:"The ePDG pair only, additive: its mode and, in dual-active mode, which node holds the control role and every SWu address bucket. Absent when the ePDG is not owned by EasyManager or its kit predates buckets"`
	// Agw is the Wi-Fi gateway pair's own state (EasyManager adds it from the nodes' management API).
	Agw *AgwState `json:"agw,omitempty" required:"false" doc:"The Wi-Fi gateway pair only, additive: sessions by access mode, the default access mode, tunnels, the STa link to the AAA and the S2a link to the core, RadSec. Absent from older producers: readers treat it as Not Known"`
}

// Access modes of the Wi-Fi gateway: how the access points reach it.
const (
	AgwAuthOnly = "auth_only"
	AgwTunnel   = "tunnel"
	AgwVLAN     = "vlan"
)

// AgwState is the Wi-Fi gateway pair's state as the diagram and the pages show it (easycore.cluster/v1, additive).
type AgwState struct {
	Sessions     int            `json:"sessions" doc:"Wi-Fi sessions on the active node"`
	ByAccessMode map[string]int `json:"by_access_mode" doc:"The active node's sessions by access mode: auth_only, tunnel and vlan (each present, 0 when none)"`
	DefaultMode  string         `json:"default_mode" enum:"auth_only,tunnel,vlan" doc:"The access mode an SSID or access point group without its own gets (the site's ACCESS_MODE)"`
	Tunnels      int            `json:"tunnels" doc:"SoftGRE / EoGRE tunnels the active node holds (one per access point)"`
	AAA          AgwPeer        `json:"aaa" doc:"The STa (Diameter) link to the AAA of the ePDG pair, as the active node sees it"`
	S2a          AgwS2a         `json:"s2a" doc:"The S2a (GTPv2-C) link to the core's SMF/PGW-C, as the active node sees it"`
	RadSec       bool           `json:"radsec" doc:"RADIUS over TLS (TCP 2083) is enabled"`
}

// AgwPeer is the STa link.
type AgwPeer struct {
	Address   string `json:"address" example:"203.0.113.11" doc:"The AAA's Diameter address"`
	Connected bool   `json:"connected" doc:"The Diameter peer is open (CER/CEA done)"`
}

// AgwS2a is the S2a link.
type AgwS2a struct {
	Peer string `json:"peer" example:"198.51.100.37" doc:"The SMF/PGW-C GTP-C address"`
	Echo string `json:"echo" enum:"healthy,unhealthy,unknown" doc:"The GTP-C echo state: healthy, unhealthy or unknown (no echo yet, or no access mode needs S2a)"`
}

// Modes of the ePDG pair.
const (
	EpdgActiveStandby = "active-standby"
	EpdgDualActive    = "dual-active"
)

// EpdgState is the ePDG pair's mode and SWu address buckets (dual-active mode).
type EpdgState struct {
	Mode          string                 `json:"mode" enum:"active-standby,dual-active" doc:"active-standby: one node serves (today's behaviour); dual-active: both nodes serve, each holding some SWu address buckets"`
	ControlActive string                 `json:"control_active,omitempty" required:"false" enum:",a,b" doc:"The node that holds the control role (AAA address and epdg-aaa); it keeps the Active badge"`
	Serving       map[string]EpdgServing `json:"serving,omitempty" required:"false" doc:"Per node (a, b): its serving state; dual-active only"`
	Buckets       []EpdgBucket           `json:"buckets,omitempty" required:"false" doc:"Every SWu address bucket; dual-active only"`
	Balance       *EpdgBalance           `json:"balance,omitempty" required:"false" doc:"Target against actual share of the sessions; dual-active only"`
}

// EpdgServing is one node's serving state.
type EpdgServing struct {
	Ready       bool    `json:"ready" doc:"The node's ePDG daemon is up and bound on every bucket address"`
	Sessions    int     `json:"sessions" doc:"IKE sessions on the node"`
	Calls       int     `json:"calls" doc:"Sessions in a call: a voice or video bearer (QCI 1 or 2), or voice media on the default bearer"`
	Calls24h    int     `json:"calls_24h,omitempty" required:"false" doc:"Calls that started on the node in the last 24 hours, from the call history (media bursts with no IMS call are left out). Set on the live buckets view only"`
	Held        int     `json:"held" doc:"Buckets the node holds"`
	Draining    bool    `json:"draining" doc:"The node is drained: it holds none and takes none"`
	Weight      int     `json:"weight" doc:"The node's load-balancing weight (0-100)"`
	TargetShare float64 `json:"target_share" doc:"The share of the sessions the weights ask for, in percent"`
	ActualShare float64 `json:"actual_share" doc:"The share of the sessions the node serves now, in percent"`
}

// EpdgBalance is how far the sessions are from the weights.
type EpdgBalance struct {
	Target       map[string]float64 `json:"target" doc:"Per node (a, b): the share of the sessions the weights ask for, in percent"`
	Actual       map[string]float64 `json:"actual" doc:"Per node: the share the node serves now, in percent"`
	DeviationPct float64            `json:"deviation_pct" doc:"The largest gap between target and actual over the nodes, in percentage points"`
}

// EpdgBucket is one SWu address bucket.
type EpdgBucket struct {
	Index     int             `json:"index"`
	Address   string          `json:"address" example:"192.0.2.30"`
	Preferred string          `json:"preferred" enum:"a,b" doc:"The node that should hold it"`
	Holder    string          `json:"holder,omitempty" required:"false" enum:",a,b" doc:"The node that holds it now; empty when none does"`
	State     string          `json:"state" doc:"held, adopting, releasing, moving, free, conflict or pinned"`
	Sessions  int             `json:"sessions"`
	Calls     int             `json:"calls"`
	Calls24h  int             `json:"calls_24h,omitempty" required:"false" doc:"Calls that started on the bucket's address in the last 24 hours, from the call history (media bursts with no IMS call are left out). Set on the live buckets view only"`
	LastMove  *EpdgBucketMove `json:"last_move,omitempty" required:"false"`
}

// EpdgBucketMove is a bucket's last move.
type EpdgBucketMove struct {
	At     string `json:"at,omitempty" required:"false"`
	From   string `json:"from,omitempty" required:"false"`
	To     string `json:"to,omitempty" required:"false"`
	Reason string `json:"reason,omitempty" required:"false"`
}

// Switch is whether the host serving the model has a working path to
// switch a pair over (POST /ha/cluster/switchover).
type Switch struct {
	Available bool   `json:"available" doc:"True when this host has a working path to switch the pair over; the pair's active node still checks the target (standby, heard, eligible, caught up) when asked"`
	Reason    string `json:"reason" example:"Single Node: Nothing To Switch" doc:"Why not, in Title Case words; empty when available"`
}

// CanSwitch is an available path.
func CanSwitch() Switch { return Switch{Available: true} }

// NoSwitch is no path, for the reason given.
func NoSwitch(reason string) Switch { return Switch{Reason: reason} }

// PurposeRADIUS is the floating address of the Wi-Fi gateway (TWAG_IP): RADIUS, RadSec and the tunnel endpoint.
const PurposeRADIUS = "radius"

// Switch reasons every product uses.
const (
	SwitchAbsent  = "Not Part Of This Stack"
	SwitchSingle  = "Single Node: Nothing To Switch"
	SwitchStandby = "Standby Node: Use The Active Node"
)

// Node is one node of a pair.
type Node struct {
	ID         string `json:"id" enum:"a,b" doc:"The node: a or b (a single node is a, with role single)"`
	Hostname   string `json:"hostname,omitempty" required:"false"`
	Management string `json:"management,omitempty" required:"false" doc:"Its management address (web UI and API)"`
	Transit    string `json:"transit,omitempty" required:"false" doc:"Its address on the OSPF transit network (its OSPF router ID)"`
	Loopback   string `json:"loopback,omitempty" required:"false" doc:"Its own loopback /32 (the core and EasyIMS: the BGP loopback; EasyDNS: its name server address; the Wi-Fi gateway: its S2a GTP and STa source)"`
	Link       string `json:"link,omitempty" required:"false" doc:"Its address inside the pair link (WireGuard ha0); never announced"`
	// NSName is EasyDNS's name server on this node.
	NSName string `json:"ns_name,omitempty" required:"false" example:"ns1.dns.example.net." doc:"EasyDNS only: the name server this node serves (ns1 on node a, ns2 on node b)"`
	Role   string `json:"role" doc:"active, standby, promoting, demoting, fault, single (a node without a pair) or unknown"`
	// Answering: the node answered the last read.
	Answering *bool      `json:"answering,omitempty" required:"false" doc:"The node answered the last read; absent when it was not asked"`
	Version   string     `json:"version,omitempty" required:"false"`
	LastHeard *time.Time `json:"last_heard,omitempty" required:"false" doc:"When the pair last heard this node (its peer's heartbeat), or the core last reached it"`
	Detail    string     `json:"detail,omitempty" required:"false" doc:"Why the node is not answering or its role is unknown"`
}

// Address is one floating service address.
type Address struct {
	Address string `json:"address" example:"192.0.2.30"`
	Purpose string `json:"purpose" example:"dns-auth" doc:"What it serves: core-nf (a service /32 of the core), ims (EasyIMS's), epdg (the ePDG's SWu address), aaa (its AAA address), epdg-service (another ePDG floating address), dns-auth, dns-recursive, radius (the Wi-Fi gateway's RADIUS, RadSec and tunnel address)"`
	Holder  string `json:"holder,omitempty" required:"false" enum:",a,b" doc:"The node that holds it now; empty when unknown"`
}

// Health is a pair's own view of its links.
type Health struct {
	LinkUp                *bool    `json:"link_up,omitempty" required:"false" doc:"The pair link (WireGuard) is up"`
	HeartbeatUp           *bool    `json:"heartbeat_up,omitempty" required:"false" doc:"The nodes hear each other"`
	ReplicationOK         *bool    `json:"replication_ok,omitempty" required:"false" doc:"The standby's data follows the active's"`
	ReplicationLagSeconds *float64 `json:"replication_lag_seconds,omitempty" required:"false"`
	// LastPulse is when the active node last heard its peer.
	LastPulse *time.Time `json:"last_pulse,omitempty" required:"false" doc:"When the active node last heard its peer's heartbeat"`
}

// Absent is the entry of a pair the stack does not have.
func Absent(kind, product string) Pair {
	return Pair{Kind: kind, Product: product, State: "absent", Source: "none", Floating: []Address{}, Nodes: []Node{}}
}

// Normalize gives a pair's lists their empty form and sorts its nodes
// (a first).
func (p *Pair) Normalize() {
	if p.Floating == nil {
		p.Floating = []Address{}
	}
	if p.Nodes == nil {
		p.Nodes = []Node{}
	}
	for i := 1; i < len(p.Nodes); i++ {
		for j := i; j > 0 && p.Nodes[j].ID < p.Nodes[j-1].ID; j-- {
			p.Nodes[j], p.Nodes[j-1] = p.Nodes[j-1], p.Nodes[j]
		}
	}
}

// Bool is a pointer to b.
func Bool(b bool) *bool { return &b }

// ManagerNode is one node of an EasyManager pair as the model carries it.
type ManagerNode struct {
	ID         string `json:"id" enum:"a,b" doc:"The node's letter: a or b"`
	Name       string `json:"name" doc:"The node's name"`
	Role       string `json:"role" enum:"active,standby,unknown" doc:"The node's role in the pair; unknown when the reporter cannot tell (the core's owner record carries no role)"`
	Management string `json:"management,omitempty" required:"false" doc:"The node's management address"`
	Transit    string `json:"transit,omitempty" required:"false" doc:"The node's address on the transit"`
	Loopback   string `json:"loopback,omitempty" required:"false" doc:"The node's loopback"`
	Health     string `json:"health" enum:"ok,failing,unknown" doc:"The node's own health as the reporter knows it"`
	URL        string `json:"url,omitempty" required:"false" doc:"Where to open the node's own web UI"`
}
