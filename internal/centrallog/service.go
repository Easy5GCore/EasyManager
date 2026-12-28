package centrallog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/Easy5GCore/EasyManager/internal/ws"
)

// Fleet is what the central log needs of the cluster EasyManager holds.
type Fleet interface {
	// LogNodes lists the cluster's core, IMS, DNS and ePDG nodes.
	LogNodes(ctx context.Context) ([]Node, error)
	// ProductLogs GETs /api/v1/logs?rawQuery on a core, IMS or DNS node
	// with EasyManager's owner token, and returns the node's answer.
	ProductLogs(ctx context.Context, product, letter, rawQuery string) (status int, body []byte, err error)
	// EpdgLogShip reads an ePDG node's log shipping; PutEpdgLogShip sets it.
	EpdgLogShip(ctx context.Context, letter string) (oscfg.LogShip, error)
	PutEpdgLogShip(ctx context.Context, letter string, l oscfg.LogShip) error
}

// Options configure the service.
type Options struct {
	// Dir holds the database (central-log.db).
	Dir      string
	Fleet    Fleet
	Settings SettingsStore
	Secrets  Secrets
	Log      *slog.Logger
	// Self is EasyManager's own host name and, on a pair, this node's letter.
	Self func() (host, node string)
	// Advertise is the address the ePDG nodes send to (EasyManager's
	// management address as they reach it).
	Advertise func() string
	// SelfAddresses are EasyManager's own addresses (a shipping destination
	// there on the receiver's port is refused).
	SelfAddresses func() []string
	// Firewall opens the receiver's port to these networks (CIDR) in
	// EasyManager's own firewall.
	Firewall func(ctx context.Context, from []string) error
	// SyslogListen is the receiver's listen address (default ":5514"; "-"
	// for none).
	SyslogListen string
	// Journal runs journalctl (nil: the host's); NoJournal turns the
	// follower off (tests).
	Journal   JournalCommand
	NoJournal bool
	Now       func() time.Time
	// ReconcileEvery is how often the node list is read (default 10 s);
	// WireEvery how often the ePDG nodes' destinations are checked
	// (default 1 min).
	ReconcileEvery, WireEvery time.Duration
}

// Service is the central log.
type Service struct {
	o     Options
	store *Store
	w     *writer
	feed  feed
	facet facets
	reg   *registry
	recv  *receiver
	now   func() time.Time

	mu       sync.Mutex
	nodes    []Node
	pullers  map[string]*puller
	syslogBy map[netip.Addr]Source
	wiredAt  map[string]time.Time
	fwFrom   []string
	fwAt     time.Time
	fwErr    string
	listen   string
	listenOK bool
	listenEr string
	runCtx   context.Context

	shipMu   sync.Mutex
	shippers map[string]*shipWorker

	diskFree atomic.Int64
}

// New opens the store; Run starts everything else.
func New(o Options) (*Service, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Journal == nil {
		o.Journal = execJournal
	}
	if o.SyslogListen == "" {
		o.SyslogListen = ":" + strconv.Itoa(DefaultSyslogPort)
	}
	if o.ReconcileEvery <= 0 {
		o.ReconcileEvery = 10 * time.Second
	}
	if o.WireEvery <= 0 {
		o.WireEvery = time.Minute
	}
	if o.Self == nil {
		o.Self = func() (string, string) { return "easymanager", "" }
	}
	if o.Settings == nil {
		o.Settings = &MemSettings{}
	}
	st, err := OpenStore(filepath.Join(o.Dir, "central-log.db"))
	if err != nil {
		return nil, err
	}
	s := &Service{o: o, store: st, now: o.Now, pullers: map[string]*puller{}, shippers: map[string]*shipWorker{},
		syslogBy: map[netip.Addr]Source{}, wiredAt: map[string]time.Time{}, runCtx: context.Background()}
	s.reg = newRegistry(o.Now)
	s.w = newWriter(st, o.Log, s.committed)
	s.recv = &receiver{log: o.Log, reg: s.reg, now: o.Now, lookup: s.syslogSource, out: s.fromSyslog}
	host, node := o.Self()
	s.reg.setNodes([]Source{{ID: SourceID(ProductEasyManager, node), Product: ProductEasyManager, Node: node, Hostname: host, Method: MethodJournal, Role: "active"}})
	return s, nil
}

