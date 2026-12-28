package centrallog

import (
	"slices"
	"sync"
	"time"
)

// How a source's entries reach EasyManager.
const (
	MethodAPI     = "api"     // EasyManager reads the node's central log over its API
	MethodSyslog  = "syslog"  // the node's rsyslog sends to EasyManager's receiver
	MethodJournal = "journal" // EasyManager's own journal
)

// Source states.
const (
	StateReceiving = "receiving"
	StateSilent    = "silent"
	StateError     = "error"
	StatePending   = "pending"
)

// Source is one node's log feed as the Sources tab shows it.
type Source struct {
	ID       string `json:"id" doc:"core-a, ims-b, dns-a, epdg-b, easymanager..."`
	Product  string `json:"product" enum:"core,ims,dns,epdg,easymanager"`
	Node     string `json:"node" enum:",a,b" doc:"The node of the pair; empty for EasyManager when it is a single node"`
	Hostname string `json:"hostname"`
	Address  string `json:"address" doc:"The node's management address"`
	Role     string `json:"role" doc:"The node's role as the cluster view last showed it: active, standby, single..."`
	Method   string `json:"method" enum:"api,syslog,journal" doc:"api: EasyManager reads the node's central log over its API every second (core, EasyIMS, EasyDNS); syslog: the node's rsyslog sends to EasyManager's receiver on TCP 5514 (ePDG); journal: EasyManager's own journal"`
	State    string `json:"state" enum:"receiving,silent,error,pending" doc:"receiving: entries arrive (api: the last read succeeded within 15 s; syslog: a connection is open or an entry came in the last 5 minutes); silent: nothing heard; error: the last attempt failed (see last_error); pending: not tried yet"`
	// Connected: a syslog connection is open, or the last API read succeeded.
	Connected     bool       `json:"connected" doc:"syslog: the node holds a connection to the receiver; api: the last read succeeded; journal: the follower runs"`
	LastMessageAt *time.Time `json:"last_message_at,omitempty" required:"false" doc:"When the newest entry from this node arrived"`
	LastContactAt *time.Time `json:"last_contact_at,omitempty" required:"false" doc:"When EasyManager last heard from the node (a successful read, or data on the connection)"`
	RatePerMinute int        `json:"rate_per_minute" doc:"Entries received in the last minute"`
	Received      int64      `json:"received" doc:"Entries received since EasyManager started"`
	Dropped       int64      `json:"dropped" doc:"Entries lost on EasyManager's side (the store was behind or the disk nearly full)"`
	Rejected      int64      `json:"rejected" doc:"Messages refused (syslog: unreadable or over the size limit)"`
	LastError     string     `json:"last_error,omitempty" required:"false"`
	LastErrorAt   *time.Time `json:"last_error_at,omitempty" required:"false"`
	Note          string     `json:"note,omitempty" required:"false" doc:"What EasyManager did or noticed, for example that it recreated its destination on the node"`
}

// rateWindow is how many seconds the rate covers.
const rateWindow = 60

type sourceState struct {
	Source
	known      bool // the node is part of the cluster now (or EasyManager itself)
	conns      int  // open syslog connections
	buckets    [rateWindow]int
	bucketAt   [rateWindow]int64
	lastPollOK time.Time
}

// registry keeps every source's status.
type registry struct {
	mu      sync.Mutex
	sources map[string]*sourceState
	now     func() time.Time
	changed func()
}

func newRegistry(now func() time.Time) *registry {
	return &registry{sources: map[string]*sourceState{}, now: now}
}

func (r *registry) get(id string) *sourceState {
	s := r.sources[id]
	if s == nil {
		s = &sourceState{Source: Source{ID: id, State: StatePending}}
		r.sources[id] = s
	}
	return s
}

// SourceID names a node's source: product-letter, or the product alone.
func SourceID(product, node string) string {
	if node == "" {
		return product
	}
	return product + "-" + node
}

