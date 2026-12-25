// Package secretstore keeps named secrets (component DB passwords, API keys
// found in config files) envelope-encrypted in the management database.
package secretstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/secrets"
)

// ErrNotFound is returned for unknown secret names.
var ErrNotFound = errors.New("secret not found")

// Store is the secret store.
type Store struct {
	db  *sql.DB
	box *secrets.Box
}

// New returns a store.
func New(db *sql.DB, box *secrets.Box) *Store { return &Store{db: db, box: box} }

func identity(name string) string { return "secret:" + name }

// Put stores or replaces a secret. It reports whether the value changed.
func (s *Store) Put(ctx context.Context, name, value, description string) (bool, error) {
	if cur, err := s.Get(ctx, name); err == nil && cur == value {
		return false, nil
	}
	ct, err := s.box.Seal(identity(name), []byte(value))
	if err != nil {
		return false, err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO secrets (name, description, ciphertext) VALUES (?,?,?)
		 ON DUPLICATE KEY UPDATE ciphertext = VALUES(ciphertext),
		   description = IF(VALUES(description) = '', description, VALUES(description))`,
		name, description, ct)
	return err == nil, err
}

// Get returns a secret's plaintext.
func (s *Store) Get(ctx context.Context, name string) (string, error) {
	var ct []byte
	err := s.db.QueryRowContext(ctx, `SELECT ciphertext FROM secrets WHERE name = ?`, name).Scan(&ct)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	pt, err := s.box.Open(identity(name), ct)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// GetMany returns the values for names; unknown names are omitted.
func (s *Store) GetMany(ctx context.Context, names []string) (map[string]string, error) {
	out := make(map[string]string, len(names))
	for _, n := range names {
		v, err := s.Get(ctx, n)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[n] = v
	}
	return out, nil
}

// Meta describes a secret without its value.
type Meta struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// List returns secret metadata.
func (s *Store) List(ctx context.Context) ([]Meta, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, description, updated_at FROM secrets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Meta{}
	for rows.Next() {
		var m Meta
		if err := rows.Scan(&m.Name, &m.Description, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Delete removes a secret; deleting an unknown name is not an error.
func (s *Store) Delete(ctx context.Context, name string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM secrets WHERE name = ?`, name)
	return err
}
