// Package hapair makes a pair out of two EasyManager nodes. It runs as root
// (the helper easymanagerctl ha process, started by a systemd path unit when
// the API queues a request): it writes a node's identity and the pair's keys,
// turns the live single node into node a of a pair while it keeps serving
// (Pair), makes a freshly installed node its standby (Join), and turns a node
// back into a single node (Leave).
//
// Every command is a list of steps. Each step is idempotent: run again, it
// finds what is done and goes on. A step list reports its progress to a Sink
// (the file the page reads). No secret is ever printed: files that hold one
// are named, never shown.
package hapair

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/hajoin"
	_ "github.com/Easy5GCore/EasyManager/internal/haprod" // the HA module's EasyManager names
)

// Units the pairing starts and restarts.
const (
	ControllerUnit = "easymanager-ha.service"
	APIUnit        = "easymanager-api.service"
)

// Fixed paths besides those of the packages the pairing writes for.
const (
	// WireGuardGroup may read the WireGuard key (networkd).
	WireGuardGroup = "systemd-network"
	// SetupTokenFile is the first-administrator token a node writes at install.
	SetupTokenFile = "/var/lib/easymanager/setup-token"
	// DefaultWebPort is the web UI's port when the configuration names none:
	// both nodes of a pair serve their web UI on the same port.
	DefaultWebPort = 8443
	// PeerPinFile is where each node keeps the fingerprint of its peer's HTTPS
	// certificate (proven by the join code), relative to the state directory.
	PeerPinFile = "ha/peer.pin"
)

// Host settings every HA node carries.
const (
	// SoftdogLoadFile asks systemd-modules-load for the softdog at boot. On
	// Ubuntu it loads nothing (the kernel package blacklists softdog): the
	// controller's unit loads it with an explicit modprobe at every start.
	SoftdogLoadFile = "/etc/modules-load.d/easymanager-ha-softdog.conf"
	// SoftdogOptionsFile sets its timeout: 45 s after the controller's last
	// feed the host reboots; nowayout=0 lets a clean stop disarm it.
	SoftdogOptionsFile = "/etc/modprobe.d/easymanager-ha-softdog.conf"
	// NoAutoUpgradeFile keeps unattended-upgrades away from what the pair
	// upgrades itself, one node at a time in maintenance mode.
	NoAutoUpgradeFile = "/etc/apt/apt.conf.d/51easymanager-ha-no-auto-upgrade"
)

const softdogLoad = "# EasyManager HA: the controller's softdog (a hung node reboots 45 s after\n" +
	"# the controller's last feed). Where the kernel package blacklists softdog\n" +
	"# (Ubuntu) this file loads nothing: easymanager-ha.service loads it.\nsoftdog\n"

const softdogOptions = "# EasyManager HA: reboot 45 s after the last feed; a clean controller stop\n" +
	"# disarms it (magic close, nowayout=0).\noptions softdog soft_margin=45 nowayout=0\n"

const noAutoUpgrade = "// EasyManager HA: never upgraded unattended. A pair upgrades these itself,\n" +
	"// one node at a time with the pair in maintenance mode.\n" +
	"Unattended-Upgrade::Package-Blacklist {\n    \"^frr\";\n    \"^mariadb\";\n    \"^galera\";\n    \"^easymanager\";\n};\n"

