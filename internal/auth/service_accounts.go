package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// Service accounts: users of kind "service". They have no password and
// can't sign in; their API tokens (owned by an administrator, optionally
// bound to source addresses) are their only credentials.

// User kinds.
const (
	KindUser    = "user"
	KindService = "service"
)

// TokenError says why a bearer token was refused.
type TokenError struct {
	// Reason: invalid, revoked, expired, source_not_allowed.
	Reason string
	// Username and Kind of the token's owner ("" when unknown).
	Username, Kind string
}

func (e *TokenError) Error() string {
	switch e.Reason {
	case "revoked":
		return "the API token was revoked"
	case "expired":
		return "the API token expired"
	case "source_not_allowed":
		return "the API token may not be used from this address"
	}
	return "invalid API token"
}

// Is makes every TokenError match ErrUnauthenticated.
func (e *TokenError) Is(target error) bool { return target == ErrUnauthenticated }

// ServiceAccount is a machine principal.
type ServiceAccount struct {
	ID          uint64     `json:"id"`
	Name        string     `json:"name" example:"provisioning-bot"`
	Description string     `json:"description"`
	Roles       []string   `json:"roles"`
	Disabled    bool       `json:"disabled"`
	CreatedAt   time.Time  `json:"created_at"`
	Tokens      []APIToken `json:"tokens"`
}

// CreateServiceAccount adds a service account with roles.
func (s *Service) CreateServiceAccount(ctx context.Context, name, description string, roles []string) (uint64, error) {
	if !usernameRe.MatchString(name) || len(name) > 64 {
		return 0, errors.New("name must be 2-64 characters: letters, digits, '.', '_' or '-'")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	// "!" is no valid hash: the account can never sign in with a password.
	res, err := tx.ExecContext(ctx, `INSERT INTO users (username, display_name, password_hash, kind, description) VALUES (?,?,?,?,?)`,
		name, name, "!", KindService, strings.TrimSpace(description))
	if err != nil {
		if isDup(err) {
			return 0, ErrConflict
		}
		return 0, err
	}
	id64, _ := res.LastInsertId()
	if err := setRolesTx(ctx, tx, uint64(id64), roles); err != nil {
		return 0, err
	}
	return uint64(id64), tx.Commit()
}

// ServiceAccounts lists the service accounts with their tokens.
func (s *Service) ServiceAccounts(ctx context.Context) ([]ServiceAccount, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT u.id, u.username, u.description, u.disabled, u.created_at,
		        COALESCE(GROUP_CONCAT(r.name ORDER BY r.name SEPARATOR ','), '')
		   FROM users u
		   LEFT JOIN user_roles ur ON ur.user_id = u.id
		   LEFT JOIN roles r ON r.id = ur.role_id
		  WHERE u.kind = 'service'
		  GROUP BY u.id ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	out := []ServiceAccount{}
	for rows.Next() {
		var a ServiceAccount
		var roles string
		if err := rows.Scan(&a.ID, &a.Name, &a.Description, &a.Disabled, &a.CreatedAt, &roles); err != nil {
			rows.Close()
			return nil, err
		}
		a.Roles = []string{}
		if roles != "" {
			a.Roles = strings.Split(roles, ",")
		}
		out = append(out, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		t, err := s.ListAPITokens(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Tokens = t
	}
	return out, nil
}

// ServiceAccount returns one service account.
func (s *Service) ServiceAccount(ctx context.Context, id uint64) (*ServiceAccount, error) {
	all, err := s.ServiceAccounts(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range all {
		if a.ID == id {
			return &a, nil
		}
	}
	return nil, ErrNotFound
}

// DeleteServiceAccount removes a service account and its tokens.
func (s *Service) DeleteServiceAccount(ctx context.Context, id uint64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE id = ? AND kind = 'service'`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DisableServiceAccount turns a service account off (its tokens stop
// working) and revokes its tokens.
func (s *Service) DisableServiceAccount(ctx context.Context, id uint64) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET disabled = TRUE WHERE id = ? AND kind = 'service'`, id); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE api_tokens SET revoked = TRUE WHERE user_id = ?`, id)
	return err
}

// SetServiceAccountDescription replaces a service account's description.
func (s *Service) SetServiceAccountDescription(ctx context.Context, id uint64, description string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET description = ? WHERE id = ? AND kind = 'service'`, strings.TrimSpace(description), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// MySQL reports 0 rows when the value is unchanged: check it exists.
		var k int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = ? AND kind = 'service'`, id).Scan(&k); err != nil {
			return err
		}
		if k == 0 {
			return ErrNotFound
		}
	}
	return nil
}

// EnableServiceAccount turns a service account back on (its revoked
// tokens stay revoked).
func (s *Service) EnableServiceAccount(ctx context.Context, id uint64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET disabled = FALSE WHERE id = ? AND kind = 'service'`, id)
	return err
}

// NormalizeSources checks a CIDR list (addresses become /32 or /128).
func NormalizeSources(in []string) ([]string, error) {
	out := []string{}
	for _, x := range in {
		x = strings.TrimSpace(x)
		if x == "" {
			continue
		}
		if p, err := netip.ParsePrefix(x); err == nil {
			out = append(out, p.Masked().String())
			continue
		}
		a, err := netip.ParseAddr(x)
		if err != nil {
			return nil, fmt.Errorf("%q is not an address or CIDR", x)
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()).String())
	}
	return out, nil
}

// sourceAllowed reports whether ip is in one of the CIDRs.
func sourceAllowed(cidrs []string, ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil && p.Contains(a) {
			return true
		}
	}
	return false
}

