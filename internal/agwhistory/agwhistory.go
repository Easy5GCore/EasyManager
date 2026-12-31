// Package agwhistory keeps the Wi-Fi gateway's history: EasyManager reads each held node's event ring (GET
// /api/v1/twag/events: authentications, attaches, detaches, recoveries, admin actions, HA and config changes) every
// few seconds and keeps the events in a SQLite file of its own, with its own retention (days and size), so the History
// page can answer what happened to a subscriber, an access point or an SSID long after the node's ring (1000 events)
// moved on. The page reads it by filter and as one subscriber's timeline.
package agwhistory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // the driver
)

const schema = `
CREATE TABLE IF NOT EXISTS events (
  node TEXT NOT NULL, ev_id INTEGER NOT NULL, at INTEGER NOT NULL, type TEXT NOT NULL,
  result TEXT NOT NULL DEFAULT '', cause TEXT NOT NULL DEFAULT '', imsi TEXT NOT NULL DEFAULT '', msisdn TEXT NOT NULL DEFAULT '',
  mac TEXT NOT NULL DEFAULT '', ip TEXT NOT NULL DEFAULT '', ssid TEXT NOT NULL DEFAULT '', ap TEXT NOT NULL DEFAULT '',
  apn TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (node, ev_id, at)
);
CREATE INDEX IF NOT EXISTS events_at ON events(at);
CREATE INDEX IF NOT EXISTS events_imsi ON events(imsi, at);
CREATE INDEX IF NOT EXISTS events_mac ON events(mac, at);
CREATE TABLE IF NOT EXISTS state (name TEXT PRIMARY KEY, value TEXT NOT NULL);
`

