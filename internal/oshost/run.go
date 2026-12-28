package oshost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/Easy5GCore/EasyManager/internal/peeraddr"
)

func (e *Env) runHost(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[HostArgs, *HostArgs](c)
	if err != nil {
		return nil, err
	}
	files, err := oscfg.Settings{Host: &a.Host}.Render()
	if err != nil {
		return nil, err
	}
	if err := e.writeFiles(files); err != nil {
		return nil, err
	}
	if err := e.run(ctx, c, "hostnamectl", "set-hostname", a.Host.Hostname); err != nil {
		return nil, err
	}
	if a.Timezone != "" {
		if err := e.run(ctx, c, "timedatectl", "set-timezone", a.Timezone); err != nil {
			return nil, err
		}
	}
	return nil, e.saveModel("host", map[string]any{"host": a.Host, "timezone": a.Timezone})
}

func (e *Env) runTime(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[TimeArgs, *TimeArgs](c)
	if err != nil {
		return nil, err
	}
	files, err := oscfg.Settings{Time: &a.Time}.Render()
	if err != nil {
		return nil, err
	}
	if err := e.writeFiles(files); err != nil {
		return nil, err
	}
	if a.Time.Zone != "" {
		if err := e.run(ctx, c, "timedatectl", "set-timezone", a.Time.Zone); err != nil {
			return nil, err
		}
	}
	if err := e.run(ctx, c, "systemctl", "restart", "chrony"); err != nil {
		return nil, err
	}
	return nil, e.saveModel("time", a.Time)
}

func (e *Env) runTimeSet(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[TimeSetArgs, *TimeSetArgs](c)
	if err != nil {
		return nil, err
	}
	// a manual time needs the NTP client off; it is switched on again at once and steps the clock back if it can
	if err := e.run(ctx, c, "timedatectl", "set-ntp", "false"); err != nil {
		return nil, err
	}
	err = e.run(ctx, c, "timedatectl", "set-time", a.Time.UTC().Format("2006-01-02 15:04:05"))
	if err2 := e.run(ctx, c, "timedatectl", "set-ntp", "true"); err == nil {
		err = err2
	}
	return nil, err
}

func (e *Env) runTimeSync(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	return nil, e.run(ctx, c, "chronyc", "makestep")
}

func (e *Env) runPolicy(_ context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[PolicyArgs, *PolicyArgs](c)
	if err != nil {
		return nil, err
	}
	if err := e.writeFiles(a.Updates.Render()); err != nil {
		return nil, err
	}
	return nil, e.saveModel("updates", a.Updates)
}

// UpdateResult is the result of os.updates.apply.
type UpdateResult struct {
	Upgraded       int  `json:"upgraded"`
	RebootRequired bool `json:"reboot_required"`
}

var upgradedRe = regexp.MustCompile(`(?m)^(\d+) upgraded,`)

func (e *Env) runUpdates(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	c.Report("holding the product's packages", 5)
	for _, h := range e.Held {
		if _, err := e.Sys.Run(ctx, "apt-mark", "hold", h); err != nil {
			c.Logf("apt-mark hold %s: %v", h, err)
		}
	}
	c.Report("apt-get update", 15)
	if err := e.run(ctx, c, "apt-get", "update"); err != nil {
		return nil, err
	}
	c.Report("apt-get upgrade", 40)
	out, err := e.Sys.Run(ctx, "apt-get", "-y", "-o", "Dpkg::Options::=--force-confold", "-o", "Dpkg::Options::=--force-confdef", "upgrade")
	for _, l := range strings.Split(trim(out), "\n") {
		c.Logf("%s", l)
	}
	if err != nil {
		return nil, fmt.Errorf("apt-get upgrade: %w", err)
	}
	r := UpdateResult{RebootRequired: exists(e.Sys, "/var/run/reboot-required")}
	if m := upgradedRe.FindSubmatch(out); m != nil {
		r.Upgraded, _ = strconv.Atoi(string(m[1]))
	}
	return json.Marshal(r)
}

