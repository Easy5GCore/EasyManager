package epdghistory

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// HistorySession is one tunnel: from the tunnel_up to the tunnel_down of the daemon's feed.
type HistorySession struct {
	ID        int64      `json:"id"`
	Node      string     `json:"node" doc:"The node that held the tunnel (a or b)"`
	IMSI      string     `json:"imsi"`
	MSISDN    string     `json:"msisdn,omitempty" required:"false" doc:"The subscriber's number, from the core's subscribers"`
	Address   string     `json:"address" doc:"The SWu address the phone connected to"`
	InnerIP   string     `json:"inner_ip"`
	APN       string     `json:"apn"`
	UpAt      time.Time  `json:"up_at"`
	DownAt    *time.Time `json:"down_at,omitempty" required:"false" doc:"Absent while the tunnel is up"`
	Cause     string     `json:"cause" doc:"Why it went down: ue, dpd, epdg, release, move, failover, restart, or node failure (inferred)"`
	DurationS *int64     `json:"duration_s,omitempty" required:"false"`
	Inferred  bool       `json:"inferred" doc:"The end was not seen: the node failed or restarted and EasyManager closed the row"`
}

// HistoryCall is one call on a tunnel, matched with EasyIMS's call record: a voice or video bearer (QCI 1 or 2), or
// voice media on the default bearer (EBI 0: the IMS asked for no QoS on Wi-Fi, so the call got no bearer of its own).
type HistoryCall struct {
	ID         int64      `json:"id"`
	Node       string     `json:"node"`
	IMSI       string     `json:"imsi"`
	MSISDN     string     `json:"msisdn,omitempty" required:"false"`
	Address    string     `json:"address"`
	EBI        int        `json:"ebi"`
	QCI        int        `json:"qci" doc:"1 voice, 2 video"`
	Kind       string     `json:"kind" enum:"voice,video"`
	Detected   string     `json:"detected" enum:"bearer,media" doc:"bearer: a QCI 1 or 2 bearer; media: voice media on the default bearer, found by its ESP rate (no dedicated bearer)"`
	StartAt    time.Time  `json:"start_at"`
	EndAt      *time.Time `json:"end_at,omitempty" required:"false"`
	DurationS  *int64     `json:"duration_s,omitempty" required:"false"`
	Cause      string     `json:"cause"`
	Inferred   bool       `json:"inferred"`
	From       string     `json:"from" doc:"The calling number, from the IMS call record"`
	To         string     `json:"to" doc:"The called number"`
	Result     string     `json:"result" doc:"The IMS call record's result: answered, busy, no_answer..."`
	IMSCallID  string     `json:"ims_call_id" doc:"The SIP HistoryCall-ID of the matching IMS call record"`
	Correlated string     `json:"correlated" enum:"pending,matched,none" doc:"pending: not looked up yet; matched: an IMS call record fits; none: no record fits"`
}

// HistoryMove is one bucket event (adopt, release, move, conflict, pinned, weight change) or a gap marker.
type HistoryMove struct {
	ID           int64     `json:"id"`
	At           time.Time `json:"at"`
	Node         string    `json:"node" doc:"The node whose controller reported it"`
	Type         string    `json:"type" doc:"bucket_adopt, bucket_release, bucket_move, conflict, pinned, weight_change, or gap (events lost)"`
	Address      string    `json:"address"`
	From         string    `json:"from"`
	To           string    `json:"to"`
	Reason       string    `json:"reason"`
	Released     int       `json:"released" doc:"Tunnels released by the move"`
	SkippedCalls int       `json:"skipped_calls"`
	DurationMS   int       `json:"duration_ms"`
	Detail       string    `json:"detail,omitempty" required:"false" doc:"The event's other fields, as JSON"`
}

// Filter selects rows. IMSIs are the subscribers of an MSISDN filter (resolved by the caller); a filter that names an
// MSISDN nobody has sets NoMatch.
type Filter struct {
	IMSI    string
	IMSIs   []string
	NoMatch bool
	Node    string
	Address string
	From    time.Time
	To      time.Time
	Open    bool   // only rows that are not ended
	Result  string // calls
	Type    string // moves
	Reason  string // moves
	Offset  int
	Limit   int
}

type cond struct {
	sql  []string
	args []any
}

