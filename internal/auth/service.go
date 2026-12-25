// Package auth implements users, roles, sessions, API tokens, TOTP and
// login rate limiting for the EasyManager management plane.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pquerna/otp/totp"
	"golang.org/x/time/rate"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/secrets"
)

// Errors returned by the service. Messages are safe to show to clients.
var (
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrMFARequired        = errors.New("a one-time code is required")
	ErrMFAInvalid         = errors.New("invalid one-time code")
	ErrLocked             = errors.New("account temporarily locked after repeated failures")
	ErrDisabled           = errors.New("account disabled")
	ErrRateLimited        = errors.New("too many login attempts; try again shortly")
	ErrUnauthenticated    = errors.New("not authenticated")
	ErrNotFound           = errors.New("not found")
	ErrConflict           = errors.New("already exists")
	ErrBuiltin            = errors.New("built-in roles cannot be changed or deleted")
	ErrLastAdmin          = errors.New("the last active administrator cannot be removed or disabled")
)

// Principal is the authenticated caller of a request.
type Principal struct {
	UserID      uint64
	Username    string
	DisplayName string
	Roles       []string
	Permissions map[Permission]bool
	Via         string // "session" | "token"
	SessionHash []byte
	CSRFToken   string
	TokenPerms  []Permission // non-nil: API token restricted to these
	// MFASetupRequired: the policy requires two-factor sign-in and this
	// session didn't use one. Only enrolment and sign-out are allowed.
	MFASetupRequired bool
	// Kind is the user's kind (KindUser or KindService); TokenID the API
	// token used (Via "token").
	Kind    string
	TokenID uint64
}

// Can reports whether the principal holds permission p.
func (p *Principal) Can(perm Permission) bool {
	if p == nil {
		return false
	}
	if p.TokenPerms != nil && !slices.Contains(p.TokenPerms, perm) {
		return false
	}
	return p.Permissions[perm]
}

// PermissionList returns the principal's effective permissions, sorted.
func (p *Principal) PermissionList() []string {
	out := make([]string, 0, len(p.Permissions))
	for k, v := range p.Permissions {
		if v && (p.TokenPerms == nil || slices.Contains(p.TokenPerms, k)) {
			out = append(out, string(k))
		}
	}
	slices.Sort(out)
	return out
}

// Service is the authentication service.
type Service struct {
	db  *sql.DB
	box *secrets.Box
	cfg appconfig.Auth

	mu       sync.Mutex
	limiters map[string]*limiterEntry

	pmu     sync.Mutex
	pending map[string]*pending // MFA tickets and WebAuthn ceremonies
	policy  atomic.Pointer[Policy]
}

type limiterEntry struct {
	l    *rate.Limiter
	seen time.Time
}

// NewService returns an auth service.
func NewService(db *sql.DB, box *secrets.Box, cfg appconfig.Auth) *Service {
	return &Service{db: db, box: box, cfg: cfg, limiters: map[string]*limiterEntry{}, pending: map[string]*pending{}}
}