// TokenOptions are the optional parts of a new token.
type TokenOptions struct {
	// Perms restricts the token (nil: all of the owner's permissions).
	Perms   []Permission
	Expires *time.Time
	// AllowedSources binds the token to these CIDRs (nil: anywhere).
	AllowedSources []string
}

// CreateToken issues a token for userID with options.
func (s *Service) CreateToken(ctx context.Context, userID uint64, name string, o TokenOptions) (*CreatedToken, error) {
	for _, p := range o.Perms {
		if !ValidPermission(p) {
			return nil, fmt.Errorf("unknown permission %q", p)
		}
	}
	var src any
	if o.AllowedSources != nil {
		n, err := NormalizeSources(o.AllowedSources)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(n)
		src = string(b)
	}
	prefixRaw := make([]byte, 4)
	if _, err := rand.Read(prefixRaw); err != nil {
		return nil, err
	}
	prefix := hex.EncodeToString(prefixRaw)
	secret, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	full := tokenPrefix + prefix + "_" + secret
	var permJSON any
	if o.Perms != nil {
		b, _ := json.Marshal(o.Perms)
		permJSON = string(b)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO api_tokens (user_id, name, prefix, token_hash, permissions, expires_at, allowed_sources) VALUES (?,?,?,?,?,?,?)`,
		userID, name, prefix, hashToken(full), permJSON, o.Expires, src)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &CreatedToken{ID: uint64(id), Token: full, Prefix: prefix}, nil
}

// SetTokenSources replaces a token's allowed sources (nil: anywhere).
func (s *Service) SetTokenSources(ctx context.Context, tokenID uint64, sources []string) error {
	var src any
	if sources != nil {
		n, err := NormalizeSources(sources)
		if err != nil {
			return err
		}
		b, _ := json.Marshal(n)
		src = string(b)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE api_tokens SET allowed_sources = ? WHERE id = ?`, src, tokenID)
	return err
}

// SetTokenExpiry sets when a token stops working (for example a rotated
// token's grace period).
func (s *Service) SetTokenExpiry(ctx context.Context, tokenID uint64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE api_tokens SET expires_at = ? WHERE id = ?`, at.UTC(), tokenID)
	return err
}

// AuthenticateAPITokenFrom resolves a bearer token used from ip. Failures
// are *TokenError (which matches ErrUnauthenticated).
func (s *Service) AuthenticateAPITokenFrom(ctx context.Context, tok, ip string) (*Principal, error) {
	return s.authenticateAPIToken(ctx, tok, ip, true)
}

// VerifyStandbyToken resolves an API token against an HA standby's read-only
// replica: its use is not recorded, and failed attempts are rate limited per
// source address like a sign-in (ErrRateLimited).
func (s *Service) VerifyStandbyToken(ctx context.Context, tok, ip string) (*Principal, error) {
	if !s.allow("standby-token:" + ip) {
		return nil, ErrRateLimited
	}
	return s.authenticateAPIToken(ctx, tok, ip, false)
}

// authenticateAPIToken resolves a bearer token; touch records its use
// (never on an HA standby, whose database is a read-only replica).
func (s *Service) authenticateAPIToken(ctx context.Context, tok, ip string, touch bool) (*Principal, error) {
	if !strings.HasPrefix(tok, tokenPrefix) {
		return nil, &TokenError{Reason: "invalid"}
	}
	rest := strings.TrimPrefix(tok, tokenPrefix)
	i := strings.IndexByte(rest, '_')
	if i != 8 {
		return nil, &TokenError{Reason: "invalid"}
	}
	prefix := rest[:i]
	var (
		id, userID         uint64
		hash               []byte
		permJSON, srcJSON  sql.NullString
		expires            sql.NullTime
		revoked, disabled  bool
		username, userKind string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT t.id, t.user_id, t.token_hash, t.permissions, t.expires_at, t.revoked, t.allowed_sources, u.disabled, u.username, u.kind
		   FROM api_tokens t JOIN users u ON u.id = t.user_id
		  WHERE t.prefix = ?`, prefix).
		Scan(&id, &userID, &hash, &permJSON, &expires, &revoked, &srcJSON, &disabled, &username, &userKind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &TokenError{Reason: "invalid"}
	}
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(hash, hashToken(tok)) != 1 {
		return nil, &TokenError{Reason: "invalid"}
	}
	switch {
	case revoked || disabled:
		return nil, &TokenError{Reason: "revoked", Username: username, Kind: userKind}
	case expires.Valid && time.Now().After(expires.Time):
		return nil, &TokenError{Reason: "expired", Username: username, Kind: userKind}
	}
	if srcJSON.Valid {
		var cidrs []string
		if err := json.Unmarshal([]byte(srcJSON.String), &cidrs); err != nil || !sourceAllowed(cidrs, ip) {
			return nil, &TokenError{Reason: "source_not_allowed", Username: username, Kind: userKind}
		}
	}
	p, err := s.loadPrincipal(ctx, userID)
	if err != nil {
		return nil, err
	}
	p.Via, p.Kind, p.TokenID = "token", userKind, id
	if permJSON.Valid {
		var perms []Permission
		if err := json.Unmarshal([]byte(permJSON.String), &perms); err == nil {
			p.TokenPerms = perms
		}
	}
	if touch {
		_, _ = s.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ?, last_used_ip = ? WHERE id = ?`, time.Now().UTC(), ip, id)
	}
	return p, nil
}
