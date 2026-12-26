package tlsutil

import (
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"strings"
	"sync"
	"time"
)

// SPKI is the SHA-256 of the DER SubjectPublicKeyInfo of a certificate, in
// the same colon-hex form as the certificate fingerprint. It names the KEY,
// not the certificate: a renewal that keeps the key keeps the SPKI, so a pin
// on it survives renewals (the fingerprint of the leaf does not).
func SPKI(c *x509.Certificate) string {
	sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	return formatHex(sum[:])
}

// SPKIOfDER is SPKI for a DER certificate.
func SPKIOfDER(der []byte) (string, error) {
	c, err := x509.ParseCertificate(der)
	if err != nil {
		return "", err
	}
	return SPKI(c), nil
}

// FingerprintOf is the leaf fingerprint (SHA-256 of the DER certificate),
// colon-hex uppercase.
func FingerprintOf(der []byte) string { return fingerprint(der) }

// NormPin normalises a fingerprint or SPKI given with or without colons,
// spaces or a "sha256:" prefix, in any case; "" stays "".
func NormPin(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	s = strings.TrimPrefix(strings.ToLower(s), "sha256:")
	var b strings.Builder
	for _, c := range s {
		switch {
		case c == ':' || c == ' ' || c == '-':
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
			b.WriteRune(c)
		default:
			return "", errors.New("a pin is the SHA-256 in hex")
		}
	}
	if b.Len() != 64 {
		return "", errors.New("a pin is 32 bytes (64 hex characters)")
	}
	return formatHex(mustHex(b.String())), nil
}

func mustHex(h string) []byte {
	out := make([]byte, len(h)/2)
	for i := range out {
		out[i] = hexNibble(h[2*i])<<4 | hexNibble(h[2*i+1])
	}
	return out
}

func hexNibble(c byte) byte {
	if c >= 'a' {
		return c - 'a' + 10
	}
	return c - '0'
}

func formatHex(sum []byte) string {
	const digits = "0123456789ABCDEF"
	var b strings.Builder
	for i, x := range sum {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteByte(digits[x>>4])
		b.WriteByte(digits[x&15])
	}
	return b.String()
}

// NextWindow is how long a client keeps a staged "next" key it has not yet
// seen served: after it the next pin is dropped and only the current one
// counts.
const NextWindow = 30 * 24 * time.Hour

// ErrPin means a server presented a key (or, for a legacy pin, a certificate)
// that is neither the pinned one nor the staged next one.
var ErrPin = errors.New("the node presented another TLS certificate than the one pinned")

// Pin is everything a client remembers about one server's certificate. A pin
// made before the SPKI existed has only Fingerprint; it learns the SPKI on
// the next successful pinned connection.
type Pin struct {
	// Fingerprint is the SHA-256 of the leaf last seen (display, and the whole pin of a legacy one).
	Fingerprint string `json:"fingerprint"`
	// SPKI is the SHA-256 of the pinned public key; empty for a legacy pin.
	SPKI string `json:"spki,omitempty"`
	// NextSPKI and NextFingerprint are the staged key: accepted next to the current one until it is seen served.
	NextSPKI        string    `json:"next_spki,omitempty"`
	NextFingerprint string    `json:"next_fingerprint,omitempty"`
	NextSince       time.Time `json:"next_since,omitzero"`
}

// Check decides on the leaf a server presented. ok says to accept; changed
// says the pin learned something and must be stored. Order:
//   - the staged next key: the server has activated it: promote it, and the
//     old key is refused from now on;
//   - the pinned SPKI (a renewed certificate with the same key passes);
//   - a legacy pin (no SPKI yet): the leaf fingerprint, which then teaches
//     the SPKI.
func (p *Pin) Check(der []byte, now time.Time) (ok, changed bool) {
	c, err := x509.ParseCertificate(der)
	if err != nil {
		return false, false
	}
	fp, sp := fingerprint(der), SPKI(c)
	if p.NextSPKI != "" && !p.NextSince.IsZero() && now.Sub(p.NextSince) > NextWindow {
		p.NextSPKI, p.NextFingerprint, p.NextSince = "", "", time.Time{}
		changed = true
	}
	if p.NextSPKI != "" && sp == p.NextSPKI {
		p.Fingerprint, p.SPKI = fp, sp
		p.NextSPKI, p.NextFingerprint, p.NextSince = "", "", time.Time{}
		return true, true
	}
	if p.SPKI != "" {
		if sp != p.SPKI {
			return false, changed
		}
		if p.Fingerprint != fp {
			p.Fingerprint, changed = fp, true
		}
		return true, changed
	}
	if p.Fingerprint != "" && fp == p.Fingerprint {
		p.SPKI = sp
		return true, true
	}
	return false, changed
}

// SetNext records a staged key (from the node's answer over the old,
// trusted channel).
func (p *Pin) SetNext(spki, fingerprint string, now time.Time) {
	p.NextSPKI, p.NextFingerprint, p.NextSince = spki, fingerprint, now
}

// Pinned is a Pin shared by the connections of one client: Verify is its
// tls.Config.VerifyPeerCertificate, and OnChange stores what it learned.
type Pinned struct {
	mu       sync.Mutex
	pin      Pin
	OnChange func(Pin)
	Now      func() time.Time
	// Err is what Verify answers for a refusal (default ErrPin): a product words it for its own users.
	Err error
}

func (x *Pinned) refuse() error {
	if x.Err != nil {
		return x.Err
	}
	return ErrPin
}

// NewPinned wraps a pin.
func NewPinned(p Pin, onChange func(Pin)) *Pinned { return &Pinned{pin: p, OnChange: onChange} }

// Verify is a tls.Config.VerifyPeerCertificate.
func (x *Pinned) Verify(raw [][]byte, _ [][]*x509.Certificate) error {
	if len(raw) == 0 {
		return x.refuse()
	}
	now := time.Now()
	if x.Now != nil {
		now = x.Now()
	}
	x.mu.Lock()
	ok, changed := x.pin.Check(raw[0], now)
	cur := x.pin
	x.mu.Unlock()
	if changed && x.OnChange != nil {
		x.OnChange(cur)
	}
	if !ok {
		return x.refuse()
	}
	return nil
}

// Pin is the current state.
func (x *Pinned) Pin() Pin {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.pin
}

// SetNext records the staged key.
func (x *Pinned) SetNext(spki, fingerprint string) {
	now := time.Now()
	if x.Now != nil {
		now = x.Now()
	}
	x.mu.Lock()
	x.pin.SetNext(spki, fingerprint, now)
	cur := x.pin
	x.mu.Unlock()
	if x.OnChange != nil {
		x.OnChange(cur)
	}
}