func (e *Env) runNeedRestart(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	return nil, e.run(ctx, c, "needrestart", "-r", "a")
}

func (e *Env) runPower(verb string) func(context.Context, *hostjob.Call) (json.RawMessage, error) {
	return func(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
		c.Report(verb, 50)
		// a moment for the job state to be written and the API's answer to leave
		if e.Sleep != nil {
			e.Sleep(2 * time.Second)
		} else {
			time.Sleep(2 * time.Second)
		}
		return nil, e.run(ctx, c, "systemctl", verb)
	}
}

func (e *Env) runGrow(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[GrowArgs, *GrowArgs](c)
	if err != nil {
		return nil, err
	}
	cmds, err := a.Grow.Plan()
	if err != nil {
		return nil, err
	}
	for _, x := range cmds {
		out, err := e.Sys.Run(ctx, x.Argv[0], x.Argv[1:]...)
		c.Logf("%s", trim(out))
		// growpart exits 1 with NOCHANGE when the partition fills the disk already: not an error
		if err != nil && !strings.Contains(string(out), "NOCHANGE") {
			return nil, fmt.Errorf("%s: %w", x.Argv[0], err)
		}
	}
	return nil, nil
}

const swappinessFile = "/etc/sysctl.d/98-easycore-swap.conf"

func (e *Env) runSwap(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[SwapArgs, *SwapArgs](c)
	if err != nil {
		return nil, err
	}
	cur := int(e.Sys.Size(oscfg.SwapPath) >> 20)
	cmds, err := a.Swap.Plan(cur)
	if err != nil {
		return nil, err
	}
	if err := e.runCmds(ctx, c, cmds); err != nil {
		return nil, err
	}
	fstab, _ := e.Sys.Read("/etc/fstab")
	if err := e.Sys.Write("/etc/fstab", []byte(oscfg.EditFstab(string(fstab), a.Swap.Enabled)), 0o644); err != nil {
		return nil, err
	}
	if a.Swap.Swappiness != nil {
		body := oscfg.Header + "vm.swappiness = " + strconv.Itoa(*a.Swap.Swappiness) + "\n"
		if err := e.Sys.Write(swappinessFile, []byte(body), 0o644); err != nil {
			return nil, err
		}
		if err := e.run(ctx, c, "sysctl", "-p", swappinessFile); err != nil {
			return nil, err
		}
	}
	return nil, e.saveModel("swap", a.Swap)
}

func (e *Env) runSysctl(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[SysctlArgs, *SysctlArgs](c)
	if err != nil {
		return nil, err
	}
	f, err := a.Sysctl.Render()
	if err != nil {
		return nil, err
	}
	if err := e.writeFiles([]oscfg.File{f}); err != nil {
		return nil, err
	}
	if err := e.run(ctx, c, "sysctl", "-p", f.Path); err != nil {
		return nil, err
	}
	return nil, e.saveModel("sysctl", a.Sysctl)
}

func (e *Env) runLogShip(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[LogShipArgs, *LogShipArgs](c)
	if err != nil {
		return nil, err
	}
	f, err := a.LogShip.Render()
	if err != nil {
		return nil, err
	}
	if err := e.writeFiles([]oscfg.File{f}); err != nil {
		return nil, err
	}
	if err := e.run(ctx, c, "systemctl", "restart", "rsyslog"); err != nil {
		return nil, err
	}
	return nil, e.saveModel("logship", a.LogShip)
}

func (e *Env) validateService(raw json.RawMessage) error {
	var a ServiceArgs
	if err := strictJSON(raw, &a); err != nil {
		return fmt.Errorf("%w: %v", hostjob.ErrInvalid, err)
	}
	acts, ok := e.Units[a.Unit]
	if !ok {
		return fmt.Errorf("%w: %q is not a unit this node manages", hostjob.ErrInvalid, a.Unit)
	}
	if !slices.Contains(acts, a.Action) {
		return fmt.Errorf("%w: %s cannot be %sed here (allowed: %s)", hostjob.ErrInvalid, a.Unit, a.Action, strings.Join(acts, ", "))
	}
	return nil
}

