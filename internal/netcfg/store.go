package netcfg

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
)

// Directories. The exchange directory is writable by the API (settings and
// requests in, the helper's state out). The private directory is the helper's
// alone (root): what it restores from is never reachable by the API user.
const (
	DefaultPrivateDir = "/var/lib/easymanager-net"
	UnitName          = "easymanager-network-revert"
	DefaultRevert     = 120 * time.Second
)

// Request is what the API asks the helper to do.
type Request struct {
	ID     string    `json:"id"`
	Action string    `json:"action"` // apply, confirm, revert
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at"`
}

// Actions of a Request.
const (
	ActionApply   = "apply"
	ActionConfirm = "confirm"
	ActionRevert  = "revert"
)

// Result is one helper action's outcome.
type Result struct {
	ID      string    `json:"id"`
	Action  string    `json:"action"`
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	Status  string    `json:"status"` // applied, pending_confirm, confirmed, reverted, failed
	Error   string    `json:"error,omitempty"`
	Changed []string  `json:"changed"`
	Kept    []string  `json:"kept"`
	Message string    `json:"message,omitempty"`
}

// Pending is an apply waiting for its confirm.
type Pending struct {
	ID       string    `json:"id"`
	Deadline time.Time `json:"deadline"`
}

// State is state.json: what the helper last did and what waits for a confirm.
type State struct {
	Last    *Result  `json:"last,omitempty"`
	Pending *Pending `json:"pending,omitempty"`
	// Applied: a network is applied (confirmed, or applied without a confirm).
	Applied bool `json:"applied"`
	// AppliedSettings are the settings that are applied now (the GUI compares the saved ones to them).
	AppliedSettings *appconfig.Network `json:"applied_settings,omitempty"`
}

// Store is the exchange directory (/var/lib/easymanager/network).
type Store struct{ Dir string }

// NewStore returns the store under the state directory.
func NewStore(stateDir string) *Store { return &Store{Dir: filepath.Join(stateDir, "network")} }

func (s *Store) settingsPath() string { return filepath.Join(s.Dir, "settings.json") }
func (s *Store) requestPath() string  { return filepath.Join(s.Dir, "request.json") }
func (s *Store) statePath() string    { return filepath.Join(s.Dir, "state.json") }

// readRegular reads a regular file only (never through a symlink).
func readRegular(p string) ([]byte, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", p)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

func writeAtomic(p string, b []byte, mode os.FileMode) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Saved returns the settings saved from the GUI, if any.
func (s *Store) Saved() (appconfig.Network, bool, error) {
	b, err := readRegular(s.settingsPath())
	if errors.Is(err, os.ErrNotExist) {
		return appconfig.Network{}, false, nil
	}
	if err != nil {
		return appconfig.Network{}, false, err
	}
	var n appconfig.Network
	if err := json.Unmarshal(b, &n); err != nil {
		return appconfig.Network{}, false, fmt.Errorf("settings.json: %w", err)
	}
	return n.Normalized(), true, nil
}

// Effective is the network to apply and show: what the GUI saved, else the
// configuration file's network section.
func (s *Store) Effective(cfg appconfig.Config) (appconfig.Network, error) {
	n, ok, err := s.Saved()
	if err != nil {
		return cfg.Network.Normalized(), err
	}
	if ok {
		return n, nil
	}
	return cfg.Network.Normalized(), nil
}

// Save stores validated settings (the API validates; the helper validates again).
func (s *Store) Save(n appconfig.Network) error {
	if err := os.MkdirAll(s.Dir, 0o750); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(n.Normalized(), "", "  ")
	return writeAtomic(s.settingsPath(), b, 0o640)
}

// ErrBusy: a request is waiting for the helper.
var ErrBusy = errors.New("a network request is still waiting for the helper")

// Submit writes a request for the helper (the path unit starts it).
func (s *Store) Submit(action, by string, now time.Time) (Request, error) {
	if err := os.MkdirAll(s.Dir, 0o750); err != nil {
		return Request{}, err
	}
	if _, err := os.Lstat(s.requestPath()); err == nil {
		return Request{}, ErrBusy
	}
	r := Request{ID: newID(), Action: action, By: by, At: now.UTC()}
	b, _ := json.Marshal(r)
	return r, writeAtomic(s.requestPath(), b, 0o640)
}

// TakeRequest reads and removes the waiting request (the helper).
func (s *Store) TakeRequest() (*Request, error) {
	b, err := readRegular(s.requestPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	_ = os.Remove(s.requestPath())
	if err != nil {
		return nil, err
	}
	var r Request
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("request.json: %w", err)
	}
	return &r, nil
}

// Waiting reports a request the helper has not taken yet.
func (s *Store) Waiting() bool {
	_, err := os.Lstat(s.requestPath())
	return err == nil
}

// State reads state.json (empty when the helper has not run).
func (s *Store) State() (State, error) {
	var st State
	b, err := readRegular(s.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(b, &st)
}

// WriteState stores state.json (the helper). It is world-readable inside the
// exchange directory; it holds no secret.
func (s *Store) WriteState(st State) error {
	if err := os.MkdirAll(s.Dir, 0o750); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	return writeAtomic(s.statePath(), b, 0o644)
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// NewID returns a fresh request id.
func NewID() string { return newID() }