// Close closes the store (after Run returned).
func (s *Service) Close() error { return s.store.Close() }

// committed hands a written batch to the live streams and the shippers.
func (s *Service) committed(batch []*Entry) {
	s.facet.observe(batch)
	s.feed.publish(batch)
	s.shipMu.Lock()
	for _, w := range s.shippers {
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
	s.shipMu.Unlock()
}

func (s *Service) syslogSource(a netip.Addr) (Source, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	src, ok := s.syslogBy[a]
	return src, ok
}

func (s *Service) fromSyslog(src Source, entries []*Entry) {
	if !s.w.Append(entries, nil) {
		s.reg.dropped(src.ID, len(entries))
		return
	}
	s.reg.received(src.ID, len(entries), s.now())
}

// Run runs the central log until ctx ends.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.runCtx = ctx
	s.mu.Unlock()
	var wg sync.WaitGroup
	wctx, wcancel := context.WithCancel(context.WithoutCancel(ctx))
	wg.Add(1)
	go func() { defer wg.Done(); s.w.Run(wctx) }()

	if err := s.store.seedFacets(ctx, &s.facet, s.now().Add(-facetWindow)); err != nil {
		s.o.Log.Debug("central log: reading the recent units and functions", "err", err)
	}
	var bg sync.WaitGroup
	if s.o.SyslogListen != "-" {
		bg.Add(1)
		go func() { defer bg.Done(); s.listenLoop(ctx) }()
	}
	if !s.o.NoJournal {
		_, node := s.o.Self()
		cur, _ := s.store.State(ctx, cursorKey(journalSource))
		f := &journalFollower{log: s.o.Log, id: SourceID(ProductEasyManager, node), cmd: s.o.Journal, reg: s.reg, now: s.now, self: s.o.Self, cursor: cur,
			out: func(entries []*Entry, cursor string) {
				id := SourceID(ProductEasyManager, entries[0].Node)
				if !s.w.Append(entries, map[string]string{cursorKey(journalSource): cursor}) {
					s.reg.dropped(id, len(entries))
					return
				}
				s.reg.received(id, len(entries), s.now())
			}}
		bg.Add(1)
		go func() { defer bg.Done(); f.run(ctx) }()
	}
	bg.Add(1)
	go func() { defer bg.Done(); s.retentionLoop(ctx) }()
	bg.Add(1)
	go func() { defer bg.Done(); s.reconcileLoop(ctx) }()
	s.startShippers(ctx)

	<-ctx.Done()
	bg.Wait()
	s.stopAll()
	wcancel()
	wg.Wait()
}

func (s *Service) stopAll() {
	s.mu.Lock()
	for id, p := range s.pullers {
		p.stop()
		delete(s.pullers, id)
	}
	s.mu.Unlock()
	s.shipMu.Lock()
	ws := make([]*shipWorker, 0, len(s.shippers))
	for id, w := range s.shippers {
		w.stop()
		ws = append(ws, w)
		delete(s.shippers, id)
	}
	s.shipMu.Unlock()
	for _, w := range ws {
		<-w.done
	}
}

