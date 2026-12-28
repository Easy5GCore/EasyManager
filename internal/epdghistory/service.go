package epdghistory

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Caller reaches the ePDG nodes' management API (fleet.Service).
type Caller interface {
	EpdgCall(ctx context.Context, letter, method, path string, in, out any) error
	EpdgOwnedNodes() []string
}

// Product reaches the packet core's and EasyIMS's API through EasyManager's owner tokens (fleet.Service). Either may be
// nil: the history then shows no numbers and no call details.
type Product interface {
	CoreCall(ctx context.Context, method, path string, in, out any) error
	ImsCall(ctx context.Context, method, path string, in, out any) error
}

// SettingsStore keeps named JSON settings (EasyManager's app_settings).
type SettingsStore interface {
	Get(ctx context.Context, name string, v any) (bool, error)
	Put(ctx context.Context, name string, v any) error
}

// Options are what the service needs.
type Options struct {
	Dir      string
	Caller   Caller
	Product  Product
	Settings SettingsStore
	// Publish sends a websocket event (topic, type, data); nil: none.
	Publish func(topic, typ string, data any)
	Log     *slog.Logger
	Now     func() time.Time
}

// Intervals (variables so tests run fast).
var (
	PullEvery     = time.Second
	DeadAfter     = 30 * time.Second
	CorrelateEach = 10 * time.Second
	PruneEach     = time.Minute
	// MatchWithin is how long a call without an IMS record keeps being looked up (the IMS collects its records in rounds).
	MatchWithin = 10 * time.Minute
	pullLimit   = 2000
	pullPages   = 10
	subsTTL     = 5 * time.Minute
)

// Settings name and topic.
const (
	SettingName = "epdg.history.settings"
	Topic       = "epdg-history:rows"
)

// HistoryRetention is how long and how much the history keeps.
type HistoryRetention struct {
	MaxMB int `json:"max_mb" minimum:"10" maximum:"20000" doc:"Largest size of the history file, in MB; the oldest rows go first"`
	Days  int `json:"days" minimum:"1" maximum:"3650" doc:"Rows older than this many days are dropped"`
}

// DefaultRetention is 200 MB and 30 days.
func DefaultRetention() HistoryRetention { return HistoryRetention{MaxMB: 200, Days: 30} }

// Validate checks the limits.
func (r HistoryRetention) Validate() error {
	if r.MaxMB < 10 || r.MaxMB > 20000 {
		return errors.New("the size limit is 10 to 20000 MB")
	}
	if r.Days < 1 || r.Days > 3650 {
		return errors.New("the retention is 1 to 3650 days")
	}
	return nil
}

// Service pulls, stores and serves the history.
type Service struct {
	o     Options
	store *Store
	log   *slog.Logger

	mu    sync.Mutex
	feeds map[string]*feed
	ret   HistoryRetention

	subsMu     sync.Mutex
	subsAt     time.Time
	subsTried  time.Time
	byIMSI     map[string]string
	byMSISDN   map[string][]string
	subsLoaded bool
}

// feed is one node's one feed.
type feed struct {
	node, kind string
	boot       string
	next       uint64
	loaded     bool
	state      string // ok, standby, down, unreachable, unsupported
	err        string
	lastOK     time.Time
	failSince  time.Time
	closed     bool // the node's open rows were closed as a node failure
	events     int64
	retryAfter time.Time
}

