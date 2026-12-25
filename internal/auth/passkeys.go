package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// Passkeys (WebAuthn). Each passkey is bound to the host name it was
// registered on (the relying party ID); the API decides which host names
// may be used (those in the GUI certificate).

var (
	ErrPasskey          = errors.New("the passkey could not be verified")
	ErrPasskeyHere      = errors.New("passkeys can't be used on this address")
	ErrTooManyPasskeys  = fmt.Errorf("a user can have at most %d passkeys", maxPasskeysUser)
	ErrPasskeySignInOff = errors.New("signing in with a passkey alone is turned off")
)

// RP is the WebAuthn relying party of a request: the host name the browser
// used and the page origin. The zero RP means passkeys don't work here.
type RP struct {
	ID     string
	Origin string
}

// Passkey describes a registered passkey (public data only).
type Passkey struct {
	ID         uint64     `json:"id"`
	Name       string     `json:"name"`
	RPID       string     `json:"rp_id" doc:"The host name the passkey works on"`
	Synced     bool       `json:"synced" doc:"Backed up by a passkey provider, so usable on the owner's other devices"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type waUser struct {
	id      uint64
	handle  []byte
	name    string
	display string
	creds   []webauthn.Credential
	rowIDs  []uint64
}

func (u *waUser) WebAuthnID() []byte                         { return u.handle }
func (u *waUser) WebAuthnName() string                       { return u.name }
func (u *waUser) WebAuthnDisplayName() string                { return u.display }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// ValidRPID reports whether name can be a passkey host name: localhost or
// a domain with at least two labels (not an IP address).
func ValidRPID(name string) error {
	return protocol.ValidateRPID(name)
}

func newWA(rp RP) (*webauthn.WebAuthn, error) {
	if rp.ID == "" {
		return nil, ErrPasskeyHere
	}
	return webauthn.New(&webauthn.Config{
		RPID:          rp.ID,
		RPDisplayName: "EasyManager",
		RPOrigins:     []string{rp.Origin},
		Timeouts: webauthn.TimeoutsConfig{
			Login:        webauthn.TimeoutConfig{Enforce: true, Timeout: 2 * time.Minute, TimeoutUVD: 2 * time.Minute},
			Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: 3 * time.Minute, TimeoutUVD: 3 * time.Minute},
		},
	})
}

func credHash(id []byte) []byte {
	h := sha256.Sum256(id)
	return h[:]
}

// loadWAUser loads a user and their passkeys for rpID. ensureHandle creates
// the random user handle on first use.
func (s *Service) loadWAUser(ctx context.Context, userID uint64, rpID string, ensureHandle bool) (*waUser, error) {
	u := &waUser{id: userID}
	if err := s.db.QueryRowContext(ctx, `SELECT username, display_name, webauthn_handle FROM users WHERE id = ?`, userID).
		Scan(&u.name, &u.display, &u.handle); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if u.display == "" {
		u.display = u.name
	}
	if len(u.handle) == 0 && ensureHandle {
		h := make([]byte, 32)
		if _, err := rand.Read(h); err != nil {
			return nil, err
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE users SET webauthn_handle = ? WHERE id = ? AND webauthn_handle IS NULL`, h, userID); err != nil {
			return nil, err
		}
		if err := s.db.QueryRowContext(ctx, `SELECT webauthn_handle FROM users WHERE id = ?`, userID).Scan(&u.handle); err != nil {
			return nil, err
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, credential FROM passkeys WHERE user_id = ? AND rp_id = ? ORDER BY id`, userID, rpID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var c webauthn.Credential
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("passkey %d: %w", id, err)
		}
		u.creds = append(u.creds, c)
		u.rowIDs = append(u.rowIDs, id)
	}
	return u, rows.Err()
}

func passkeyErr(err error) error {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		d := pe.Details
		if pe.DevInfo != "" {
			d += " (" + pe.DevInfo + ")"
		}
		return fmt.Errorf("%w: %s", ErrPasskey, d)
	}
	return fmt.Errorf("%w: %v", ErrPasskey, err)
}

// BeginPasskeyRegistration starts adding a passkey for userID on rp. It
// returns the creation options for navigator.credentials.create and a flow
// ID for FinishPasskeyRegistration.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, userID uint64, rp RP) (json.RawMessage, string, error) {
	wa, err := newWA(rp)
	if err != nil {
		return nil, "", err
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM passkeys WHERE user_id = ?`, userID).Scan(&n); err != nil {
		return nil, "", err
	}
	if n >= maxPasskeysUser {
		return nil, "", ErrTooManyPasskeys
	}
	u, err := s.loadWAUser(ctx, userID, rp.ID, true)
	if err != nil {
		return nil, "", err
	}
	excl := make([]protocol.CredentialDescriptor, 0, len(u.creds))
	for i := range u.creds {
		excl = append(excl, u.creds[i].Descriptor())
	}
	yes := true
	creation, sess, err := wa.BeginRegistration(u,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: &yes,
			UserVerification:   protocol.VerificationPreferred,
		}),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
		webauthn.WithExclusions(excl),
		webauthn.WithExtensions(webauthn.WithExtensionCredProps()),
	)
	if err != nil {
		return nil, "", passkeyErr(err)
	}
	opts, err := json.Marshal(creation)
	if err != nil {
		return nil, "", err
	}
	flow, err := s.putPending(&pending{kind: kindRegister, userID: userID, rp: rp, wa: sess})
	if err != nil {
		return nil, "", err
	}
	return opts, flow, nil
}