// AgwEvent is one gateway event (the node's shape, with the node letter).
type AgwEvent struct {
	Node   string    `json:"node" doc:"The node (a or b) that logged it"`
	ID     uint64    `json:"id" doc:"The event's id in the node's ring (restarts with the daemon)"`
	Time   time.Time `json:"time"`
	Type   string    `json:"type" enum:"auth,attach,detach,recovery,admin,ha,config" doc:"auth: an EAP exchange ended; attach and detach: a session; recovery: a session was rebuilt; admin: a release or disconnect; ha: a role change; config: a config apply"`
	Result string    `json:"result,omitempty"`
	Cause  string    `json:"cause,omitempty"`
	IMSI   string    `json:"imsi,omitempty"`
	MSISDN string    `json:"msisdn,omitempty"`
	MAC    string    `json:"mac,omitempty"`
	IP     string    `json:"ip,omitempty"`
	SSID   string    `json:"ssid,omitempty"`
	AP     string    `json:"ap,omitempty"`
	APN    string    `json:"apn,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// Store is the history database.
type Store struct {
	db   *sql.DB
	path string
}

// Open opens (and creates) the history database in dir.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "history.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=auto_vacuum(INCREMENTAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("agw history: %w", err)
	}
	return &Store{db: db, path: path}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Add stores events (an event already stored is skipped); it answers how many were new.
func (s *Store) Add(ctx context.Context, evs []AgwEvent) (int, error) {
	if len(evs) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	st, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO events (node, ev_id, at, type, result, cause, imsi, msisdn, mac, ip, ssid, ap, apn, detail) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer st.Close()
	n := 0
	for _, e := range evs {
		r, err := st.ExecContext(ctx, e.Node, int64(e.ID), e.Time.UnixMilli(), e.Type, e.Result, e.Cause, e.IMSI, e.MSISDN, e.MAC, e.IP, e.SSID, e.AP, e.APN, e.Detail)
		if err != nil {
			return 0, err
		}
		if k, _ := r.RowsAffected(); k > 0 {
			n++
		}
	}
	return n, tx.Commit()
}

// Filter selects events.
type Filter struct {
	// Subscriber matches the IMSI or the MSISDN (exact) or the MAC (exact, any case).
	Subscriber string
	Node       string
	Type       string
	Result     string
	AP, SSID   string
	From, To   time.Time
	Offset     int
	Limit      int
}

func (f Filter) where() (string, []any) {
	var w []string
	var a []any
	if f.Subscriber != "" {
		w = append(w, "(imsi = ? OR msisdn = ? OR lower(mac) = lower(?))")
		a = append(a, f.Subscriber, f.Subscriber, f.Subscriber)
	}
	for _, c := range []struct{ col, v string }{{"node", f.Node}, {"type", f.Type}, {"result", f.Result}, {"ap", f.AP}, {"ssid", f.SSID}} {
		if c.v != "" {
			w = append(w, c.col+" = ?")
			a = append(a, c.v)
		}
	}
	if !f.From.IsZero() {
		w = append(w, "at >= ?")
		a = append(a, f.From.UnixMilli())
	}
	if !f.To.IsZero() {
		w = append(w, "at < ?")
		a = append(a, f.To.UnixMilli())
	}
	if len(w) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(w, " AND "), a
}

// List answers the events that match, newest first, and how many match in all.
func (s *Store) List(ctx context.Context, f Filter) ([]AgwEvent, int, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	w, a := f.where()
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM events`+w, a...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT node, ev_id, at, type, result, cause, imsi, msisdn, mac, ip, ssid, ap, apn, detail FROM events`+w+` ORDER BY at DESC, ev_id DESC LIMIT ? OFFSET ?`, append(a, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []AgwEvent{}
	for rows.Next() {
		var e AgwEvent
		var id, at int64
		if err := rows.Scan(&e.Node, &id, &at, &e.Type, &e.Result, &e.Cause, &e.IMSI, &e.MSISDN, &e.MAC, &e.IP, &e.SSID, &e.AP, &e.APN, &e.Detail); err != nil {
			return nil, 0, err
		}
		e.ID, e.Time = uint64(id), time.UnixMilli(at).UTC()
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// AgwTimeline is one subscriber's story: its events oldest first, and what they add up to.
type AgwTimeline struct {
	Subscriber string     `json:"subscriber"`
	IMSI       string     `json:"imsi,omitempty"`
	MSISDN     string     `json:"msisdn,omitempty"`
	MACs       []string   `json:"macs"`
	APs        []string   `json:"aps"`
	SSIDs      []string   `json:"ssids"`
	Auths      int        `json:"auths"`
	AuthFails  int        `json:"auth_failures"`
	Attaches   int        `json:"attaches"`
	Detaches   int        `json:"detaches"`
	Events     []AgwEvent `json:"events"`
}

// AgwTimeline reads one subscriber's events in a window (at most 2000, the newest kept).
func (s *Store) Timeline(ctx context.Context, sub string, from, to time.Time) (*AgwTimeline, error) {
	evs, _, err := s.List(ctx, Filter{Subscriber: sub, From: from, To: to, Limit: 1000})
	if err != nil {
		return nil, err
	}
	t := &AgwTimeline{Subscriber: sub, MACs: []string{}, APs: []string{}, SSIDs: []string{}, Events: make([]AgwEvent, 0, len(evs))}
	add := func(l *[]string, v string) {
		if v == "" {
			return
		}
		for _, x := range *l {
			if x == v {
				return
			}
		}
		*l = append(*l, v)
	}
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		t.Events = append(t.Events, e)
		if e.IMSI != "" {
			t.IMSI = e.IMSI
		}
		if e.MSISDN != "" {
			t.MSISDN = e.MSISDN
		}
		add(&t.MACs, e.MAC)
		add(&t.APs, e.AP)
		add(&t.SSIDs, e.SSID)
		switch e.Type {
		case "auth":
			t.Auths++
			if e.Result != "" && e.Result != "success" && e.Result != "ok" {
				t.AuthFails++
			}
		case "attach":
			t.Attaches++
		case "detach":
			t.Detaches++
		}
	}
	return t, nil
}

// Counts are the stored events by type.
func (s *Store) Counts(ctx context.Context) (map[string]int, int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT type, count(*) FROM events GROUP BY type`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out, total := map[string]int{}, 0
	for rows.Next() {
		var t string
		var n int
		if err := rows.Scan(&t, &n); err != nil {
			return nil, 0, err
		}
		out[t], total = n, total+n
	}
	return out, total, rows.Err()
}

