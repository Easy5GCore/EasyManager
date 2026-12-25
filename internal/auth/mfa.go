package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/hotp"
)

// Two-factor sign-in. After the password, a user with a second factor gets
// an MFA ticket instead of a session; the ticket is redeemed with a passkey
// (preferred) or an authenticator-app code. Tickets and WebAuthn ceremony
// state live only in memory: an API restart means signing in again.

var (
	ErrMFAExpired  = errors.New("the sign-in attempt expired; enter your password again")
	ErrLastFactor  = errors.New("two-factor sign-in is required on this system: add another method before removing this one")
	ErrNoFactor    = errors.New("set up two-factor sign-in for your own account first")
	ErrSetupNeeded = errors.New("mfa_setup_required: set up two-factor sign-in to continue")
	ErrTOTPOn      = errors.New("the authenticator app is already on; turn it off first")
)

const (
	pendingTTL      = 5 * time.Minute
	pendingMax      = 10000 // tickets and registrations (after a password or in a session)
	signInMax       = 2000  // passkey-only sign-in flows (anyone can start one)
	mfaMaxAttempts  = 5
	policySetting   = "auth.policy"
	kindMFA         = "mfa"
	kindSignIn      = "signin"
	kindRegister    = "register"
	maxPasskeysUser = 10
)

// MFAChallenge is returned by Login when a second step is needed.
type MFAChallenge struct {
	Ticket       string    `json:"ticket" doc:"Redeem with a passkey or a one-time code"`
	Methods      []string  `json:"methods" doc:"Second steps that work on this host name, preferred first: passkey, totp"`
	PasskeyHosts []string  `json:"passkey_hosts" doc:"Host names the user has passkeys for"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// Policy is the system-wide sign-in policy.
type Policy struct {
	Require2FA    bool `json:"require_2fa" doc:"Every user must sign in with a passkey or an authenticator app. Users without one set it up at their next sign-in."`
	PasskeySignIn bool `json:"passkey_signin" doc:"Allow signing in with a passkey alone (no password). The passkey must verify the user (PIN or biometrics), so it counts as two factors."`
}

// DefaultPolicy is used until an administrator changes it.
var DefaultPolicy = Policy{PasskeySignIn: true}

type pending struct {
	kind     string
	userID   uint64
	rp       RP
	wa       *webauthn.SessionData
	expires  time.Time
	attempts int
}

func (s *Service) putPending(p *pending) (string, error) {
	tok, err := randomToken(32)
	if err != nil {
		return "", err
	}
	p.expires = time.Now().Add(pendingTTL)
	key := hex.EncodeToString(hashToken(tok))
	s.pmu.Lock()
	defer s.pmu.Unlock()
	now := time.Now()
	for k, v := range s.pending {
		if now.After(v.expires) {
			delete(s.pending, k)
		}
	}
	n, limit := 0, pendingMax
	if p.kind == kindSignIn {
		limit = signInMax
	}
	for _, v := range s.pending {
		if (v.kind == kindSignIn) == (p.kind == kindSignIn) {
			n++
		}
	}
	if n >= limit {
		return "", ErrRateLimited
	}
	s.pending[key] = p
	return tok, nil
}

// getPending returns the live entry for tok if it is of the given kind.
// The caller holds no lock afterwards; entries are only mutated under pmu.
func (s *Service) getPending(tok, kind string) (*pending, bool) {
	key := hex.EncodeToString(hashToken(tok))
	s.pmu.Lock()
	defer s.pmu.Unlock()
	p, ok := s.pending[key]
	if !ok || p.kind != kind {
		return nil, false
	}
	if time.Now().After(p.expires) {
		delete(s.pending, key)
		return nil, false
	}
	return p, true
}

// takePending removes and returns the entry (single use, atomically).
func (s *Service) takePending(tok, kind string) (*pending, bool) {
	key := hex.EncodeToString(hashToken(tok))
	s.pmu.Lock()
	defer s.pmu.Unlock()
	p, ok := s.pending[key]
	if !ok || p.kind != kind {
		return nil, false
	}
	delete(s.pending, key)
	if time.Now().After(p.expires) {
		return nil, false
	}
	return p, true
}

func (s *Service) dropPending(tok string) {
	s.pmu.Lock()
	delete(s.pending, hex.EncodeToString(hashToken(tok)))
	s.pmu.Unlock()
}

// countAttempt records a second-step attempt on an MFA ticket and reports
// whether another one is still allowed.
func (s *Service) countAttempt(tok string, p *pending) bool {
	s.pmu.Lock()
	p.attempts++
	n := p.attempts
	s.pmu.Unlock()
	if n > mfaMaxAttempts {
		s.dropPending(tok)
		return false
	}
	return true
}

// factors reports the user's second factors: TOTP and the host names it has
// passkeys for.
func (s *Service) factors(ctx context.Context, userID uint64) (totpOn bool, hosts []string, err error) {
	if err = s.db.QueryRowContext(ctx, `SELECT totp_enabled FROM users WHERE id = ?`, userID).Scan(&totpOn); err != nil {
		return false, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT rp_id FROM passkeys WHERE user_id = ? ORDER BY rp_id`, userID)
	if err != nil {
		return false, nil, err
	}
	defer rows.Close()
	hosts = []string{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return false, nil, err
		}
		hosts = append(hosts, h)
	}
	return totpOn, hosts, rows.Err()
}

