package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

// User is a management-plane user (never includes the password hash).
type User struct {
	ID          uint64     `json:"id"`
	Username    string     `json:"username"`
	DisplayName string     `json:"display_name"`
	Roles       []string   `json:"roles"`
	TOTPEnabled bool       `json:"totp_enabled"`
	Passkeys    int        `json:"passkeys" doc:"Number of registered passkeys"`
	Disabled    bool       `json:"disabled"`
	LockedUntil *time.Time `json:"locked_until,omitempty"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// Role is a named permission set.
type Role struct {
	ID          uint64   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Builtin     bool     `json:"builtin"`
	Permissions []string `json:"permissions"`
}

var usernameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{1,63}$`)

func isDup(err error) bool {
	var me *mysql.MySQLError
	return errors.As(err, &me) && me.Number == 1062
}

// SeedBuiltinRoles creates or refreshes the built-in roles.
func (s *Service) SeedBuiltinRoles(ctx context.Context) error {
	for _, r := range BuiltinRoles {
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO roles (name, description, builtin) VALUES (?,?,TRUE)
			 ON DUPLICATE KEY UPDATE description = VALUES(description), builtin = TRUE`, r.Name, r.Description); err != nil {
			return err
		}
		var id uint64
		if err := s.db.QueryRowContext(ctx, `SELECT id FROM roles WHERE name = ?`, r.Name).Scan(&id); err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM role_permissions WHERE role_id = ?`, id); err != nil {
			return err
		}
		for _, p := range r.Permissions {
			if _, err := s.db.ExecContext(ctx, `INSERT INTO role_permissions (role_id, permission) VALUES (?,?)`, id, string(p)); err != nil {
				return err
			}
		}
	}
	return nil
}

// UserCount returns the number of users.
func (s *Service) UserCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CreateUser creates a user with the given roles.
func (s *Service) CreateUser(ctx context.Context, username, displayName, password string, roles []string) (*User, error) {
	if !usernameRe.MatchString(username) {
		return nil, errors.New("username must be 2–64 characters: letters, digits, '.', '_' or '-'")
	}
	if err := CheckPolicy(password); err != nil {
		return nil, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT INTO users (username, display_name, password_hash) VALUES (?,?,?)`,
		username, strings.TrimSpace(displayName), hash)
	if err != nil {
		if isDup(err) {
			return nil, ErrConflict
		}
		return nil, err
	}
	id64, _ := res.LastInsertId()
	id := uint64(id64)
	if err := setRolesTx(ctx, tx, id, roles); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetUser(ctx, id)
}

func setRolesTx(ctx context.Context, tx *sql.Tx, userID uint64, roles []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_roles WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, r := range roles {
		var rid uint64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM roles WHERE name = ?`, r).Scan(&rid); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("unknown role %q", r)
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_roles (user_id, role_id) VALUES (?,?)`, userID, rid); err != nil {
			return err
		}
	}
	return nil
}

// GetUser returns one user.
func (s *Service) GetUser(ctx context.Context, id uint64) (*User, error) {
	us, err := s.listUsers(ctx, `WHERE u.id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(us) == 0 {
		return nil, ErrNotFound
	}
	return &us[0], nil
}

// ListUsers returns all users.
func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	// Service accounts are listed apart (ServiceAccounts).
	return s.listUsers(ctx, "WHERE u.kind = 'user'")
}

