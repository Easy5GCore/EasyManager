// Package settingsver keeps the history of EasyManager's structured settings
// that aren't configuration files (the network model, trace retention, log
// shipping destinations, the sign-in policy, the packet-core profile), so
// any earlier value can be rolled back to. A version is recorded whenever a
// value is saved (for the network, confirmed) and whenever one is rolled
// back; history is never rewritten.
package settingsver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/audit"
)

// Kinds of settings.
const (
	KindNetwork    = "network"
	KindTracing    = "tracing"
	KindLogShip    = "logship"
	KindAuth       = "auth"
	KindPacketCore = "packetcore"
	// KindChargingRecords is the charging records' retention.
	KindChargingRecords = "chargingrecords"
	// KindCallRecords is the call records' retention.
	KindCallRecords = "callrecords"
)

// Sources.
const (
	SourceInitial  = "initial"  // in force when the history began
	SourceSave     = "save"     // saved from the GUI or API
	SourceApply    = "apply"    // a network change that was confirmed
	SourceRollback = "rollback" // rolled back to an earlier version
)

// keep is how many versions of each kind are kept.
const keep = 200

// ErrNotFound means the version doesn't exist (or is of another kind).
var ErrNotFound = errors.New("version not found")

// Meta describes a version without its value.
type Meta struct {
	ID        uint64    `json:"id"`
	Kind      string    `json:"kind"`
	Created   time.Time `json:"created"`
	Source    string    `json:"source" enum:"initial,save,apply,rollback"`
	ActorName string    `json:"actor_name"`
	Summary   string    `json:"summary"`
	SHA256    string    `json:"-"`
}

// Version is a recorded value.
type Version struct {
	Meta
	Value json.RawMessage `json:"value"`
}

// Store records and reads versions.
type Store struct{ db *sql.DB }

// New returns a store.
func New(db *sql.DB) *Store { return &Store{db: db} }

// Encode returns a value's JSON and its sha256, as recorded.
func Encode(v any) (string, string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", "", err
	}
	h := sha256.Sum256(b)
	return string(b), hex.EncodeToString(h[:]), nil
}

// Record stores after as the kind's newest version, unless it equals the
// newest one. When the kind has no history yet, before (the value in force
// until now, if known) is recorded first, so the first change can be rolled
// back too.
func (s *Store) Record(ctx context.Context, kind string, before, after any, source string, actor audit.Actor, summary string) (uint64, error) {
	val, sum, err := Encode(after)
	if err != nil {
		return 0, err
	}
	var lastID uint64
	var lastSHA string
	err = s.db.QueryRowContext(ctx, `SELECT id, sha256 FROM settings_versions WHERE kind = ? ORDER BY id DESC LIMIT 1`, kind).Scan(&lastID, &lastSHA)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if before != nil {
			bv, bs, err := Encode(before)
			if err != nil {
				return 0, err
			}
			if bs != sum {
				if _, err := s.insert(ctx, kind, SourceInitial, audit.SystemActor, "in force before this history began", bv, bs); err != nil {
					return 0, err
				}
			}
		}
	case err != nil:
		return 0, err
	case lastSHA == sum:
		return lastID, nil
	}
	id, err := s.insert(ctx, kind, source, actor, summary, val, sum)
	if err != nil {
		return 0, err
	}
	s.prune(ctx, kind)
	return id, nil
}

func (s *Store) insert(ctx context.Context, kind, source string, actor audit.Actor, summary, value, sum string) (uint64, error) {
	if len(summary) > 500 {
		summary = summary[:500] + "…"
	}
	var actorID any
	if actor.ID != 0 {
		actorID = actor.ID
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO settings_versions (kind, source, actor_id, actor_name, summary, value, sha256) VALUES (?,?,?,?,?,?,?)`,
		kind, source, actorID, actor.Name, summary, value, sum)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return uint64(id), nil
}

func (s *Store) prune(ctx context.Context, kind string) {
	var cut uint64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM settings_versions WHERE kind = ? ORDER BY id DESC LIMIT 1 OFFSET ?`, kind, keep).Scan(&cut)
	if err == nil {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM settings_versions WHERE kind = ? AND id <= ?`, kind, cut)
	}
}

const metaCols = `id, kind, created_at, source, actor_name, summary, sha256`

func scanMeta(sc interface{ Scan(...any) error }, extra ...any) (Meta, error) {
	var m Meta
	err := sc.Scan(append([]any{&m.ID, &m.Kind, &m.Created, &m.Source, &m.ActorName, &m.Summary, &m.SHA256}, extra...)...)
	return m, err
}

// List returns a kind's versions, newest first.
func (s *Store) List(ctx context.Context, kind string, limit int) ([]Meta, error) {
	if limit <= 0 || limit > keep {
		limit = keep
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+metaCols+` FROM settings_versions WHERE kind = ? ORDER BY id DESC LIMIT ?`, kind, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Meta{}
	for rows.Next() {
		m, err := scanMeta(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Get returns one version of a kind.
func (s *Store) Get(ctx context.Context, kind string, id uint64) (*Version, error) {
	var raw string
	m, err := scanMeta(s.db.QueryRowContext(ctx, `SELECT `+metaCols+`, value FROM settings_versions WHERE kind = ? AND id = ?`, kind, id), &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &Version{Meta: m, Value: json.RawMessage(raw)}, nil
}