// AuthStats counts the auth events since a time by result and cause (the alert's failure rate).
func (s *Store) AuthStats(ctx context.Context, since time.Time) (ok, failed int, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT result, count(*) FROM events WHERE type = 'auth' AND at >= ? GROUP BY result`, since.UnixMilli())
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var r string
		var n int
		if err := rows.Scan(&r, &n); err != nil {
			return 0, 0, err
		}
		if r == "success" || r == "ok" {
			ok += n
		} else if r != "challenge" {
			failed += n
		}
	}
	return ok, failed, rows.Err()
}

// Bytes is the database's size on disk (with its WAL).
func (s *Store) Bytes() int64 {
	var n int64
	for _, p := range []string{s.path, s.path + "-wal"} {
		if st, err := os.Stat(p); err == nil {
			n += st.Size()
		}
	}
	return n
}

// Oldest is the time of the oldest event (zero: none).
func (s *Store) Oldest(ctx context.Context) time.Time {
	var v sql.NullInt64
	_ = s.db.QueryRowContext(ctx, `SELECT min(at) FROM events`).Scan(&v)
	if !v.Valid {
		return time.Time{}
	}
	return time.UnixMilli(v.Int64).UTC()
}

// Prune drops the events older than keep, then the oldest until the file is under maxBytes.
func (s *Store) Prune(ctx context.Context, now time.Time, keep time.Duration, maxBytes int64) (int64, error) {
	var dropped int64
	if keep > 0 {
		r, err := s.db.ExecContext(ctx, `DELETE FROM events WHERE at < ?`, now.Add(-keep).UnixMilli())
		if err != nil {
			return 0, err
		}
		dropped, _ = r.RowsAffected()
	}
	for i := 0; maxBytes > 0 && s.Bytes() > maxBytes && i < 20; i++ {
		r, err := s.db.ExecContext(ctx, `DELETE FROM events WHERE rowid IN (SELECT rowid FROM events ORDER BY at LIMIT 5000)`)
		if err != nil {
			return dropped, err
		}
		n, _ := r.RowsAffected()
		dropped += n
		_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
		_, _ = s.db.ExecContext(ctx, `PRAGMA incremental_vacuum`)
		if n == 0 {
			break
		}
	}
	return dropped, nil
}

func (s *Store) state(ctx context.Context, name string) string {
	var v string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM state WHERE name = ?`, name).Scan(&v)
	return v
}