// setNodes marks the sources of the cluster's nodes now; the others are
// dropped from the list.
func (r *registry) setNodes(list []Source) {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]bool{}
	for _, n := range list {
		s := r.get(n.ID)
		s.Product, s.Node, s.Hostname, s.Address, s.Role, s.Method = n.Product, n.Node, n.Hostname, n.Address, n.Role, n.Method
		s.known = true
		seen[n.ID] = true
	}
	for id, s := range r.sources {
		if !seen[id] {
			s.known = false
		}
	}
}

func (r *registry) received(id string, n int, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.get(id)
	s.Received += int64(n)
	t := at
	s.LastMessageAt = &t
	s.LastContactAt = &t
	sec := at.Unix()
	i := sec % rateWindow
	if s.bucketAt[i] != sec {
		s.bucketAt[i], s.buckets[i] = sec, 0
	}
	s.buckets[i] += n
}

func (r *registry) contact(id string, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.get(id)
	t := at
	s.LastContactAt = &t
	s.lastPollOK = at
	s.LastError, s.LastErrorAt = "", nil
}

func (r *registry) failed(id string, msg string, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.get(id)
	t := at
	if s.LastError != msg || s.LastErrorAt == nil {
		s.LastErrorAt = &t
	}
	s.LastError = msg
	s.lastPollOK = time.Time{}
}

func (r *registry) clearError(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.get(id)
	s.LastError, s.LastErrorAt = "", nil
}

func (r *registry) note(id, msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.get(id).Note = msg
}

func (r *registry) dropped(id string, n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.get(id).Dropped += int64(n)
}

func (r *registry) rejected(id string, n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.get(id).Rejected += int64(n)
}

func (r *registry) conn(id string, delta int, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.get(id)
	s.conns += delta
	if s.conns < 0 {
		s.conns = 0
	}
	t := at
	s.LastContactAt = &t
}

// Thresholds of the states.
const (
	apiFreshFor    = 15 * time.Second
	syslogFreshFor = 5 * time.Minute
)

func (s *sourceState) view(now time.Time) Source {
	out := s.Source
	sec := now.Unix()
	rate := 0
	for i := range rateWindow {
		if sec-s.bucketAt[i] < rateWindow {
			rate += s.buckets[i]
		}
	}
	out.RatePerMinute = rate
	switch s.Method {
	case MethodAPI:
		out.Connected = !s.lastPollOK.IsZero() && now.Sub(s.lastPollOK) < apiFreshFor
		switch {
		case out.Connected:
			out.State = StateReceiving
		case s.LastError != "":
			out.State = StateError
		case s.LastContactAt == nil:
			out.State = StatePending
		default:
			out.State = StateSilent
		}
	case MethodSyslog:
		out.Connected = s.conns > 0
		fresh := s.LastMessageAt != nil && now.Sub(*s.LastMessageAt) < syslogFreshFor
		switch {
		case out.Connected || fresh:
			out.State = StateReceiving
		case s.LastError != "":
			out.State = StateError
		default:
			out.State = StateSilent
		}
	case MethodJournal:
		out.Connected = s.conns > 0
		switch {
		case out.Connected:
			out.State = StateReceiving
		case s.LastError != "":
			out.State = StateError
		default:
			out.State = StatePending
		}
	}
	return out
}

// list returns the cluster's sources: core, ims, dns, epdg, then
// EasyManager, a before b.
func (r *registry) list() []Source {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	out := []Source{}
	for _, s := range r.sources {
		if s.known {
			out = append(out, s.view(now))
		}
	}
	order := func(p string) int { return slices.Index(Products, p) }
	slices.SortFunc(out, func(a, b Source) int {
		if d := order(a.Product) - order(b.Product); d != 0 {
			return d
		}
		switch {
		case a.Node < b.Node:
			return -1
		case a.Node > b.Node:
			return 1
		}
		return 0
	})
	return out
}

func (r *registry) one(id string) (Source, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sources[id]
	if !ok || !s.known {
		return Source{}, false
	}
	return s.view(r.now()), true
}
