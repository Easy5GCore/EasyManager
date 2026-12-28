package centrallog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // the pure-Go SQLite driver ("sqlite")
)

// Store is the central log database: one SQLite file (WAL) holding the
// entries in buckets, each a table with its own trigram text index, and the
// readers' positions (state).
//
// Entries are never deleted one by one: a bucket holds one day (UTC, by
// arrival) or a sixteenth of the size limit, whichever fills first, and
// retention drops the oldest buckets whole. Dropping a table frees its pages
// at once (the next entries reuse them), where deleting rows from a text
// index would leave delete markers holding the space until a full merge.
// Ids are global and grow in arrival order across buckets.
type Store struct {
	db   *sql.DB
	path string

	mu      sync.RWMutex
	buckets []bucket // oldest first
	nextID  int64
	// rollBytes starts a new bucket once the current one's text passes it.
	rollBytes int64
}

type bucket struct {
	Seq     int64
	FirstID int64
	LastID  int64
	// MinTS and MaxTS bound the entries' own times (late arrivals make a
	// bucket's times overlap its neighbours').
	MinTS, MaxTS int64
	Bytes        int64
	Day          string
}

const schema = `
CREATE TABLE IF NOT EXISTS buckets (
  seq      INTEGER PRIMARY KEY,
  first_id INTEGER NOT NULL DEFAULT 0,
  last_id  INTEGER NOT NULL DEFAULT 0,
  min_ts   INTEGER NOT NULL DEFAULT 0,
  max_ts   INTEGER NOT NULL DEFAULT 0,
  bytes    INTEGER NOT NULL DEFAULT 0,
  day      TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS state (name TEXT PRIMARY KEY, value TEXT NOT NULL);
`

func entriesTable(seq int64) string { return "e_" + strconv.FormatInt(seq, 10) }
func textTable(seq int64) string    { return "f_" + strconv.FormatInt(seq, 10) }

func bucketDDL(seq int64) []string {
	e, f := entriesTable(seq), textTable(seq)
	return []string{
		`CREATE TABLE ` + e + ` (
  id       INTEGER PRIMARY KEY,
  ts       INTEGER NOT NULL,
  received INTEGER NOT NULL,
  product  TEXT NOT NULL,
  node     TEXT NOT NULL,
  host     TEXT NOT NULL,
  function TEXT NOT NULL,
  unit     TEXT NOT NULL,
  priority INTEGER NOT NULL,
  message  TEXT NOT NULL,
  fields   TEXT
)`,
		`CREATE INDEX ` + e + `_ts ON ` + e + `(ts)`,
		`CREATE INDEX ` + e + `_src ON ` + e + `(product, node)`,
		`CREATE INDEX ` + e + `_unit ON ` + e + `(unit)`,
		`CREATE INDEX ` + e + `_fn ON ` + e + `(function)`,
		`CREATE VIRTUAL TABLE ` + f + ` USING fts5(message, content='` + e + `', content_rowid='id', tokenize='trigram', detail='full')`,
		`CREATE TRIGGER ` + e + `_ai AFTER INSERT ON ` + e + ` BEGIN INSERT INTO ` + f + `(rowid, message) VALUES (new.id, new.message); END`,
	}
}

// DefaultRollBytes is a bucket's text size before the size limit is known.
const DefaultRollBytes = 64 << 20

// OpenStore opens (creating it when missing) the database at path.
func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)" +
		"&_pragma=journal_size_limit(67108864)&_pragma=temp_store(MEMORY)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("central log database %s: %w", path, err)
	}
	s := &Store{db: db, path: path, rollBytes: DefaultRollBytes, nextID: 1}
	rows, err := db.Query(`SELECT seq, first_id, last_id, min_ts, max_ts, bytes, day FROM buckets ORDER BY seq`)
	if err != nil {
		db.Close()
		return nil, err
	}
	for rows.Next() {
		var b bucket
		if err := rows.Scan(&b.Seq, &b.FirstID, &b.LastID, &b.MinTS, &b.MaxTS, &b.Bytes, &b.Day); err != nil {
			rows.Close()
			db.Close()
			return nil, err
		}
		s.buckets = append(s.buckets, b)
	}
	rows.Close()
	var last sql.NullInt64
	if err := db.QueryRow(`SELECT value FROM state WHERE name = 'next_id'`).Scan(&last); err == nil && last.Valid {
		s.nextID = last.Int64
	}
	for _, b := range s.buckets {
		s.nextID = max(s.nextID, b.LastID+1)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Path is the database file.
func (s *Store) Path() string { return s.path }

// SetRollBytes sets the text size at which a new bucket is started.
func (s *Store) SetRollBytes(n int64) {
	s.mu.Lock()
	s.rollBytes = max(n, 64<<10)
	s.mu.Unlock()
}

func micros(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMicro()
}

// snapshot copies the bucket list.
func (s *Store) snapshot() []bucket {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.buckets)
}