func (s *Service) mfaChallenge(userID uint64, totpOn bool, hosts []string, rp RP) (*MFAChallenge, error) {
	ch := &MFAChallenge{Methods: []string{}, PasskeyHosts: hosts}
	for _, h := range hosts {
		if rp.ID != "" && h == rp.ID {
			ch.Methods = append(ch.Methods, "passkey")
			break
		}
	}
	if totpOn {
		ch.Methods = append(ch.Methods, "totp")
	}
	tok, err := s.putPending(&pending{kind: kindMFA, userID: userID, rp: rp})
	if err != nil {
		return nil, err
	}
	ch.Ticket = tok
	ch.ExpiresAt = time.Now().Add(pendingTTL).UTC()
	return ch, nil
}

// createSession starts a session for userID. mfa records whether the
// sign-in used a second factor.
func (s *Service) createSession(ctx context.Context, userID uint64, mfa bool, ip, ua string) (*LoginResult, error) {
	_, _ = s.db.ExecContext(ctx, `UPDATE users SET failed_logins = 0, locked_until = NULL, last_login_at = ? WHERE id = ?`, time.Now().UTC(), userID)
	tok, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	csrf := make([]byte, 32)
	if _, err := rand.Read(csrf); err != nil {
		return nil, err
	}
	csrfHex := hex.EncodeToString(csrf)
	exp := time.Now().UTC().Add(s.cfg.SessionTTL)
	if len(ua) > 255 {
		ua = ua[:255]
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id_hash, user_id, csrf_token, mfa_ok, ip, user_agent, expires_at) VALUES (?,?,?,?,?,?,?)`,
		hashToken(tok), userID, csrfHex, mfa, ip, ua, exp); err != nil {
		return nil, err
	}
	p, err := s.loadPrincipal(ctx, userID)
	if err != nil {
		return nil, err
	}
	p.Via = "session"
	p.SessionHash = hashToken(tok)
	p.CSRFToken = csrfHex
	if pol := s.Policy(ctx); pol.Require2FA && !mfa {
		p.MFASetupRequired = true
	}
	return &LoginResult{SessionToken: tok, Principal: p, ExpiresAt: exp}, nil
}

// checkUsable refuses disabled and locked accounts.
func (s *Service) checkUsable(ctx context.Context, userID uint64) error {
	var disabled bool
	var lockedUntil sql.NullTime
	if err := s.db.QueryRowContext(ctx, `SELECT disabled, locked_until FROM users WHERE id = ?`, userID).
		Scan(&disabled, &lockedUntil); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidCredentials
		}
		return err
	}
	if disabled {
		return ErrDisabled
	}
	if lockedUntil.Valid && lockedUntil.Time.After(time.Now()) {
		return ErrLocked
	}
	return nil
}

var totpOpts = hotp.ValidateOpts{Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}

// matchTOTPStep checks code against the time steps around now (±1, for
// clock skew) that are later than after, and returns the step it matched.
func matchTOTPStep(secret, code string, after int64) (int64, bool) {
	now := time.Now().Unix() / 30
	for step := now - 1; step <= now+1; step++ {
		if step <= after {
			continue
		}
		if ok, err := hotp.ValidateCustom(code, uint64(step), secret, totpOpts); err == nil && ok {
			return step, true
		}
	}
	return 0, false
}

// validTOTP checks a sign-in code and records its time step, so the same
// code can't be used again.
func (s *Service) validTOTP(ctx context.Context, userID uint64, code string) (bool, error) {
	var enc []byte
	var on bool
	var last sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT totp_secret_enc, totp_enabled, totp_last_step FROM users WHERE id = ?`, userID).
		Scan(&enc, &on, &last); err != nil {
		return false, err
	}
	if !on {
		return false, nil
	}
	secret, err := s.box.Open(fmt.Sprintf("user:%d:totp", userID), enc)
	if err != nil {
		return false, fmt.Errorf("decrypt totp secret: %w", err)
	}
	after := int64(-1)
	if last.Valid {
		after = last.Int64
	}
	step, ok := matchTOTPStep(string(secret), code, after)
	if !ok {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE users SET totp_last_step = ? WHERE id = ? AND (totp_last_step IS NULL OR totp_last_step < ?)`, step, userID, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// secondStepTOTP checks an authenticator-app code at sign-in. Every path
// shares one rate limit per user, and wrong codes count towards the
// account lockout like wrong passwords.
func (s *Service) secondStepTOTP(ctx context.Context, userID uint64, code string) error {
	if !s.allow(fmt.Sprintf("mfa:%d", userID)) {
		return ErrRateLimited
	}
	ok, err := s.validTOTP(ctx, userID, code)
	if err != nil {
		return err
	}
	if !ok {
		s.failedAttempt(ctx, userID)
		return ErrMFAInvalid
	}
	return nil
}

// failedAttempt counts a failed sign-in step and locks the account at the
// configured threshold.
func (s *Service) failedAttempt(ctx context.Context, userID uint64) {
	var failed int
	if err := s.db.QueryRowContext(ctx, `SELECT failed_logins FROM users WHERE id = ?`, userID).Scan(&failed); err != nil {
		return
	}
	failed++
	var lock any
	if s.cfg.LockoutAfter > 0 && failed >= s.cfg.LockoutAfter {
		lock = time.Now().UTC().Add(s.cfg.LockoutFor)
		failed = 0
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE users SET failed_logins = ?, locked_until = ? WHERE id = ?`, failed, lock, userID)
}