func (c *cond) add(s string, a ...any) { c.sql = append(c.sql, s); c.args = append(c.args, a...) }
func (c *cond) where() string {
	if len(c.sql) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(c.sql, " AND ")
}

func (f Filter) subject(c *cond) {
	if f.NoMatch {
		c.add("1 = 0")
	}
	if v := strings.TrimSpace(f.IMSI); v != "" {
		c.add(`imsi LIKE ? ESCAPE '\'`, like(v))
	}
	if len(f.IMSIs) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(f.IMSIs)), ",")
		c.add("imsi IN ("+ph+")", anys(f.IMSIs)...)
	}
	if f.Node != "" {
		c.add("node = ?", f.Node)
	}
	if v := strings.TrimSpace(f.Address); v != "" {
		c.add(`address LIKE ? ESCAPE '\'`, like(v))
	}
}

func anys(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// span adds the time filter: rows whose [start, end] overlaps [From, To).
func (f Filter) span(c *cond, start, end string) {
	if !f.To.IsZero() {
		c.add(start+" < ?", ms(f.To))
	}
	if !f.From.IsZero() {
		c.add("("+end+" IS NULL OR "+end+" >= ?)", ms(f.From))
	}
	if f.Open {
		c.add(end + " IS NULL")
	}
}

func page(f Filter) (int, int) {
	l := f.Limit
	if l <= 0 || l > 1000 {
		l = 100
	}
	o := f.Offset
	if o < 0 {
		o = 0
	}
	return o, l
}

const sessionCols = `id, node, imsi, address, inner_ip, apn, up_ms, down_ms, cause, duration_s, inferred`

func scanSession(r interface{ Scan(...any) error }) (HistorySession, error) {
	var s HistorySession
	var up int64
	var down, dur sql.NullInt64
	var inf int
	if err := r.Scan(&s.ID, &s.Node, &s.IMSI, &s.Address, &s.InnerIP, &s.APN, &up, &down, &s.Cause, &dur, &inf); err != nil {
		return s, err
	}
	s.UpAt, s.DownAt, s.DurationS, s.Inferred = tm(up), tmp(down), i64p(dur), inf != 0
	return s, nil
}

// Sessions lists sessions, newest first, and the total matching.
func (s *Store) Sessions(ctx context.Context, f Filter) ([]HistorySession, int64, error) {
	var c cond
	f.subject(&c)
	f.span(&c, "up_ms", "down_ms")
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`+c.where(), c.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	o, l := page(f)
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions`+c.where()+` ORDER BY up_ms DESC, id DESC LIMIT ? OFFSET ?`, append(c.args, l, o)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []HistorySession{}
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, x)
	}
	return out, total, rows.Err()
}

const callCols = `id, node, imsi, address, ebi, qci, start_ms, end_ms, duration_s, cause, inferred, from_num, to_num, result, ims_call_id, corr`

func scanCall(r interface{ Scan(...any) error }) (HistoryCall, error) {
	var x HistoryCall
	var st int64
	var end, dur sql.NullInt64
	var inf, corr int
	if err := r.Scan(&x.ID, &x.Node, &x.IMSI, &x.Address, &x.EBI, &x.QCI, &st, &end, &dur, &x.Cause, &inf, &x.From, &x.To, &x.Result, &x.IMSCallID, &corr); err != nil {
		return x, err
	}
	x.StartAt, x.EndAt, x.DurationS, x.Inferred = tm(st), tmp(end), i64p(dur), inf != 0
	x.Kind, x.Detected = "voice", "bearer"
	if x.QCI == 2 {
		x.Kind = "video"
	}
	if x.EBI == 0 {
		x.Detected = "media"
	}
	x.Correlated = [...]string{"pending", "matched", "none"}[min(max(corr, 0), 2)]
	return x, nil
}