func (s *Service) allow(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	e, ok := s.limiters[key]
	if !ok {
		per := s.cfg.LoginRatePerMin
		if per <= 0 {
			per = 10
		}
		e = &limiterEntry{l: rate.NewLimiter(rate.Every(time.Minute/time.Duration(per)), per)}
		s.limiters[key] = e
	}
	e.seen = now
	if len(s.limiters) > 10000 {
		for k, v := range s.limiters {
			if now.Sub(v.seen) > 10*time.Minute {
				delete(s.limiters, k)
			}
		}
	}
	return e.l.Allow()
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

// LoginResult is returned by Login.
type LoginResult struct {
	SessionToken string
	Principal    *Principal
	ExpiresAt    time.Time
	// MFA is set instead of a session when a second step is needed.
	MFA *MFAChallenge
}

// Login verifies the password. A user with a second factor gets an MFA
// challenge (or, with code, is checked against TOTP at once, for scripts);
// otherwise a session is created. rp is the request's passkey relying
// party (zero when passkeys don't work on the address used).
func (s *Service) Login(ctx context.Context, username, password, code string, rp RP, ip, ua string) (*LoginResult, error) {
	username = strings.TrimSpace(username)
	if !s.allow("ip:"+ip) || !s.allow("user:"+strings.ToLower(username)) {
		return nil, ErrRateLimited
	}
	var (
		id          uint64
		hash        string
		totpEnc     []byte
		totpEnabled bool
		disabled    bool
		failed      int
		lockedUntil sql.NullTime
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, password_hash, totp_secret_enc, totp_enabled, disabled, failed_logins, locked_until
		   FROM users WHERE username = ? AND kind = 'user'`, username).
		Scan(&id, &hash, &totpEnc, &totpEnabled, &disabled, &failed, &lockedUntil)
	if errors.Is(err, sql.ErrNoRows) {
		_, _ = VerifyPassword(password, dummyHash)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if lockedUntil.Valid && lockedUntil.Time.After(time.Now()) {
		return nil, ErrLocked
	}
	ok, err := VerifyPassword(password, hash)
	if err != nil {
		return nil, err
	}
	if !ok {
		failed++
		var lock any
		if s.cfg.LockoutAfter > 0 && failed >= s.cfg.LockoutAfter {
			lock = time.Now().UTC().Add(s.cfg.LockoutFor)
			failed = 0
		}
		_, _ = s.db.ExecContext(ctx, `UPDATE users SET failed_logins = ?, locked_until = ? WHERE id = ?`, failed, lock, id)
		return nil, ErrInvalidCredentials
	}
	if disabled {
		return nil, ErrDisabled
	}
	_, hosts, err := s.factors(ctx, id)
	if err != nil {
		return nil, err
	}
	if !totpEnabled && len(hosts) == 0 {
		return s.createSession(ctx, id, false, ip, ua)
	}
	if code != "" && totpEnabled {
		if err := s.secondStepTOTP(ctx, id, code); err != nil {
			return nil, err
		}
		return s.createSession(ctx, id, true, ip, ua)
	}
	ch, err := s.mfaChallenge(id, totpEnabled, hosts, rp)
	if err != nil {
		return nil, err
	}
	return &LoginResult{MFA: ch}, nil
}

// Authenticate resolves a session token to a principal.
func (s *Service) Authenticate(ctx context.Context, sessionToken string) (*Principal, error) {
	if sessionToken == "" {
		return nil, ErrUnauthenticated
	}
	h := hashToken(sessionToken)
	var (
		userID   uint64
		csrf     string
		mfaOK    bool
		lastSeen time.Time
		expires  time.Time
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT s.user_id, s.csrf_token, s.mfa_ok, s.last_seen_at, s.expires_at
		   FROM sessions s JOIN users u ON u.id = s.user_id
		  WHERE s.id_hash = ? AND u.disabled = FALSE`, h).Scan(&userID, &csrf, &mfaOK, &lastSeen, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if now.After(expires) || (s.cfg.SessionIdle > 0 && now.Sub(lastSeen) > s.cfg.SessionIdle) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, h)
		return nil, ErrUnauthenticated
	}
	if now.Sub(lastSeen) > 30*time.Second {
		_, _ = s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id_hash = ?`, now, h)
	}
	p, err := s.loadPrincipal(ctx, userID)
	if err != nil {
		return nil, err
	}
	p.Via = "session"
	p.SessionHash = h
	p.CSRFToken = csrf
	p.MFASetupRequired = !mfaOK && s.Policy(ctx).Require2FA
	return p, nil
}

// CheckCSRF compares the request's CSRF header with the session's token.
func CheckCSRF(p *Principal, header string) bool {
	if p == nil || p.Via != "session" {
		return true // API tokens are not ambient credentials
	}
	return header != "" && subtle.ConstantTimeCompare([]byte(header), []byte(p.CSRFToken)) == 1
}

// Logout deletes the session.
func (s *Service) Logout(ctx context.Context, p *Principal) error {
	if p == nil || p.SessionHash == nil {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, p.SessionHash)
	return err
}

// PurgeExpiredSessions removes expired sessions.
func (s *Service) PurgeExpiredSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, time.Now().UTC())
	return err
}

func (s *Service) loadPrincipal(ctx context.Context, userID uint64) (*Principal, error) {
	p := &Principal{UserID: userID, Permissions: map[Permission]bool{}}
	if err := s.db.QueryRowContext(ctx, `SELECT username, display_name FROM users WHERE id = ?`, userID).
		Scan(&p.Username, &p.DisplayName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUnauthenticated
		}
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.name, rp.permission FROM user_roles ur
		   JOIN roles r ON r.id = ur.role_id
		   LEFT JOIN role_permissions rp ON rp.role_id = r.id
		  WHERE ur.user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var role string
		var perm sql.NullString
		if err := rows.Scan(&role, &perm); err != nil {
			return nil, err
		}
		if !slices.Contains(p.Roles, role) {
			p.Roles = append(p.Roles, role)
		}
		if perm.Valid {
			p.Permissions[Permission(perm.String)] = true
		}
	}
	slices.Sort(p.Roles)
	return p, rows.Err()
}

// --- API tokens ---

const tokenPrefix = "emgr_"

// CreatedToken is returned once when a token is created.
type CreatedToken struct {
	ID     uint64 `json:"id"`
	Token  string `json:"token"`
	Prefix string `json:"prefix"`
}

// CreateAPIToken issues a token for userID. perms nil means "all of the
// user's permissions".
func (s *Service) CreateAPIToken(ctx context.Context, userID uint64, name string, perms []Permission, expires *time.Time) (*CreatedToken, error) {
	for _, p := range perms {
		if !ValidPermission(p) {
			return nil, fmt.Errorf("unknown permission %q", p)
		}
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
	if perms != nil {
		b, _ := json.Marshal(perms)
		permJSON = string(b)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO api_tokens (user_id, name, prefix, token_hash, permissions, expires_at) VALUES (?,?,?,?,?,?)`,
		userID, name, prefix, hashToken(full), permJSON, expires)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &CreatedToken{ID: uint64(id), Token: full, Prefix: prefix}, nil
}

