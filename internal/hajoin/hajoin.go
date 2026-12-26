// Package hajoin is how a node is added to an EasyManager pair: the new node
// shows a one-time join code, the node it joins proves it knows the code
// without sending it, and the pair's secrets travel sealed under a key made
// from the code. Nothing here is trusted without the code: the proofs bind
// the code to the new node's TLS certificate, so a man in the middle that
// does not hold the code is refused (no fingerprint has to be compared by
// hand, though the page shows it).
//
// The join code is a bearer secret with these limits: it is valid for a short
// time (default 15 minutes), it works once, and five wrong proofs burn it.
// Only a key derived from the code is stored (HKDF-SHA256 with a salt), never
// the code.
package hajoin

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/hkdf"
)

// Paths of the join exchange, under the state directory's ha directory.
const (
	// RecordFile holds the join code's key (API only).
	RecordFile = "join.json"
	// DefaultTTL is how long a join code is valid.
	DefaultTTL = 15 * time.Minute
	// MaxAttempts wrong proofs burn the code.
	MaxAttempts = 5
	// nonceTTL is how long a hello's nonce lives: the sealed message must follow within it.
	nonceTTL = time.Minute
)

// Errors of the join protocol.
var (
	ErrNoCode  = errors.New("this node has no join code (make one: it is valid for 15 minutes)")
	ErrExpired = errors.New("the join code has expired: make a new one")
	ErrBurnt   = errors.New("the join code is burnt (used, or five wrong proofs): make a new one")
	ErrProof   = errors.New("the join code does not match")
)

// Record is the join code's state on the node that shows it.
type Record struct {
	Created  time.Time `json:"created"`
	Expires  time.Time `json:"expires"`
	Salt     string    `json:"salt"`
	Key      string    `json:"key"` // hex: HKDF(code, salt)
	Attempts int       `json:"attempts"`
	Burnt    bool      `json:"burnt"`
	// ProgressUntil: after the code was used, the pairing's progress may be
	// asked (with a proof) until then.
	ProgressUntil time.Time `json:"progress_until,omitzero"`
	// WireGuardPrivate is this node's pair-link key, made with the code: the
	// pairing installs it. Never leaves the node.
	WireGuardPrivate string `json:"wireguard_private"`
	WireGuardPublic  string `json:"wireguard_public"`
}

// Offer is the node that shows a join code (the one that is added).
type Offer struct {
	Dir string
	// Now is the clock (time.Now when nil).
	Now func() time.Time
	// Fingerprint is this node's HTTPS certificate fingerprint, read at every
	// call (a renewed certificate follows).
	Fingerprint func() (string, error)
	// NewKey makes a WireGuard key pair (private, public).
	NewKey func() (string, string, error)

	mu     sync.Mutex
	nonces map[string]time.Time
}

func (o *Offer) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *Offer) path() string { return filepath.Join(o.Dir, RecordFile) }

// NewCode makes a code: 20 letters and digits in four groups, 100 bits.
func NewCode() (string, error) {
	var b [13]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:])[:20]
	return s[:5] + "-" + s[5:10] + "-" + s[10:15] + "-" + s[15:20], nil
}

// NormalizeCode upper-cases a typed code and drops separators and spaces.
func NormalizeCode(c string) string {
	c = strings.ToUpper(c)
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' || r == '\n' {
			return -1
		}
		return r
	}, c)
}

func deriveKey(code string, salt []byte) ([]byte, error) {
	k := make([]byte, 32)
	if _, err := io.ReadFull(hkdf.New(sha256.New, []byte(NormalizeCode(code)), salt, []byte("easymanager join v1")), k); err != nil {
		return nil, err
	}
	return k, nil
}

// Make creates a join code valid for ttl (DefaultTTL when 0), replacing any
// earlier one, and returns it with its expiry. The code is shown once.
func (o *Offer) Make(ttl time.Duration) (code string, expires time.Time, err error) {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if code, err = NewCode(); err != nil {
		return "", time.Time{}, err
	}
	salt := make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return "", time.Time{}, err
	}
	key, err := deriveKey(code, salt)
	if err != nil {
		return "", time.Time{}, err
	}
	priv, pub := "", ""
	if o.NewKey != nil {
		if priv, pub, err = o.NewKey(); err != nil {
			return "", time.Time{}, err
		}
	}
	now := o.now()
	rec := Record{Created: now.UTC(), Expires: now.Add(ttl).UTC(), Salt: hex.EncodeToString(salt), Key: hex.EncodeToString(key),
		WireGuardPrivate: priv, WireGuardPublic: pub}
	if err := o.save(rec); err != nil {
		return "", time.Time{}, err
	}
	o.mu.Lock()
	o.nonces = nil
	o.mu.Unlock()
	return code, rec.Expires, nil
}

func (o *Offer) save(r Record) error {
	if err := os.MkdirAll(o.Dir, 0o750); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(r, "", "  ")
	tmp := o.path() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, o.path())
}

