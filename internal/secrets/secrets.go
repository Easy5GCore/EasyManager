// Package secrets implements envelope encryption for data at rest
// (ADR-0015).
//
// A key-encryption key (KEK) is loaded from a systemd credential (encrypted
// at rest with systemd-creds, TPM-bound when available) or, in development,
// from a file. Each record gets a fresh data-encryption key (DEK). The DEK
// encrypts the record with AES-256-GCM, using the record identity as
// associated data, and the KEK wraps the DEK. Destroying a record's
// ciphertext destroys its DEK (crypto-shredding).
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	formatV1 = 0x01
	keyLen   = 32
	nonceLen = 12
	tagLen   = 16
)

// ErrNoKEK is returned when no key-encryption key is available.
var ErrNoKEK = errors.New("secrets: no key-encryption key available")

// Box encrypts and decrypts records with envelope encryption.
type Box struct {
	kek cipher.AEAD
}

// LoadKEK reads a 32-byte KEK (raw or hex) from the systemd credential
// directory ($CREDENTIALS_DIRECTORY/<credName>), or from file if set.
func LoadKEK(credName, file string) ([]byte, error) {
	var path string
	if dir := os.Getenv("CREDENTIALS_DIRECTORY"); dir != "" && credName != "" {
		p := filepath.Join(dir, credName)
		if _, err := os.Stat(p); err == nil {
			path = p
		}
	}
	if path == "" && file != "" {
		path = file
	}
	if path == "" {
		return nil, ErrNoKEK
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("secrets: read KEK: %w", err)
	}
	return parseKey(b)
}

// ParseKEK parses a KEK as LoadKEK does (raw or hex), for a key read from
// elsewhere (the high-availability controller unseals the installer's
// credential itself).
func ParseKEK(b []byte) ([]byte, error) { return parseKey(b) }

func parseKey(b []byte) ([]byte, error) {
	if len(b) == keyLen {
		return b, nil
	}
	s := strings.TrimSpace(string(b))
	if len(s) == keyLen*2 {
		k, err := hex.DecodeString(s)
		if err == nil {
			return k, nil
		}
	}
	return nil, fmt.Errorf("secrets: KEK must be %d raw bytes or %d hex characters", keyLen, keyLen*2)
}

// GenerateKEK returns a new random KEK encoded as hex (for provisioning).
func GenerateKEK() (string, error) {
	k := make([]byte, keyLen)
	if _, err := io.ReadFull(rand.Reader, k); err != nil {
		return "", err
	}
	return hex.EncodeToString(k), nil
}

// New returns a Box using kek.
func New(kek []byte) (*Box, error) {
	if len(kek) != keyLen {
		return nil, fmt.Errorf("secrets: KEK must be %d bytes", keyLen)
	}
	a, err := newGCM(kek)
	if err != nil {
		return nil, err
	}
	return &Box{kek: a}, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// Seal encrypts plaintext for the record identified by identity (for
// example "secret:logship.password" or "tsig:example.net").
func (b *Box) Seal(identity string, plaintext []byte) ([]byte, error) {
	dek := make([]byte, keyLen)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return nil, err
	}
	defer clear(dek)

	wrapNonce := make([]byte, nonceLen)
	if _, err := io.ReadFull(rand.Reader, wrapNonce); err != nil {
		return nil, err
	}
	wrapped := b.kek.Seal(nil, wrapNonce, dek, []byte("dek:"+identity))

	data, err := newGCM(dek)
	if err != nil {
		return nil, err
	}
	dataNonce := make([]byte, nonceLen)
	if _, err := io.ReadFull(rand.Reader, dataNonce); err != nil {
		return nil, err
	}
	ct := data.Seal(nil, dataNonce, plaintext, []byte("rec:"+identity))

	out := make([]byte, 0, 1+nonceLen+len(wrapped)+nonceLen+len(ct))
	out = append(out, formatV1)
	out = append(out, wrapNonce...)
	out = append(out, wrapped...)
	out = append(out, dataNonce...)
	out = append(out, ct...)
	return out, nil
}

// Open decrypts a value produced by Seal for the same identity.
func (b *Box) Open(identity string, sealed []byte) ([]byte, error) {
	wrappedLen := keyLen + tagLen
	if len(sealed) < 1+nonceLen+wrappedLen+nonceLen+tagLen || sealed[0] != formatV1 {
		return nil, errors.New("secrets: malformed ciphertext")
	}
	p := sealed[1:]
	wrapNonce, p := p[:nonceLen], p[nonceLen:]
	wrapped, p := p[:wrappedLen], p[wrappedLen:]
	dataNonce, ct := p[:nonceLen], p[nonceLen:]

	dek, err := b.kek.Open(nil, wrapNonce, wrapped, []byte("dek:"+identity))
	if err != nil {
		return nil, errors.New("secrets: cannot unwrap data key (wrong KEK or identity)")
	}
	defer clear(dek)
	data, err := newGCM(dek)
	if err != nil {
		return nil, err
	}
	pt, err := data.Open(nil, dataNonce, ct, []byte("rec:"+identity))
	if err != nil {
		return nil, errors.New("secrets: authentication failed")
	}
	return pt, nil
}