// New opens the store and returns the service (Run starts the pulling).
func New(o Options) (*Service, error) {
	st, err := Open(o.Dir)
	if err != nil {
		return nil, err
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Service{o: o, store: st, log: o.Log, feeds: map[string]*feed{}, ret: DefaultRetention()}
	if o.Settings != nil {
		var r HistoryRetention
		if ok, err := o.Settings.Get(context.Background(), SettingName, &r); err == nil && ok && r.Validate() == nil {
			s.ret = r
		}
	}
	return s, nil
}

// Close stops nothing (cancel Run's context first) and closes the store.
func (s *Service) Close() error { return s.store.Close() }

// Store is the database (tests).
func (s *Service) Store() *Store { return s.store }

// HistoryRetention is the current limits.
func (s *Service) Retention() HistoryRetention {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ret
}

// SetRetention saves the limits and prunes at once.
func (s *Service) SetRetention(ctx context.Context, r HistoryRetention) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if s.o.Settings != nil {
		if err := s.o.Settings.Put(ctx, SettingName, r); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.ret = r
	s.mu.Unlock()
	return s.prune(ctx)
}

func (s *Service) prune(ctx context.Context) error {
	r := s.Retention()
	_, err := s.store.Prune(ctx, s.o.Now(), time.Duration(r.Days)*24*time.Hour, int64(r.MaxMB)<<20)
	return err
}

// Run pulls both feeds of both nodes until ctx ends.
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, n := range []string{"a", "b"} {
		for _, k := range []string{"tunnel", "bucket"} {
			f := &feed{node: n, kind: k, state: "unknown"}
			s.mu.Lock()
			s.feeds[n+":"+k] = f
			s.mu.Unlock()
			wg.Add(1)
			go func() { defer wg.Done(); s.runFeed(ctx, f) }()
		}
	}
	wg.Add(2)
	go func() { defer wg.Done(); every(ctx, CorrelateEach, s.correlate) }()
	go func() {
		defer wg.Done()
		every(ctx, PruneEach, func(ctx context.Context) {
			if err := s.prune(ctx); err != nil {
				s.log.Warn("epdg history: pruning", "err", err)
			}
		})
	}()
	wg.Wait()
}

func every(ctx context.Context, d time.Duration, f func(context.Context)) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		f(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (f *feed) path() string {
	if f.kind == "tunnel" {
		return "/api/v1/epdg/events"
	}
	return "/api/v1/buckets/events"
}

func (f *feed) key() string { return "cur:" + f.node + ":" + f.kind }

func (s *Service) runFeed(ctx context.Context, f *feed) {
	every(ctx, PullEvery, func(ctx context.Context) {
		if !s.owned(f.node) {
			s.setState(f, "unowned", "", false)
			return
		}
		if s.o.Now().Before(f.retryAfter) {
			return
		}
		s.pullFeed(ctx, f)
	})
}

func (s *Service) owned(node string) bool {
	for _, n := range s.o.Caller.EpdgOwnedNodes() {
		if n == node {
			return true
		}
	}
	return false
}

func (s *Service) setState(f *feed, state, msg string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f.state, f.err = state, msg
	if ok {
		f.lastOK, f.failSince, f.closed = s.o.Now(), time.Time{}, false
	}
}

// pullFeed reads what is new on one feed, until it has caught up.
func (s *Service) pullFeed(ctx context.Context, f *feed) {
	if !f.loaded {
		if v := s.store.State(ctx, f.key()); v != "" {
			if b, n, ok := strings.Cut(v, "|"); ok {
				f.boot = b
				f.next, _ = strconv.ParseUint(n, 10, 64)
			}
		}
		f.loaded = true
	}
	for p := 0; p < pullPages && ctx.Err() == nil; p++ {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		var pg Page
		q := url.Values{"after": {strconv.FormatUint(f.next, 10)}, "limit": {strconv.Itoa(pullLimit)}}
		err := s.o.Caller.EpdgCall(cctx, f.node, http.MethodGet, f.path()+"?"+q.Encode(), nil, &pg)
		cancel()
		if err != nil {
			s.feedError(ctx, f, err)
			return
		}
		s.setState(f, "ok", "", true)
		if pg.BootID != "" && f.boot != "" && pg.BootID != f.boot {
			// the daemon (or controller) restarted: its seq starts again; what was open on it ended without a down
			if f.kind == "tunnel" {
				if t, err := s.store.CloseNode(ctx, f.node, s.lastSeen(f), CauseRestart); err == nil {
					s.publish(ctx, t, nil)
				}
			}
			f.boot, f.next = pg.BootID, 0
			_ = s.store.SetState(ctx, f.key(), f.boot+"|0")
			continue
		}
		if f.boot == "" {
			f.boot = pg.BootID
		}
		if pg.Lost > 0 {
			if id, err := s.store.AddGap(ctx, f.node, f.kind, pg.Lost, s.o.Now()); err == nil {
				s.publish(ctx, Touched{Moves: []int64{id}}, nil)
			}
		}
		next := pg.Next
		if next < f.next {
			next = f.next
		}
		cursor := f.boot + "|" + strconv.FormatUint(next, 10)
		if err := s.apply(ctx, f, pg, cursor); err != nil {
			s.setState(f, "error", err.Error(), false)
			return
		}
		f.next = next
		f.events += int64(len(pg.Events))
		if len(pg.Events) < pullLimit {
			return
		}
	}
}

// lastSeen is when the feed last answered (the end of what a restart cut off).
func (s *Service) lastSeen(f *feed) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.lastOK.IsZero() {
		return s.o.Now()
	}
	return f.lastOK
}

