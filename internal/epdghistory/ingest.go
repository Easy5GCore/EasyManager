package epdghistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"
)

// Event is one entry of the daemon's feed (GET /api/v1/epdg/events).
type Event struct {
	Seq       uint64    `json:"seq"`
	At        time.Time `json:"at"`
	Type      string    `json:"type"`
	IMSI      string    `json:"imsi"`
	Address   string    `json:"address"`
	Node      string    `json:"node"`
	InnerIP   string    `json:"inner_ip"`
	APN       string    `json:"apn"`
	EBI       int       `json:"ebi"`
	QCI       int       `json:"qci"`
	Cause     string    `json:"cause"`
	DurationS *int64    `json:"duration_s"`
}

// Page is the answer of a feed.
type Page struct {
	BootID string            `json:"boot_id"`
	Next   uint64            `json:"next"`
	Lost   uint64            `json:"lost"`
	Events []json.RawMessage `json:"events"`
}

// Cause words EasyManager itself writes.
const (
	CauseNodeFailure = "node failure (inferred)"
	CauseRestart     = "restart (inferred)"
)

// Touched are the rows a batch inserted or changed.
type Touched struct {
	Sessions, Calls, Moves []int64
}

func (t *Touched) empty() bool { return len(t.Sessions)+len(t.Calls)+len(t.Moves) == 0 }

func (t *Touched) merge(o Touched) {
	t.Sessions = append(t.Sessions, o.Sessions...)
	t.Calls = append(t.Calls, o.Calls...)
	t.Moves = append(t.Moves, o.Moves...)
}