func strictJSON(raw json.RawMessage, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

func (e *Env) runService(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	if err := e.validateService(c.Args); err != nil {
		return nil, err
	}
	var a ServiceArgs
	_ = strictJSON(c.Args, &a)
	args := []string{a.Action, a.Unit + ".service"}
	return nil, e.run(ctx, c, "systemctl", args...)
}

// ---- snapshots for the kinds that revert

// snapshot saves the files before a change (a file that does not exist is recorded as absent) so a revert puts back
// exactly what was there.
type snapshot struct {
	Files []snapFile `json:"files"`
}

type snapFile struct {
	Path    string `json:"path"`
	Absent  bool   `json:"absent,omitempty"`
	Content string `json:"content,omitempty"`
	Mode    uint32 `json:"mode,omitempty"`
}

func (e *Env) takeSnapshot(id string, paths []string) error {
	var s snapshot
	for _, p := range paths {
		b, err := e.Sys.Read(p)
		if err != nil {
			s.Files = append(s.Files, snapFile{Path: p, Absent: true})
			continue
		}
		s.Files = append(s.Files, snapFile{Path: p, Content: string(b), Mode: 0o644})
	}
	b, _ := json.Marshal(s)
	return e.Sys.Write(path.Join(e.rollDir(id), "snapshot.json"), b, 0o600)
}

func (e *Env) restoreSnapshot(id string) error {
	b, err := e.Sys.Read(path.Join(e.rollDir(id), "snapshot.json"))
	if err != nil {
		return fmt.Errorf("no rollback snapshot for job %s: %w", id, err)
	}
	var s snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	for _, f := range s.Files {
		if f.Absent {
			if err := e.Sys.Remove(f.Path); err != nil {
				return err
			}
			continue
		}
		if err := e.Sys.Write(f.Path, []byte(f.Content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (e *Env) commitSnapshot(_ context.Context, c *hostjob.Call) error {
	for _, f := range []string{"snapshot.json", "active"} {
		if err := e.Sys.Remove(path.Join(e.rollDir(c.ID), f)); err != nil {
			return err
		}
	}
	return nil
}

// ---- firewall

func (e *Env) runFirewall(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[FirewallArgs, *FirewallArgs](c)
	if err != nil {
		return nil, err
	}
	files, err := a.Firewall.Render(e.EffectiveFirewallBase())
	if err != nil {
		return nil, err
	}
	paths := []string{oscfg.PathFirewall, oscfg.PathFirewallUnit, e.modelPath("firewall"), path.Join(e.rollDir(c.ID), "active")}
	was := trim(mustOut(e.Sys.Run(ctx, "systemctl", "is-active", "easycore-firewall.service")))
	if err := e.takeSnapshot(c.ID, paths[:3]); err != nil {
		return nil, err
	}
	if err := e.Sys.Write(paths[3], []byte(was), 0o600); err != nil {
		return nil, err
	}
	if err := e.writeFiles(files); err != nil {
		return nil, err
	}
	if err := e.run(ctx, c, "systemctl", "daemon-reload"); err != nil {
		return nil, err
	}
	if a.Firewall.Mode == oscfg.FirewallOff {
		if err := e.run(ctx, c, "systemctl", "disable", "--now", "easycore-firewall.service"); err != nil {
			return nil, err
		}
	} else {
		if err := e.run(ctx, c, "systemctl", "enable", "easycore-firewall.service"); err != nil {
			return nil, err
		}
		if err := e.run(ctx, c, "systemctl", "restart", "easycore-firewall.service"); err != nil {
			return nil, err
		}
	}
	return nil, e.saveModel("firewall", a.Firewall)
}

func mustOut(b []byte, _ error) []byte { return b }

func (e *Env) revertFirewall(ctx context.Context, c *hostjob.Call) error {
	was, _ := e.Sys.Read(path.Join(e.rollDir(c.ID), "active"))
	if err := e.restoreSnapshot(c.ID); err != nil {
		return err
	}
	// --no-block: the boot guard runs before the network, and a blocking restart of a unit ordered after it would wait for the guard itself
	_, _ = e.Sys.Run(ctx, "systemctl", "daemon-reload")
	if string(was) == "active" {
		_, err := e.Sys.Run(ctx, "systemctl", "restart", "--no-block", "easycore-firewall.service")
		return err
	}
	_, _ = e.Sys.Run(ctx, "systemctl", "disable", "--no-block", "easycore-firewall.service")
	// the table may stay loaded when the unit never ran: delete it, a missing one is fine
	_, _ = e.Sys.Run(ctx, "nft", "delete", "table", "inet", oscfg.FirewallTable)
	return nil
}

// ---- access

func (e *Env) homeOf(u string) string {
	if u == "root" {
		return "/root"
	}
	return "/home/" + u
}

func (e *Env) runAccess(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[AccessArgs, *AccessArgs](c)
	if err != nil {
		return nil, err
	}
	sshd, keys, err := a.Access.Render()
	if err != nil {
		return nil, err
	}
	paths := []string{oscfg.PathSSHD, e.modelPath("access")}
	for _, u := range a.Access.Users {
		paths = append(paths, e.homeOf(u.Name)+"/.ssh/authorized_keys")
	}
	if err := e.takeSnapshot(c.ID, paths); err != nil {
		return nil, err
	}
	for _, u := range a.Access.Users {
		_, err := e.Sys.Run(ctx, "id", "-u", u.Name)
		if err := e.runCmds(ctx, c, oscfg.UserCmds(u, err == nil)); err != nil {
			return nil, err
		}
		kp := e.homeOf(u.Name) + "/.ssh/authorized_keys"
		if err := e.Sys.Write(kp, []byte(keys[u.Name]), 0o600); err != nil {
			return nil, err
		}
		if err := e.run(ctx, c, "chown", "-R", u.Name+":"+u.Name, e.homeOf(u.Name)+"/.ssh"); err != nil {
			return nil, err
		}
		if u.Locked {
			if err := e.run(ctx, c, "usermod", "--lock", u.Name); err != nil {
				return nil, err
			}
		} else if u.Name != "root" {
			if err := e.run(ctx, c, "usermod", "--unlock", u.Name); err != nil {
				c.Logf("unlock: %v", err) // an account with no password cannot be unlocked: keys still work
			}
		}
	}
	if err := e.Sys.Write(sshd.Path, []byte(sshd.Content), 0o644); err != nil {
		return nil, err
	}
	if err := e.run(ctx, c, "sshd", "-t"); err != nil {
		return nil, fmt.Errorf("the new sshd settings do not pass sshd -t, nothing was reloaded: %w", err)
	}
	if err := e.run(ctx, c, "systemctl", "reload", "ssh.service"); err != nil {
		return nil, err
	}
	return nil, e.saveModel("access", a.Access)
}

func (e *Env) revertAccess(ctx context.Context, c *hostjob.Call) error {
	if err := e.restoreSnapshot(c.ID); err != nil {
		return err
	}
	_, err := e.Sys.Run(ctx, "systemctl", "reload", "--no-block", "ssh.service")
	return err
}

// ---- management NIC

// Files the management change owns.
var (
	netplanFile = "/etc/netplan/50-cloud-init.yaml"
	netplanKept = "/etc/easymanager-netplan.pre-easycore"
)

// Listen is /var/lib/easymanager/listen.json: the addresses the API listens on besides http.listen (the old and the new
// address while a management change waits for its confirm; empty after it).
type Listen struct {
	// Addresses are listened on with IP_FREEBIND, next to http.listen (the window's old and new address).
	Addresses []string `json:"addresses,omitempty"`
}

func (e *Env) mgmtPaths() []string {
	return []string{oscfg.PathManagement, oscfg.PathResolved, netplanFile, netplanKept, e.ListenFile(), e.ConfigPath, e.modelPath("management")}
}

func (e *Env) runMgmt(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[MgmtArgs, *MgmtArgs](c)
	if err != nil {
		return nil, err
	}
	ch, err := oscfg.PlanChange(a.Old, a.New)
	if err != nil {
		return nil, err
	}
	if err := e.takeSnapshot(c.ID, e.mgmtPaths()); err != nil {
		return nil, err
	}
	s := oscfg.Settings{Management: &a.New, Resolvers: a.Resolvers}
	files, err := s.Render()
	if err != nil {
		return nil, err
	}
	c.Report("listen on the old and the new address", 20)
	l := Listen{}
	for _, ad := range ch.Old.IPs() {
		l.Addresses = append(l.Addresses, ad.String())
	}
	for _, ad := range ch.New.IPs() {
		if !slices.Contains(l.Addresses, ad.String()) {
			l.Addresses = append(l.Addresses, ad.String())
		}
	}
	lb, _ := json.Marshal(l)
	if err := e.Sys.Write(e.ListenFile(), lb, 0o644); err != nil {
		return nil, err
	}
	c.Report("adopting the NIC into systemd-networkd", 40)
	if old, err := e.Sys.Read(netplanFile); err == nil { // netplan stops owning the NIC: its file is kept, not deleted
		if err := e.Sys.Write(netplanKept, old, 0o600); err != nil {
			return nil, err
		}
		if err := e.Sys.Remove(netplanFile); err != nil {
			return nil, err
		}
	}
	if err := e.writeFiles(files); err != nil {
		return nil, err
	}
	for _, args := range [][]string{{"netplan", "generate"}, {"networkctl", "reload"}, {"networkctl", "reconfigure", a.New.Interface}} {
		if a.New.Interface == "" && args[0] == "networkctl" && args[1] == "reconfigure" {
			continue
		}
		if _, err := e.Sys.Run(ctx, args[0], args[1:]...); err != nil {
			c.Logf("%s: %v", strings.Join(args, " "), err)
		}
	}
	if a.Resolvers != nil {
		_, _ = e.Sys.Run(ctx, "systemctl", "restart", "systemd-resolved")
	}
	c.Report("restarting the API on both addresses", 80)
	if err := e.run(ctx, c, "systemctl", "restart", "easymanager-api.service"); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"added": addrStrings(ch.Added), "removed": addrStrings(ch.Removed), "readdressed": ch.Readdressed()})
}

func addrStrings(l []netip.Addr) []string {
	out := []string{}
	for _, a := range l {
		out = append(out, a.String())
	}
	return out
}

func (e *Env) revertMgmt(ctx context.Context, c *hostjob.Call) error {
	if err := e.restoreSnapshot(c.ID); err != nil {
		return err
	}
	for _, args := range [][]string{{"netplan", "generate"}, {"networkctl", "reload"}, {"systemctl", "restart", "--no-block", "systemd-resolved"}, {"systemctl", "restart", "--no-block", "easymanager-api.service"}} {
		_, _ = e.Sys.Run(ctx, args[0], args[1:]...)
	}
	return nil
}

// commitMgmt runs after the confirm: the API keeps listening on the new addresses only, http.listen follows, and a
// paired node's node file follows (the pair link and the WireGuard endpoint do not use the management address).
func (e *Env) commitMgmt(ctx context.Context, c *hostjob.Call) error {
	a, err := decode[MgmtArgs, *MgmtArgs](c)
	if err != nil {
		return err
	}
	ch, err := oscfg.PlanChange(a.Old, a.New)
	if err != nil {
		return err
	}
	newIPs := ch.New.IPs()
	if len(newIPs) > 0 {
		if err := e.Sys.Write(e.ListenFile(), []byte("{}"), 0o644); err != nil { // http.listen carries the new address now
			return err
		}
		oldListen := e.currentListen()
		if err := e.setListen(newIPs[0], a.Port); err != nil {
			return err
		}
		e.followCertificate(c, oldListen, newIPs[0], newIPs)
		if e.NodeFile != "" {
			if paired, err := e.followNodeFile(ch); err != nil {
				c.Logf("node file: %v", err)
			} else if paired {
				// The other node's copy of this address is stale now: the API tells it over the pair link and keeps
				// trying until it has (peeraddr), which it can also do when the other node is down at this moment.
				if err := e.announcePeer(ch); err != nil {
					c.Logf("peer announcement: %v", err)
				}
			}
		}
	}
	if err := e.saveModel("management", map[string]any{"management": a.New, "resolvers": a.Resolvers}); err != nil {
		return err
	}
	_ = e.commitSnapshot(ctx, c)
	_, err = e.Sys.Run(ctx, "systemctl", "restart", "easymanager-api.service")
	return err
}

// currentListen is http.listen as the configuration has it now ("" when it cannot be read).
func (e *Env) currentListen() string {
	b, err := e.Sys.Read(e.ConfigPath)
	if err != nil {
		return ""
	}
	in := false
	for _, l := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") && t != "" && !strings.HasPrefix(t, "#") {
			in = t == "http:"
		}
		if in {
			if m := listenLineRe.FindStringSubmatch(l); m != nil {
				return strings.Trim(strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(l, m[1]), m[2])), `"'`)
			}
		}
	}
	return ""
}