// Calls lists calls, newest first, and the total matching.
func (s *Store) Calls(ctx context.Context, f Filter) ([]HistoryCall, int64, error) {
	var c cond
	f.subject(&c)
	f.span(&c, "start_ms", "end_ms")
	if f.Result != "" {
		c.add("result = ?", f.Result)
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM calls`+c.where(), c.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	o, l := page(f)
	rows, err := s.db.QueryContext(ctx, `SELECT `+callCols+` FROM calls`+c.where()+` ORDER BY start_ms DESC, id DESC LIMIT ? OFFSET ?`, append(c.args, l, o)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []HistoryCall{}
	for rows.Next() {
		x, err := scanCall(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, x)
	}
	return out, total, rows.Err()
}

const moveCols = `id, at_ms, node, type, address, from_node, to_node, reason, released, skipped_calls, duration_ms, detail`

func scanMove(r interface{ Scan(...any) error }) (HistoryMove, error) {
	var m HistoryMove
	var at int64
	if err := r.Scan(&m.ID, &at, &m.Node, &m.Type, &m.Address, &m.From, &m.To, &m.Reason, &m.Released, &m.SkippedCalls, &m.DurationMS, &m.Detail); err != nil {
		return m, err
	}
	m.At = tm(at)
	return m, nil
}

// Moves lists bucket events, newest first, and the total matching.
func (s *Store) Moves(ctx context.Context, f Filter) ([]HistoryMove, int64, error) {
	var c cond
	if f.Node != "" {
		c.add("(node = ? OR from_node = ? OR to_node = ?)", f.Node, f.Node, f.Node)
	}
	if v := strings.TrimSpace(f.Address); v != "" {
		c.add(`address LIKE ? ESCAPE '\'`, like(v))
	}
	if !f.From.IsZero() {
		c.add("at_ms >= ?", ms(f.From))
	}
	if !f.To.IsZero() {
		c.add("at_ms < ?", ms(f.To))
	}
	if f.Type != "" {
		c.add("type = ?", f.Type)
	}
	if f.Reason != "" {
		c.add("reason = ?", f.Reason)
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM moves`+c.where(), c.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	o, l := page(f)
	rows, err := s.db.QueryContext(ctx, `SELECT `+moveCols+` FROM moves`+c.where()+` ORDER BY at_ms DESC, id DESC LIMIT ? OFFSET ?`, append(c.args, l, o)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []HistoryMove{}
	for rows.Next() {
		x, err := scanMove(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, x)
	}
	return out, total, rows.Err()
}

// byIDs loads rows by id (the ws rows of a batch).
func (s *Store) sessionsByID(ctx context.Context, ids []int64) []HistorySession {
	out := []HistorySession{}
	for _, id := range ids {
		if x, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE id = ?`, id)); err == nil {
			out = append(out, x)
		}
	}
	return out
}

func (s *Store) callsByID(ctx context.Context, ids []int64) []HistoryCall {
	out := []HistoryCall{}
	for _, id := range ids {
		if x, err := scanCall(s.db.QueryRowContext(ctx, `SELECT `+callCols+` FROM calls WHERE id = ?`, id)); err == nil {
			out = append(out, x)
		}
	}
	return out
}

func (s *Store) movesByID(ctx context.Context, ids []int64) []HistoryMove {
	out := []HistoryMove{}
	for _, id := range ids {
		if x, err := scanMove(s.db.QueryRowContext(ctx, `SELECT `+moveCols+` FROM moves WHERE id = ?`, id)); err == nil {
			out = append(out, x)
		}
	}
	return out
}

// CallCounts are calls counted per node and per SWu address.
type CallCounts struct {
	ByNode    map[string]int `json:"by_node"`
	ByAddress map[string]int `json:"by_address"`
}

// CallsSince counts the calls that started at or after since and are real: a call found by a QCI 1 or 2 bearer (EBI not
// 0) always counts; a call found only by its media (EBI 0, no bearer of its own) counts when an IMS call record matched
// it or the lookup is still pending (corr 0 or 1). Media with no IMS record (corr 2) is a false positive, such as the
// phone's periodic data bursts that look like a short call, and is left out. One indexed query (calls_start).
func (s *Store) CallsSince(ctx context.Context, since time.Time) (CallCounts, error) {
	out := CallCounts{ByNode: map[string]int{}, ByAddress: map[string]int{}}
	rows, err := s.db.QueryContext(ctx, `SELECT node, address, COUNT(*) FROM calls WHERE start_ms >= ? AND (ebi != 0 OR corr != 2) GROUP BY node, address`, ms(since))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var node, addr string
		var n int
		if err := rows.Scan(&node, &addr, &n); err != nil {
			return out, err
		}
		out.ByNode[node] += n
		out.ByAddress[addr] += n
	}
	return out, rows.Err()
}
