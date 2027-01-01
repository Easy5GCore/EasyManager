package fleet

// The Wi-Fi gateway in the cluster model. EasyManager owns the gateway directly, so it builds the gateway's pair entry
// itself from the nodes' management API at every poll (GET /api/v1/status and /api/v1/ha, the site file every minute)
// and puts it in the cluster view in place of the core's (a core that predates the gateway does not list it at all).
// The entry has the generic pair shape (nodes, roles, addresses, health, the floating RADIUS address, the switch path)
// plus the additive agw block (sessions by access mode, tunnels, STa, S2a, RadSec): easycore.cluster/v1.

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

const (
	agwReadTimeout = 4 * time.Second
	agwSiteTTL     = time.Minute
)

// agwStatus is the node's GET /api/v1/status (easyagw-api).
type agwStatus struct {
	Node struct {
		Letter     string `json:"letter"`
		Name       string `json:"name"`
		Management string `json:"management"`
		Installed  bool   `json:"installed"`
	} `json:"node"`
	Kit struct {
		Commit   string `json:"commit"`
		Describe string `json:"describe"`
		Dirty    bool   `json:"dirty"`
	} `json:"kit"`
	API      string `json:"api"`
	Paired   bool   `json:"paired"`
	Role     string `json:"role"`
	Floating struct {
		Address string `json:"address"`
		Present bool   `json:"present"`
	} `json:"floating"`
	Access struct {
		DefaultMode        string         `json:"default_mode"`
		RadSec             bool           `json:"radsec"`
		ActiveByAccessMode map[string]int `json:"active_by_access_mode"`
		Tunnels            struct {
			Enabled bool `json:"enabled"`
			Count   int  `json:"count"`
		} `json:"tunnels"`
	} `json:"access"`
	Twag      *agwDaemon `json:"twag"`
	TwagError string     `json:"twag_error"`
	Units     []struct {
		Name    string `json:"name"`
		Active  string `json:"active"`
		Sub     string `json:"sub"`
		Enabled string `json:"enabled"`
	} `json:"units"`
}

// agwDaemon is the gateway daemon's own status, inside the node status.
type agwDaemon struct {
	Build struct {
		Version string `json:"version"`
		Commit  string `json:"commit"`
	} `json:"build"`
	Role     string `json:"role"`
	Sessions struct {
		Total              int            `json:"total"`
		ActiveByAccessMode map[string]int `json:"active_by_access_mode"`
	} `json:"sessions"`
	STa struct {
		OriginHost  string `json:"origin_host"`
		PeerAddr    string `json:"peer_addr"`
		State       string `json:"state"`
		CERComplete bool   `json:"cer_complete"`
		LastError   string `json:"last_error"`
	} `json:"sta"`
	S2a struct {
		LocalIP             string `json:"local_ip"`
		PeerIP              string `json:"peer_ip"`
		Echo                string `json:"echo"`
		ConsecutiveFailures int    `json:"consecutive_failures"`
	} `json:"s2a"`
	Gtp0 struct {
		Name string `json:"name"`
		Up   bool   `json:"up"`
	} `json:"gtp0"`
	Tunnels struct {
		Enabled bool `json:"enabled"`
		Count   int  `json:"count"`
	} `json:"tunnels"`
}

// staUp says whether the STa Diameter peer is open.
func (d *agwDaemon) staUp() bool {
	if d == nil {
		return false
	}
	st := strings.ToLower(d.STa.State)
	return d.STa.CERComplete || st == "open" || st == "connected" || st == "up" || st == "i_open" || st == "r_open"
}

// agwNodeRead is what one poll read from one owned node.
type agwNodeRead struct {
	letter string
	ok     bool
	err    string
	status agwStatus
	ha     agwHAView
	site   map[string]string
}

// agwHAView is the node's GET /api/v1/ha, as far as the model needs it.
type agwHAView struct {
	agwHA
	Peer *struct {
		Name       string `json:"name"`
		Management string `json:"management"`
		Loopback   string `json:"loopback"`
	} `json:"peer"`
	Link       string `json:"link"`
	PairStatus string `json:"pair_status"`
}

// agwSiteCache keeps each node's site values for a minute (the addresses change only with a site change).
type agwSiteCache struct {
	mu sync.Mutex
	at map[string]time.Time
	v  map[string]map[string]string
}

func (c *agwSiteCache) get(letter string, now time.Time) (map[string]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.v == nil || now.Sub(c.at[letter]) > agwSiteTTL {
		return nil, false
	}
	return c.v[letter], true
}