// insert stores the entries (assigning their ids) and the state values in
// one transaction. One writer at a time (the writer goroutine).
func (s *Store) insert(ctx context.Context, entries []*Entry, state map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	s.mu.RLock()
	next := s.nextID
	var cur *bucket
	if n := len(s.buckets); n > 0 {
		c := s.buckets[n-1]
		cur = &c
	}
	roll := s.rollBytes
	s.mu.RUnlock()
	var created *bucket
	if len(entries) > 0 {
		day := entries[0].Received.UTC().Format("2006-01-02")
		if cur == nil || cur.Day != day || cur.Bytes >= roll {
			seq := int64(1)
			if cur != nil {
				seq = cur.Seq + 1
			}
			for _, ddl := range bucketDDL(seq) {
				if _, err := tx.ExecContext(ctx, ddl); err != nil {
					return fmt.Errorf("new bucket: %w", err)
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO buckets (seq, day) VALUES (?, ?)`, seq, day); err != nil {
				return err
			}
			created = &bucket{Seq: seq, Day: day}
			cur = created
		}
		st, err := tx.PrepareContext(ctx, `INSERT INTO `+entriesTable(cur.Seq)+` (id, ts, received, product, node, host, function, unit, priority, message, fields)
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer st.Close()
		b := *cur
		for _, e := range entries {
			var fields any
			if len(e.Fields) > 0 {
				j, _ := json.Marshal(e.Fields)
				fields = string(j)
			}
			ts := micros(e.Time)
			if _, err := st.ExecContext(ctx, next, ts, micros(e.Received), e.Product, e.Node, e.Host, e.Function, e.Unit, e.Priority, e.Message, fields); err != nil {
				return err
			}
			e.id = next
			e.ID = strconv.FormatInt(next, 10)
			if b.FirstID == 0 {
				b.FirstID, b.MinTS, b.MaxTS = next, ts, ts
			}
			b.LastID = next
			b.MinTS, b.MaxTS = min(b.MinTS, ts), max(b.MaxTS, ts)
			b.Bytes += int64(len(e.Message) + len(e.Unit) + len(e.Host) + 64)
			next++
		}
		if _, err := tx.ExecContext(ctx, `UPDATE buckets SET first_id = ?, last_id = ?, min_ts = ?, max_ts = ?, bytes = ? WHERE seq = ?`,
			b.FirstID, b.LastID, b.MinTS, b.MaxTS, b.Bytes, b.Seq); err != nil {
			return err
		}
		cur = &b
		if state == nil {
			state = map[string]string{}
		}
		state["next_id"] = strconv.FormatInt(next, 10)
	}
	for k, v := range state {
		if _, err := tx.ExecContext(ctx, `INSERT INTO state (name, value) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(entries) > 0 {
		s.mu.Lock()
		if created != nil {
			s.buckets = append(s.buckets, *cur)
		} else {
			s.buckets[len(s.buckets)-1] = *cur
		}
		s.nextID = next
		s.mu.Unlock()
	}
	return nil
}

// State reads a saved value ("" when none).
func (s *Store) State(ctx context.Context, name string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM state WHERE name = ?`, name).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetState saves a value.
func (s *Store) SetState(ctx context.Context, name, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO state (name, value) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value`, name, value)
	return err
}

// DeleteState removes a value.
func (s *Store) DeleteState(ctx context.Context, name string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM state WHERE name = ?`, name)
	return err
}

const entryCols = `id, ts, received, product, node, host, function, unit, priority, message, fields`

func scanEntry(rows *sql.Rows) (*Entry, error) {
	var e Entry
	var ts, rcv int64
	var fields sql.NullString
	if err := rows.Scan(&e.id, &ts, &rcv, &e.Product, &e.Node, &e.Host, &e.Function, &e.Unit, &e.Priority, &e.Message, &fields); err != nil {
		return nil, err
	}
	e.ID = strconv.FormatInt(e.id, 10)
	e.Time = time.UnixMicro(ts).UTC()
	e.Received = time.UnixMicro(rcv).UTC()
	if fields.Valid && fields.String != "" {
		_ = json.Unmarshal([]byte(fields.String), &e.Fields)
	}
	return &e, nil
}

// where builds the SQL conditions of a filter on one bucket (everything but
// the text patterns, which are checked on the rows; the text index narrows
// the rows to those holding every literal of three characters or more).
func where(f Filter, seq int64) (string, []any) {
	var conds []string
	var args []any
	in := func(col string, l []string) {
		if len(l) == 0 {
			return
		}
		conds = append(conds, col+" IN ("+strings.TrimSuffix(strings.Repeat("?,", len(l)), ",")+")")
		for _, v := range l {
			args = append(args, v)
		}
	}
	in("product", f.Products)
	in("node", f.Nodes)
	in("host", f.Hosts)
	in("unit", f.Units)
	in("function", f.Functions)
	if f.MaxPriority < 7 {
		conds = append(conds, "priority <= ?")
		args = append(args, f.MaxPriority)
	}
	if !f.Since.IsZero() {
		conds = append(conds, "ts >= ?")
		args = append(args, micros(f.Since))
	}
	if !f.Until.IsZero() {
		conds = append(conds, "ts < ?")
		args = append(args, micros(f.Until))
	}
	var phrases []string
	for _, l := range f.literals() {
		if len([]rune(l)) >= 3 {
			phrases = append(phrases, `"`+strings.ReplaceAll(l, `"`, `""`)+`"`)
		}
	}
	if len(phrases) > 0 {
		conds = append(conds, "id IN (SELECT rowid FROM "+textTable(seq)+" WHERE "+textTable(seq)+" MATCH ?)")
		args = append(args, strings.Join(phrases, " AND "))
	}
	if len(conds) == 0 {
		return "1=1", args
	}
	return strings.Join(conds, " AND "), args
}

// overlaps says whether a bucket may hold entries of the filter's time range.
func (b bucket) overlaps(f Filter) bool {
	if b.FirstID == 0 {
		return false
	}
	if !f.Since.IsZero() && b.MaxTS < micros(f.Since) {
		return false
	}
	if !f.Until.IsZero() && b.MinTS >= micros(f.Until) {
		return false
	}
	return true
}

func noTable(err error) bool { return err != nil && strings.Contains(err.Error(), "no such table") }

// Page is one page of the central log, oldest entry first.
type Page struct {
	Entries []*Entry `json:"entries"`
	// OlderCursor continues backwards (pass it as before).
	OlderCursor string `json:"older_cursor,omitempty" required:"false" doc:"Pass as before to read the entries older than this page"`
	// NewerCursor continues forwards (pass it as after).
	NewerCursor string `json:"newer_cursor,omitempty" required:"false" doc:"Pass as after to read the entries newer than this page"`
	More        bool   `json:"more" doc:"There may be more entries in the paging direction"`
	Truncated   bool   `json:"truncated,omitempty" required:"false" doc:"The search stopped at its scan or time limit before the page was full: narrow the filter or the time range"`
	Scanned     int    `json:"scanned" doc:"Entries examined"`
}

// Search limits.
const (
	queryChunk     = 2000
	queryScanLimit = 2_000_000
	queryTimeLimit = 15 * time.Second
)

// walk visits the entries matching m in id order (asc: above from;
// otherwise below from, or from the newest when from is 0), bucket by
// bucket, until visit returns false or the scan limits are reached. It
// returns how many rows were examined, the last id examined, and whether it
// stopped at a limit.
func (s *Store) walk(ctx context.Context, m *Matcher, asc bool, from int64, scanLimit int, deadline time.Time, visit func(*Entry) bool) (scanned int, last int64, limited bool, err error) {
	bs := s.snapshot()
	if !asc {
		slices.Reverse(bs)
	}
	last = from
	for _, b := range bs {
		if asc && from > 0 && b.LastID <= from || !asc && from > 0 && b.FirstID >= from || !b.overlaps(m.f) {
			continue
		}
		cond, args := where(m.f, b.Seq)
		pos := from
		for {
			q := "SELECT " + entryCols + " FROM " + entriesTable(b.Seq) + " WHERE " + cond
			a := append([]any(nil), args...)
			switch {
			case asc:
				q += " AND id > ? ORDER BY id ASC"
				a = append(a, pos)
			case pos > 0:
				q += " AND id < ? ORDER BY id DESC"
				a = append(a, pos)
			default:
				q += " ORDER BY id DESC"
			}
			q += " LIMIT ?"
			a = append(a, queryChunk)
			rows, err := s.db.QueryContext(ctx, q, a...)
			if noTable(err) {
				break // pruned meanwhile
			}
			if err != nil {
				return scanned, last, false, err
			}
			n := 0
			stop := false
			for rows.Next() {
				e, err := scanEntry(rows)
				if err != nil {
					rows.Close()
					return scanned, last, false, err
				}
				n++
				scanned++
				pos, last = e.id, e.id
				if m.MatchText(e.Message) && !visit(e) {
					stop = true
					break
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil && !noTable(err) {
				return scanned, last, false, err
			}
			if stop {
				return scanned, last, false, nil
			}
			if scanned >= scanLimit || (!deadline.IsZero() && time.Now().After(deadline)) {
				return scanned, last, true, nil
			}
			if n < queryChunk {
				break // the end of this bucket in this direction
			}
		}
		// the next bucket starts where this one ended
		if asc {
			from = max(from, b.LastID)
		} else {
			from = b.FirstID
		}
	}
	return scanned, last, false, nil
}

// Query returns up to limit entries matching f: the newest ones, those
// before a cursor (scrolling back) or those after one (catching up).
func (s *Store) Query(ctx context.Context, f Filter, before, after int64, limit int) (*Page, error) {
	m, err := f.Compile()
	if err != nil {
		return nil, err
	}
	if before > 0 && after > 0 {
		return nil, errors.New("use before or after, not both")
	}
	if limit <= 0 {
		limit = 500
	}
	asc := after > 0
	from := before
	if asc {
		from = after
	}
	page := &Page{Entries: []*Entry{}}
	scanned, _, limited, err := s.walk(ctx, m, asc, from, queryScanLimit, time.Now().Add(queryTimeLimit), func(e *Entry) bool {
		if len(page.Entries) == limit {
			page.More = true
			return false
		}
		page.Entries = append(page.Entries, e)
		return true
	})
	if err != nil {
		return nil, err
	}
	page.Scanned = scanned
	if limited {
		page.Truncated, page.More = true, true
	}
	if asc {
		if n := len(page.Entries); n > 0 {
			page.NewerCursor = page.Entries[n-1].ID
		} else {
			page.NewerCursor = strconv.FormatInt(after, 10)
		}
		return page, nil
	}
	// newest first from the database: the page reads oldest first
	slices.Reverse(page.Entries)
	if n := len(page.Entries); n > 0 {
		page.OlderCursor = page.Entries[0].ID
		page.NewerCursor = page.Entries[n-1].ID
	} else if before > 0 {
		page.OlderCursor = strconv.FormatInt(before, 10)
	}
	return page, nil
}

// Scan calls fn for the entries matching m with an id above after, oldest
// first, at most limit of them (examining at most scan rows), and returns the
// last id examined (after when none).
func (s *Store) Scan(ctx context.Context, m *Matcher, after int64, limit, scan int, fn func(*Entry) error) (int64, error) {
	matched := 0
	var ferr error
	last := after
	top, _ := s.MaxID(ctx)
	_, l, limited, err := s.walk(ctx, m, true, after, scan, time.Time{}, func(e *Entry) bool {
		if ferr = fn(e); ferr != nil {
			return false
		}
		last = e.id
		matched++
		return matched < limit
	})
	if ferr != nil {
		return last, ferr
	}
	if err != nil {
		return last, err
	}
	if matched < limit {
		// everything examined was passed or filtered out: the position moves past it,
		// and past every row up to the newest when the walk got to the end
		last = max(last, l)
		if !limited {
			last = max(last, top)
		}
	}
	return last, nil
}

// nthNewest returns the id of the n-th newest entry matching m (the oldest
// match when there are fewer; 0 when none).
func (s *Store) nthNewest(ctx context.Context, m *Matcher, n int) (int64, error) {
	var id int64
	count := 0
	_, _, _, err := s.walk(ctx, m, false, 0, 50_000_000, time.Time{}, func(e *Entry) bool {
		id = e.id
		count++
		return count < n
	})
	return id, err
}

// MaxID is the newest entry's id (0 when the log is empty).
func (s *Store) MaxID(context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nextID - 1, nil
}

// Usage is the database's size and contents.
type Usage struct {
	// UsedBytes are the pages in use (FileBytes minus free pages).
	UsedBytes int64
	FileBytes int64
	Entries   int64
	Oldest    time.Time
	Newest    time.Time
	Buckets   int
}

// Usage reads the database's size and contents.
func (s *Store) Usage(ctx context.Context) (Usage, error) {
	var u Usage
	var pages, free, size int64
	if err := s.db.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		return u, err
	}
	if err := s.db.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil {
		return u, err
	}
	if err := s.db.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&size); err != nil {
		return u, err
	}
	u.FileBytes = pages * size
	u.UsedBytes = (pages - free) * size
	if fi, err := os.Stat(s.path + "-wal"); err == nil {
		u.FileBytes += fi.Size()
	}
	bs := s.snapshot()
	u.Buckets = len(bs)
	for _, b := range bs {
		if b.FirstID == 0 {
			continue
		}
		u.Entries += b.LastID - b.FirstID + 1
		if u.Oldest.IsZero() || b.MinTS < u.Oldest.UnixMicro() {
			u.Oldest = time.UnixMicro(b.MinTS).UTC()
		}
		if b.MaxTS > micros(u.Newest) {
			u.Newest = time.UnixMicro(b.MaxTS).UTC()
		}
	}
	return u, nil
}

// dropOldest drops the oldest bucket and returns how many entries it held.
func (s *Store) dropOldest(ctx context.Context) (int64, error) {
	s.mu.RLock()
	if len(s.buckets) == 0 {
		s.mu.RUnlock()
		return 0, nil
	}
	b := s.buckets[0]
	s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	for _, q := range []string{`DROP TABLE IF EXISTS ` + textTable(b.Seq), `DROP TABLE IF EXISTS ` + entriesTable(b.Seq)} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM buckets WHERE seq = ?`, b.Seq); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	if len(s.buckets) > 0 && s.buckets[0].Seq == b.Seq {
		s.buckets = s.buckets[1:]
	}
	s.mu.Unlock()
	if b.FirstID == 0 {
		return 0, nil
	}
	return b.LastID - b.FirstID + 1, nil
}

// PruneAge drops the buckets whose entries are all older than t.
func (s *Store) PruneAge(ctx context.Context, t time.Time) (int64, error) {
	var total int64
	for {
		bs := s.snapshot()
		if len(bs) == 0 || bs[0].MaxTS >= micros(t) {
			return total, nil
		}
		n, err := s.dropOldest(ctx)
		total += n
		if err != nil {
			return total, err
		}
	}
}

// PruneSize drops the oldest buckets until the pages in use are at most
// target bytes. The newest bucket is kept (it is being written); when it
// alone is over target the next entry starts a new one, and the next prune
// drops it.
func (s *Store) PruneSize(ctx context.Context, target int64) (int64, error) {
	var total int64
	for {
		u, err := s.Usage(ctx)
		if err != nil {
			return total, err
		}
		if u.UsedBytes <= target {
			break
		}
		if u.Buckets <= 1 {
			s.mu.Lock()
			if n := len(s.buckets); n == 1 {
				s.buckets[0].Bytes = s.rollBytes // the next insert starts a new bucket
			}
			s.mu.Unlock()
			break
		}
		n, err := s.dropOldest(ctx)
		total += n
		if err != nil {
			return total, err
		}
	}
	if total > 0 {
		// hand the WAL's pages back to the file system
		_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	return total, nil
}