// Runner runs host commands.
type Runner interface {
	// Run returns the command's combined output.
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// ExecRunner runs commands on the host.
type ExecRunner struct{}

// Run runs name with args.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// DataSetup is the database side of a node (*hadb.DB).
type DataSetup interface {
	EnsureSecrets(ctx context.Context) error
	Install(ctx context.Context) (bool, error)
	ProvisionUsers(ctx context.Context) error
	Promote(ctx context.Context, forced bool) error
	// Release gives the database a single node's settings after the node left
	// its pair; the data stays.
	Release(ctx context.Context) error
}

// KEKStore reads and seals the key-encryption key.
type KEKStore interface {
	Read(ctx context.Context) ([]byte, error)
	Write(ctx context.Context, kek []byte) error
}

// NetApplier saves and applies this node's network settings (the same root
// helper as System > Network, without the confirm window: a pairing is run
// from the console or the page, and each node keeps its management address).
type NetApplier interface {
	// Effective is the network settings in force.
	Effective() (appconfig.Network, error)
	// Apply saves n and applies it; the node identity on disk decides the HA rendering.
	Apply(ctx context.Context, n appconfig.Network) error
}

// PeerClient is node a's side of the join protocol.
type PeerClient interface {
	// HelloAccept proves the code, then sends the sealed bundle.
	HelloAccept(ctx context.Context, b hajoin.Bundle) (hajoin.HelloResponse, error)
	// Hello only proves the code (the pre-check).
	Hello(ctx context.Context) (hajoin.HelloResponse, error)
	// Progress asks how the join goes on the peer.
	Progress(ctx context.Context, out any) error
}

// Env is the host the commands act on. NewEnv fills it for a real host; tests
// replace the parts and prefix every path with Root.
type Env struct {
	// Root prefixes every path ("" on a host).
	Root string
	Run  Runner
	Now  func() time.Time
	// Sleep waits (a fake in tests).
	Sleep func(ctx context.Context, d time.Duration)
	// Data returns the database side of a node.
	Data func(node hanode.Node) DataSetup
	KEK  KEKStore
	Net  NetApplier
	// Peer returns the client for the node at base (https://host:port) and the code.
	Peer func(base, code string) PeerClient
	// LocalAddrs lists this host's addresses; LinkAddrs one link's.
	LocalAddrs func() ([]netip.Addr, error)
	LinkAddrs  func(iface string) ([]netip.Addr, error)
	// Status reads the controller's published status (fresh: recent).
	Status func() (st ha.Status, fresh bool, err error)
	// GroupID resolves a group name; Chown changes a file's owner.
	GroupID func(name string) (int, error)
	Chown   func(path string, uid, gid int) error
	// Fingerprint is this node's HTTPS certificate fingerprint (nil: none).
	Fingerprint func() (string, error)
	// StateDir is /var/lib/easymanager (the peer's pin is kept under it).
	StateDir string
	// Version is this build's version: both nodes run the same.
	Version string
	// Sink receives the progress of a command (nil: none).
	Sink Sink
	// Timeouts (0: the defaults).
	ControllerWait time.Duration // the controller publishes the expected role
	SeedWait       time.Duration // the active node seeds a joining node
	LinkWait       time.Duration // networkd puts the addresses up
	PeerWait       time.Duration // the joining node finishes
}

// NewEnv is the environment of the real host.
func NewEnv(data func(hanode.Node) DataSetup, kek KEKStore, net NetApplier, status func() (ha.Status, bool, error), version string) *Env {
	return &Env{
		Run: ExecRunner{}, Now: time.Now, Sleep: sleepCtx, Data: data, KEK: kek, Net: net, Status: status, Version: version,
		Peer:       func(base, code string) PeerClient { return &hajoin.Client{Base: base, Code: code} },
		LocalAddrs: localAddrs, LinkAddrs: linkAddrs,
		GroupID: func(name string) (int, error) {
			g, err := user.LookupGroup(name)
			if err != nil {
				return -1, err
			}
			return strconv.Atoi(g.Gid)
		},
		Chown: os.Chown,
	}
}

func (e *Env) wait(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func localAddrs() ([]netip.Addr, error) {
	as, err := hostPrefixes()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, ps := range as {
		for _, p := range ps {
			out = append(out, p.Addr())
		}
	}
	return out, nil
}

func linkAddrs(iface string) ([]netip.Addr, error) {
	as, err := hostPrefixes()
	if err != nil {
		return nil, err
	}
	ps, ok := as[iface]
	if !ok {
		return nil, fmt.Errorf("no interface %s", iface)
	}
	var out []netip.Addr
	for _, p := range ps {
		out = append(out, p.Addr())
	}
	return out, nil
}

// ------------------------------------------------------------------ steps

// step is one idempotent step of a command.
type step struct {
	name string
	// disrupts says what the step interrupts on a live node, and for how long
	// ("" nothing).
	disrupts string
	do       func(ctx context.Context, r *run) error
}

// run is one execution of a command: the host operations every step goes
// through, and the progress it reports.
type run struct {
	env *Env
	rep *reporter
}

// runSteps runs the steps in order and stops at the first failure.
func (e *Env) runSteps(ctx context.Context, kind, title string, steps []step) error {
	rep := newReporter(e, kind, title, steps)
	r := &run{env: e, rep: rep}
	for i, s := range steps {
		rep.begin(i, s.disrupts)
		if err := s.do(ctx, r); err != nil {
			rep.fail(i, err)
			return fmt.Errorf("step %d (%s): %w", i+1, s.name, err)
		}
		rep.done(i)
	}
	rep.finish()
	return nil
}

func (r *run) note(format string, args ...any) { r.rep.note(fmt.Sprintf(format, args...)) }

// path is p on the host (under Root in tests).
func (r *run) path(p string) string {
	if r.env.Root == "" {
		return p
	}
	return filepath.Join(r.env.Root, p)
}

// writePin records the peer's certificate fingerprint.
func (r *run) writePin(fp string) error {
	if fp == "" {
		return nil
	}
	dir := r.env.StateDir
	if dir == "" {
		dir = "/var/lib/easymanager"
	}
	_, err := r.write(file{path: filepath.Join(dir, PeerPinFile), data: []byte(fp + "\n"), mode: 0o644})
	return err
}

func (r *run) read(p string) ([]byte, error) { return os.ReadFile(r.path(p)) }

func (r *run) exists(p string) bool {
	_, err := os.Lstat(r.path(p))
	return err == nil
}

// file is a file a step writes. Secret files are named, never shown.
type file struct {
	path  string
	data  []byte
	mode  os.FileMode
	group string // "" root
	// dirMode is the mode of a directory the write creates (0755 when 0).
	dirMode os.FileMode
}

// write makes the file exactly f (content, mode, group). It reports whether it
// changed anything.
func (r *run) write(f file) (bool, error) {
	p := r.path(f.path)
	group := f.group
	if group == "" {
		group = "root"
	}
	gid, err := r.env.GroupID(group)
	if err != nil {
		return false, fmt.Errorf("group %s: %w", group, err)
	}
	if cur, err := os.ReadFile(p); err == nil && bytes.Equal(cur, f.data) {
		if fi, err := os.Stat(p); err == nil && fi.Mode().Perm() == f.mode && fileGID(fi) == gid {
			r.note("unchanged %s", f.path)
			return false, nil
		}
	}
	dir := filepath.Dir(p)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		dm := f.dirMode
		if dm == 0 {
			dm = 0o755
		}
		if err := os.MkdirAll(dir, dm); err != nil {
			return false, err
		}
		if err := os.Chmod(dir, dm); err != nil {
			return false, err
		}
	}
	tmp := p + ".easymanager-new"
	if err := os.WriteFile(tmp, f.data, f.mode); err != nil {
		return false, err
	}
	if err := os.Chmod(tmp, f.mode); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	if err := r.env.Chown(tmp, 0, gid); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	r.note("wrote %s (%04o)", f.path, f.mode)
	return true, nil
}

// remove deletes a file when it exists.
func (r *run) remove(p string) (bool, error) {
	if !r.exists(p) {
		return false, nil
	}
	if err := os.Remove(r.path(p)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	r.note("removed %s", p)
	return true, nil
}

// cmd runs a host command.
func (r *run) cmd(ctx context.Context, name string, args ...string) (string, error) {
	out, err := r.env.Run.Run(ctx, name, args...)
	if err != nil {
		return out, err
	}
	r.note("ran: %s", strings.TrimSpace(name+" "+strings.Join(args, " ")))
	return out, nil
}

// query runs a command that only reads.
func (r *run) query(ctx context.Context, name string, args ...string) (string, error) {
	return r.env.Run.Run(ctx, name, args...)
}

// until polls cond every second until it reports done, for at most d.
func (r *run) until(ctx context.Context, d time.Duration, cond func() (bool, string, error)) error {
	deadline := r.env.Now().Add(d)
	last := ""
	for {
		done, why, err := cond()
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if why != last && why != "" {
			r.note("waiting: %s", why)
			last = why
		}
		if r.env.Now().After(deadline) {
			return fmt.Errorf("gave up after %s: %s", d, why)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.env.Sleep(ctx, time.Second)
	}
}

// isLocal reports whether a is configured on this host.
func (r *run) isLocal(a netip.Addr) (bool, error) {
	as, err := r.env.LocalAddrs()
	if err != nil {
		return false, err
	}
	return slices.Contains(as, a), nil
}

func (r *run) mustBeLocal(what string, a netip.Addr) error {
	ok, err := r.isLocal(a)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the %s address %s is not on this host: is this the right node?", what, a)
	}
	return nil
}

func fileGID(fi os.FileInfo) int {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Gid)
	}
	return -1
}