func (s *Service) listenLoop(ctx context.Context) {
	for ctx.Err() == nil {
		var lc net.ListenConfig
		ln, err := lc.Listen(ctx, "tcp", s.o.SyslogListen)
		s.mu.Lock()
		s.listen = s.o.SyslogListen
		if err != nil {
			s.listenOK, s.listenEr = false, err.Error()
		} else {
			s.listenOK, s.listenEr = true, ""
		}
		s.mu.Unlock()
		if err != nil {
			s.o.Log.Warn("central log: the syslog receiver cannot listen; retrying in 30 s", "listen", s.o.SyslogListen, "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
			continue
		}
		if err := s.recv.serve(ctx, ln); err != nil && ctx.Err() == nil {
			s.o.Log.Warn("central log: the syslog receiver stopped; starting it again", "err", err)
			time.Sleep(time.Second)
		}
	}
}

// ---- the node list, the pullers, the ePDG destinations and the firewall

func (s *Service) reconcileLoop(ctx context.Context) {
	t := time.NewTicker(s.o.ReconcileEvery)
	defer t.Stop()
	for {
		s.reconcile(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func hostPrefix(a string) (string, bool) {
	ip, err := netip.ParseAddr(strings.TrimSpace(a))
	if err != nil {
		return "", false
	}
	ip = ip.Unmap()
	return netip.PrefixFrom(ip, ip.BitLen()).String(), true
}

// reconcile reads the node list and brings the pullers, the receiver's
// senders, the ePDG destinations and the firewall in line with it.
func (s *Service) reconcile(ctx context.Context) {
	if s.o.Fleet == nil {
		return
	}
	nodes, err := s.o.Fleet.LogNodes(ctx)
	if err != nil {
		s.o.Log.Debug("central log: reading the cluster's nodes", "err", err)
		return
	}
	host, mnode := s.o.Self()
	list := []Source{{ID: SourceID(ProductEasyManager, mnode), Product: ProductEasyManager, Node: mnode, Hostname: host, Method: MethodJournal, Role: "active"}}
	syslogBy := map[netip.Addr]Source{}
	var fw []string
	want := map[string]Node{}
	for _, n := range nodes {
		src := Source{ID: SourceID(n.Product, n.Letter), Product: n.Product, Node: n.Letter, Hostname: n.Hostname, Address: n.Management, Role: n.Role, Method: MethodAPI}
		if n.Product == ProductEPDG {
			src.Method = MethodSyslog
			for _, a := range n.Addresses {
				if ip, err := netip.ParseAddr(a); err == nil {
					syslogBy[ip.Unmap()] = src
				}
				if p, ok := hostPrefix(a); ok {
					fw = append(fw, p)
				}
			}
		} else if n.Owned {
			want[src.ID] = n
		}
		list = append(list, src)
	}
	s.reg.setNodes(list)
	for _, n := range nodes {
		id := SourceID(n.Product, n.Letter)
		if !n.Owned && n.NotOwnedNote != "" {
			s.reg.failed(id, n.NotOwnedNote, s.now())
		}
	}
	slices.Sort(fw)
	fw = slices.Compact(fw)

	s.mu.Lock()
	s.nodes = nodes
	s.syslogBy = syslogBy
	for id, p := range s.pullers {
		if _, ok := want[id]; !ok {
			p.stop()
			delete(s.pullers, id)
		}
	}
	for id := range want {
		if _, ok := s.pullers[id]; ok {
			continue
		}
		pctx, cancel := context.WithCancel(ctx)
		p := &puller{s: s, id: id, kick: make(chan struct{}, 1), stop: cancel}
		pid := id
		p.node = func() Node { return s.node(pid) }
		s.pullers[id] = p
		go p.run(pctx)
	}
	// the firewall follows the senders; it is also checked every few minutes (a job that failed is queued again)
	fwDue := s.fwAt.IsZero() || !slices.Equal(fw, s.fwFrom) || s.now().Sub(s.fwAt) >= fwRecheck
	s.mu.Unlock()

	if fwDue && s.o.Firewall != nil && s.o.SyslogListen != "-" {
		err := s.o.Firewall(ctx, fw)
		s.mu.Lock()
		if err != nil {
			if msg := err.Error(); msg != s.fwErr {
				s.fwErr = msg
				s.o.Log.Warn("central log: opening the syslog receiver to the ePDG nodes in the firewall (retried)", "err", err)
			}
		} else {
			s.fwFrom, s.fwAt, s.fwErr = fw, s.now(), ""
		}
		s.mu.Unlock()
	}
	for _, n := range nodes {
		if n.Product == ProductEPDG && n.Owned {
			s.wireIfDue(ctx, n, false)
		}
	}
}

// node returns a node as last listed.
func (s *Service) node(id string) Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.nodes {
		if SourceID(n.Product, n.Letter) == id {
			return n
		}
	}
	return Node{}
}

// fwRecheck is how often the firewall's senders are checked when nothing changed.
const fwRecheck = 5 * time.Minute

// EasyManager's destination in the ePDG nodes' log shipping.
const epdgDestName = "easymanager"

func (s *Service) wireIfDue(ctx context.Context, n Node, force bool) {
	id := SourceID(n.Product, n.Letter)
	s.mu.Lock()
	due := force || s.now().Sub(s.wiredAt[id]) >= s.o.WireEvery
	if due {
		s.wiredAt[id] = s.now()
	}
	s.mu.Unlock()
	if !due {
		return
	}
	note, err := s.wireEpdg(ctx, n.Letter)
	switch {
	case err != nil:
		s.reg.failed(id, "setting EasyManager's destination on the node: "+err.Error(), s.now())
	case note != "":
		s.reg.note(id, note)
		s.reg.clearError(id)
		s.o.Log.Info("central log: "+strings.ToLower(note[:1])+note[1:], "node", id)
	default:
		s.reg.clearError(id)
	}
}

func (s *Service) advertise() string {
	if s.o.Advertise == nil {
		return ""
	}
	return strings.TrimSpace(s.o.Advertise())
}

func (s *Service) port() int {
	_, p, err := net.SplitHostPort(s.o.SyslogListen)
	if err != nil {
		return DefaultSyslogPort
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		return DefaultSyslogPort
	}
	return n
}

// wireEpdg makes sure the node's log shipping has EasyManager's destination
// (address, port 5514, tcp), keeping every other destination as it is.
func (s *Service) wireEpdg(ctx context.Context, letter string) (string, error) {
	addr := s.advertise()
	if addr == "" {
		return "", errors.New("EasyManager's own management address is not known")
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cur, err := s.o.Fleet.EpdgLogShip(cctx, letter)
	if err != nil {
		return "", err
	}
	want := oscfg.LogDestination{Name: epdgDestName, Host: addr, Port: s.port(), Proto: "tcp"}
	next := oscfg.LogShip{Destinations: []oscfg.LogDestination{}}
	found := false
	note := ""
	for _, d := range cur.Destinations {
		if d.Name != epdgDestName {
			next.Destinations = append(next.Destinations, d)
			continue
		}
		found = true
		if d == want {
			return "", nil
		}
		note = "EasyManager's destination on the node pointed elsewhere; it was set again."
	}
	if !found {
		note = "EasyManager's destination was missing on the node; it was added."
	}
	next.Destinations = append(next.Destinations, want)
	if err := next.Validate(); err != nil {
		return "", err
	}
	if err := s.o.Fleet.PutEpdgLogShip(cctx, letter, next); err != nil {
		return "", err
	}
	return note, nil
}

// unwireEpdg removes EasyManager's destination from an ePDG node's log
// shipping (the node is being released).
func (s *Service) unwireEpdg(ctx context.Context, letter string) error {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cur, err := s.o.Fleet.EpdgLogShip(cctx, letter)
	if err != nil {
		return err
	}
	next := oscfg.LogShip{Destinations: []oscfg.LogDestination{}}
	for _, d := range cur.Destinations {
		if d.Name != epdgDestName {
			next.Destinations = append(next.Destinations, d)
		}
	}
	if len(next.Destinations) == len(cur.Destinations) {
		return nil
	}
	return s.o.Fleet.PutEpdgLogShip(cctx, letter, next)
}

// BeforeRelease is called before EasyManager gives up a product's owner
// token: an ePDG node's "easymanager" destination is removed while the
// token still works. The core, EasyIMS and EasyDNS need nothing removed
// (EasyManager only reads them); their readers stop at the next reconcile.
func (s *Service) BeforeRelease(ctx context.Context, product string) {
	if letter, ok := strings.CutPrefix(product, "epdg-"); ok && (letter == "a" || letter == "b") {
		if err := s.unwireEpdg(ctx, letter); err != nil {
			s.o.Log.Warn("central log: removing EasyManager's destination from the ePDG node before its release", "node", product, "err", err)
		}
	}
}

// ---- retention

func (s *Service) loadSettings(ctx context.Context) Settings {
	var st Settings
	_, _ = s.o.Settings.Get(ctx, settingsName, &st)
	return st
}

func (s *Service) retentionLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		s.enforce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// enforce prunes by age and size and stops writing when the disk is nearly full.
func (s *Service) enforce(ctx context.Context) {
	d, err := DiskOf(s.o.Dir)
	if err != nil {
		return
	}
	s.diskFree.Store(d.Free)
	low := d.Free < d.Reserve()/2
	if low != s.w.diskLow.Load() {
		s.w.diskLow.Store(low)
		if low {
			s.o.Log.Warn("central log: the disk is nearly full: new entries are dropped until there is room", "free_bytes", d.Free)
		} else {
			s.o.Log.Info("central log: the disk has room again: entries are stored again")
		}
	}
	u, err := s.store.Usage(ctx)
	if err != nil {
		return
	}
	allowed := allowedMB(d, u.UsedBytes)
	st := s.loadSettings(ctx).withDefaults(allowed)
	if _, err := s.store.PruneAge(ctx, s.now().Add(-time.Duration(st.MaxAgeDays)*24*time.Hour)); err != nil {
		s.o.Log.Warn("central log: pruning by age", "err", err)
	}
	limit := int64(min(st.MaxSizeMB, max(allowed, MinSizeMB))) * mib
	// a sixteenth of the limit per bucket: pruning frees about 6% at a time
	s.store.SetRollBytes(limit / 16)
	if u.UsedBytes > limit {
		if _, err := s.store.PruneSize(ctx, limit*9/10); err != nil {
			s.o.Log.Warn("central log: pruning by size", "err", err)
		}
	}
}

// Settings returns the retention and the store's use.
func (s *Service) Settings(ctx context.Context) (SettingsView, error) {
	d, err := DiskOf(s.o.Dir)
	if err != nil {
		return SettingsView{}, err
	}
	u, err := s.store.Usage(ctx)
	if err != nil {
		return SettingsView{}, err
	}
	allowed := allowedMB(d, u.UsedBytes)
	st := s.loadSettings(ctx).withDefaults(allowed)
	v := SettingsView{Settings: st, MaxAllowedMB: allowed, UsedBytes: u.UsedBytes, FileBytes: u.FileBytes, Entries: u.Entries,
		DiskTotalBytes: d.Total, DiskFreeBytes: d.Free, ReserveBytes: d.Reserve(), Writing: !s.w.diskLow.Load()}
	v.EffectiveMaxSizeMB = min(st.MaxSizeMB, max(allowed, MinSizeMB))
	if v.EffectiveMaxSizeMB < st.MaxSizeMB {
		v.Note = fmt.Sprintf("The disk has room for %d MiB only (the reserve stays free): the log is kept below that.", allowed)
	}
	if !u.Oldest.IsZero() {
		o, n := u.Oldest, u.Newest
		v.Oldest, v.Newest = &o, &n
	}
	return v, nil
}

// PutSettings saves the retention; a size that would fill the disk is refused.
func (s *Service) PutSettings(ctx context.Context, in Settings) (SettingsView, error) {
	d, err := DiskOf(s.o.Dir)
	if err != nil {
		return SettingsView{}, err
	}
	u, err := s.store.Usage(ctx)
	if err != nil {
		return SettingsView{}, err
	}
	if err := in.check(allowedMB(d, u.UsedBytes)); err != nil {
		return SettingsView{}, err
	}
	if err := s.o.Settings.Put(ctx, settingsName, in); err != nil {
		return SettingsView{}, err
	}
	go s.enforce(context.WithoutCancel(ctx))
	return s.Settings(ctx)
}

// ---- reading

// Query returns a page of entries (see Store.Query); before and after are ids.
func (s *Service) Query(ctx context.Context, f Filter, before, after string, limit int) (*Page, error) {
	b, err := parseCursor(before)
	if err != nil {
		return nil, invalid("before: %v", err)
	}
	a, err := parseCursor(after)
	if err != nil {
		return nil, invalid("after: %v", err)
	}
	if b > 0 && a > 0 {
		return nil, invalid("use before or after, not both")
	}
	if err := f.Validate(); err != nil {
		return nil, &InvalidError{Err: err}
	}
	return s.store.Query(ctx, f, b, a, limit)
}

func parseCursor(c string) (int64, error) {
	if c == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(c, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("not a cursor of this log")
	}
	return n, nil
}

// Export formats.
const (
	FormatJSONL  = "jsonl"
	FormatSyslog = "syslog"
)

// Export writes the entries matching f, oldest first: from Since when set,
// otherwise the newest limit entries. It returns how many it wrote.
func (s *Service) Export(ctx context.Context, f Filter, format string, limit int, w io.Writer) (int, error) {
	m, err := f.Compile()
	if err != nil {
		return 0, &InvalidError{Err: err}
	}
	enc, err := newExportEncoder(w, format)
	if err != nil {
		return 0, &InvalidError{Err: err}
	}
	start := int64(0)
	if f.Since.IsZero() {
		// the newest limit entries: start before the limit-th newest match
		first, err := s.store.nthNewest(ctx, m, limit)
		if err != nil {
			return 0, err
		}
		if first == 0 {
			return 0, nil
		}
		start = first - 1
	}
	n := 0
	_, err = s.store.Scan(ctx, m, start, limit, 50_000_000, func(e *Entry) error {
		n++
		return enc.write(e)
	})
	return n, err
}

// Facets lists the products, nodes, hosts, units and functions seen in the
// last 24 hours.
func (s *Service) Facets() Facets { return s.facet.list(s.now()) }

// ---- sources

// Sources lists every node's feed.
func (s *Service) Sources() []Source { return s.reg.list() }

// Repair applies EasyManager's side of a source again at once: the ePDG
// node's destination is checked and set, a product node is read now.
func (s *Service) Repair(ctx context.Context, id string) (Source, error) {
	src, ok := s.reg.one(id)
	if !ok {
		return Source{}, ErrNotFound
	}
	switch src.Method {
	case MethodSyslog:
		n := s.node(id)
		if !n.Owned {
			return src, invalid("EasyManager does not own this ePDG node: claim it first (Adopt and Own)")
		}
		s.wireIfDue(ctx, n, true)
	case MethodAPI:
		s.reg.clearError(id)
		s.mu.Lock()
		p := s.pullers[id]
		s.mu.Unlock()
		if p == nil {
			return src, invalid("EasyManager does not own this node, so it cannot read its log")
		}
		select {
		case p.kick <- struct{}{}:
		default:
		}
	}
	src, _ = s.reg.one(id)
	return src, nil
}

// Receiver is the syslog receiver's state.
type Receiver struct {
	Listen    string `json:"listen"`
	Listening bool   `json:"listening"`
	Error     string `json:"error,omitempty"`
	Refused   int64  `json:"refused"`
}

// ReceiverState returns the syslog receiver's state.
func (s *Service) ReceiverState() Receiver {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Receiver{Listen: s.listen, Listening: s.listenOK, Error: s.listenEr, Refused: s.recv.Refused()}
}

// ---- live topics

// Topics.
const (
	TopicLive     = "logs.central"
	TopicSources  = "logs.sources"
	TopicShipping = "logs.shipping"
)

// LiveBatch is one frame of the live topic: the entries that matched since
// the last frame, and how many were left out to keep up.
type LiveBatch struct {
	Entries []*Entry `json:"entries"`
	// Skipped entries matched but were not sent: the browser could not keep
	// up, or more arrived than one frame carries. Read them from the REST query.
	Skipped int64 `json:"skipped,omitempty"`
}

// Live stream limits: a frame every liveFrame at most, with at most
// liveMax entries (the newest).
const (
	liveFrame = 250 * time.Millisecond
	liveMax   = 200
)

// RegisterTopics installs the live topics on the hub:
//
//	logs.central:?<filter>  the entries matching the filter, as they arrive (type "entries", data LiveBatch)
//	logs.sources            every node's feed every 2 s (type "sources", data []Source)
//	logs.shipping           the shipping destinations with their status every 2 s (type "shipping", data []ShipDestination)
func (s *Service) RegisterTopics(h *ws.Hub) {
	h.HandleTopics(TopicLive, s.liveStream)
	h.HandleTopics(TopicSources, s.tick(TopicSources, "sources", func(ctx context.Context) any { return s.Sources() }))
	h.HandleTopics(TopicShipping, s.tick(TopicShipping, "shipping", func(ctx context.Context) any {
		l, err := s.ListShipping(ctx)
		if err != nil {
			return []ShipDestination{}
		}
		return l
	}))
}

// LiveFilter reads the filter of a live topic ("logs.central:?<query>").
func LiveFilter(topic string, now time.Time) (Filter, error) {
	rest, ok := strings.CutPrefix(topic, TopicLive)
	if !ok || (rest != "" && !strings.HasPrefix(rest, ":")) {
		return Filter{}, errors.New("not a central log topic")
	}
	rest = strings.TrimPrefix(strings.TrimPrefix(rest, ":"), "?")
	v, err := url.ParseQuery(rest)
	if err != nil {
		return Filter{}, err
	}
	f, err := ParseFilter(v, now)
	if err != nil {
		return Filter{}, err
	}
	// a live stream has no time range
	f.Since, f.Until = time.Time{}, time.Time{}
	return f, nil
}

func (s *Service) liveStream(_ context.Context, topic string, emit func(ws.Event)) (func(), error) {
	f, err := LiveFilter(topic, s.now())
	if err != nil {
		return nil, err
	}
	m, err := f.Compile()
	if err != nil {
		return nil, err
	}
	sub := s.feed.subscribe(256)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		t := time.NewTicker(liveFrame)
		defer t.Stop()
		var pending []*Entry
		var skipped int64
		for {
			select {
			case <-ctx.Done():
				return
			case batch := <-sub.c:
				for _, e := range batch {
					if m.Match(e) {
						pending = append(pending, e)
					}
				}
				if len(pending) > liveMax*4 {
					skipped += int64(len(pending) - liveMax)
					pending = append([]*Entry(nil), pending[len(pending)-liveMax:]...)
				}
			case <-t.C:
				skipped += sub.skipped.Swap(0)
				if len(pending) == 0 && skipped == 0 {
					continue
				}
				out := pending
				if len(out) > liveMax {
					skipped += int64(len(out) - liveMax)
					out = out[len(out)-liveMax:]
				}
				emit(ws.Event{Topic: topic, Type: "entries", Data: LiveBatch{Entries: out, Skipped: skipped}})
				pending, skipped = nil, 0
			}
		}
	}()
	return func() { cancel(); s.feed.unsubscribe(sub) }, nil
}

// tick is a topic that sends get() every 2 s while anyone listens.
func (s *Service) tick(topic, typ string, get func(context.Context) any) ws.StreamStarter {
	return func(_ context.Context, t string, emit func(ws.Event)) (func(), error) {
		if t != topic {
			return nil, errors.New("unknown topic")
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			tk := time.NewTicker(2 * time.Second)
			defer tk.Stop()
			for {
				emit(ws.Event{Topic: topic, Type: typ, Data: get(ctx)})
				select {
				case <-ctx.Done():
					return
				case <-tk.C:
				}
			}
		}()
		return cancel, nil
	}
}