func (s *Service) apply(ctx context.Context, f *feed, pg Page, cursor string) error {
	if f.kind == "tunnel" {
		evs := make([]Event, 0, len(pg.Events))
		for _, r := range pg.Events {
			var e Event
			if json.Unmarshal(r, &e) == nil {
				evs = append(evs, e)
			}
		}
		t, err := s.store.ApplyTunnel(ctx, f.node, evs, f.key(), cursor)
		if err != nil {
			return err
		}
		s.publish(ctx, t, nil)
		return nil
	}
	t, evs, err := s.store.ApplyBuckets(ctx, f.node, pg.Events, f.key(), cursor)
	if err != nil {
		return err
	}
	// a failover adoption: the dead node's tunnels on that address ended without a down
	for _, m := range evs {
		if str(m["type"]) == "bucket_adopt" && str(m["reason"]) == "failover" {
			from, addr := str(m["from"]), firstStr(m, "address", "bucket")
			at := s.o.Now()
			if ts, err := time.Parse(time.RFC3339Nano, str(m["at"])); err == nil {
				at = ts
			}
			if (from == "a" || from == "b") && addr != "" {
				if ct, err := s.store.CloseAddress(ctx, from, addr, at, CauseNodeFailure); err == nil {
					t.merge(ct)
				}
			}
		}
	}
	s.publish(ctx, t, nil)
	return nil
}

func (s *Service) feedError(ctx context.Context, f *feed, err error) {
	status, code := errStatus(err)
	switch {
	case status == http.StatusServiceUnavailable && code != "buckets.down":
		// no daemon on this node (a control standby in active-standby mode): normal
		s.setState(f, "standby", "", true)
	case status == http.StatusServiceUnavailable:
		s.setState(f, "down", "The node's controller does not answer.", false)
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented:
		s.setState(f, "unsupported", "This node's kit has no event feed: upgrade it.", false)
		f.retryAfter = s.o.Now().Add(time.Minute)
	default:
		s.mu.Lock()
		if f.failSince.IsZero() {
			f.failSince = s.o.Now()
		}
		since, closed := f.failSince, f.closed
		f.state, f.err = "unreachable", err.Error()
		s.mu.Unlock()
		if f.kind == "tunnel" && !closed && s.o.Now().Sub(since) >= DeadAfter {
			// a node that does not answer for this long is down: its tunnels and calls ended without a down event
			if t, cerr := s.store.CloseNode(ctx, f.node, since, CauseNodeFailure); cerr == nil {
				s.mu.Lock()
				f.closed = true
				s.mu.Unlock()
				s.publish(ctx, t, nil)
			}
		}
	}
}