func (s *Store) setState(ctx context.Context, name, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO state (name, value) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value`, name, value)
	return err
}

// ---- the service

// Caller reads the gateway nodes (the fleet Service; a fake in tests).
type Caller interface {
	AgwCall(ctx context.Context, letter, method, path string, in, out any) error
	AgwOwnedNodes() []string
}

// AgwRetention is how long and how much the history keeps.
type AgwRetention struct {
	Days   int `json:"days" minimum:"1" maximum:"3650" doc:"Events older than this are dropped"`
	SizeMB int `json:"size_mb" minimum:"16" maximum:"65536" doc:"The history file's limit; the oldest events go first"`
}

// AgwHistoryStatus is the History page's header.
type AgwHistoryStatus struct {
	Retention AgwRetention   `json:"retention"`
	Events    int            `json:"events"`
	ByType    map[string]int `json:"by_type"`
	Bytes     int64          `json:"bytes"`
	Oldest    *time.Time     `json:"oldest,omitempty"`
	LastRead  *time.Time     `json:"last_read,omitempty"`
	LastError string         `json:"last_error,omitempty"`
}

// Options configure the service.
type Options struct {
	Dir     string
	Caller  Caller
	Log     *slog.Logger
	Period  time.Duration // how often the nodes are read (default 5 s)
	Publish func(topic, typ string, data any)
	Now     func() time.Time
}

// Service reads the nodes into the store.
type Service struct {
	o     Options
	st    *Store
	mu    sync.Mutex
	ret   AgwRetention
	last  time.Time
	err   string
	prune time.Time
}

// TopicHistory is the topic new events are published on.
const TopicHistory = "agw-history:events"

// New opens the store.
func New(o Options) (*Service, error) {
	st, err := Open(o.Dir)
	if err != nil {
		return nil, err
	}
	if o.Period <= 0 {
		o.Period = 5 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Service{o: o, st: st, ret: AgwRetention{Days: 90, SizeMB: 512}}
	var r AgwRetention
	if v := st.state(context.Background(), "retention"); v != "" {
		if _, err := fmt.Sscanf(v, "%d/%d", &r.Days, &r.SizeMB); err == nil && r.Days > 0 && r.SizeMB > 0 {
			s.ret = r
		}
	}
	return s, nil
}

// Store is the database (the alerts read the auth failure rate from it).
func (s *Service) Store() *Store { return s.st }

// Close closes the store.
func (s *Service) Close() error { return s.st.Close() }

// Run reads the nodes until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(s.o.Period)
	defer t.Stop()
	for {
		s.Once(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// nodeEvents is the node's answer.
type nodeEvents struct {
	Count  int        `json:"count"`
	Events []AgwEvent `json:"events"`
}

// Once reads every held node's ring once and stores what is new.
func (s *Service) Once(ctx context.Context) {
	if s.o.Caller == nil {
		return
	}
	var errs []string
	added := 0
	for _, n := range s.o.Caller.AgwOwnedNodes() {
		var r nodeEvents
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.o.Caller.AgwCall(cctx, n, http.MethodGet, "/api/v1/twag/events?limit=1000", nil, &r)
		cancel()
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				errs = append(errs, "node "+strings.ToUpper(n)+": "+err.Error())
			}
			continue
		}
		for i := range r.Events {
			r.Events[i].Node = n
		}
		k, err := s.st.Add(ctx, r.Events)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		added += k
	}
	now := s.o.Now()
	s.mu.Lock()
	s.last, s.err = now, strings.Join(errs, "; ")
	ret, doPrune := s.ret, now.Sub(s.prune) > 10*time.Minute
	if doPrune {
		s.prune = now
	}
	s.mu.Unlock()
	if added > 0 && s.o.Publish != nil {
		s.o.Publish(TopicHistory, "events", map[string]any{"added": added, "at": now.UTC()})
	}
	if doPrune {
		if _, err := s.st.Prune(ctx, now, time.Duration(ret.Days)*24*time.Hour, int64(ret.SizeMB)<<20); err != nil {
			s.o.Log.Warn("agw history: prune", "err", err)
		}
	}
}

// AgwHistoryStatus reads the header.
func (s *Service) Status(ctx context.Context) (*AgwHistoryStatus, error) {
	by, total, err := s.st.Counts(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	st := &AgwHistoryStatus{Retention: s.ret, Events: total, ByType: by, Bytes: s.st.Bytes(), LastError: s.err}
	if !s.last.IsZero() {
		t := s.last.UTC()
		st.LastRead = &t
	}
	s.mu.Unlock()
	if o := s.st.Oldest(ctx); !o.IsZero() {
		st.Oldest = &o
	}
	return st, nil
}

// SetRetention changes the retention (and prunes at the next read).
func (s *Service) SetRetention(ctx context.Context, r AgwRetention) (*AgwHistoryStatus, error) {
	if r.Days < 1 || r.Days > 3650 || r.SizeMB < 16 || r.SizeMB > 65536 {
		return nil, errors.New("days is 1 to 3650 and size_mb 16 to 65536")
	}
	if err := s.st.setState(ctx, "retention", fmt.Sprintf("%d/%d", r.Days, r.SizeMB)); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.ret, s.prune = r, time.Time{}
	s.mu.Unlock()
	return s.Status(ctx)
}