// FinishTOTPMFA redeems an MFA ticket with an authenticator-app code.
func (s *Service) FinishTOTPMFA(ctx context.Context, ticket, code, ip, ua string) (*LoginResult, error) {
	p, ok := s.getPending(ticket, kindMFA)
	if !ok {
		return nil, ErrMFAExpired
	}
	if !s.countAttempt(ticket, p) {
		return nil, ErrMFAExpired
	}
	if err := s.checkUsable(ctx, p.userID); err != nil {
		return nil, err
	}
	if err := s.secondStepTOTP(ctx, p.userID, code); err != nil {
		return nil, err
	}
	s.dropPending(ticket)
	return s.createSession(ctx, p.userID, true, ip, ua)
}

// MFAUser returns the username an MFA ticket belongs to (for audit).
func (s *Service) MFAUser(ctx context.Context, ticket string) string {
	p, ok := s.getPending(ticket, kindMFA)
	if !ok {
		return ""
	}
	var name string
	_ = s.db.QueryRowContext(ctx, `SELECT username FROM users WHERE id = ?`, p.userID).Scan(&name)
	return name
}

// failClosed is used when the stored policy can't be read: two-factor
// required, no passkey-only sign-in.
var failClosed = Policy{Require2FA: true}

// Policy returns the sign-in policy (cached; the default until set). If it
// can't be read, it fails closed and is read again on the next call.
func (s *Service) Policy(ctx context.Context) Policy {
	if p := s.policy.Load(); p != nil {
		return *p
	}
	pol := DefaultPolicy
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, policySetting).Scan(&raw)
	switch {
	case err == nil:
		if json.Unmarshal(raw, &pol) != nil {
			return failClosed
		}
	case errors.Is(err, sql.ErrNoRows):
	default:
		return failClosed
	}
	s.policy.Store(&pol)
	return pol
}