// publish pushes the rows a batch touched to the websocket topic.
func (s *Service) publish(ctx context.Context, t Touched, _ any) {
	if s.o.Publish == nil || t.empty() {
		return
	}
	if len(t.Sessions) > 200 {
		t.Sessions = t.Sessions[:200]
	}
	if len(t.Calls) > 200 {
		t.Calls = t.Calls[:200]
	}
	if len(t.Moves) > 200 {
		t.Moves = t.Moves[:200]
	}
	s.o.Publish(Topic, "rows", map[string]any{
		"sessions": s.withNumbers(s.store.sessionsByID(ctx, t.Sessions)),
		"calls":    s.withNumbersC(s.store.callsByID(ctx, t.Calls)),
		"moves":    s.store.movesByID(ctx, t.Moves),
	})
}

// ---- numbers (MSISDN of an IMSI, from the core's subscribers)

type subscriber struct {
	IMSI   string   `json:"imsi"`
	MSISDN []string `json:"msisdn"`
}

// loadSubscribers refreshes the IMSI and MSISDN maps (at most every subsTTL; a failed read keeps the old maps and is not
// retried for a minute).
func (s *Service) loadSubscribers(ctx context.Context, force bool) {
	if s.o.Product == nil {
		return
	}
	s.subsMu.Lock()
	defer s.subsMu.Unlock()
	now := s.o.Now()
	if s.subsLoaded && now.Sub(s.subsAt) < subsTTL && !force {
		return
	}
	if now.Sub(s.subsTried) < time.Minute && s.subsLoaded {
		return
	}
	s.subsTried = now
	byIMSI, byMSISDN := map[string]string{}, map[string][]string{}
	for off := 0; off < 100000; off += 1000 {
		var out struct {
			Items []subscriber `json:"items"`
			Total int          `json:"total"`
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := s.o.Product.CoreCall(cctx, http.MethodGet, "/api/v1/subscribers?limit=1000&offset="+strconv.Itoa(off), nil, &out)
		cancel()
		if err != nil {
			return
		}
		for _, it := range out.Items {
			if len(it.MSISDN) > 0 {
				m := strings.TrimPrefix(it.MSISDN[0], "+")
				byIMSI[it.IMSI] = m
				for _, x := range it.MSISDN {
					x = strings.TrimPrefix(x, "+")
					byMSISDN[x] = append(byMSISDN[x], it.IMSI)
				}
			}
		}
		if len(out.Items) < 1000 || off+len(out.Items) >= out.Total {
			break
		}
	}
	s.byIMSI, s.byMSISDN, s.subsAt, s.subsLoaded = byIMSI, byMSISDN, now, true
}

// MSISDN is the number of an IMSI ("" unknown).
func (s *Service) MSISDN(imsi string) string {
	s.subsMu.Lock()
	defer s.subsMu.Unlock()
	return s.byIMSI[imsi]
}

func (s *Service) withNumbers(in []HistorySession) []HistorySession {
	for i := range in {
		in[i].MSISDN = s.MSISDN(in[i].IMSI)
	}
	return in
}

func (s *Service) withNumbersC(in []HistoryCall) []HistoryCall {
	for i := range in {
		in[i].MSISDN = s.MSISDN(in[i].IMSI)
	}
	return in
}

// ResolveNumber turns an MSISDN (a prefix or part of one) into the IMSIs that have it.
func (s *Service) ResolveNumber(ctx context.Context, number string) (imsis []string, known bool) {
	number = strings.TrimPrefix(strings.TrimSpace(number), "+")
	if number == "" {
		return nil, true
	}
	s.loadSubscribers(ctx, false)
	s.subsMu.Lock()
	defer s.subsMu.Unlock()
	seen := map[string]bool{}
	for m, list := range s.byMSISDN {
		if strings.Contains(m, number) {
			for _, i := range list {
				if !seen[i] {
					seen[i] = true
					imsis = append(imsis, i)
				}
			}
		}
	}
	sort.Strings(imsis)
	return imsis, s.subsLoaded
}

// ---- queries the API serves

// List answers a filter with numbers resolved.
func (s *Service) prep(ctx context.Context, f Filter, number string) Filter {
	if number != "" {
		ims, _ := s.ResolveNumber(ctx, number)
		f.IMSIs = ims
		f.NoMatch = len(ims) == 0
	}
	return f
}

// Sessions lists sessions; number filters by MSISDN.
func (s *Service) Sessions(ctx context.Context, f Filter, number string) ([]HistorySession, int64, error) {
	rows, n, err := s.store.Sessions(ctx, s.prep(ctx, f, number))
	return s.withNumbers(rows), n, err
}

// Calls lists calls; number filters by MSISDN.
func (s *Service) Calls(ctx context.Context, f Filter, number string) ([]HistoryCall, int64, error) {
	rows, n, err := s.store.Calls(ctx, s.prep(ctx, f, number))
	return s.withNumbersC(rows), n, err
}

// Moves lists bucket events.
func (s *Service) Moves(ctx context.Context, f Filter) ([]HistoryMove, int64, error) {
	return s.store.Moves(ctx, f)
}

// SubscriberTimeline is everything one subscriber did on the pair in a period: which node and address held the phone when.
type SubscriberTimeline struct {
	IMSI     string           `json:"imsi"`
	MSISDN   string           `json:"msisdn,omitempty" required:"false"`
	From     time.Time        `json:"from"`
	To       time.Time        `json:"to"`
	Sessions []HistorySession `json:"sessions"`
	Calls    []HistoryCall    `json:"calls"`
}

// SubscriberTimeline reads one subscriber (by IMSI, or by an MSISDN that names one subscriber).
func (s *Service) Timeline(ctx context.Context, imsi, number string, from, to time.Time) (*SubscriberTimeline, error) {
	if imsi == "" && number != "" {
		ims, _ := s.ResolveNumber(ctx, number)
		if len(ims) == 0 {
			return nil, errors.New("no subscriber has that number")
		}
		if len(ims) > 1 {
			return nil, errors.New("more than one subscriber has a number like that: use the IMSI")
		}
		imsi = ims[0]
	}
	if imsi == "" {
		return nil, errors.New("give an IMSI or an MSISDN")
	}
	f := Filter{IMSIs: []string{imsi}, From: from, To: to, Limit: 1000}
	ss, _, err := s.store.Sessions(ctx, f)
	if err != nil {
		return nil, err
	}
	cs, _, err := s.store.Calls(ctx, f)
	if err != nil {
		return nil, err
	}
	// oldest first: a timeline reads forward
	sort.SliceStable(ss, func(i, j int) bool { return ss[i].UpAt.Before(ss[j].UpAt) })
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].StartAt.Before(cs[j].StartAt) })
	return &SubscriberTimeline{IMSI: imsi, MSISDN: s.MSISDN(imsi), From: from, To: to, Sessions: s.withNumbers(ss), Calls: s.withNumbersC(cs)}, nil
}

