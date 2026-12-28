// Package epdghistory keeps the ePDG pair's history: which node and SWu address served each phone (sessions), each call
// (QCI 1 or 2 bearers, matched with EasyIMS's call records) and every bucket move. EasyManager pulls the daemon's event
// feed (GET /api/v1/epdg/events) and the controller's (GET /api/v1/buckets/events) from both nodes every second, like the
// central log, pairs the up and down events into rows and keeps them in a SQLite file with its own retention (size and
// days). The rings on the nodes are in memory only; this is where the history survives.
package epdghistory

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // the pure-Go SQLite driver ("sqlite")
)

// Store is the history database.
type Store struct {
	db   *sql.DB
	path string
	mu   sync.Mutex // one writer at a time (reads run beside it in WAL mode)
}

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  node TEXT NOT NULL, imsi TEXT NOT NULL, address TEXT NOT NULL, inner_ip TEXT NOT NULL DEFAULT '', apn TEXT NOT NULL DEFAULT '',
  up_ms INTEGER NOT NULL, down_ms INTEGER, cause TEXT NOT NULL DEFAULT '', duration_s INTEGER, inferred INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS sessions_imsi ON sessions (imsi, up_ms);
CREATE INDEX IF NOT EXISTS sessions_up ON sessions (up_ms);
CREATE INDEX IF NOT EXISTS sessions_open ON sessions (node, down_ms);
CREATE TABLE IF NOT EXISTS calls (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  node TEXT NOT NULL, imsi TEXT NOT NULL, address TEXT NOT NULL, ebi INTEGER NOT NULL DEFAULT 0, qci INTEGER NOT NULL DEFAULT 0,
  start_ms INTEGER NOT NULL, end_ms INTEGER, duration_s INTEGER, cause TEXT NOT NULL DEFAULT '', inferred INTEGER NOT NULL DEFAULT 0,
  from_num TEXT NOT NULL DEFAULT '', to_num TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '', ims_call_id TEXT NOT NULL DEFAULT '',
  corr INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS calls_imsi ON calls (imsi, start_ms);
CREATE INDEX IF NOT EXISTS calls_start ON calls (start_ms);
CREATE INDEX IF NOT EXISTS calls_open ON calls (node, end_ms);
CREATE INDEX IF NOT EXISTS calls_corr ON calls (corr, end_ms);
CREATE TABLE IF NOT EXISTS moves (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  at_ms INTEGER NOT NULL, node TEXT NOT NULL, type TEXT NOT NULL, address TEXT NOT NULL DEFAULT '',
  from_node TEXT NOT NULL DEFAULT '', to_node TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
  released INTEGER NOT NULL DEFAULT 0, skipped_calls INTEGER NOT NULL DEFAULT 0, duration_ms INTEGER NOT NULL DEFAULT 0, detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS moves_at ON moves (at_ms);
CREATE TABLE IF NOT EXISTS state (name TEXT PRIMARY KEY, value TEXT NOT NULL);
`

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
		return nil, fmt.Errorf("epdg history: %w", err)
	}
	return &Store{db: db, path: path}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func ms(t time.Time) int64 { return t.UnixMilli() }

func msp(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixMilli()
}

func tm(v int64) time.Time { return time.UnixMilli(v).UTC() }

func tmp(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := tm(v.Int64)
	return &t
}

func i64p(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	x := v.Int64
	return &x
}

// State reads a named value.
func (s *Store) State(ctx context.Context, name string) string {
	var v string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM state WHERE name = ?`, name).Scan(&v)
	return v
}

// SetState saves a named value.
func (s *Store) SetState(ctx context.Context, name, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO state (name, value) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value`, name, value)
	return err
}

// Counts are the rows held.
type Counts struct {
	Sessions int64 `json:"sessions"`
	Calls    int64 `json:"calls"`
	Moves    int64 `json:"moves"`
}

// Counts counts the rows.
func (s *Store) Counts(ctx context.Context) (Counts, error) {
	var c Counts
	for q, dst := range map[string]*int64{`SELECT COUNT(*) FROM sessions`: &c.Sessions, `SELECT COUNT(*) FROM calls`: &c.Calls, `SELECT COUNT(*) FROM moves`: &c.Moves} {
		if err := s.db.QueryRowContext(ctx, q).Scan(dst); err != nil {
			return c, err
		}
	}
	return c, nil
}

// Bytes is the size of the database file with its write-ahead log.
func (s *Store) Bytes() int64 {
	var n int64
	for _, suf := range []string{"", "-wal"} {
		if fi, err := os.Stat(s.path + suf); err == nil {
			n += fi.Size()
		}
	}
	return n
}

// Oldest is the time of the oldest row (zero: none).
func (s *Store) Oldest(ctx context.Context) time.Time {
	var v sql.NullInt64
	_ = s.db.QueryRowContext(ctx, `SELECT MIN(m) FROM (SELECT MIN(up_ms) m FROM sessions UNION ALL SELECT MIN(start_ms) FROM calls UNION ALL SELECT MIN(at_ms) FROM moves)`).Scan(&v)
	if !v.Valid {
		return time.Time{}
	}
	return tm(v.Int64)
}

// Prune drops the rows older than keep, then the oldest rows while the file is larger than maxBytes. It returns the rows
// dropped.
func (s *Store) Prune(ctx context.Context, now time.Time, keep time.Duration, maxBytes int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var dropped int64
	cut := ms(now.Add(-keep))
	for _, q := range []string{
		`DELETE FROM sessions WHERE COALESCE(down_ms, up_ms) < ?`,
		`DELETE FROM calls WHERE COALESCE(end_ms, start_ms) < ?`,
		`DELETE FROM moves WHERE at_ms < ?`,
	} {
		r, err := s.db.ExecContext(ctx, q, cut)
		if err != nil {
			return dropped, err
		}
		n, _ := r.RowsAffected()
		dropped += n
	}
	for round := 0; round < 20 && maxBytes > 0 && s.sizeNoWAL() > maxBytes; round++ {
		// drop the oldest tenth of every table, then give the pages back
		for _, t := range []struct{ table, col string }{{"sessions", "up_ms"}, {"calls", "start_ms"}, {"moves", "at_ms"}} {
			r, err := s.db.ExecContext(ctx, `DELETE FROM `+t.table+` WHERE id IN (SELECT id FROM `+t.table+` ORDER BY `+t.col+` LIMIT MAX(1, (SELECT COUNT(*) FROM `+t.table+`)/10))`)
			if err != nil {
				return dropped, err
			}
			n, _ := r.RowsAffected()
			dropped += n
		}
		_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
		_, _ = s.db.ExecContext(ctx, `PRAGMA incremental_vacuum`)
	}
	return dropped, nil
}

func (s *Store) sizeNoWAL() int64 {
	if fi, err := os.Stat(s.path); err == nil {
		return fi.Size()
	}
	return 0
}

// like escapes a LIKE pattern.
func like(v string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(v) + "%"
}