func (c *agwSiteCache) put(letter string, v map[string]string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.v == nil {
		c.v, c.at = map[string]map[string]string{}, map[string]time.Time{}
	}
	c.v[letter], c.at[letter] = v, now
}

// forget drops what the cache holds (a settings write, a new claim).
func (c *agwSiteCache) forget() {
	c.mu.Lock()
	c.v, c.at = nil, nil
	c.mu.Unlock()
}

// readAgwNodes reads every owned gateway node in parallel.
func (s *Service) readAgwNodes(ctx context.Context) []agwNodeRead {
	owned := s.AgwOwnedNodes()
	out := make([]agwNodeRead, len(owned))
	var wg sync.WaitGroup
	for i, l := range owned {
		wg.Add(1)
		go func(i int, l string) {
			defer wg.Done()
			out[i] = s.readAgwNode(ctx, l)
		}(i, l)
	}
	wg.Wait()
	return out
}

func (s *Service) readAgwNode(ctx context.Context, l string) agwNodeRead {
	r := agwNodeRead{letter: l}
	cctx, cancel := context.WithTimeout(ctx, agwReadTimeout)
	defer cancel()
	if err := s.AgwCall(cctx, l, http.MethodGet, "/api/v1/status", nil, &r.status); err != nil {
		r.err = err.Error()
		return r
	}
	r.ok = true
	_ = s.AgwCall(cctx, l, http.MethodGet, "/api/v1/ha", nil, &r.ha)
	now := s.o.Now()
	if v, ok := s.agwSites.get(l, now); ok {
		r.site = v
	} else {
		var sv struct {
			Values map[string]string `json:"values"`
		}
		if err := s.AgwCall(cctx, l, http.MethodGet, "/api/v1/settings", nil, &sv); err == nil {
			r.site = sv.Values
			s.agwSites.put(l, sv.Values, now)
		}
	}
	if r.site == nil {
		r.site = map[string]string{}
	}
	return r
}

// agwRoleOf is the role a node read gives the model: active or standby on a pair node, single on a node that is not
// part of a pair, unknown when the node does not answer.
func agwRoleOf(r agwNodeRead, paired bool) string {
	if !r.ok {
		return "unknown"
	}
	role := r.ha.role()
	if role == "" {
		role = r.status.Role
	}
	switch {
	case !paired && (role == "active" || role == "single" || role == ""):
		return "single"
	case role == "":
		return "unknown"
	}
	return role
}

// AgwBuilt is the gateway's pair entry EasyManager built, with what the alerts and the pages need beside it.
type AgwBuilt struct {
	Pair  cluster.Pair
	Nodes []agwNodeRead
	// Active is the node that serves (the single node, or the pair's active one); "" when none does.
	Active string
}