var listenLineRe = regexp.MustCompile(`(?m)^(\s*listen:\s*)\S+(\s*(#.*)?)$`)

// setListen rewrites http.listen in easymanager.yaml (the one line; comments and the rest stay).
func (e *Env) setListen(ip netip.Addr, port int) error {
	b, err := e.Sys.Read(e.ConfigPath)
	if err != nil {
		return err
	}
	host := ip.String()
	if ip.Is6() {
		host = "[" + host + "]"
	}
	out, n := replaceListen(string(b), host+":"+strconv.Itoa(port))
	if n != 1 {
		return fmt.Errorf("http.listen not found once in %s", e.ConfigPath)
	}
	return e.Sys.Write(e.ConfigPath, []byte(out), 0o640)
}

// replaceListen swaps the listen value inside the "http:" block.
func replaceListen(src, val string) (string, int) {
	lines := strings.Split(src, "\n")
	in, n := false, 0
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") && t != "" && !strings.HasPrefix(t, "#") {
			in = t == "http:"
		}
		if in && listenLineRe.MatchString(l) {
			lines[i] = listenLineRe.ReplaceAllString(l, "${1}"+val+"${2}")
			n++
		}
	}
	return strings.Join(lines, "\n"), n
}

var nodeMgmtRe = regexp.MustCompile(`(?m)^management:\s*\S+`)

