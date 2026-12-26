// Package selfupgrade is EasyManager upgrading itself: the API cannot do it (it runs unprivileged and the install
// restarts it), so it queues a typed request through EasyCore-HA's hostjob envelope and a root path unit
// (easymanager-upgrade.path) starts "easymanagerctl hostjob process", which runs the installer of the staged release
// in a transient unit that outlives the API's restart. The same pattern as the network and pairing helpers.
//
// Two kinds, a closed registry (no generic exec):
//
//	release.install   back up the running binaries (and the database, when asked), run the staged release's
//	                  "install.sh --yes --upgrade --offline --job ID", wait until the API answers and reports the new
//	                  version; when it does not, put the old binaries back and restart
//	release.rollback  put the previous release's binaries back (and the safety backup, when asked)
//
// The job files (<dir>/<id>.req.json, .state.json) are the record: they survive the API restart, and GET
// /system/upgrade reads them.
package selfupgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/release"
)

// Job kinds.
const (
	KindInstall  = "release.install"
	KindRollback = "release.rollback"
)

// ProductName names the transient units (easymanager-job-<id>).
const ProductName = "easymanager"

// Errors the API maps.
var (
	ErrNoRelease  = errors.New("that release is not in this node's release store")
	ErrNoPrevious = errors.New("there is no previous release to roll back to")
	ErrBusy       = errors.New("an upgrade or rollback is running already")
)

// InstallArgs are the arguments of release.install.
type InstallArgs struct {
	Version       string `json:"version"`
	Dir           string `json:"dir"`
	SafetyBackup  bool   `json:"safety_backup"`
	ExpectCurrent string `json:"expect_current,omitempty"`
}

// RollbackArgs are the arguments of release.rollback.
type RollbackArgs struct {
	RestoreBackup bool `json:"restore_backup"`
}

// UpgradeResult is a finished job's result.
type UpgradeResult struct {
	From         string `json:"from,omitempty"`
	To           string `json:"to"`
	SafetyBackup string `json:"safety_backup,omitempty"`
	RolledBack   bool   `json:"rolled_back,omitempty"`
}

// Env is everything the kinds touch outside their own files (fakes in tests).
type Env struct {
	// BinDir holds the binaries (default /usr/bin); Bins are their names.
	BinDir string
	Bins   []string
	// StateDir holds the previous binaries and the safety backup (/var/lib/easymanager/upgrade).
	StateDir string
	// Releases is the release store's root (/var/lib/easymanager/releases): an install runs only from <Releases>/manager/<version>.
	Releases string
	// Database is the name dumped for the safety backup ("" none).
	Database string
	// Exec runs a command in dir with stdin and returns its combined output.
	Exec func(ctx context.Context, dir string, stdin io.Reader, name string, args ...string) ([]byte, error)
	// Health answers nil when the API serves; Version is the version it runs.
	Health  func(ctx context.Context) error
	Version func(ctx context.Context) (string, error)
	// Restart restarts the API unit.
	Restart func(ctx context.Context) error
	// HealthTimeout bounds the wait after the install (default 3 minutes); Poll its interval (default 2 s).
	HealthTimeout, Poll time.Duration
	Sleep               func(time.Duration)
	// Extend adds more kinds to the registry (EasyManager's OS settings, internal/oshost): one job directory, one root helper.
	Extend func(*hostjob.Registry)
}

func (e *Env) bins() []string {
	if len(e.Bins) > 0 {
		return e.Bins
	}
	return []string{"easymanager-api", "easymanagerctl"}
}

func (e *Env) binDir() string {
	if e.BinDir != "" {
		return e.BinDir
	}
	return "/usr/bin"
}

