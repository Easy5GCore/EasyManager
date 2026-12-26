package hapair

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// SystemdCreds is the key-encryption key sealed with the host's credential key
// (systemd-creds; the TPM when there is one), as the installer makes it.
type SystemdCreds struct {
	// Name is the credential's name (easymanager-kek) and Path its file.
	Name, Path string
}

// DefaultKEKPath is where the installer seals the key.
const DefaultKEKPath = "/etc/easymanager/credentials/easymanager-kek.cred"

// Read unseals the key.
func (s SystemdCreds) Read(ctx context.Context) ([]byte, error) {
	out, err := exec.CommandContext(ctx, "systemd-creds", "decrypt", "--name="+s.Name, s.Path, "-").Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("systemd-creds decrypt: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, err
	}
	return bytes.TrimSpace(out), nil
}

// Write seals kek (replacing the key in place: the old file is kept as
// <file>.pre-pair until the pairing succeeded, for a way back).
func (s SystemdCreds) Write(ctx context.Context, kek []byte) error {
	tmp := filepath.Join(filepath.Dir(s.Path), "."+filepath.Base(s.Path)+".new")
	cmd := exec.CommandContext(ctx, "systemd-creds", "encrypt", "--name="+s.Name, "-", tmp)
	cmd.Stdin = bytes.NewReader(kek)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("systemd-creds encrypt: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if _, err := os.Stat(s.Path + ".pre-pair"); errors.Is(err, os.ErrNotExist) {
		if b, err := os.ReadFile(s.Path); err == nil {
			_ = os.WriteFile(s.Path+".pre-pair", b, 0o600)
		}
	}
	return os.Rename(tmp, s.Path)
}