// newMgmtIP is the address the node file and the peer should hold after the change.
func newMgmtIP(ch oscfg.Change) string {
	var newIP string
	for _, a := range ch.New.IPs() {
		newIP = a.String()
		break
	}
	if len(ch.Added) > 0 {
		newIP = ch.Added[0].String()
	}
	return newIP
}

// followNodeFile points the pair node file's own management address at the new one. paired is false on a single
// node (no node file).
func (e *Env) followNodeFile(ch oscfg.Change) (paired bool, err error) {
	b, err := e.Sys.Read(e.NodeFile)
	if err != nil {
		return false, nil // a single node has none
	}
	newIP := newMgmtIP(ch)
	if !nodeMgmtRe.Match(b) || newIP == "" {
		return true, errors.New("no management line in the node file")
	}
	return true, e.Sys.Write(e.NodeFile, nodeMgmtRe.ReplaceAll(b, []byte("management: "+newIP)), 0o640)
}

func (e *Env) clock() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// announcePeer leaves the announcement for the API (peeraddr.Reconciler), which tells the other node over the pair
// link and retries until it answers.
func (e *Env) announcePeer(ch oscfg.Change) error {
	b, err := json.Marshal(peeraddr.Pending{Management: newMgmtIP(ch), Since: e.clock()})
	if err != nil {
		return err
	}
	return e.Sys.Write(peeraddr.Path(e.StateDir), append(b, '\n'), 0o644)
}