// HistoryFeedStatus is one feed's state.
type HistoryFeedStatus struct {
	Node   string     `json:"node"`
	Feed   string     `json:"feed" enum:"tunnel,bucket"`
	State  string     `json:"state" enum:"unknown,ok,standby,down,unreachable,unsupported,unowned,error" doc:"standby: the node has no daemon (a control standby in active-standby mode), which is normal"`
	Error  string     `json:"error,omitempty" required:"false"`
	LastOK *time.Time `json:"last_ok,omitempty" required:"false"`
	Next   uint64     `json:"next"`
	BootID string     `json:"boot_id,omitempty" required:"false"`
	Events int64      `json:"events" doc:"Events read since EasyManager started"`
}

// HistoryStatus is the history's own state.
type HistoryStatus struct {
	HistoryRetention HistoryRetention    `json:"retention"`
	Counts           Counts              `json:"counts"`
	Bytes            int64               `json:"bytes"`
	Oldest           *time.Time          `json:"oldest,omitempty" required:"false"`
	Feeds            []HistoryFeedStatus `json:"feeds"`
}

// Status reports the retention, the size and every feed.
func (s *Service) Status(ctx context.Context) (*HistoryStatus, error) {
	c, err := s.store.Counts(ctx)
	if err != nil {
		return nil, err
	}
	st := &HistoryStatus{HistoryRetention: s.Retention(), Counts: c, Bytes: s.store.Bytes(), Feeds: []HistoryFeedStatus{}}
	if o := s.store.Oldest(ctx); !o.IsZero() {
		st.Oldest = &o
	}
	s.mu.Lock()
	for _, n := range []string{"a", "b"} {
		for _, k := range []string{"tunnel", "bucket"} {
			if f := s.feeds[n+":"+k]; f != nil {
				fs := HistoryFeedStatus{Node: n, Feed: k, State: f.state, Error: f.err, Next: f.next, BootID: f.boot, Events: f.events}
				if !f.lastOK.IsZero() {
					t := f.lastOK
					fs.LastOK = &t
				}
				st.Feeds = append(st.Feeds, fs)
			}
		}
	}
	s.mu.Unlock()
	return st, nil
}