// AuthenticateAPIToken resolves a bearer token used from an unknown
// address (tokens bound to sources are refused).
func (s *Service) AuthenticateAPIToken(ctx context.Context, tok string) (*Principal, error) {
	return s.AuthenticateAPITokenFrom(ctx, tok, "")
}

// APIToken is a token's metadata (never the token itself).
type APIToken struct {
	ID          uint64     `json:"id"`
	UserID      uint64     `json:"user_id"`
	Username    string     `json:"username"`
	Name        string     `json:"name"`
	Prefix      string     `json:"prefix"`
	Permissions []string   `json:"permissions,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	Revoked     bool       `json:"revoked"`
	// AllowedSources are the CIDRs the token may be used from (empty:
	// anywhere); LastUsedIP the last address it came from.
	AllowedSources []string `json:"allowed_sources" doc:"CIDRs the token may be used from; empty: anywhere"`
	LastUsedIP     string   `json:"last_used_ip,omitempty" required:"false"`
}

// ListAPITokens lists tokens; userID 0 lists all.
func (s *Service) ListAPITokens(ctx context.Context, userID uint64) ([]APIToken, error) {
	q := `SELECT t.id, t.user_id, u.username, t.name, t.prefix, t.permissions, t.created_at, t.expires_at, t.last_used_at, t.revoked,
	             t.allowed_sources, t.last_used_ip
	        FROM api_tokens t JOIN users u ON u.id = t.user_id`
	args := []any{}
	if userID != 0 {
		q += ` WHERE t.user_id = ?`
		args = append(args, userID)
	}
	q += ` ORDER BY t.id DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		var t APIToken
		var perms, srcs sql.NullString
		var exp, used sql.NullTime
		if err := rows.Scan(&t.ID, &t.UserID, &t.Username, &t.Name, &t.Prefix, &perms, &t.CreatedAt, &exp, &used, &t.Revoked, &srcs, &t.LastUsedIP); err != nil {
			return nil, err
		}
		t.AllowedSources = []string{}
		if srcs.Valid {
			_ = json.Unmarshal([]byte(srcs.String), &t.AllowedSources)
		}
		if perms.Valid {
			_ = json.Unmarshal([]byte(perms.String), &t.Permissions)
		}
		if exp.Valid {
			t.ExpiresAt = &exp.Time
		}
		if used.Valid {
			t.LastUsedAt = &used.Time
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeAPIToken revokes a token. If userID is non-zero, the token must
// belong to that user.
func (s *Service) RevokeAPIToken(ctx context.Context, id, userID uint64) error {
	q := `UPDATE api_tokens SET revoked = TRUE WHERE id = ?`
	args := []any{id}
	if userID != 0 {
		q += ` AND user_id = ?`
		args = append(args, userID)
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- TOTP ---

// TOTPEnrollment is returned when a user starts TOTP enrolment.
type TOTPEnrollment struct {
	Secret string `json:"secret"`
	URL    string `json:"otpauth_url"`
}

// BeginTOTP generates a new TOTP secret for the user. It is stored only
// after ConfirmTOTP succeeds.
func (s *Service) BeginTOTP(username string) (*TOTPEnrollment, error) {
	k, err := totp.Generate(totp.GenerateOpts{Issuer: "EasyManager", AccountName: username})
	if err != nil {
		return nil, err
	}
	return &TOTPEnrollment{Secret: k.Secret(), URL: k.URL()}, nil
}

// ConfirmTOTP validates code against secret and enables TOTP for the user.
// An app that is already on is never replaced: turn it off first.
func (s *Service) ConfirmTOTP(ctx context.Context, userID uint64, secret, code string) error {
	step, ok := matchTOTPStep(secret, code, -1)
	if !ok {
		return ErrMFAInvalid
	}
	enc, err := s.box.Seal(fmt.Sprintf("user:%d:totp", userID), []byte(secret))
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE users SET totp_secret_enc = ?, totp_enabled = TRUE, totp_last_step = ? WHERE id = ? AND totp_enabled = FALSE`,
		enc, step, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrTOTPOn
	}
	return nil
}

// DisableTOTP removes TOTP from the user (refused if it is their last
// second factor while the policy requires one).
func (s *Service) DisableTOTP(ctx context.Context, userID uint64) error {
	if err := s.guardLastFactor(ctx, userID, true, 0); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE users SET totp_secret_enc = NULL, totp_enabled = FALSE, totp_last_step = NULL WHERE id = ?`, userID)
	return err
}