// buildAgwPair turns the node reads into the gateway's pair entry (pure: tested without nodes).
func buildAgwPair(reads []agwNodeRead, now time.Time) *AgwBuilt {
	if len(reads) == 0 {
		return nil
	}
	sort.Slice(reads, func(i, j int) bool { return reads[i].letter < reads[j].letter })
	paired := false
	for _, r := range reads {
		if r.ok && (r.status.Paired || r.ha.Paired || r.site["NODE_ID"] != "") {
			paired = true
		}
	}
	twoSingles := len(reads) == 2 && !paired
	p := cluster.Pair{Kind: cluster.KindAGW, Product: cluster.Products[cluster.KindAGW], Source: "owner", Floating: []cluster.Address{}, Nodes: []cluster.Node{}}
	at := now.UTC()
	p.At = &at
	answering, active := 0, ""
	known := map[string]bool{}
	var serving *agwNodeRead
	for i := range reads {
		r := &reads[i]
		known[r.letter] = true
		n := cluster.Node{ID: r.letter, Answering: cluster.Bool(r.ok)}
		if !r.ok {
			n.Role, n.Detail = "unknown", r.err
			p.Nodes = append(p.Nodes, n)
			continue
		}
		answering++
		n.Hostname = firstNonEmpty(r.site["NODE_NAME"], r.status.Node.Name)
		n.Management = firstNonEmpty(r.site["MGMT_IP"], r.status.Node.Management)
		n.Transit, n.Loopback = r.site["TRANSIT_IP"], r.site["NODE_LOOPBACK"]
		n.Role = agwRoleOf(*r, paired && !twoSingles)
		if twoSingles {
			n.Role = "single"
		}
		if r.status.Twag != nil && r.status.Twag.Build.Version != "" {
			n.Version = r.status.Twag.Build.Version
		} else {
			n.Version = r.status.Kit.Describe
		}
		t := at
		n.LastHeard = &t
		// A TWAG-daemon error is a node-level fault only on the node that
		// serves (active, or a single unpaired node): a standby deliberately
		// runs no data plane, so "the gateway daemon does not answer on this
		// node" is expected there, not a fault that should paint it failing.
		// The serving node's daemon is still reported at the pair level below.
		if r.status.TwagError != "" && (n.Role == "active" || n.Role == "single") {
			n.Detail = r.status.TwagError
		}
		if n.Role == "active" || (n.Role == "single" && !twoSingles) {
			if active == "" {
				active, serving = r.letter, r
			}
		}
		p.Nodes = append(p.Nodes, n)
	}
	// A pair node EasyManager does not hold yet: what the held node's site file says about its peer.
	if paired && len(reads) == 1 && reads[0].ok {
		r := reads[0]
		other := peerOf(r.letter)
		if !known[other] {
			pn := cluster.Node{ID: other, Role: "unknown", Hostname: r.site["PEER_NODE_NAME"], Management: r.site["PEER_MGMT_IP"],
				Transit: r.site["PEER_TRANSIT_IP"], Loopback: r.site["PEER_LOOPBACK"], Detail: "EasyManager does not hold this node: claim it on Adopt and Own"}
			p.Nodes = append(p.Nodes, pn)
		}
	}
	p.Paired = paired || twoSingles
	p.Normalize()
	p.Active = active
	if twoSingles {
		p.Active = ""
	}
	// The floating RADIUS address: the node that holds it now (else the active one).
	var twag string
	holder := ""
	for _, r := range reads {
		if !r.ok {
			continue
		}
		if a := firstNonEmpty(r.status.Floating.Address, r.site["TWAG_IP"]); a != "" && twag == "" {
			twag = a
		}
		if r.status.Floating.Present && holder == "" {
			holder = r.letter
		}
	}
	if holder == "" {
		holder = p.Active
	}
	if twag != "" {
		p.Floating = append(p.Floating, cluster.Address{Address: twag, Purpose: cluster.PurposeRADIUS, Holder: holder})
	}
	// State and reason.
	reasons := []string{}
	switch {
	case answering == 0:
		p.State = "down"
		reasons = append(reasons, "No Node Answers")
	case twoSingles:
		p.State, p.Degraded = "degraded", true
		reasons = append(reasons, "Not Paired Yet: Pair The Two Nodes On High Availability")
	default:
		p.State = "ok"
		if p.Paired {
			standby := false
			for _, n := range p.Nodes {
				if n.ID != p.Active && n.Role == "standby" {
					standby = true
				}
			}
			if p.Active == "" {
				reasons = append(reasons, "No Active Node")
			}
			if !standby {
				reasons = append(reasons, "No Standby")
			}
			for _, n := range p.Nodes {
				if n.Answering == nil || !*n.Answering {
					reasons = append(reasons, "Node "+strings.ToUpper(n.ID)+" Does Not Answer")
				}
			}
		}
		if serving != nil {
			switch d := serving.status.Twag; {
			case d == nil:
				reasons = append(reasons, "The Gateway Daemon Does Not Answer On Node "+strings.ToUpper(serving.letter))
			case !d.staUp():
				reasons = append(reasons, "STa To The AAA Is Down")
			}
		}
		if len(reasons) > 0 {
			p.State, p.Degraded = "degraded", true
		}
	}
	p.Reason = strings.Join(reasons, "; ")
	// Health: the pair link as the nodes report it (the controller adds it; absent before).
	for _, r := range reads {
		if r.ok && r.ha.Link != "" {
			up := r.ha.Link == "up"
			p.Health = &cluster.Health{LinkUp: &up}
			break
		}
	}
	// The switch path: EasyManager switches through the nodes' own API.
	switch {
	case !p.Paired:
		p.Switch = cluster.NoSwitch(cluster.SwitchSingle)
	case twoSingles:
		p.Switch = cluster.NoSwitch("Not Paired Yet")
	case len(reads) < 2:
		p.Switch = cluster.NoSwitch("Node Not Owned By EasyManager")
	default:
		p.Switch = cluster.CanSwitch()
	}
	p.Agw = agwStateOf(serving)
	if p.Agw == nil {
		// no serving node: still say what the site files say
		for _, r := range reads {
			if r.ok {
				st := agwStateOf(&r)
				st.Sessions, st.Tunnels, st.ByAccessMode = 0, 0, map[string]int{cluster.AgwAuthOnly: 0, cluster.AgwTunnel: 0, cluster.AgwVLAN: 0}
				st.AAA.Connected, st.S2a.Echo = false, "unknown"
				p.Agw = st
				break
			}
		}
	}
	if len(p.Nodes) > 0 {
		p.Name = p.Nodes[0].Hostname
	}
	return &AgwBuilt{Pair: p, Nodes: reads, Active: active}
}