// ---- export

// Kinds of history.
const (
	KindSessions = "sessions"
	KindCalls    = "calls"
	KindMoves    = "moves"
)

func tstr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func i64str(p *int64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatInt(*p, 10)
}

// Export writes the rows matching the filter as CSV (at most limit, newest first) and returns the count.
func (s *Service) Export(ctx context.Context, kind string, f Filter, number string, limit int, w io.Writer) (int, error) {
	f.Offset, f.Limit = 0, 1000
	cw := csv.NewWriter(w)
	defer cw.Flush()
	n := 0
	switch kind {
	case KindSessions:
		_ = cw.Write([]string{"up_at", "down_at", "duration_s", "node", "address", "imsi", "msisdn", "inner_ip", "apn", "cause", "inferred"})
		for ; n < limit; f.Offset += 1000 {
			rows, _, err := s.Sessions(ctx, f, number)
			if err != nil {
				return n, err
			}
			for _, r := range rows {
				_ = cw.Write([]string{r.UpAt.UTC().Format(time.RFC3339), tstr(r.DownAt), i64str(r.DurationS), r.Node, r.Address, r.IMSI, r.MSISDN, r.InnerIP, r.APN, r.Cause, strconv.FormatBool(r.Inferred)})
				if n++; n >= limit {
					break
				}
			}
			if len(rows) < 1000 {
				break
			}
		}
	case KindCalls:
		_ = cw.Write([]string{"start_at", "end_at", "duration_s", "kind", "node", "address", "imsi", "msisdn", "from", "to", "result", "ims_call_id", "correlated", "cause", "inferred"})
		for ; n < limit; f.Offset += 1000 {
			rows, _, err := s.Calls(ctx, f, number)
			if err != nil {
				return n, err
			}
			for _, r := range rows {
				_ = cw.Write([]string{r.StartAt.UTC().Format(time.RFC3339), tstr(r.EndAt), i64str(r.DurationS), r.Kind, r.Node, r.Address, r.IMSI, r.MSISDN, r.From, r.To, r.Result, r.IMSCallID, r.Correlated, r.Cause, strconv.FormatBool(r.Inferred)})
				if n++; n >= limit {
					break
				}
			}
			if len(rows) < 1000 {
				break
			}
		}
	case KindMoves:
		_ = cw.Write([]string{"at", "node", "type", "address", "from", "to", "reason", "released", "skipped_calls", "duration_ms"})
		for ; n < limit; f.Offset += 1000 {
			rows, _, err := s.Moves(ctx, f)
			if err != nil {
				return n, err
			}
			for _, r := range rows {
				_ = cw.Write([]string{r.At.UTC().Format(time.RFC3339), r.Node, r.Type, r.Address, r.From, r.To, r.Reason, strconv.Itoa(r.Released), strconv.Itoa(r.SkippedCalls), strconv.Itoa(r.DurationMS)})
				if n++; n >= limit {
					break
				}
			}
			if len(rows) < 1000 {
				break
			}
		}
	default:
		return 0, fmt.Errorf("unknown history %q", kind)
	}
	return n, cw.Error()
}
