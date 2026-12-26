package netcfg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
)

// Helper is the root side: it renders EasyManager's network files from the
// settings, applies them, and reverts them when a change is not confirmed in
// time. The hand-edit rule of the ePDG kit applies: each written file has a
// copy of what was written (a .base); a live file that differs from it was
// edited by hand and is kept, with the new version written as <file>.new.
type Helper struct {
	// Root prefixes every target path (empty in production; a test directory).
	Root string
	// Private is the helper's own directory (base copies, backups).
	Private string
	Store   *Store
	Exec    Exec
	Clock   Clock
	// Hostname is the FRR host name.
	Hostname string
	// Settings returns the network to apply.
	Settings func() (appconfig.Network, error)
	// Listen is the web UI's listen address (host or host:port): the transit
	// interface must not hold it.
	Listen string
	// Self and ConfigPath start the automatic revert (this program, its -config).
	Self       string
	ConfigPath string
	// HA returns the node's pair identity and role (nil: a single node). It is
	// read at every apply, so the files carry the role the host is in.
	HA func() (*HA, error)
	// RevertAfter is how long an applied change waits for its confirm.
	RevertAfter time.Duration
}

// ApplyOptions tune an apply.
type ApplyOptions struct {
	// Adopt replaces files this helper never wrote (kept as <file>.pre-kit).
	Adopt bool
	// NoConfirm skips the automatic revert (the installer, at the console).
	NoConfirm bool
}

func (h *Helper) abs(p string) string  { return filepath.Join(h.Root, p) }
func (h *Helper) base(p string) string { return filepath.Join(h.Private, "base", p) }
func (h *Helper) revertAfter() time.Duration {
	if h.RevertAfter > 0 {
		return h.RevertAfter
	}
	return DefaultRevert
}

func readOpt(p string) (b []byte, exists bool, err error) {
	b, err = os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return b, err == nil, err
}

// backup is one apply's rollback record.
type backup struct {
	h       *Helper
	dir     string
	Entries []backupEntry `json:"entries"`
	seen    map[string]bool
}

type backupEntry struct {
	Path       string `json:"path"`
	Existed    bool   `json:"existed"`
	Mode       uint32 `json:"mode"`
	Group      string `json:"group,omitempty"`
	BaseExists bool   `json:"base_existed"`
}

func (h *Helper) newBackup(id string) *backup {
	b := &backup{h: h, dir: filepath.Join(h.Private, "backup", id), seen: map[string]bool{}}
	_ = os.MkdirAll(b.dir, 0o700)
	return b
}

func (b *backup) save(p string) error {
	if b.seen[p] {
		return nil
	}
	b.seen[p] = true
	e := backupEntry{Path: p, Mode: 0o644}
	live, ex, err := readOpt(b.h.abs(p))
	if err != nil {
		return err
	}
	if ex {
		e.Existed = true
		if fi, err := os.Stat(b.h.abs(p)); err == nil {
			e.Mode = uint32(fi.Mode().Perm())
		}
		if err := putFile(filepath.Join(b.dir, "files", p), live, 0o600); err != nil {
			return err
		}
	}
	bs, bex, err := readOpt(b.h.base(p))
	if err != nil {
		return err
	}
	if bex {
		e.BaseExists = true
		if err := putFile(filepath.Join(b.dir, "base", p), bs, 0o600); err != nil {
			return err
		}
	}
	b.Entries = append(b.Entries, e)
	m, _ := json.MarshalIndent(b, "", "  ")
	return os.WriteFile(filepath.Join(b.dir, "manifest.json"), m, 0o600)
}

func putFile(p string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, b, mode)
}

func (h *Helper) setGroup(p, group string) {
	if group == "" {
		return
	}
	if g, err := user.LookupGroup(group); err == nil {
		if gid, err := strconv.Atoi(g.Gid); err == nil {
			_ = os.Chown(h.abs(p), 0, gid)
		}
	}
}

