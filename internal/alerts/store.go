package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const (
	channelsName = "alerts.channels"
	rulesName    = "alerts.rules"
	stateName    = "alerts.state"

	// HistoryKept is how many delivery records are kept.
	HistoryKept = 5000
	historyAge  = 90 * 24 * time.Hour
)

// Store keeps the channels, rules, evaluator state and history.
type Store struct{ db *sql.DB }

// NewStore returns a store on the management database.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

func (s *Store) get(ctx context.Context, name string, v any) (bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), v)
}

func (s *Store) put(ctx context.Context, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, name, string(b))
	return err
}

// Channels returns the channels.
func (s *Store) Channels(ctx context.Context) ([]Channel, error) {
	out := []Channel{}
	if _, err := s.get(ctx, channelsName, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SaveChannels replaces the channels.
func (s *Store) SaveChannels(ctx context.Context, cs []Channel) error {
	return s.put(ctx, channelsName, cs)
}

// Rules returns every rule: the stored settings over the defaults.
func (s *Store) Rules(ctx context.Context) ([]Rule, error) {
	out := DefaultRules()
	var stored []Rule
	if _, err := s.get(ctx, rulesName, &stored); err != nil {
		return nil, err
	}
	for _, r := range stored {
		if i := slices.IndexFunc(out, func(x Rule) bool { return x.ID == r.ID }); i >= 0 {
			if r.Channels == nil {
				r.Channels = []string{}
			}
			out[i] = WithDefaultThreshold(r)
		}
	}
	return out, nil
}

// SaveRules replaces the stored rule settings.
func (s *Store) SaveRules(ctx context.Context, rs []Rule) error { return s.put(ctx, rulesName, rs) }

// Delivery is one delivery of an alert to a channel.
type Delivery struct {
	ID          uint64    `json:"id"`
	At          time.Time `json:"at"`
	State       string    `json:"state" enum:"firing,reminder,resolved,event,test"`
	Severity    string    `json:"severity" enum:"info,warning,critical"`
	Rule        string    `json:"rule" doc:"The rule's ID (empty for a test)"`
	Key         string    `json:"key" doc:"What the alert is about, for example the function or the target"`
	Title       string    `json:"title"`
	Detail      string    `json:"detail"`
	ChannelID   string    `json:"channel_id"`
	ChannelName string    `json:"channel_name"`
	ChannelType string    `json:"channel_type"`
	OK          bool      `json:"ok" doc:"The channel accepted the message"`
	Error       string    `json:"error,omitempty"`
}

// AddDelivery stores a delivery record.
func (s *Store) AddDelivery(ctx context.Context, e Delivery) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO alert_history (at, state, severity, rule_id, cond_key, title, detail, channel_id, channel_name, channel_type, ok, error)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, e.At.UTC(), e.State, e.Severity, e.Rule, clip(e.Key, 255), clip(e.Title, 255), clip(e.Detail, 2048),
		e.ChannelID, clip(e.ChannelName, 64), e.ChannelType, e.OK, clip(e.Error, 1024))
	return err
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	for len(string(r)) > n-3 {
		r = r[:len(r)-1]
	}
	return string(r) + "..."
}

// History lists delivery records, newest first. state filters ("" all).
func (s *Store) History(ctx context.Context, limit, offset int, state string, onlyFailed bool) ([]Delivery, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where, args := ` WHERE 1=1`, []any{}
	if state != "" {
		where += ` AND state = ?`
		args = append(args, state)
	}
	if onlyFailed {
		where += ` AND ok = 0`
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM alert_history`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, state, severity, rule_id, cond_key, title, detail, channel_id, channel_name, channel_type, ok, error
		FROM alert_history`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Delivery{}
	for rows.Next() {
		var e Delivery
		if err := rows.Scan(&e.ID, &e.At, &e.State, &e.Severity, &e.Rule, &e.Key, &e.Title, &e.Detail, &e.ChannelID, &e.ChannelName, &e.ChannelType, &e.OK, &e.Error); err != nil {
			return nil, 0, err
		}
		e.At = e.At.UTC()
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// Silence holds back the notifications of the alerts it matches until it ends.
type Silence struct {
	ID        string    `json:"id"`
	Rule      string    `json:"rule" doc:"The rule's ID; empty: every rule"`
	KeyPrefix string    `json:"key_prefix" doc:"Alerts whose key starts with this; empty: every alert of the rule"`
	Reason    string    `json:"reason"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	EndsAt    time.Time `json:"ends_at"`
}

// Matches says whether the silence covers an alert now.
func (sl Silence) Matches(rule, key string, now time.Time) bool {
	if !now.Before(sl.EndsAt) {
		return false
	}
	return (sl.Rule == "" || sl.Rule == rule) && strings.HasPrefix(key, sl.KeyPrefix)
}

// Silences lists the silences that have not ended, soonest ending first.
func (s *Store) Silences(ctx context.Context, now time.Time) ([]Silence, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, rule_id, key_prefix, reason, created_by, created_at, ends_at FROM alert_silences WHERE ends_at > ? ORDER BY ends_at`, now.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Silence{}
	for rows.Next() {
		var x Silence
		if err := rows.Scan(&x.ID, &x.Rule, &x.KeyPrefix, &x.Reason, &x.CreatedBy, &x.CreatedAt, &x.EndsAt); err != nil {
			return nil, err
		}
		x.CreatedAt, x.EndsAt = x.CreatedAt.UTC(), x.EndsAt.UTC()
		out = append(out, x)
	}
	return out, rows.Err()
}

// AddSilence stores a silence.
func (s *Store) AddSilence(ctx context.Context, x Silence) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO alert_silences (id, rule_id, key_prefix, reason, created_by, created_at, ends_at) VALUES (?,?,?,?,?,?,?)`,
		x.ID, x.Rule, clip(x.KeyPrefix, 255), clip(x.Reason, 255), clip(x.CreatedBy, 128), x.CreatedAt.UTC(), x.EndsAt.UTC())
	return err
}

// DeleteSilence removes a silence; it reports whether it existed.
func (s *Store) DeleteSilence(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM alert_silences WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Prune drops old delivery records and ended silences.
func (s *Store) Prune(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM alert_silences WHERE ends_at < ?`, time.Now().UTC().Add(-24*time.Hour)); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM alert_history WHERE at < ?`, time.Now().UTC().Add(-historyAge)); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM alert_history WHERE id <= (SELECT id FROM (SELECT id FROM alert_history ORDER BY id DESC LIMIT 1 OFFSET ?) t)`, HistoryKept)
	return err
}

// LoadState reads the evaluator's state.
func (s *Store) LoadState(ctx context.Context) (State, error) {
	st := State{Active: map[string]*Tracked{}}
	if _, err := s.get(ctx, stateName, &st); err != nil {
		return State{Active: map[string]*Tracked{}}, err
	}
	if st.Active == nil {
		st.Active = map[string]*Tracked{}
	}
	return st, nil
}

// SaveState stores the evaluator's state.
func (s *Store) SaveState(ctx context.Context, st State) error { return s.put(ctx, stateName, st) }