func (e *Env) sleep(d time.Duration) {
	if e.Sleep != nil {
		e.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (e *Env) prevDir() string { return filepath.Join(e.StateDir, "previous") }

// StagedDir is where a version of EasyManager is unpacked.
func (e *Env) StagedDir(version string) string { return filepath.Join(e.Releases, "manager", version) }

// Validate checks the install arguments (the API and the executor both do).
func (e *Env) validateInstall(raw json.RawMessage) error {
	var a InstallArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	if err := release.ValidVersion(a.Version); err != nil {
		return err
	}
	if a.Dir != e.StagedDir(a.Version) {
		return fmt.Errorf("dir must be the release store's directory of %s", a.Version)
	}
	if a.ExpectCurrent != "" {
		return release.ValidVersion(a.ExpectCurrent)
	}
	return nil
}

// Registry is the closed set of kinds the helper runs.
func (e *Env) Registry() *hostjob.Registry {
	r := hostjob.NewRegistry()
	r.MustRegister(hostjob.Kind{Name: KindInstall, Validate: e.validateInstall, Run: e.runInstall, Settle: e.settleInstall,
		Lock: "release.install", Timeout: 40 * time.Minute, Detach: true})
	r.MustRegister(hostjob.Kind{Name: KindRollback, Validate: hostjob.Typed[RollbackArgs, *RollbackArgs](), Run: e.runRollback, Settle: e.settleRollback,
		Lock: "release.install", Timeout: 20 * time.Minute, Detach: true})
	if e.Extend != nil {
		e.Extend(r)
	}
	return r
}

// Validate makes RollbackArgs a hostjob.Validator.
func (*RollbackArgs) Validate() error { return nil }

func (e *Env) copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// backupBinaries keeps the running binaries as the previous release.
func (e *Env) backupBinaries(version string) error {
	d := e.prevDir()
	if err := os.RemoveAll(d); err != nil {
		return err
	}
	if err := os.MkdirAll(d, 0o750); err != nil {
		return err
	}
	for _, b := range e.bins() {
		if err := e.copyFile(filepath.Join(e.binDir(), b), filepath.Join(d, b)); err != nil {
			return fmt.Errorf("backing up %s: %w", b, err)
		}
	}
	return os.WriteFile(filepath.Join(d, "VERSION"), []byte(version+"\n"), 0o640)
}

// PreviousVersion is the release the node can roll back to ("" when there is none).
func (e *Env) PreviousVersion() string {
	b, err := os.ReadFile(filepath.Join(e.prevDir(), "VERSION"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (e *Env) restoreBinaries() error {
	if e.PreviousVersion() == "" {
		return ErrNoPrevious
	}
	for _, b := range e.bins() {
		if err := e.copyFile(filepath.Join(e.prevDir(), b), filepath.Join(e.binDir(), b)); err != nil {
			return fmt.Errorf("restoring %s: %w", b, err)
		}
	}
	return nil
}

func (e *Env) dumpDatabase(ctx context.Context) (string, error) {
	if e.Database == "" {
		return "", nil
	}
	out, err := e.Exec(ctx, "", nil, "mariadb-dump", "--single-transaction", "--databases", e.Database)
	if err != nil {
		return "", fmt.Errorf("the safety backup of the database failed: %w: %s", err, tail(string(out)))
	}
	p := filepath.Join(e.prevDir(), "db.sql")
	if err := os.WriteFile(p, out, 0o600); err != nil {
		return "", err
	}
	return p, nil
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 600 {
		s = "..." + s[len(s)-600:]
	}
	return s
}

// waitFor waits until the API serves and runs version.
func (e *Env) waitFor(ctx context.Context, version string) error {
	timeout, poll := e.HealthTimeout, e.Poll
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}
	if poll <= 0 {
		poll = 2 * time.Second
	}
	var last error
	for waited := time.Duration(0); ; waited += poll {
		if err := e.Health(ctx); err != nil {
			last = err
		} else if v, err := e.Version(ctx); err != nil {
			last = err
		} else if v != version {
			last = fmt.Errorf("the API runs %s, not %s", v, version)
		} else {
			return nil
		}
		if waited >= timeout {
			return fmt.Errorf("the API did not come back on %s within %s: %w", version, timeout, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		e.sleep(poll)
	}
}

func logLines(c *hostjob.Call, out []byte) {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			c.Logf("%s", l)
		}
	}
}

func (e *Env) runInstall(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	var a InstallArgs
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return nil, err
	}
	from, err := e.Version(ctx)
	if err != nil {
		return nil, fmt.Errorf("the running version cannot be read: %w", err)
	}
	if a.ExpectCurrent != "" && from != a.ExpectCurrent {
		return nil, fmt.Errorf("this node runs %s, not the %s the request expected: nothing was changed", from, a.ExpectCurrent)
	}
	if _, err := os.Stat(filepath.Join(a.Dir, "install.sh")); err != nil {
		return nil, fmt.Errorf("%w: install.sh is missing in %s", ErrNoRelease, a.Dir)
	}
	c.Report("backing up the running release", 10)
	if err := e.backupBinaries(from); err != nil {
		return nil, fmt.Errorf("nothing was changed: %w", err)
	}
	res := UpgradeResult{From: from, To: a.Version}
	if a.SafetyBackup {
		p, err := e.dumpDatabase(ctx)
		if err != nil {
			return nil, fmt.Errorf("nothing was changed: %w", err)
		}
		res.SafetyBackup = p
	}
	c.Report("running install.sh", 30)
	out, err := e.Exec(ctx, a.Dir, nil, "./install.sh", "--yes", "--upgrade", "--offline", "--job", c.ID)
	logLines(c, out)
	if err == nil {
		c.Report("waiting for the API on "+a.Version, 80)
		err = e.waitFor(ctx, a.Version)
	}
	if err != nil {
		c.Logf("the install failed: %v; putting %s back", err, from)
		res.RolledBack = true
		if rerr := e.restoreBinaries(); rerr != nil {
			return nil, fmt.Errorf("%w; and putting the old release back failed: %v", err, rerr)
		}
		if rerr := e.Restart(ctx); rerr != nil {
			return nil, fmt.Errorf("%w; the old release is back but the API did not restart: %v", err, rerr)
		}
		if werr := e.waitFor(ctx, from); werr != nil {
			return nil, fmt.Errorf("%w; the old release is back but the API does not answer: %v", err, werr)
		}
		return nil, fmt.Errorf("%w; the node is back on %s", err, from)
	}
	b, _ := json.Marshal(res)
	return b, nil
}

// settleInstall decides a job whose unit has gone: the version the API reports tells.
func (e *Env) settleInstall(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	var a InstallArgs
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return nil, err
	}
	v, err := e.Version(ctx)
	if err != nil {
		return nil, err
	}
	if v != a.Version {
		return nil, fmt.Errorf("the job was interrupted and the node runs %s, not %s", v, a.Version)
	}
	b, _ := json.Marshal(UpgradeResult{To: a.Version})
	return b, nil
}

func (e *Env) runRollback(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	var a RollbackArgs
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return nil, err
	}
	to := e.PreviousVersion()
	if to == "" {
		return nil, ErrNoPrevious
	}
	from, _ := e.Version(ctx)
	c.Report("putting "+to+" back", 30)
	if err := e.restoreBinaries(); err != nil {
		return nil, err
	}
	if a.RestoreBackup {
		p := filepath.Join(e.prevDir(), "db.sql")
		f, err := os.Open(p)
		if err != nil {
			return nil, fmt.Errorf("there is no safety backup to restore: %w", err)
		}
		defer f.Close()
		c.Report("restoring the safety backup", 50)
		if out, err := e.Exec(ctx, "", f, "mariadb"); err != nil {
			return nil, fmt.Errorf("restoring the safety backup failed: %w: %s", err, tail(string(out)))
		}
	}
	c.Report("restarting the API", 70)
	if err := e.Restart(ctx); err != nil {
		return nil, err
	}
	if err := e.waitFor(ctx, to); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(UpgradeResult{From: from, To: to})
	return b, nil
}

func (e *Env) settleRollback(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	to := e.PreviousVersion()
	v, err := e.Version(ctx)
	if err != nil {
		return nil, err
	}
	if to == "" || v != to {
		return nil, fmt.Errorf("the rollback was interrupted and the node runs %s", v)
	}
	b, _ := json.Marshal(UpgradeResult{To: to})
	return b, nil
}
