// Package audit writes the append-only, hash-chained audit log.
//
// Each record's hash is SHA-256(prev_hash || canonical JSON of the record).
// The table rejects UPDATE and DELETE with triggers, and Verify recomputes
// the chain to detect tampering. Secret values never enter the log: details
// are passed through Redact before they are stored.
package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/logging"
)

// Result values.
const (
	ResultSuccess = "success"
	ResultFailure = "failure"
	ResultDenied  = "denied"
)

// Actor identifies who acted.
type Actor struct {
	Type string // user | token | system | agent
	ID   uint64
	Name string
	IP   string
}

// SystemActor is used for automatic actions.
var SystemActor = Actor{Type: "system", Name: "easymanager"}

// Entry is one audit record to write.
type Entry struct {
	Actor      Actor
	Action     string // e.g. "auth.login", "config.apply", "service.restart"
	TargetType string
	TargetID   string
	Result     string
	Error      string
	Details    map[string]any
}

// Record is a stored audit record.
type Record struct {
	ID         uint64          `json:"id"`
	TS         time.Time       `json:"ts"`
	ActorType  string          `json:"actor_type"`
	ActorID    *uint64         `json:"actor_id,omitempty"`
	ActorName  string          `json:"actor_name"`
	IP         string          `json:"ip"`
	Action     string          `json:"action"`
	TargetType string          `json:"target_type"`
	TargetID   string          `json:"target_id"`
	Result     string          `json:"result"`
	Error      string          `json:"error,omitempty"`
	Details    json.RawMessage `json:"details,omitempty"`
	Hash       string          `json:"hash"`
}

// Logger writes audit records.
type Logger struct {
	db *sql.DB
}

// New returns an audit logger.
func New(db *sql.DB) *Logger { return &Logger{db: db} }

// Redact returns a copy of v with secret-keyed values replaced, recursively.
func Redact(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if _, isBool := val.(bool); logging.IsSecretKey(k) && !isBool { // has_password: true stays
				out[k] = logging.Redacted
			} else {
				out[k] = Redact(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = Redact(val)
		}
		return out
	case logging.Secret:
		return logging.Redacted
	default:
		return v
	}
}

type canonical struct {
	TS         string          `json:"ts"`
	ActorType  string          `json:"actor_type"`
	ActorID    *uint64         `json:"actor_id"`
	ActorName  string          `json:"actor_name"`
	IP         string          `json:"ip"`
	Action     string          `json:"action"`
	TargetType string          `json:"target_type"`
	TargetID   string          `json:"target_id"`
	Result     string          `json:"result"`
	Error      string          `json:"error"`
	Details    json.RawMessage `json:"details"`
}

func chainHash(prev []byte, c canonical) []byte {
	if c.Details == nil {
		c.Details = json.RawMessage("null")
	}
	b, _ := json.Marshal(c)
	h := sha256.New()
	h.Write(prev)
	h.Write(b)
	return h.Sum(nil)
}

func tsString(t time.Time) string {
	return t.UTC().Truncate(time.Microsecond).Format("2006-01-02T15:04:05.000000Z")
}