// runPeerAddr is ha.peer_address: the node file's peer.management follows the other node's new address. Nothing is
// restarted: the API reads the node file at every call; the HA controller reads it at its next start, and the pair
// link, which carries the heartbeat meanwhile, does not use the management address.
func (e *Env) runPeerAddr(_ context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[PeerAddrArgs, *PeerAddrArgs](c)
	if err != nil {
		return nil, err
	}
	if e.NodeFile == "" {
		return nil, errors.New("this node has no node file")
	}
	b, err := e.Sys.Read(e.NodeFile)
	if err != nil {
		return nil, fmt.Errorf("this node is not part of a pair: %w", err)
	}
	ip := netip.MustParseAddr(a.Management)
	out, changed, err := peeraddr.SetPeerManagement(string(b), ip)
	if err != nil {
		return nil, err
	}
	if !changed {
		c.Logf("peer.management is %s already", ip)
		return nil, nil
	}
	if err := e.Sys.Write(e.NodeFile, []byte(out), 0o640); err != nil {
		return nil, err
	}
	c.Logf("peer.management is %s now (node %s was re-addressed)", ip, a.Node)
	return nil, nil
}

// ---- easymanager.yaml

func (e *Env) validateSettings(raw json.RawMessage) error {
	var a SettingsArgs
	if err := strictJSON(raw, &a); err != nil {
		return fmt.Errorf("%w: %v", hostjob.ErrInvalid, err)
	}
	bad := func(m string) error { return fmt.Errorf("%w: %s", hostjob.ErrInvalid, m) }
	if a.OwnerWebURL != nil && *a.OwnerWebURL != "" && !regexp.MustCompile(`^https?://[A-Za-z0-9.\-\[\]:]+(:\d+)?/?$`).MatchString(*a.OwnerWebURL) {
		return bad("owner_web_url is https://host[:port]")
	}
	if a.OwnerCallerAddrs != nil {
		for _, x := range *a.OwnerCallerAddrs {
			if _, err := netip.ParseAddr(x); err != nil {
				return bad(x + " is not an address")
			}
		}
	}
	if a.LogLevel != nil && !slices.Contains([]string{"debug", "info", "warn", "error"}, *a.LogLevel) {
		return bad("log_level is debug, info, warn or error")
	}
	if a.FleetServiceSeconds != nil && (*a.FleetServiceSeconds < 2 || *a.FleetServiceSeconds > 300) {
		return bad("fleet_service_interval_seconds is 2-300")
	}
	return nil
}

