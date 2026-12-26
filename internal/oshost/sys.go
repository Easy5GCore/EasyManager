// Package oshost is EasyManager's own node's OS settings: the root side (hostjob kinds that write the host's files and
// run its tools) and the API side (reading the settings back, queueing a job). The renderers are EasyCore-HA's oscfg
// and this repository's oscfgx; nothing here decides a file's content.
//
// The API runs unprivileged: it queues a typed request (EasyCore-HA hostjob) and easymanager-upgrade.path starts
// "easymanagerctl hostjob process" as root, which runs the kind. The kinds are a closed registry; there is no generic
// exec. Each kind that can lock the operator out (net.mgmt, os.firewall, os.access) waits for a confirm and reverts
// on its own, also after a crash or a reboot (the hostjob revert timer and boot guard).
package oshost

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Sys is everything the kinds touch on the host. OSSys is the real one; the tests use an in-memory fake.
type Sys interface {
	// Read returns a file, fs.ErrNotExist when it is missing.
	Read(path string) ([]byte, error)
	// Write replaces a file atomically with the mode (the directory is created).
	Write(path string, data []byte, mode fs.FileMode) error
	// Remove deletes a file (a missing one is not an error).
	Remove(path string) error
	// Rename moves a file.
	Rename(from, to string) error
	// Size is the size of a file in bytes (0 when it does not exist).
	Size(path string) int64
	// Run runs a command and returns its combined output.
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// OSSys runs on the host.
type OSSys struct{}

func (OSSys) Read(p string) ([]byte, error) { return os.ReadFile(p) }

func (OSSys) Write(p string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

func (OSSys) Remove(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (OSSys) Rename(a, b string) error { return os.Rename(a, b) }

func (OSSys) Size(p string) int64 {
	fi, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return fi.Size()
}

func (OSSys) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, name, args...)
	c.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive", "LC_ALL=C")
	var b bytes.Buffer
	c.Stdout, c.Stderr = &b, &b
	err := c.Run()
	return b.Bytes(), err
}

func exists(s Sys, p string) bool {
	_, err := s.Read(p)
	return err == nil
}

func trim(b []byte) string { return strings.TrimSpace(string(b)) }