// Write appends an entry. Audit failures are returned: callers performing
// a privileged change must not proceed silently without an audit trail.
func (l *Logger) Write(ctx context.Context, e Entry) error {
	if e.Result == "" {
		e.Result = ResultSuccess
	}
	var details json.RawMessage
	if e.Details != nil {
		b, err := json.Marshal(Redact(e.Details))
		if err != nil {
			return fmt.Errorf("audit details: %w", err)
		}
		details = b
	}
	var actorID *uint64
	if e.Actor.ID != 0 {
		id := e.Actor.ID
		actorID = &id
	}
	ts := time.Now().UTC().Truncate(time.Microsecond)
	c := canonical{
		TS: tsString(ts), ActorType: e.Actor.Type, ActorID: actorID, ActorName: e.Actor.Name, IP: e.Actor.IP,
		Action: e.Action, TargetType: e.TargetType, TargetID: e.TargetID, Result: e.Result, Error: e.Error, Details: details,
	}

	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var prev []byte
	if err := tx.QueryRowContext(ctx, `SELECT hash FROM audit_head WHERE id = 1 FOR UPDATE`).Scan(&prev); err != nil {
		return fmt.Errorf("audit head: %w", err)
	}
	h := chainHash(prev, c)
	var detailsArg any
	if details != nil {
		detailsArg = string(details)
	}
	var errArg any
	if e.Error != "" {
		errArg = e.Error
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO audit_log (ts, actor_type, actor_id, actor_name, ip, action, target_type, target_id, result, error, details, prev_hash, hash)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		ts, e.Actor.Type, actorID, e.Actor.Name, e.Actor.IP, e.Action, e.TargetType, e.TargetID, e.Result, errArg, detailsArg, prev, h); err != nil {
		return fmt.Errorf("audit insert: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE audit_head SET hash = ? WHERE id = 1`, h); err != nil {
		return err
	}
	return tx.Commit()
}

// Query filters audit records.
type Query struct {
	Action     string // prefix match
	ActorName  string
	TargetType string
	TargetID   string
	Result     string
	Since      *time.Time
	Until      *time.Time
	BeforeID   uint64 // pagination: records with id < BeforeID
	Limit      int
}

// List returns records newest first.
func (l *Logger) List(ctx context.Context, q Query) ([]Record, error) {
	var where []string
	var args []any
	if q.Action != "" {
		where = append(where, "action LIKE ?")
		args = append(args, strings.ReplaceAll(q.Action, "%", `\%`)+"%")
	}
	if q.ActorName != "" {
		where = append(where, "actor_name = ?")
		args = append(args, q.ActorName)
	}
	if q.TargetType != "" {
		where = append(where, "target_type = ?")
		args = append(args, q.TargetType)
	}
	if q.TargetID != "" {
		where = append(where, "target_id = ?")
		args = append(args, q.TargetID)
	}
	if q.Result != "" {
		where = append(where, "result = ?")
		args = append(args, q.Result)
	}
	if q.Since != nil {
		where = append(where, "ts >= ?")
		args = append(args, q.Since.UTC())
	}
	if q.Until != nil {
		where = append(where, "ts < ?")
		args = append(args, q.Until.UTC())
	}
	if q.BeforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, q.BeforeID)
	}
	limit := q.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	sqlq := `SELECT id, ts, actor_type, actor_id, actor_name, ip, action, target_type, target_id, result, error, details, hash FROM audit_log`
	if len(where) > 0 {
		sqlq += " WHERE " + strings.Join(where, " AND ")
	}
	sqlq += fmt.Sprintf(" ORDER BY id DESC LIMIT %d", limit)
	rows, err := l.db.QueryContext(ctx, sqlq, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		var r Record
		var actorID sql.NullInt64
		var errStr, details sql.NullString
		var hash []byte
		if err := rows.Scan(&r.ID, &r.TS, &r.ActorType, &actorID, &r.ActorName, &r.IP, &r.Action, &r.TargetType, &r.TargetID, &r.Result, &errStr, &details, &hash); err != nil {
			return nil, err
		}
		if actorID.Valid {
			id := uint64(actorID.Int64)
			r.ActorID = &id
		}
		r.Error = errStr.String
		if details.Valid {
			r.Details = json.RawMessage(details.String)
		}
		r.Hash = hex.EncodeToString(hash)
		out = append(out, r)
	}
	return out, rows.Err()
}

// VerifyResult reports the outcome of a chain verification.
type VerifyResult struct {
	Checked  int    `json:"checked"`
	OK       bool   `json:"ok"`
	BrokenAt uint64 `json:"broken_at,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Verify recomputes the whole chain.
func (l *Logger) Verify(ctx context.Context) (VerifyResult, error) {
	rows, err := l.db.QueryContext(ctx,
		`SELECT id, ts, actor_type, actor_id, actor_name, ip, action, target_type, target_id, result, error, details, prev_hash, hash
		   FROM audit_log ORDER BY id`)
	if err != nil {
		return VerifyResult{}, err
	}
	defer rows.Close()
	prev := make([]byte, 32)
	res := VerifyResult{OK: true}
	for rows.Next() {
		var (
			id                 uint64
			ts                 time.Time
			c                  canonical
			actorID            sql.NullInt64
			errStr, details    sql.NullString
			prevHash, recorded []byte
		)
		if err := rows.Scan(&id, &ts, &c.ActorType, &actorID, &c.ActorName, &c.IP, &c.Action, &c.TargetType, &c.TargetID, &c.Result, &errStr, &details, &prevHash, &recorded); err != nil {
			return res, err
		}
		c.TS = tsString(ts)
		if actorID.Valid {
			v := uint64(actorID.Int64)
			c.ActorID = &v
		}
		c.Error = errStr.String
		if details.Valid {
			c.Details = json.RawMessage(details.String)
		}
		res.Checked++
		if !bytes.Equal(prevHash, prev) {
			return VerifyResult{Checked: res.Checked, OK: false, BrokenAt: id, Reason: "previous-hash link does not match"}, nil
		}
		if !bytes.Equal(chainHash(prev, c), recorded) {
			return VerifyResult{Checked: res.Checked, OK: false, BrokenAt: id, Reason: "record content does not match its hash"}, nil
		}
		prev = recorded
	}
	if err := rows.Err(); err != nil {
		return res, err
	}
	var head []byte
	if err := l.db.QueryRowContext(ctx, `SELECT hash FROM audit_head WHERE id = 1`).Scan(&head); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return res, err
	}
	if !bytes.Equal(head, prev) {
		return VerifyResult{Checked: res.Checked, OK: false, Reason: "chain head does not match the last record (records removed?)"}, nil
	}
	return res, nil
}