// restore puts the files of a backup back.
func (b *backup) restore() (changed []string, err error) {
	var errs []error
	for i := len(b.Entries) - 1; i >= 0; i-- {
		e := b.Entries[i]
		live := b.h.abs(e.Path)
		if e.Existed {
			c, rerr := os.ReadFile(filepath.Join(b.dir, "files", e.Path))
			if rerr != nil {
				errs = append(errs, rerr)
				continue
			}
			if cur, ex, _ := readOpt(live); !ex || string(cur) != string(c) {
				changed = append(changed, e.Path)
			}
			errs = append(errs, putFile(live, c, os.FileMode(e.Mode)))
			b.h.setGroup(e.Path, e.Group)
		} else if _, ex, _ := readOpt(live); ex {
			errs = append(errs, os.Remove(live))
			changed = append(changed, e.Path)
		}
		if e.BaseExists {
			c, rerr := os.ReadFile(filepath.Join(b.dir, "base", e.Path))
			if rerr == nil {
				errs = append(errs, putFile(b.h.base(e.Path), c, 0o600))
			}
		} else {
			_ = os.Remove(b.h.base(e.Path))
		}
	}
	sort.Strings(changed)
	return changed, errors.Join(errs...)
}

func loadBackup(h *Helper, id string) (*backup, error) {
	b := &backup{h: h, dir: filepath.Join(h.Private, "backup", id)}
	m, err := os.ReadFile(filepath.Join(b.dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("no backup %s to restore: %w", id, err)
	}
	if err := json.Unmarshal(m, b); err != nil {
		return nil, err
	}
	for _, e := range b.Entries {
		// The manifest is the helper's own, but never write outside the two trees it manages.
		if !isNetworkd(e.Path) && !isFRR(e.Path) {
			return nil, fmt.Errorf("backup %s names %s, which is not a managed file", id, e.Path)
		}
	}
	return b, nil
}

// managedPaths lists the files this helper wrote before (those with a base copy).
func (h *Helper) managedPaths() []string {
	var out []string
	root := filepath.Join(h.Private, "base")
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			out = append(out, "/"+strings.TrimPrefix(strings.TrimPrefix(p, root), "/"))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// Validate checks the settings against this host: the transit interface
// exists, is not the management interface, and the addresses stay clear of
// the management network.
func (h *Helper) Validate(ctx context.Context, n appconfig.Network) error {
	if n.Mode != appconfig.NetworkL3 {
		return n.Validate(nil)
	}
	mgmt, err := ManagementPrefixes(ctx, h.Exec, n.Transit.Interface)
	if err != nil {
		return fmt.Errorf("reading the host's addresses: %w", err)
	}
	if err := n.Validate(mgmt); err != nil {
		return err
	}
	addrs, err := readAddrs(ctx, h.Exec)
	if err != nil {
		return fmt.Errorf("reading the host's addresses: %w", err)
	}
	found := false
	for _, a := range addrs {
		if a.Ifname != n.Transit.Interface {
			continue
		}
		found = true
		listen := h.Listen
		if i := strings.LastIndex(listen, ":"); i >= 0 {
			listen = listen[:i]
		}
		listen = strings.Trim(listen, "[]")
		for _, s := range a.v4() {
			if p, perr := netip.ParsePrefix(s); perr == nil && p.Addr().String() == listen {
				return fmt.Errorf("network.transit.interface %s holds the web UI's address %s: pick the transit NIC, not the management one", a.Ifname, listen)
			}
		}
	}
	if !found {
		return fmt.Errorf("network.transit.interface %s is not an interface of this host", n.Transit.Interface)
	}
	if out, err := h.Exec.Run(ctx, "ip", "-j", "route", "show", "default"); err == nil {
		var rs []struct {
			Dev string `json:"dev"`
		}
		if json.Unmarshal(out, &rs) == nil {
			for _, r := range rs {
				if r.Dev == n.Transit.Interface {
					return fmt.Errorf("network.transit.interface %s carries the host's default route: that is the management interface", r.Dev)
				}
			}
		}
	}
	return nil
}

func (h *Helper) result(id, action string) Result {
	return Result{ID: id, Action: action, At: h.Clock.Now().UTC(), Changed: []string{}, Kept: []string{}}
}

func (h *Helper) writeState(mut func(*State)) {
	st, _ := h.Store.State()
	mut(&st)
	_ = h.Store.WriteState(st)
}

// Apply renders the settings, writes the files that differ, restarts what
// changed and, unless NoConfirm, arms the automatic revert.
func (h *Helper) Apply(ctx context.Context, id string, opt ApplyOptions) (res Result) {
	res = h.result(id, ActionApply)
	defer func() {
		h.writeState(func(s *State) { s.Last = &res })
	}()
	fail := func(err error) Result {
		res.OK, res.Status, res.Error = false, "failed", err.Error()
		return res
	}
	if st, _ := h.Store.State(); st.Pending != nil {
		return fail(errors.New("an earlier change is waiting for its confirm: confirm or revert it first"))
	}
	n, err := h.Settings()
	if err != nil {
		return fail(err)
	}
	n = n.Normalized()
	if err := h.Validate(ctx, n); err != nil {
		return fail(err)
	}
	var haNode *HA
	if h.HA != nil {
		var herr error
		if haNode, herr = h.HA(); herr != nil {
			return fail(fmt.Errorf("the node identity: %w", herr))
		}
	}
	files := RenderHA(n, h.Hostname, haNode)
	bk := h.newBackup(id)
	want := map[string]bool{}
	var changed, kept []string
	for _, f := range files {
		want[f.Path] = true
		c, k, err := h.put(bk, f, opt.Adopt)
		if err != nil {
			return h.rollback(ctx, bk, res, err)
		}
		if c {
			changed = append(changed, f.Path)
		}
		if k {
			kept = append(kept, f.Path)
		}
	}
	// Files an earlier apply wrote that the settings no longer need.
	for _, p := range h.managedPaths() {
		if want[p] {
			continue
		}
		live, ex, _ := readOpt(h.abs(p))
		base, _, _ := readOpt(h.base(p))
		if ex && string(live) != string(base) {
			kept = append(kept, p)
			continue
		}
		if err := bk.save(p); err != nil {
			return h.rollback(ctx, bk, res, err)
		}
		if ex {
			_ = os.Remove(h.abs(p))
			changed = append(changed, p)
		}
		_ = os.Remove(h.base(p))
	}
	if n.Mode == appconfig.NetworkL3 {
		if c, err := h.enableOSPFD(bk); err != nil {
			return h.rollback(ctx, bk, res, err)
		} else if c {
			changed = append(changed, FRRDaemons)
		}
	}
	res.Changed, res.Kept = nonNil(changed), nonNil(kept)
	if err := h.activate(ctx, changed, n.Transit.Interface, n.Transit.MTU, true); err != nil {
		return h.rollback(ctx, bk, res, err)
	}
	if err := h.saveSettings(id, n); err != nil {
		return h.rollback(ctx, bk, res, err)
	}
	_ = os.WriteFile(filepath.Join(h.Private, "last-backup"), []byte(id), 0o600)
	if opt.NoConfirm {
		applied := h.promote()
		res.OK, res.Status = true, "applied"
		res.Message = fmt.Sprintf("Applied: %d files written, %d kept as they were edited by hand.", len(changed), len(kept))
		h.writeState(func(s *State) { s.Pending, s.Applied, s.AppliedSettings = nil, true, applied })
		return res
	}
	if err := h.armRevert(ctx, id); err != nil {
		return h.rollback(ctx, bk, res, fmt.Errorf("arming the automatic revert: %w", err))
	}
	deadline := h.Clock.Now().Add(h.revertAfter()).UTC()
	res.OK, res.Status = true, "pending_confirm"
	res.Message = fmt.Sprintf("Applied. Confirm within %d seconds or the previous network is restored.", int(h.revertAfter().Seconds()))
	h.writeState(func(s *State) { s.Pending = &Pending{ID: id, Deadline: deadline} })
	return res
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// rollback restores a failed apply's files, restarts what that touches and
// returns the failed result.
func (h *Helper) rollback(ctx context.Context, bk *backup, res Result, cause error) Result {
	changed, rerr := bk.restore()
	res.OK, res.Status, res.Error = false, "failed", cause.Error()
	if rerr != nil {
		res.Error += "; restoring the previous files: " + rerr.Error()
	} else {
		res.Error += " (the previous files are restored)"
	}
	if err := h.activate(ctx, changed, "", 0, false); err != nil {
		res.Error += "; " + err.Error()
	}
	return res
}

// put writes one rendered file under the hand-edit rule.
func (h *Helper) put(bk *backup, f File, adopt bool) (changed, kept bool, err error) {
	live, ex, err := readOpt(h.abs(f.Path))
	if err != nil {
		return false, false, err
	}
	base, bex, err := readOpt(h.base(f.Path))
	if err != nil {
		return false, false, err
	}
	switch {
	case ex && string(live) == f.Content:
		if !bex || string(base) != f.Content {
			if err := bk.save(f.Path); err != nil {
				return false, false, err
			}
			return false, false, putFile(h.base(f.Path), []byte(f.Content), 0o600)
		}
		return false, false, nil
	case !ex, bex && string(live) == string(base), adopt && !bex:
		if err := bk.save(f.Path); err != nil {
			return false, false, err
		}
		if ex && !bex {
			if err := putFile(h.abs(f.Path+".pre-kit"), live, 0o600); err != nil {
				return false, false, err
			}
		}
	default:
		// Edited by hand (or never ours): keep it, write the new one next to it.
		if err := putFile(h.abs(f.Path+".new"), []byte(f.Content), os.FileMode(f.Mode)); err != nil {
			return false, false, err
		}
		return false, true, nil
	}
	if err := putFile(h.abs(f.Path), []byte(f.Content), os.FileMode(f.Mode)); err != nil {
		return false, false, err
	}
	h.setGroup(f.Path, f.Group)
	_ = os.Chmod(h.abs(f.Path), os.FileMode(f.Mode))
	return true, false, putFile(h.base(f.Path), []byte(f.Content), 0o600)
}

var ospfdRe = regexp.MustCompile(`(?m)^ospfd=no\b`)

// enableOSPFD turns ospfd on in /etc/frr/daemons (the other daemons stay as they are).
func (h *Helper) enableOSPFD(bk *backup) (bool, error) {
	b, ex, err := readOpt(h.abs(FRRDaemons))
	if err != nil || !ex || !ospfdRe.Match(b) {
		return false, err
	}
	if err := bk.save(FRRDaemons); err != nil {
		return false, err
	}
	fi, _ := os.Stat(h.abs(FRRDaemons))
	mode := os.FileMode(0o640)
	if fi != nil {
		mode = fi.Mode().Perm()
	}
	return true, os.WriteFile(h.abs(FRRDaemons), ospfdRe.ReplaceAll(b, []byte("ospfd=yes")), mode)
}

// activate makes the changed files take effect. FRR is restarted, never
// reloaded: a networkd reconfigure of the transit NIC makes the kernel drop
// zebra's nexthop groups, and only a restart brings the OSPF routes back.
func (h *Helper) activate(ctx context.Context, changed []string, transit string, mtu int, check bool) error {
	var netCh, frrCh, transitCh, confd bool
	ifaces := map[string]bool{}
	for _, p := range changed {
		switch {
		case isNetworkd(p):
			netCh = true
			if transitFile(p) {
				transitCh = true
			}
			if strings.HasPrefix(p, "/etc/systemd/networkd.conf.d/") {
				confd = true
			}
			if i := ifaceOf(p); i != "" {
				ifaces[i] = true
			}
		case isFRR(p):
			frrCh = true
		}
	}
	run := func(name string, args ...string) error {
		if out, err := h.Exec.Run(ctx, name, args...); err != nil {
			return fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), oneLine(string(out), err))
		}
		return nil
	}
	if netCh {
		if confd {
			if err := run("systemctl", "restart", "systemd-networkd"); err != nil {
				return err
			}
			h.Clock.Sleep(2 * time.Second)
		}
		if transit != "" && mtu != 0 {
			_ = run("ip", "link", "set", "dev", transit, "mtu", strconv.Itoa(mtu))
		}
		if err := run("networkctl", "reload"); err != nil {
			return err
		}
		names := make([]string, 0, len(ifaces))
		for i := range ifaces {
			names = append(names, i)
		}
		sort.Strings(names)
		if len(names) > 0 {
			_ = run("networkctl", append([]string{"reconfigure"}, names...)...)
		}
		// A removed svc0 netdev leaves the dummy device behind.
		if _, ex, _ := readOpt(h.abs(svc0Netdev)); !ex && ifaces[Svc0Interface] {
			_ = run("ip", "link", "del", Svc0Interface)
		}
	}
	if frrCh && check {
		if _, ex, _ := readOpt(h.abs(FRRConf)); ex {
			if err := run("vtysh", "-C", "-f", h.abs(FRRConf)); err != nil {
				return fmt.Errorf("%s does not parse: %w", FRRConf, err)
			}
		}
	}
	if check {
		_ = run("systemctl", "enable", "-q", "frr")
	}
	if frrCh || transitCh {
		if frrCh {
			return run("systemctl", "restart", "frr")
		}
		if _, err := h.Exec.Run(ctx, "systemctl", "is-active", "-q", "frr"); err == nil {
			return run("systemctl", "restart", "frr")
		}
	}
	return nil
}

func (h *Helper) saveSettings(id string, n appconfig.Network) error {
	b, _ := json.MarshalIndent(n, "", "  ")
	// What applied.json held before is kept with the backup (a manual revert puts it back).
	bdir := filepath.Join(h.Private, "backup", id)
	if prev, ex, _ := readOpt(filepath.Join(h.Private, "applied.json")); ex {
		if err := putFile(filepath.Join(bdir, "applied-before.json"), prev, 0o600); err != nil {
			return err
		}
	}
	return putFile(filepath.Join(h.Private, "pending.json"), b, 0o600)
}

// promote makes the settings of an apply the applied ones.
func (h *Helper) promote() *appconfig.Network {
	b, ex, _ := readOpt(filepath.Join(h.Private, "pending.json"))
	if !ex {
		return h.appliedSettings()
	}
	_ = os.WriteFile(filepath.Join(h.Private, "applied.json"), b, 0o600)
	_ = os.Remove(filepath.Join(h.Private, "pending.json"))
	return h.appliedSettings()
}

// appliedSettings reads applied.json (nil: none).
func (h *Helper) appliedSettings() *appconfig.Network {
	b, ex, _ := readOpt(filepath.Join(h.Private, "applied.json"))
	if !ex {
		return nil
	}
	var n appconfig.Network
	if json.Unmarshal(b, &n) != nil {
		return nil
	}
	return &n
}

func (h *Helper) armRevert(ctx context.Context, id string) error {
	_, _ = h.Exec.Run(ctx, "systemctl", "stop", UnitName+".timer", UnitName+".service")
	args := []string{"--quiet", "--unit=" + UnitName, "--on-active=" + strconv.Itoa(int(h.revertAfter().Seconds())) + "s", h.Self}
	if h.ConfigPath != "" {
		args = append(args, "-config", h.ConfigPath)
	}
	args = append(args, "network", "revert", "--auto", "--id", id)
	if out, err := h.Exec.Run(ctx, "systemd-run", args...); err != nil {
		return errors.New(oneLine(string(out), err))
	}
	return nil
}

// Confirm keeps the applied change: the automatic revert is cancelled.
func (h *Helper) Confirm(ctx context.Context, id string) (res Result) {
	res = h.result(id, ActionConfirm)
	defer func() { h.writeState(func(s *State) { s.Last = &res }) }()
	st, _ := h.Store.State()
	if st.Pending == nil {
		res.Status, res.Error = "failed", "no change is waiting for a confirm (it was confirmed or reverted already)"
		return res
	}
	if out, err := h.Exec.Run(ctx, "systemctl", "stop", UnitName+".timer", UnitName+".service"); err != nil {
		res.Status, res.Error = "failed", "stopping the automatic revert: "+oneLine(string(out), err)
		return res
	}
	applied := h.promote()
	res.OK, res.Status, res.Message = true, "confirmed", "The change is kept."
	h.writeState(func(s *State) { s.Pending, s.Applied, s.AppliedSettings = nil, true, applied })
	return res
}

// Revert restores the files of the last apply. auto is the timer's call: it
// acts only when the apply onlyID is still waiting for its confirm.
func (h *Helper) Revert(ctx context.Context, id string, auto bool, onlyID string) (res Result) {
	res = h.result(id, ActionRevert)
	st, _ := h.Store.State()
	if auto && (st.Pending == nil || st.Pending.ID != onlyID) {
		return res // confirmed, or superseded: nothing to do, and no record
	}
	defer func() { h.writeState(func(s *State) { s.Last = &res }) }()
	fail := func(err error) Result {
		res.Status, res.Error = "failed", err.Error()
		return res
	}
	bid := onlyID
	if st.Pending != nil {
		bid = st.Pending.ID
	}
	if bid == "" {
		b, err := os.ReadFile(filepath.Join(h.Private, "last-backup"))
		if err != nil {
			return fail(errors.New("there is no applied change to revert"))
		}
		bid = strings.TrimSpace(string(b))
	}
	bk, err := loadBackup(h, bid)
	if err != nil {
		return fail(err)
	}
	_, _ = h.Exec.Run(ctx, "systemctl", "stop", UnitName+".timer", UnitName+".service")
	changed, rerr := bk.restore()
	if err := h.activate(ctx, changed, "", 0, false); err != nil {
		rerr = errors.Join(rerr, err)
	}
	// The saved settings go back to the applied ones.
	_ = os.Remove(filepath.Join(h.Private, "pending.json"))
	prev := filepath.Join(bk.dir, "applied-before.json")
	if b, ex, _ := readOpt(prev); ex {
		_ = os.WriteFile(filepath.Join(h.Private, "applied.json"), b, 0o600)
		_ = writeAtomic(h.Store.settingsPath(), b, 0o640)
	} else {
		_ = os.Remove(filepath.Join(h.Private, "applied.json"))
		_ = os.Remove(h.Store.settingsPath())
	}
	_ = os.Remove(filepath.Join(h.Private, "last-backup"))
	as := h.appliedSettings()
	res.Changed = nonNil(changed)
	h.writeState(func(s *State) { s.Pending, s.Applied, s.AppliedSettings = nil, as != nil, as })
	if rerr != nil {
		return fail(rerr)
	}
	res.OK, res.Status, res.Message = true, "reverted", "The previous network is restored."
	return res
}

// Process takes the waiting request and runs it.
func (h *Helper) Process(ctx context.Context) (*Result, error) {
	rq, err := h.Store.TakeRequest()
	if err != nil {
		return nil, err
	}
	if rq == nil {
		return nil, nil
	}
	var r Result
	switch rq.Action {
	case ActionApply:
		r = h.Apply(ctx, rq.ID, ApplyOptions{})
	case ActionConfirm:
		r = h.Confirm(ctx, rq.ID)
	case ActionRevert:
		r = h.Revert(ctx, rq.ID, false, "")
	default:
		r = h.result(rq.ID, rq.Action)
		r.Status, r.Error = "failed", fmt.Sprintf("unknown action %q", rq.Action)
		h.writeState(func(s *State) { s.Last = &r })
	}
	return &r, nil
}

// Status collects the live state for the settings the helper would apply.
func (h *Helper) Status(ctx context.Context) (Status, error) {
	n, err := h.Settings()
	return Collect(ctx, h.Exec, n, h.Clock.Now()), err
}