// SetPolicy stores the sign-in policy. Turning on Require2FA needs the
// caller to have a second factor, so an administrator can't shut
// themselves out by mistake.
func (s *Service) SetPolicy(ctx context.Context, callerID uint64, pol Policy) error {
	if pol.Require2FA {
		totpOn, hosts, err := s.factors(ctx, callerID)
		if err != nil {
			return err
		}
		if !totpOn && len(hosts) == 0 {
			return ErrNoFactor
		}
	}
	b, err := json.Marshal(pol)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`,
		policySetting, string(b)); err != nil {
		return err
	}
	s.policy.Store(&pol)
	return nil
}

// MarkSessionMFA records that the session's user now has a second factor
// (after enrolment), which lifts the setup-required restriction.
func (s *Service) MarkSessionMFA(ctx context.Context, sessionHash []byte) error {
	if sessionHash == nil {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET mfa_ok = TRUE WHERE id_hash = ?`, sessionHash)
	return err
}

// guardLastFactor refuses to remove the user's last second factor while
// the policy requires one. drop describes what is being removed.
func (s *Service) guardLastFactor(ctx context.Context, userID uint64, dropTOTP bool, dropPasskeyID uint64) error {
	if !s.Policy(ctx).Require2FA {
		return nil
	}
	var totpOn bool
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT u.totp_enabled, (SELECT COUNT(*) FROM passkeys p WHERE p.user_id = u.id AND p.id <> ?) FROM users u WHERE u.id = ?`,
		dropPasskeyID, userID).Scan(&totpOn, &n); err != nil {
		return err
	}
	if dropTOTP {
		totpOn = false
	}
	if !totpOn && n == 0 {
		return ErrLastFactor
	}
	return nil
}

// ResetMFA removes every second factor of a user and ends their sessions
// (administrator reset, or easymanagerctl on the host for a lost device).
func (s *Service) ResetMFA(ctx context.Context, userID uint64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE users SET totp_secret_enc = NULL, totp_enabled = FALSE, totp_last_step = NULL WHERE id = ?`, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE id = ?`, userID).Scan(&one); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// Security is a user's own sign-in methods.
type Security struct {
	TOTPEnabled bool      `json:"totp_enabled"`
	Passkeys    []Passkey `json:"passkeys"`
	Policy      Policy    `json:"policy"`
}

// Security returns the user's sign-in methods.
func (s *Service) Security(ctx context.Context, userID uint64) (*Security, error) {
	out := &Security{Policy: s.Policy(ctx)}
	if err := s.db.QueryRowContext(ctx, `SELECT totp_enabled FROM users WHERE id = ?`, userID).Scan(&out.TOTPEnabled); err != nil {
		return nil, err
	}
	pk, err := s.ListPasskeys(ctx, userID)
	if err != nil {
		return nil, err
	}
	out.Passkeys = pk
	return out, nil
}