// FinishPasskeyRegistration verifies the authenticator's response and stores
// the passkey.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, userID uint64, flow string, rp RP, name string, response []byte) (*Passkey, error) {
	p, ok := s.takePending(flow, kindRegister)
	if !ok || p.userID != userID {
		return nil, ErrMFAExpired
	}
	if p.rp != rp {
		return nil, ErrPasskeyHere
	}
	wa, err := newWA(rp)
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return nil, passkeyErr(err)
	}
	u, err := s.loadWAUser(ctx, userID, rp.ID, false)
	if err != nil {
		return nil, err
	}
	cred, err := wa.CreateCredential(u, *p.wa, parsed)
	if err != nil {
		return nil, passkeyErr(err)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Passkey"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO passkeys (user_id, credential_hash, rp_id, name, credential) VALUES (?,?,?,?,?)`,
		userID, credHash(cred.ID), rp.ID, name, string(raw))
	if err != nil {
		if isDup(err) {
			return nil, ErrConflict
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Passkey{ID: uint64(id), Name: name, RPID: rp.ID, Synced: cred.Flags.BackupState, CreatedAt: time.Now().UTC()}, nil
}

// ListPasskeys returns the user's passkeys.
func (s *Service) ListPasskeys(ctx context.Context, userID uint64) ([]Passkey, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, rp_id, credential, created_at, last_used_at FROM passkeys WHERE user_id = ? ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Passkey{}
	for rows.Next() {
		var pk Passkey
		var raw []byte
		var last sql.NullTime
		if err := rows.Scan(&pk.ID, &pk.Name, &pk.RPID, &raw, &pk.CreatedAt, &last); err != nil {
			return nil, err
		}
		var c webauthn.Credential
		if json.Unmarshal(raw, &c) == nil {
			pk.Synced = c.Flags.BackupState
		}
		if last.Valid {
			pk.LastUsedAt = &last.Time
		}
		out = append(out, pk)
	}
	return out, rows.Err()
}

// RenamePasskey renames one of the user's passkeys.
func (s *Service) RenamePasskey(ctx context.Context, userID, id uint64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 64 {
		return errors.New("the name must be 1 to 64 characters")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE passkeys SET name = ? WHERE id = ? AND user_id = ?`, name, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var one int
		if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM passkeys WHERE id = ? AND user_id = ?`, id, userID).Scan(&one); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
	}
	return nil
}

