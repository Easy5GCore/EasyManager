package api

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestSetupTokenMatches(t *testing.T) {
	sum := sha256.Sum256([]byte("manager-chosen-token"))
	h := hex.EncodeToString(sum[:])
	p := filepath.Join(t.TempDir(), "setup-token.sha256")
	if err := os.WriteFile(p, []byte(h+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stored, ok := ReadSetupTokenHash(p)
	if !ok {
		t.Fatal("hash not read")
	}
	for given, want := range map[string]bool{"manager-chosen-token": true, "wrong": false, "": false, h: false, "sha256:" + h: false} {
		if got := SetupTokenMatches(stored, given); got != want {
			t.Errorf("hashed: %q = %v", given, got)
		}
	}
	if !SetupTokenMatches("plain-token", "plain-token") || SetupTokenMatches("plain-token", "other") || SetupTokenMatches("", "") {
		t.Error("plain tokens")
	}
	for _, bad := range []string{"", "zz", h[:60]} {
		_ = os.WriteFile(p, []byte(bad), 0o600)
		if _, ok := ReadSetupTokenHash(p); ok {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, ok := ReadSetupTokenHash(filepath.Join(t.TempDir(), "none")); ok {
		t.Error("missing file accepted")
	}
}