// agwStateOf is the agw block from the serving node's read (nil without one).
func agwStateOf(r *agwNodeRead) *cluster.AgwState {
	if r == nil || !r.ok {
		return nil
	}
	st := &cluster.AgwState{ByAccessMode: map[string]int{cluster.AgwAuthOnly: 0, cluster.AgwTunnel: 0, cluster.AgwVLAN: 0}}
	st.DefaultMode = firstNonEmpty(r.status.Access.DefaultMode, r.site["ACCESS_MODE"], cluster.AgwAuthOnly)
	st.RadSec = r.status.Access.RadSec || r.site["RADSEC_ENABLED"] == "yes"
	st.AAA.Address = r.site["AAA_IP"]
	st.S2a.Peer, st.S2a.Echo = r.site["PGW_GTPC_IP"], "unknown"
	for k, v := range r.status.Access.ActiveByAccessMode {
		st.ByAccessMode[k] = v
	}
	st.Tunnels = r.status.Access.Tunnels.Count
	if d := r.status.Twag; d != nil {
		st.Sessions = d.Sessions.Total
		for k, v := range d.Sessions.ActiveByAccessMode {
			st.ByAccessMode[k] = v
		}
		st.AAA.Connected = d.staUp()
		if a := stripPort(d.STa.PeerAddr); a != "" {
			st.AAA.Address = a
		}
		if d.S2a.PeerIP != "" {
			st.S2a.Peer = d.S2a.PeerIP
		}
		if d.S2a.Echo != "" {
			st.S2a.Echo = d.S2a.Echo
		}
		if d.Tunnels.Count > st.Tunnels {
			st.Tunnels = d.Tunnels.Count
		}
	}
	return st
}

// stripPort drops a :port.
func stripPort(addr string) string {
	if i := strings.LastIndex(addr, ":"); i > 0 && !strings.Contains(addr[:i], ":") {
		return addr[:i]
	}
	return addr
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// attachAgw puts EasyManager's own gateway entry in the model: it replaces the core's entry (EasyManager owns the
// gateway), or is added when the core does not list the gateway. Without one (EasyManager holds no gateway node) the
// core's entry stays as it is, and a model without any gets the absent entry, so every model lists every kind.
func attachAgw(m *cluster.Model, b *AgwBuilt) {
	if m == nil {
		return
	}
	for i := range m.Pairs {
		if m.Pairs[i].Kind != cluster.KindAGW {
			continue
		}
		if b != nil {
			core := m.Pairs[i]
			np := b.Pair
			// a node EasyManager does not hold keeps what the core knows of it
			for j := range np.Nodes {
				if np.Nodes[j].Answering != nil {
					continue
				}
				for _, cn := range core.Nodes {
					if cn.ID == np.Nodes[j].ID && cn.Role != "" {
						np.Nodes[j].Role, np.Nodes[j].LastHeard, np.Nodes[j].Version = cn.Role, cn.LastHeard, cn.Version
					}
				}
			}
			m.Pairs[i] = np
		}
		return
	}
	if b != nil {
		m.Pairs = append(m.Pairs, b.Pair)
	} else {
		m.Pairs = append(m.Pairs, cluster.Absent(cluster.KindAGW, cluster.Products[cluster.KindAGW]))
	}
	m.Pairs[len(m.Pairs)-1].Normalize()
}

// AgwActive is the gateway node that serves now, from the last poll ("" when none is known).
func (s *Service) AgwActive() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agwLast != nil {
		return s.agwLast.Active
	}
	return ""
}

// AgwPairView is the gateway's entry as the last poll built it (nil: EasyManager holds no gateway node).
func (s *Service) AgwPairView() *cluster.Pair {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agwLast == nil {
		return nil
	}
	p := s.agwLast.Pair
	return &p
}

// pollAgw reads the gateway for the poll and keeps the result.
func (s *Service) pollAgw(ctx context.Context) *AgwBuilt {
	reads := s.readAgwNodes(ctx)
	b := buildAgwPair(reads, s.o.Now())
	s.mu.Lock()
	s.agwLast = b
	s.mu.Unlock()
	return b
}