// DeletePasskey removes one of the user's passkeys.
func (s *Service) DeletePasskey(ctx context.Context, userID, id uint64) error {
	if err := s.guardLastFactor(ctx, userID, false, id); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM passkeys WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// usedPasskey stores the updated counter and flags after a sign-in.
func (s *Service) usedPasskey(ctx context.Context, u *waUser, cred *webauthn.Credential) error {
	if cred.Authenticator.CloneWarning {
		return fmt.Errorf("%w: the signature counter went backwards (a cloned authenticator?)", ErrPasskey)
	}
	for i := range u.creds {
		if !bytes.Equal(u.creds[i].ID, cred.ID) {
			continue
		}
		raw, err := json.Marshal(cred)
		if err != nil {
			return err
		}
		_, err = s.db.ExecContext(ctx, `UPDATE passkeys SET credential = ?, last_used_at = ? WHERE id = ?`,
			string(raw), time.Now().UTC(), u.rowIDs[i])
		return err
	}
	return ErrPasskey
}

// PasskeyMFAOptions returns the request options for the second step of a
// password sign-in, limited to the user's passkeys for rp.
func (s *Service) PasskeyMFAOptions(ctx context.Context, ticket string, rp RP) (json.RawMessage, error) {
	p, ok := s.getPending(ticket, kindMFA)
	if !ok {
		return nil, ErrMFAExpired
	}
	wa, err := newWA(rp)
	if err != nil {
		return nil, err
	}
	u, err := s.loadWAUser(ctx, p.userID, rp.ID, false)
	if err != nil {
		return nil, err
	}
	if len(u.creds) == 0 {
		return nil, fmt.Errorf("%w: no passkey of this account works on %s", ErrPasskeyHere, rp.ID)
	}
	assertion, sess, err := wa.BeginLogin(u, webauthn.WithUserVerification(protocol.VerificationPreferred))
	if err != nil {
		return nil, passkeyErr(err)
	}
	s.pmu.Lock()
	p.wa, p.rp = sess, rp
	s.pmu.Unlock()
	return json.Marshal(assertion)
}

// FinishPasskeyMFA redeems an MFA ticket with a passkey assertion.
func (s *Service) FinishPasskeyMFA(ctx context.Context, ticket string, rp RP, response []byte, ip, ua string) (*LoginResult, error) {
	p, ok := s.getPending(ticket, kindMFA)
	if !ok {
		return nil, ErrMFAExpired
	}
	s.pmu.Lock()
	sess, prp := p.wa, p.rp
	p.wa = nil // one assertion per set of options
	s.pmu.Unlock()
	if sess == nil || prp != rp {
		return nil, fmt.Errorf("%w: request the passkey options first", ErrPasskey)
	}
	if !s.countAttempt(ticket, p) {
		return nil, ErrMFAExpired
	}
	wa, err := newWA(rp)
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return nil, passkeyErr(err)
	}
	u, err := s.loadWAUser(ctx, p.userID, rp.ID, false)
	if err != nil {
		return nil, err
	}
	cred, err := wa.ValidateLogin(u, *sess, parsed)
	if err != nil {
		return nil, passkeyErr(err)
	}
	if err := s.usedPasskey(ctx, u, cred); err != nil {
		return nil, err
	}
	s.dropPending(ticket)
	if err := s.checkUsable(ctx, p.userID); err != nil {
		return nil, err
	}
	return s.createSession(ctx, p.userID, true, ip, ua)
}

// PasskeySignInOptions starts a sign-in with a passkey alone: the browser
// offers the passkeys it has for rp, and the passkey must verify the user.
func (s *Service) PasskeySignInOptions(ctx context.Context, rp RP, ip string) (json.RawMessage, string, error) {
	if !s.Policy(ctx).PasskeySignIn {
		return nil, "", ErrPasskeySignInOff
	}
	if !s.allow("ip:" + ip) {
		return nil, "", ErrRateLimited
	}
	wa, err := newWA(rp)
	if err != nil {
		return nil, "", err
	}
	assertion, sess, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", passkeyErr(err)
	}
	opts, err := json.Marshal(assertion)
	if err != nil {
		return nil, "", err
	}
	flow, err := s.putPending(&pending{kind: kindSignIn, rp: rp, wa: sess})
	if err != nil {
		return nil, "", err
	}
	return opts, flow, nil
}

// FinishPasskeySignIn verifies a passkey-only sign-in and starts a session.
func (s *Service) FinishPasskeySignIn(ctx context.Context, flow string, rp RP, response []byte, ip, ua string) (*LoginResult, error) {
	if !s.Policy(ctx).PasskeySignIn {
		return nil, ErrPasskeySignInOff
	}
	p, ok := s.takePending(flow, kindSignIn)
	if !ok {
		return nil, ErrMFAExpired
	}
	if p.rp != rp {
		return nil, ErrPasskeyHere
	}
	wa, err := newWA(rp)
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return nil, passkeyErr(err)
	}
	var found *waUser
	handler := func(_, userHandle []byte) (webauthn.User, error) {
		var id uint64
		if err := s.db.QueryRowContext(ctx, `SELECT id FROM users WHERE webauthn_handle = ?`, userHandle).Scan(&id); err != nil {
			return nil, ErrPasskey
		}
		u, err := s.loadWAUser(ctx, id, rp.ID, false)
		if err != nil {
			return nil, err
		}
		found = u
		return u, nil
	}
	_, cred, err := wa.ValidatePasskeyLogin(handler, *p.wa, parsed)
	if err != nil {
		return nil, passkeyErr(err)
	}
	if found == nil {
		return nil, ErrPasskey
	}
	if err := s.checkUsable(ctx, found.id); err != nil {
		return nil, err
	}
	if err := s.usedPasskey(ctx, found, cred); err != nil {
		return nil, err
	}
	return s.createSession(ctx, found.id, true, ip, ua)
}