func (e *Env) runSettings(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	if err := e.validateSettings(c.Args); err != nil {
		return nil, err
	}
	var a SettingsArgs
	_ = strictJSON(c.Args, &a)
	b, err := e.Sys.Read(e.ConfigPath)
	if err != nil {
		return nil, err
	}
	var doc yaml.MapSlice
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	set := func(section, key string, v any) {
		for i := range doc {
			if doc[i].Key == section {
				m, _ := doc[i].Value.(yaml.MapSlice)
				done := false
				for j := range m {
					if m[j].Key == key {
						m[j].Value, done = v, true
					}
				}
				if !done {
					m = append(m, yaml.MapItem{Key: key, Value: v})
				}
				doc[i].Value = m
				return
			}
		}
		doc = append(doc, yaml.MapItem{Key: section, Value: yaml.MapSlice{{Key: key, Value: v}}})
	}
	if a.OwnerWebURL != nil {
		set("owner", "web_url", *a.OwnerWebURL)
	}
	if a.OwnerCallerAddrs != nil {
		set("owner", "caller_addresses", *a.OwnerCallerAddrs)
	}
	if a.LogLevel != nil {
		set("log", "level", *a.LogLevel)
	}
	if a.LogJSON != nil {
		set("log", "json", *a.LogJSON)
	}
	if a.FleetServiceSeconds != nil {
		set("fleet", "service_interval", fmt.Sprintf("%ds", *a.FleetServiceSeconds))
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if err := e.Sys.Write(e.ConfigPath+".bak", b, 0o640); err != nil {
		return nil, err
	}
	if err := e.Sys.Write(e.ConfigPath, out, 0o640); err != nil {
		return nil, err
	}
	return nil, e.run(ctx, c, "systemctl", "restart", "easymanager-api.service")
}