// Load reads the record (ErrNoCode when there is none).
func (o *Offer) Load() (Record, error) {
	b, err := os.ReadFile(o.path())
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, ErrNoCode
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("%s: %w", o.path(), err)
	}
	return r, nil
}

// Revoke removes the join code.
func (o *Offer) Revoke() error {
	if err := os.Remove(o.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Info is what a page may show about the code (never the code).
type Info struct {
	Active    bool      `json:"active" doc:"A join code exists and can still be used"`
	Expires   time.Time `json:"expires,omitzero" doc:"When the code stops working"`
	Attempts  int       `json:"attempts" doc:"Wrong proofs so far (five burn the code)"`
	PublicKey string    `json:"wireguard_public_key,omitempty" doc:"This node's pair-link public key, made with the code"`
}

// Info reports the code's state.
func (o *Offer) Info() Info {
	r, err := o.Load()
	if err != nil {
		return Info{}
	}
	return Info{Active: !r.Burnt && o.now().Before(r.Expires), Expires: r.Expires, Attempts: r.Attempts, PublicKey: r.WireGuardPublic}
}

// usable loads the record and refuses an expired or burnt one.
func (o *Offer) usable() (Record, []byte, error) {
	r, err := o.Load()
	if err != nil {
		return r, nil, err
	}
	if r.Burnt {
		return r, nil, ErrBurnt
	}
	if !o.now().Before(r.Expires) {
		return r, nil, ErrExpired
	}
	key, err := hex.DecodeString(r.Key)
	if err != nil || len(key) != 32 {
		return r, nil, errors.New("join record: bad key")
	}
	return r, key, nil
}

func (o *Offer) wrong(r Record) {
	r.Attempts++
	if r.Attempts >= MaxAttempts {
		r.Burnt = true
		r.WireGuardPrivate = "" // the join request carries it to the helper
	}
	_ = o.save(r)
}

func mac(key []byte, parts ...string) string {
	h := hmac.New(sha256.New, key)
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func macEqual(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// HelloRequest opens the exchange (node a to the joining node).
type HelloRequest struct {
	Nonce string `json:"nonce" minLength:"16" maxLength:"64" doc:"A random nonce (hex) the caller makes"`
}

// HelloResponse proves the answering node knows the code: the MAC covers both
// nonces, the node's certificate fingerprint and its pair-link public key.
type HelloResponse struct {
	Nonce       string `json:"nonce" doc:"The joining node's nonce (hex)"`
	Fingerprint string `json:"fingerprint" doc:"The joining node's HTTPS certificate fingerprint, as it sees it"`
	PublicKey   string `json:"wireguard_public_key" doc:"The joining node's pair-link public key"`
	Salt        string `json:"salt" doc:"The code's public salt (hex)"`
	Hostname    string `json:"hostname"`
	Version     string `json:"version"`
	MAC         string `json:"mac" doc:"HMAC-SHA256 under the code's key over the nonces, fingerprint and public key"`
}

// Hello answers a hello: it proves this node knows the code. It fails when
// there is no usable code.
func (o *Offer) Hello(req HelloRequest, hostname, version string) (HelloResponse, error) {
	_, key, err := o.usable()
	if err != nil {
		return HelloResponse{}, err
	}
	if len(req.Nonce) < 16 || len(req.Nonce) > 64 {
		return HelloResponse{}, errors.New("a nonce of 16 to 64 characters is required")
	}
	fp, err := o.Fingerprint()
	if err != nil {
		return HelloResponse{}, err
	}
	r, _ := o.Load()
	nb := randHex(16)
	o.mu.Lock()
	if o.nonces == nil {
		o.nonces = map[string]time.Time{}
	}
	now := o.now()
	for k, t := range o.nonces {
		if now.Sub(t) > nonceTTL {
			delete(o.nonces, k)
		}
	}
	o.nonces[nb] = now
	o.mu.Unlock()
	return HelloResponse{Nonce: nb, Fingerprint: fp, PublicKey: r.WireGuardPublic, Salt: r.Salt, Hostname: hostname, Version: version,
		MAC: mac(key, "hello", req.Nonce, nb, fp, r.WireGuardPublic)}, nil
}

// VerifyHello checks a hello response against the code the caller typed and
// the fingerprint it saw on the TLS connection.
func VerifyHello(code, sentNonce, sawFingerprint string, resp HelloResponse) error {
	salt, err := hex.DecodeString(resp.Salt)
	if err != nil || len(salt) < 8 {
		return errors.New("the answer has no valid salt")
	}
	key, err := deriveKey(code, salt)
	if err != nil {
		return err
	}
	if resp.Fingerprint != sawFingerprint {
		return errors.New("the node's certificate is not the one it vouches for: something sits between this node and it")
	}
	if !macEqual(resp.MAC, mac(key, "hello", sentNonce, resp.Nonce, resp.Fingerprint, resp.PublicKey)) {
		return ErrProof
	}
	return nil
}

// Seal is a message sealed under the code's key.
type Seal struct {
	NonceA string `json:"nonce_a" doc:"The caller's hello nonce"`
	NonceB string `json:"nonce_b" doc:"The joining node's nonce from its hello answer: single use"`
	Box    string `json:"box" doc:"AES-256-GCM(JSON), base64, under a key from the join code, bound to both nonces"`
}

func boxKey(key []byte, purpose string) []byte {
	k := make([]byte, 32)
	_, _ = io.ReadFull(hkdf.New(sha256.New, key, nil, []byte("easymanager join box "+purpose)), k)
	return k
}

// SealJSON seals v for a node that knows the code.
func SealJSON(code, saltHex, purpose, nonceA, nonceB string, v any) (Seal, error) {
	salt, err := hex.DecodeString(saltHex)
	if err != nil {
		return Seal{}, err
	}
	key, err := deriveKey(code, salt)
	if err != nil {
		return Seal{}, err
	}
	pt, err := json.Marshal(v)
	if err != nil {
		return Seal{}, err
	}
	g, err := gcm(boxKey(key, purpose))
	if err != nil {
		return Seal{}, err
	}
	n := make([]byte, g.NonceSize())
	_, _ = rand.Read(n)
	ct := g.Seal(n, n, pt, []byte(purpose+"|"+nonceA+"|"+nonceB))
	return Seal{NonceA: nonceA, NonceB: nonceB, Box: base64.StdEncoding.EncodeToString(ct)}, nil
}

func gcm(k []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// Open opens a sealed message into v. The joining node's nonce is used up (a
// replay is refused), and a message that does not open counts as a wrong proof.
func (o *Offer) Open(purpose string, s Seal, v any) error {
	r, key, err := o.usable()
	if err != nil {
		return err
	}
	o.mu.Lock()
	t, ok := o.nonces[s.NonceB]
	delete(o.nonces, s.NonceB)
	o.mu.Unlock()
	if !ok || o.now().Sub(t) > nonceTTL {
		o.wrong(r)
		return errors.New("the exchange is not current: say hello again")
	}
	ct, err := base64.StdEncoding.DecodeString(s.Box)
	g, gerr := gcm(boxKey(key, purpose))
	if err != nil || gerr != nil || len(ct) < g.NonceSize() {
		o.wrong(r)
		return ErrProof
	}
	pt, err := g.Open(nil, ct[:g.NonceSize()], ct[g.NonceSize():], []byte(purpose+"|"+s.NonceA+"|"+s.NonceB))
	if err != nil {
		o.wrong(r)
		return ErrProof
	}
	return json.Unmarshal(pt, v)
}

// Used marks the code used (it works once) and allows the pairing's progress to
// be asked, with a proof, for the next hours.
func (o *Offer) Used() {
	if r, err := o.Load(); err == nil {
		r.Burnt = true
		r.WireGuardPrivate = "" // the join request carries it to the helper
		r.ProgressUntil = o.now().Add(3 * time.Hour).UTC()
		_ = o.save(r)
	}
}

// ProgressRequest asks how the pairing goes (node a to the joining node).
type ProgressRequest struct {
	Nonce string `json:"nonce" minLength:"16" maxLength:"64" doc:"A random nonce (hex) the caller makes"`
}

// SignedProgress is the joining node's pairing progress with a proof that the
// node that made it knows the code.
type SignedProgress struct {
	Progress json.RawMessage `json:"progress" doc:"The pairing's progress (the same document as GET /ha/pair/progress)"`
	MAC      string          `json:"mac" doc:"HMAC-SHA256 under the code's key over the nonce and the progress"`
}

// SignProgress signs payload (the progress document) for a caller that knows
// the code: after the code was used it still answers until ProgressUntil. Wrong
// callers learn nothing: the progress is only returned signed, and it holds no
// secret.
func (o *Offer) SignProgress(req ProgressRequest, payload json.RawMessage) (SignedProgress, error) {
	r, err := o.Load()
	if err != nil {
		return SignedProgress{}, err
	}
	if !o.now().Before(r.Expires) && !o.now().Before(r.ProgressUntil) {
		return SignedProgress{}, ErrExpired
	}
	key, err := hex.DecodeString(r.Key)
	if err != nil {
		return SignedProgress{}, err
	}
	return SignedProgress{Progress: payload, MAC: mac(key, "progress", req.Nonce, string(payload))}, nil
}

// VerifyProgress checks a signed progress against the code and the nonce sent.
func VerifyProgress(code, salt, nonce string, sp SignedProgress) error {
	sb, err := hex.DecodeString(salt)
	if err != nil {
		return err
	}
	key, err := deriveKey(code, sb)
	if err != nil {
		return err
	}
	if !macEqual(sp.MAC, mac(key, "progress", nonce, string(sp.Progress))) {
		return ErrProof
	}
	return nil
}

// NewNonce is a random nonce for a hello or a progress request.
func NewNonce() string { return randHex(16) }