func (s *Service) listUsers(ctx context.Context, where string, args ...any) ([]User, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT u.id, u.username, u.display_name, u.totp_enabled,
		        (SELECT COUNT(*) FROM passkeys pk WHERE pk.user_id = u.id),
		        u.disabled, u.locked_until, u.last_login_at, u.created_at,
		        COALESCE(GROUP_CONCAT(r.name ORDER BY r.name SEPARATOR ','), '')
		   FROM users u
		   LEFT JOIN user_roles ur ON ur.user_id = u.id
		   LEFT JOIN roles r ON r.id = ur.role_id `+where+`
		  GROUP BY u.id ORDER BY u.username`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		var locked, last sql.NullTime
		var roles string
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.TOTPEnabled, &u.Passkeys, &u.Disabled, &locked, &last, &u.CreatedAt, &roles); err != nil {
			return nil, err
		}
		if locked.Valid && locked.Time.After(time.Now()) {
			u.LockedUntil = &locked.Time
		}
		if last.Valid {
			u.LastLoginAt = &last.Time
		}
		u.Roles = []string{}
		if roles != "" {
			u.Roles = strings.Split(roles, ",")
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UserUpdate holds optional changes to a user.
type UserUpdate struct {
	DisplayName *string
	Roles       []string // nil: unchanged
	Disabled    *bool
	Unlock      bool
}

// UpdateUser applies changes, refusing to remove the last administrator.
func (s *Service) UpdateUser(ctx context.Context, id uint64, u UserUpdate) (*User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = ? FOR UPDATE`, id).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, ErrNotFound
	}
	if u.DisplayName != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET display_name = ? WHERE id = ?`, strings.TrimSpace(*u.DisplayName), id); err != nil {
			return nil, err
		}
	}
	if u.Disabled != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET disabled = ? WHERE id = ?`, *u.Disabled, id); err != nil {
			return nil, err
		}
		if *u.Disabled {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
				return nil, err
			}
		}
	}
	if u.Unlock {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET locked_until = NULL, failed_logins = 0 WHERE id = ?`, id); err != nil {
			return nil, err
		}
	}
	if u.Roles != nil {
		if err := setRolesTx(ctx, tx, id, u.Roles); err != nil {
			return nil, err
		}
	}
	if err := checkAdminsTx(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetUser(ctx, id)
}

func checkAdminsTx(ctx context.Context, tx *sql.Tx) error {
	var n int
	err := tx.QueryRowContext(ctx,
		`SELECT COUNT(DISTINCT u.id) FROM users u
		   JOIN user_roles ur ON ur.user_id = u.id
		   JOIN role_permissions rp ON rp.role_id = ur.role_id
		  WHERE u.disabled = FALSE AND rp.permission = ?`, string(PermUsersManage)).Scan(&n)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrLastAdmin
	}
	return nil
}

// SetPassword sets a new password and ends the user's other sessions.
func (s *Service) SetPassword(ctx context.Context, id uint64, password string, keepSession []byte) error {
	if err := CheckPolicy(password); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash = ?, failed_logins = 0, locked_until = NULL WHERE id = ?`, hash, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if keepSession != nil {
		_, err = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id_hash <> ?`, id, keepSession)
	} else {
		_, err = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id)
	}
	return err
}

// VerifyUserPassword checks a user's current password (for re-authentication).
// Re-checks share the sign-in rate limit, so a stolen session can't be
// used to guess the password.
func (s *Service) VerifyUserPassword(ctx context.Context, id uint64, password string) (bool, error) {
	if !s.allow(fmt.Sprintf("verify:%d", id)) {
		return false, ErrRateLimited
	}
	var hash string
	if err := s.db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, id).Scan(&hash); err != nil {
		return false, err
	}
	return VerifyPassword(password, hash)
}

// DeleteUser deletes a user, refusing to remove the last administrator.
func (s *Service) DeleteUser(ctx context.Context, id uint64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := checkAdminsTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ListRoles returns all roles with permissions.
func (s *Service) ListRoles(ctx context.Context) ([]Role, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.id, r.name, r.description, r.builtin, COALESCE(GROUP_CONCAT(rp.permission ORDER BY rp.permission SEPARATOR ','), '')
		   FROM roles r LEFT JOIN role_permissions rp ON rp.role_id = r.id
		  GROUP BY r.id ORDER BY r.builtin DESC, r.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Role{}
	for rows.Next() {
		var r Role
		var perms string
		if err := rows.Scan(&r.ID, &r.Name, &r.Description, &r.Builtin, &perms); err != nil {
			return nil, err
		}
		r.Permissions = []string{}
		if perms != "" {
			r.Permissions = strings.Split(perms, ",")
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveRole creates (id 0) or updates a custom role.
func (s *Service) SaveRole(ctx context.Context, id uint64, name, description string, perms []string) (*Role, error) {
	for _, p := range perms {
		if !ValidPermission(Permission(p)) {
			return nil, fmt.Errorf("unknown permission %q", p)
		}
	}
	if !usernameRe.MatchString(name) {
		return nil, errors.New("role name must be 2–64 characters: letters, digits, '.', '_' or '-'")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if id == 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO roles (name, description) VALUES (?,?)`, name, description)
		if err != nil {
			if isDup(err) {
				return nil, ErrConflict
			}
			return nil, err
		}
		i, _ := res.LastInsertId()
		id = uint64(i)
	} else {
		var builtin bool
		if err := tx.QueryRowContext(ctx, `SELECT builtin FROM roles WHERE id = ?`, id).Scan(&builtin); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrNotFound
			}
			return nil, err
		}
		if builtin {
			return nil, ErrBuiltin
		}
		if _, err := tx.ExecContext(ctx, `UPDATE roles SET name = ?, description = ? WHERE id = ?`, name, description, id); err != nil {
			if isDup(err) {
				return nil, ErrConflict
			}
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM role_permissions WHERE role_id = ?`, id); err != nil {
			return nil, err
		}
	}
	for _, p := range perms {
		if _, err := tx.ExecContext(ctx, `INSERT INTO role_permissions (role_id, permission) VALUES (?,?)`, id, p); err != nil {
			return nil, err
		}
	}
	if err := checkAdminsTx(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	roles, err := s.ListRoles(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(roles, func(r Role) bool { return r.ID == id })
	if i < 0 {
		return nil, ErrNotFound
	}
	return &roles[i], nil
}

// DeleteRole deletes a custom role.
func (s *Service) DeleteRole(ctx context.Context, id uint64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var builtin bool
	if err := tx.QueryRowContext(ctx, `SELECT builtin FROM roles WHERE id = ?`, id).Scan(&builtin); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if builtin {
		return ErrBuiltin
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM roles WHERE id = ?`, id); err != nil {
		return err
	}
	if err := checkAdminsTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}