// ApplyTunnel applies a batch of the daemon's events from node, pairing ups with downs and call starts with ends. The
// events are applied in one transaction with the new cursor, so a restart of EasyManager never applies one twice.
func (s *Store) ApplyTunnel(ctx context.Context, node string, events []Event, cursorKey, cursor string) (Touched, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var t Touched
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return t, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, e := range events {
		at := ms(e.At)
		switch e.Type {
		case "tunnel_up":
			// an open row of the same tunnel means its down was missed
			if ids, err := closeOpen(ctx, tx, "sessions", "up_ms", "down_ms", "node = ? AND imsi = ? AND address = ?", []any{node, e.IMSI, e.Address}, at, CauseRestart); err == nil {
				t.Sessions = append(t.Sessions, ids...)
			}
			r, err := tx.ExecContext(ctx, `INSERT INTO sessions (node, imsi, address, inner_ip, apn, up_ms) VALUES (?, ?, ?, ?, ?, ?)`, node, e.IMSI, e.Address, e.InnerIP, e.APN, at)
			if err != nil {
				return t, err
			}
			id, _ := r.LastInsertId()
			t.Sessions = append(t.Sessions, id)
		case "tunnel_down":
			id, err := finishSession(ctx, tx, node, e, at)
			if err != nil {
				return t, err
			}
			t.Sessions = append(t.Sessions, id)
		case "call_start":
			if ids, err := closeOpen(ctx, tx, "calls", "start_ms", "end_ms", "node = ? AND imsi = ? AND ebi = ?", []any{node, e.IMSI, e.EBI}, at, CauseRestart); err == nil {
				t.Calls = append(t.Calls, ids...)
			}
			r, err := tx.ExecContext(ctx, `INSERT INTO calls (node, imsi, address, ebi, qci, start_ms) VALUES (?, ?, ?, ?, ?, ?)`, node, e.IMSI, e.Address, e.EBI, e.QCI, at)
			if err != nil {
				return t, err
			}
			id, _ := r.LastInsertId()
			t.Calls = append(t.Calls, id)
		case "call_end":
			id, err := finishCall(ctx, tx, node, e, at)
			if err != nil {
				return t, err
			}
			t.Calls = append(t.Calls, id)
		}
	}
	if cursorKey != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO state (name, value) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value`, cursorKey, cursor); err != nil {
			return t, err
		}
	}
	return t, tx.Commit()
}

func finishSession(ctx context.Context, tx *sql.Tx, node string, e Event, at int64) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM sessions WHERE node = ? AND imsi = ? AND (address = ? OR ? = '') AND down_ms IS NULL ORDER BY up_ms DESC LIMIT 1`, node, e.IMSI, e.Address, e.Address).Scan(&id)
	if err == nil {
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET down_ms = ?, cause = ?, duration_s = ?, inferred = 0 WHERE id = ?`, at, e.Cause, nullI(e.DurationS), id)
		return id, err
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	// the node closed an inferred row (its feed came back), or the up predates the history
	err = tx.QueryRowContext(ctx, `SELECT id FROM sessions WHERE node = ? AND imsi = ? AND address = ? AND inferred = 1 ORDER BY up_ms DESC LIMIT 1`, node, e.IMSI, e.Address).Scan(&id)
	if err == nil {
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET down_ms = ?, cause = ?, duration_s = ?, inferred = 0 WHERE id = ?`, at, e.Cause, nullI(e.DurationS), id)
		return id, err
	}
	up := at
	if e.DurationS != nil {
		up = at - *e.DurationS*1000
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO sessions (node, imsi, address, inner_ip, apn, up_ms, down_ms, cause, duration_s) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		node, e.IMSI, e.Address, e.InnerIP, e.APN, up, at, e.Cause, nullI(e.DurationS))
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func finishCall(ctx context.Context, tx *sql.Tx, node string, e Event, at int64) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM calls WHERE node = ? AND imsi = ? AND ebi = ? AND end_ms IS NULL ORDER BY start_ms DESC LIMIT 1`, node, e.IMSI, e.EBI).Scan(&id)
	if err == nil {
		_, err = tx.ExecContext(ctx, `UPDATE calls SET end_ms = ?, cause = ?, duration_s = ?, inferred = 0 WHERE id = ?`, at, e.Cause, nullI(e.DurationS), id)
		return id, err
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	start := at
	if e.DurationS != nil {
		start = at - *e.DurationS*1000
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO calls (node, imsi, address, ebi, qci, start_ms, end_ms, duration_s, cause) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		node, e.IMSI, e.Address, e.EBI, e.QCI, start, at, nullI(e.DurationS), e.Cause)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func nullI(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// closeOpen ends the open rows of table matching where, at the given time, as inferred with cause.
func closeOpen(ctx context.Context, tx *sql.Tx, table, startCol, endCol, where string, args []any, at int64, cause string) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, `+startCol+` FROM `+table+` WHERE `+endCol+` IS NULL AND `+where, args...)
	if err != nil {
		return nil, err
	}
	type open struct{ id, start int64 }
	var list []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.id, &o.start); err != nil {
			_ = rows.Close()
			return nil, err
		}
		list = append(list, o)
	}
	_ = rows.Close()
	var ids []int64
	for _, o := range list {
		end := max(at, o.start)
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET `+endCol+` = ?, cause = ?, duration_s = ?, inferred = 1 WHERE id = ?`, end, cause, (end-o.start)/1000, o.id); err != nil {
			return ids, err
		}
		ids = append(ids, o.id)
	}
	return ids, nil
}

// CloseNode ends every open session and call of node at the given time as inferred (the node failed, or restarted).
func (s *Store) CloseNode(ctx context.Context, node string, at time.Time, cause string) (Touched, error) {
	return s.closeWhere(ctx, "node = ?", []any{node}, at, cause)
}

// CloseAddress ends the open sessions and calls on an address of node (the peer adopted the bucket after a failover).
func (s *Store) CloseAddress(ctx context.Context, node, address string, at time.Time, cause string) (Touched, error) {
	return s.closeWhere(ctx, "node = ? AND address = ?", []any{node, address}, at, cause)
}

func (s *Store) closeWhere(ctx context.Context, where string, args []any, at time.Time, cause string) (Touched, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var t Touched
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return t, err
	}
	defer func() { _ = tx.Rollback() }()
	if t.Calls, err = closeOpen(ctx, tx, "calls", "start_ms", "end_ms", where, args, ms(at), cause); err != nil {
		return t, err
	}
	if t.Sessions, err = closeOpen(ctx, tx, "sessions", "up_ms", "down_ms", where, args, ms(at), cause); err != nil {
		return t, err
	}
	return t, tx.Commit()
}

// ApplyBuckets stores the controller's bucket events from node.
func (s *Store) ApplyBuckets(ctx context.Context, node string, raw []json.RawMessage, cursorKey, cursor string) (Touched, []map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var t Touched
	var evs []map[string]any
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return t, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, r := range raw {
		var m map[string]any
		if json.Unmarshal(r, &m) != nil {
			continue
		}
		evs = append(evs, m)
		at := time.Now()
		if ts, ok := m["at"].(string); ok {
			if p, err := time.Parse(time.RFC3339Nano, ts); err == nil {
				at = p
			}
		}
		skipped := 0
		switch v := m["skipped_calls"].(type) {
		case float64:
			skipped = int(v)
		case []any:
			skipped = len(v)
		}
		detail := map[string]any{}
		for k, v := range m {
			switch k {
			case "seq", "at", "type", "address", "from", "to", "reason", "released", "skipped_calls", "duration_ms":
			default:
				detail[k] = v
			}
		}
		db, _ := json.Marshal(detail)
		if len(detail) == 0 {
			db = nil
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO moves (at_ms, node, type, address, from_node, to_node, reason, released, skipped_calls, duration_ms, detail) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ms(at), node, str(m["type"]), firstStr(m, "address", "bucket"), str(m["from"]), str(m["to"]), str(m["reason"]), numI(m["released"]), skipped, numI(m["duration_ms"]), string(db))
		if err != nil {
			return t, nil, err
		}
		id, _ := res.LastInsertId()
		t.Moves = append(t.Moves, id)
	}
	if cursorKey != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO state (name, value) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value`, cursorKey, cursor); err != nil {
			return t, nil, err
		}
	}
	return t, evs, tx.Commit()
}

// AddGap stores a marker for events a node's ring overwrote before they were read.
func (s *Store) AddGap(ctx context.Context, node, feed string, lost uint64, at time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.db.ExecContext(ctx, `INSERT INTO moves (at_ms, node, type, reason, detail) VALUES (?, ?, 'gap', ?, ?)`, ms(at), node, feed, `{"lost":`+strconv.FormatUint(lost, 10)+`}`)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := str(m[k]); s != "" {
			return s
		}
	}
	return ""
}

func numI(v any) int {
	f, _ := v.(float64)
	return int(f)
}

// pending lists the calls to match with the IMS records: ended, not yet looked up.
func (s *Store) pending(ctx context.Context, limit int) ([]HistoryCall, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+callCols+` FROM calls WHERE corr = 0 AND end_ms IS NOT NULL ORDER BY end_ms LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryCall
	for rows.Next() {
		c, err := scanCall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// setMatch records the IMS record of a call (corr 1) or that none fits (corr 2).
func (s *Store) setMatch(ctx context.Context, id int64, corr int, from, to, result, callID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE calls SET corr = ?, from_num = ?, to_num = ?, result = ?, ims_call_id = ? WHERE id = ?`, corr, from, to, result, callID, id)
	return err
}
