package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"os"
	"strings"
)

// setupHashPrefix marks a stored setup token that is a SHA-256, not the token.
const setupHashPrefix = "sha256:"

// ReadSetupTokenHash reads a preseeded setup token's hash (64 hex digits, the
// installer's setup_token_sha256) and returns it in the form SetupToken
// reports; ok is false when there is none or it is malformed.
func ReadSetupTokenHash(path string) (stored string, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	h := strings.ToLower(strings.TrimSpace(string(b)))
	if raw, err := hex.DecodeString(h); err != nil || len(raw) != sha256.Size {
		return "", false
	}
	return setupHashPrefix + h, true
}

// SetupTokenMatches compares the token a caller gave with the stored one: the
// token itself (a random one the node wrote), or "sha256:<hex>" of it (a
// preseeded one). Either way the comparison takes the same time.
func SetupTokenMatches(stored, given string) bool {
	if stored == "" || given == "" {
		return false
	}
	if h, ok := strings.CutPrefix(stored, setupHashPrefix); ok {
		sum := sha256.Sum256([]byte(given))
		return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(h)) == 1
	}
	return subtle.ConstantTimeCompare([]byte(given), []byte(stored)) == 1
}
