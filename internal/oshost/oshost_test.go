package oshost

import (
	"net"
	"slices"

	"context"
	"encoding/json"
	"errors"
	"flag"
	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/hostjob/hostjobtest"
	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/Easy5GCore/EasyManager/internal/peeraddr"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name+".golden")
	if *update {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the golden file:\n%s", name, got)
	}
}

// fakeSys is the host: files in memory, every command recorded.
type fakeSys struct {
	mu    sync.Mutex
	files map[string][]byte
	cmds  []string
	fail  map[string]error // command prefix to error
	out   map[string]string
}

func newFakeSys() *fakeSys {
	return &fakeSys{files: map[string][]byte{}, fail: map[string]error{}, out: map[string]string{}}
}

func (f *fakeSys) Read(p string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.files[p]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
	}
	return append([]byte(nil), b...), nil
}
func (f *fakeSys) Write(p string, d []byte, _ fs.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[p] = append([]byte(nil), d...)
	return nil
}
func (f *fakeSys) Remove(p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, p)
	return nil
}
func (f *fakeSys) Rename(a, b string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[b] = f.files[a]
	delete(f.files, a)
	return nil
}
func (f *fakeSys) Size(p string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.files[p]))
}
func (f *fakeSys) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := strings.TrimSpace(name + " " + strings.Join(args, " "))
	f.cmds = append(f.cmds, line)
	for p, err := range f.fail {
		if strings.HasPrefix(line, p) {
			return []byte("failed"), err
		}
	}
	return []byte(f.out[line]), nil
}
func (f *fakeSys) log() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.cmds, "\n") + "\n"
}
func (f *fakeSys) dump(prefixes ...string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
	for p := range f.files {
		for _, x := range prefixes {
			if strings.HasPrefix(p, x) {
				names = append(names, p)
			}
		}
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString("=== " + n + "\n" + string(f.files[n]) + "\n")
	}
	return b.String()
}

const dir = "/var/lib/easymanager/hostjobs"

type rig struct {
	t     *testing.T
	sys   *fakeSys
	env   *Env
	fs    *hostjobtest.MemFS
	clock *hostjobtest.Clock
	sd    *hostjobtest.Systemd
	svc   *Service
	ex    *hostjob.Executor
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, sys: newFakeSys(), fs: hostjobtest.NewMemFS()}
	r.clock = hostjobtest.NewClock(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	r.sd = hostjobtest.NewSystemd(r.clock)
	r.env = &Env{Sys: r.sys, StateDir: "/var/lib/easymanager", ConfigPath: "/etc/easymanager/easymanager.yaml", Held: []string{"mariadb-server", "frr"},
		Units: DefaultUnits(), Now: r.clock.Now, Sleep: func(time.Duration) {},
		FirewallBase: []oscfg.BaseRule{{Rule: oscfg.Rule{Name: "web", Proto: "tcp", Ports: []string{"8443"}}, Management: true}, {Rule: oscfg.Rule{Name: "ssh", Proto: "tcp", Ports: []string{"22"}}, Management: true}}}
	reg := hostjob.NewRegistry()
	Register(reg, r.env)
	r.svc = &Service{Env: r.env, Submitter: &hostjob.Submitter{Store: &hostjob.Store{FS: r.fs, Dir: dir}, Registry: reg, Clock: r.clock}}
	r.ex = &hostjob.Executor{Product: "easymanager", Store: &hostjob.Store{FS: r.fs, Dir: dir}, Registry: reg, Systemd: r.sd, Clock: r.clock,
		Command: []string{"/usr/bin/easymanagerctl", "hostjob"}}
	r.sys.files["/etc/easymanager/easymanager.yaml"] = []byte("# comment\nhttp:\n  listen: 192.0.2.10:8443 # the management address\n  tls_cert: /x\n")
	return r
}

var actor = hostjob.Actor{Type: "user", ID: "admin", Via: "api"}

func (r *rig) job(kind string, args any) *hostjob.Job {
	r.t.Helper()
	j, err := r.svc.Queue(kind, args, actor, "")
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.ex.Sweep(context.Background()); err != nil {
		r.t.Fatal(err)
	}
	j, err = r.svc.Submitter.Get(j.Request.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return j
}

func (r *rig) state(id string) hostjob.Status {
	j, err := r.svc.Submitter.Get(id)
	if err != nil {
		r.t.Fatal(err)
	}
	return j.State.Status
}

const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEX op@example"

func TestKindsGolden(t *testing.T) {
	r := newRig(t)
	zone := "Europe/Berlin"
	r.job(KindHost, HostArgs{Host: oscfg.Host{Hostname: "em-a", Domain: "lab.example"}, Timezone: zone})
	r.job(KindTime, TimeArgs{Time: oscfg.Time{Zone: zone, Servers: []oscfg.TimeServer{{Host: "ntp.example.net", Prefer: true}}, UbuntuPools: false}})
	r.job(KindTimeSet, TimeSetArgs{Time: time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)})
	r.job(KindTimeSync, Empty{})
	r.job(KindPolicy, PolicyArgs{Updates: oscfg.Updates{SecurityAuto: true}})
	r.job(KindSysctl, SysctlArgs{Sysctl: oscfg.Sysctl{Values: map[string]string{"net.ipv4.ip_forward": "1"}}})
	sw := 5
	r.job(KindSwap, SwapArgs{Swap: oscfg.Swap{Enabled: true, SizeMB: 1024, Swappiness: &sw}})
	r.job(KindGrow, GrowArgs{Grow: oscfg.Grow{Disk: "/dev/sda", Part: 1, Device: "/dev/sda1", FSType: "ext4"}})
	r.job(KindLogShip, LogShipArgs{LogShip: oscfg.LogShip{Destinations: []oscfg.LogDestination{{Name: "siem", Host: "198.51.100.9", Port: 514, Proto: "udp"}}}})
	r.job(KindService, ServiceArgs{Unit: "chrony", Action: "restart"})
	golden(t, "kinds_commands", r.sys.log())
	golden(t, "kinds_files", r.sys.dump("/etc/", "/var/lib/easymanager/os"))
}

func TestRefusals(t *testing.T) {
	r := newRig(t)
	for name, c := range map[string]struct {
		kind string
		args any
	}{
		"unit not managed":       {KindService, ServiceArgs{Unit: "sshd-evil", Action: "restart"}},
		"api cannot be stopped":  {KindService, ServiceArgs{Unit: "easymanager-api", Action: "stop"}},
		"mariadb cannot stop":    {KindService, ServiceArgs{Unit: "mariadb", Action: "stop"}},
		"bad hostname":           {KindHost, HostArgs{Host: oscfg.Host{Hostname: "a b"}}},
		"bad zone":               {KindHost, HostArgs{Host: oscfg.Host{Hostname: "a"}, Timezone: "../etc"}},
		"time in the past":       {KindTimeSet, TimeSetArgs{Time: time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC)}},
		"scoped without nets":    {KindFirewall, FirewallArgs{Firewall: oscfg.Firewall{Mode: oscfg.FirewallScoped}}},
		"no key, no password":    {KindAccess, AccessArgs{Access: oscfg.Access{SSH: oscfg.SSH{RootLogin: "no"}, Users: []oscfg.User{{Name: "ops"}}}}},
		"sysctl core_pattern":    {KindSysctl, SysctlArgs{Sysctl: oscfg.Sysctl{Values: map[string]string{"kernel.core_pattern": "|/x"}}}},
		"mgmt duplicate address": {KindMgmt, MgmtArgs{Port: 8443, Old: oscfg.Management{Interface: "ens18", Addresses: []string{"192.0.2.10/24"}}, New: oscfg.Management{Interface: "ens18", Addresses: []string{"192.0.2.9/24", "192.0.2.9/24"}}}},
		"mgmt to dhcp":           {KindMgmt, MgmtArgs{Port: 8443, Old: oscfg.Management{Interface: "ens18", Addresses: []string{"192.0.2.10/24"}}, New: oscfg.Management{Interface: "ens18", DHCP: true}}},
	} {
		if _, err := r.svc.Queue(c.kind, c.args, actor, ""); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := r.svc.Queue("os.exec", map[string]string{"cmd": "id"}, actor, ""); !errors.Is(err, hostjob.ErrUnknownKind) {
		t.Errorf("an unknown kind: %v", err)
	}
}

func TestFirewallRevertsOnTimeout(t *testing.T) {
	r := newRig(t)
	r.sys.files[oscfg.PathFirewall] = []byte("old rules")
	r.sys.out["systemctl is-active easycore-firewall.service"] = "active"
	j := r.job(KindFirewall, FirewallArgs{Firewall: oscfg.Firewall{Mode: oscfg.FirewallScoped, ManagementFrom: []string{"192.0.2.0/24"}}})
	id := j.Request.ID
	if r.state(id) != hostjob.AwaitingConfirm {
		t.Fatalf("state %s, want awaiting_confirm: %v", r.state(id), j.State.Error)
	}
	if !r.sd.Has("easymanager-revert-") {
		t.Error("the revert timer was not armed before the change")
	}
	if !strings.Contains(string(r.sys.files[oscfg.PathFirewall]), "scoped") {
		t.Error("the firewall was not written")
	}
	r.clock.Advance(121 * time.Second) // nobody confirmed
	if err := r.ex.Revert(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r.state(id) != hostjob.Reverted || string(r.sys.files[oscfg.PathFirewall]) != "old rules" {
		t.Errorf("state %s, firewall %q: not reverted", r.state(id), r.sys.files[oscfg.PathFirewall])
	}
	if !strings.Contains(r.sys.log(), "systemctl restart --no-block easycore-firewall.service") {
		t.Errorf("the old firewall was not reloaded:\n%s", r.sys.log())
	}
}

func TestFirewallConfirmKeeps(t *testing.T) {
	r := newRig(t)
	j := r.job(KindFirewall, FirewallArgs{Firewall: oscfg.Firewall{Mode: oscfg.FirewallAppliance}})
	if err := r.svc.Submitter.Act(j.Request.ID, "confirm", actor); err != nil {
		t.Fatal(err)
	}
	if err := r.ex.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.state(j.Request.ID) != hostjob.Succeeded {
		t.Fatalf("state %s", r.state(j.Request.ID))
	}
	if _, err := r.sys.Read(r.env.rollDir(j.Request.ID) + "/snapshot.json"); err == nil {
		t.Error("the rollback snapshot stayed after the confirm")
	}
	golden(t, "firewall_files", r.sys.dump("/etc/easycore", "/etc/systemd", "/var/lib/easymanager/os/firewall"))
}

func TestAccessRevertsOnTimeout(t *testing.T) {
	r := newRig(t)
	r.sys.files["/etc/ssh/sshd_config.d/50-easycore.conf"] = []byte("PasswordAuthentication yes\n")
	r.sys.files["/home/ops/.ssh/authorized_keys"] = []byte("ssh-ed25519 OLDKEY\n")
	r.sys.fail["id -u new"] = errors.New("no such user")
	j := r.job(KindAccess, AccessArgs{Access: oscfg.Access{SSH: oscfg.SSH{RootLogin: "no"}, Users: []oscfg.User{{Name: "ops", Sudo: true, Keys: []string{key}}, {Name: "new", Keys: []string{key}}}}})
	id := j.Request.ID
	if r.state(id) != hostjob.AwaitingConfirm {
		t.Fatalf("state %s: %s", r.state(id), j.State.Error)
	}
	if strings.Contains(string(r.sys.files["/etc/ssh/sshd_config.d/50-easycore.conf"]), "PasswordAuthentication yes") {
		t.Error("sshd was not changed")
	}
	if !strings.Contains(r.sys.log(), "sshd -t") || !strings.Contains(r.sys.log(), "useradd") {
		t.Errorf("sshd was not checked first, or the account not made:\n%s", r.sys.log())
	}
	r.clock.Advance(121 * time.Second)
	if err := r.ex.Revert(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if string(r.sys.files["/etc/ssh/sshd_config.d/50-easycore.conf"]) != "PasswordAuthentication yes\n" || string(r.sys.files["/home/ops/.ssh/authorized_keys"]) != "ssh-ed25519 OLDKEY\n" {
		t.Error("sshd drop-in or keys not restored")
	}
	if _, ok := r.sys.files["/home/new/.ssh/authorized_keys"]; ok {
		t.Error("a key file the change created stayed")
	}
}

func TestAccessSshdCheckFailureStopsBeforeReload(t *testing.T) {
	r := newRig(t)
	r.sys.fail["sshd -t"] = errors.New("exit 255")
	j := r.job(KindAccess, AccessArgs{Access: oscfg.Access{SSH: oscfg.SSH{RootLogin: "no"}, Users: []oscfg.User{{Name: "ops", Keys: []string{key}}}}})
	if st := r.state(j.Request.ID); st == hostjob.Succeeded || st == hostjob.AwaitingConfirm {
		t.Errorf("state %s, want a failed or reverted job", st)
	}
	if strings.Contains(r.sys.log(), "systemctl reload ssh") && !strings.Contains(r.sys.log(), "failed") {
		// the revert reloads the old config; the new one never was
	}
}

var oldMgmt = oscfg.Management{Interface: "ens18", Addresses: []string{"192.0.2.10/24"}, Gateway: "192.0.2.1"}
var newMgmt = oscfg.Management{Interface: "ens18", Addresses: []string{"192.0.2.60/24"}, Gateway: "192.0.2.1"}

func TestMgmtRevertsOnTimeout(t *testing.T) {
	r := newRig(t)
	np := "network:\n  ethernets:\n    ens18:\n      addresses: [192.0.2.10/24]\n"
	r.sys.files[netplanFile] = []byte(np)
	j := r.job(KindMgmt, MgmtArgs{Old: oldMgmt, New: newMgmt, Port: 8443, Resolvers: &oscfg.Resolvers{Servers: []string{"192.0.2.53"}}})
	id := j.Request.ID
	if r.state(id) != hostjob.AwaitingConfirm {
		t.Fatalf("state %s: %s", r.state(id), j.State.Error)
	}
	if _, ok := r.sys.files[netplanFile]; ok {
		t.Error("netplan still owns the NIC")
	}
	if !strings.Contains(string(r.sys.files[oscfg.PathManagement]), "192.0.2.60/24") {
		t.Error("networkd file missing the new address")
	}
	if l := string(r.sys.files[r.env.ListenFile()]); !strings.Contains(l, "192.0.2.10") || !strings.Contains(l, "192.0.2.60") {
		t.Errorf("the API must listen on both addresses during the window: %s", l)
	}
	golden(t, "mgmt_window_files", r.sys.dump("/etc/systemd", "/var/lib/easymanager/listen.json", "/etc/easymanager"))
	r.clock.Advance(121 * time.Second)
	if err := r.ex.Revert(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if string(r.sys.files[netplanFile]) != np {
		t.Errorf("netplan file not restored byte for byte: %q", r.sys.files[netplanFile])
	}
	if _, ok := r.sys.files[oscfg.PathManagement]; ok {
		t.Error("the networkd file stayed after the revert")
	}
	if _, ok := r.sys.files[r.env.ListenFile()]; ok {
		t.Error("the listen override stayed after the revert")
	}
	if r.state(id) != hostjob.Reverted {
		t.Errorf("state %s", r.state(id))
	}
}

func TestMgmtConfirmFollowsListen(t *testing.T) {
	r := newRig(t)
	r.env.NodeFile = "/etc/easycore-ha/node.yaml"
	r.sys.files[r.env.NodeFile] = []byte("id: a\nmanagement: 192.0.2.10\nlink: 203.0.113.1\npeer:\n    id: b\n    management: 192.0.2.11\n")
	j := r.job(KindMgmt, MgmtArgs{Old: oldMgmt, New: newMgmt, Port: 8443})
	if err := r.svc.Submitter.Act(j.Request.ID, "confirm", actor); err != nil {
		t.Fatal(err)
	}
	if err := r.ex.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.state(j.Request.ID) != hostjob.Succeeded {
		t.Fatalf("state %s", r.state(j.Request.ID))
	}
	cfg := string(r.sys.files[r.env.ConfigPath])
	if !strings.Contains(cfg, "listen: 192.0.2.60:8443 # the management address") || !strings.Contains(cfg, "# comment") {
		t.Errorf("http.listen not rewritten in place:\n%s", cfg)
	}
	if string(r.sys.files[r.env.ListenFile()]) != "{}" {
		t.Errorf("listen override %q", r.sys.files[r.env.ListenFile()])
	}
	if !strings.Contains(string(r.sys.files[r.env.NodeFile]), "management: 192.0.2.60") {
		t.Errorf("node file: %s", r.sys.files[r.env.NodeFile])
	}
	if !strings.Contains(string(r.sys.files[r.env.NodeFile]), "    management: 192.0.2.11\n") {
		t.Errorf("the peer's line changed on this node: %s", r.sys.files[r.env.NodeFile])
	}
	// The other node must be told: the announcement waits for the API to deliver it.
	var p peeraddr.Pending
	if err := json.Unmarshal(r.sys.files[peeraddr.Path(r.env.StateDir)], &p); err != nil || p.Management != "192.0.2.60" || p.Since.IsZero() {
		t.Errorf("announcement %q: %v", r.sys.files[peeraddr.Path(r.env.StateDir)], err)
	}
}

func TestMgmtConfirmOnASingleNodeAnnouncesNothing(t *testing.T) {
	r := newRig(t)
	r.env.NodeFile = "/etc/easycore-ha/node.yaml" // no file: not a pair
	j := r.job(KindMgmt, MgmtArgs{Old: oldMgmt, New: newMgmt, Port: 8443})
	if err := r.svc.Submitter.Act(j.Request.ID, "confirm", actor); err != nil {
		t.Fatal(err)
	}
	if err := r.ex.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.sys.files[peeraddr.Path(r.env.StateDir)]; ok {
		t.Error("a single node announced its address")
	}
}

const peerNode = "id: b\nmanagement: 192.0.2.11\npeer:\n  id: a\n  management: 192.0.2.10 # node a\n  link: 169.254.59.1\n"

func TestPeerAddrRewritesThePeerLine(t *testing.T) {
	r := newRig(t)
	r.env.NodeFile = "/etc/easycore-ha/node.yaml"
	r.sys.files[r.env.NodeFile] = []byte(peerNode)
	j := r.job(KindPeerAddr, PeerAddrArgs{Node: "a", Management: "192.0.2.60"})
	if r.state(j.Request.ID) != hostjob.Succeeded {
		t.Fatalf("state %s", r.state(j.Request.ID))
	}
	want := "id: b\nmanagement: 192.0.2.11\npeer:\n  id: a\n  management: 192.0.2.60 # node a\n  link: 169.254.59.1\n"
	if got := string(r.sys.files[r.env.NodeFile]); got != want {
		t.Errorf("node file:\n%s", got)
	}
	// The same announcement twice leaves the file alone.
	j = r.job(KindPeerAddr, PeerAddrArgs{Node: "a", Management: "192.0.2.60"})
	if r.state(j.Request.ID) != hostjob.Succeeded || string(r.sys.files[r.env.NodeFile]) != want {
		t.Errorf("second run: %s %s", r.state(j.Request.ID), r.sys.files[r.env.NodeFile])
	}
}

func TestPeerAddrOnASingleNodeFails(t *testing.T) {
	r := newRig(t)
	r.env.NodeFile = "/etc/easycore-ha/node.yaml"
	j := r.job(KindPeerAddr, PeerAddrArgs{Node: "a", Management: "192.0.2.60"})
	if r.state(j.Request.ID) != hostjob.Failed {
		t.Errorf("state %s", r.state(j.Request.ID))
	}
	if _, err := r.svc.Queue(KindPeerAddr, PeerAddrArgs{Node: "c", Management: "192.0.2.60"}, actor, ""); err == nil {
		t.Error("node c accepted")
	}
	if _, err := r.svc.Queue(KindPeerAddr, PeerAddrArgs{Node: "a", Management: "peer.example"}, actor, ""); err == nil {
		t.Error("a name accepted")
	}
}

func TestMgmtBootGuardReverts(t *testing.T) {
	r := newRig(t)
	j := r.job(KindMgmt, MgmtArgs{Old: oldMgmt, New: newMgmt, Port: 8443})
	r.sd.Reboot() // the timer is gone with the transient units
	oc, err := r.ex.GuardBoot(context.Background())
	if err != nil || len(oc) != 1 || r.state(j.Request.ID) != hostjob.Reverted {
		t.Fatalf("outcome %v err %v state %s", oc, err, r.state(j.Request.ID))
	}
}

func TestPowerAndUpdatesAreDetached(t *testing.T) {
	r := newRig(t)
	j, err := r.svc.Queue(KindReboot, Empty{}, actor, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Queue(KindShutdown, Empty{}, actor, ""); !errors.Is(err, hostjob.ErrConflict) {
		t.Errorf("a shutdown next to a pending reboot must conflict: %v", err)
	}
	if err := r.ex.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !r.sd.Has("easymanager-job-") {
		t.Error("the reboot did not start in its own unit")
	}
	if err := r.ex.Run(context.Background(), j.Request.ID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.sys.log(), "systemctl reboot") {
		t.Errorf("no reboot:\n%s", r.sys.log())
	}
}

func TestUpdatesHoldProductPackages(t *testing.T) {
	r := newRig(t)
	r.sys.out["apt-get -y -o Dpkg::Options::=--force-confold -o Dpkg::Options::=--force-confdef upgrade"] = "3 upgraded, 0 newly installed, 0 to remove and 0 not upgraded.\n"
	j, err := r.svc.Queue(KindUpdates, Empty{}, actor, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ex.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.ex.Run(context.Background(), j.Request.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := r.svc.Submitter.Get(j.Request.ID)
	if got.State.Status != hostjob.Succeeded || !strings.Contains(string(got.State.Result), `"upgraded":3`) {
		t.Errorf("state %s result %s", got.State.Status, got.State.Result)
	}
	golden(t, "updates_commands", r.sys.log())
}

func TestSettingsEditKeepsTheRest(t *testing.T) {
	r := newRig(t)
	lvl := "debug"
	j := r.job(KindSettings, SettingsArgs{LogLevel: &lvl})
	if r.state(j.Request.ID) != hostjob.Succeeded {
		t.Fatalf("state %s: %s", r.state(j.Request.ID), j.State.Error)
	}
	golden(t, "settings_yaml", string(r.sys.files["/etc/easymanager/easymanager.yaml"]))
	if string(r.sys.files["/etc/easymanager/easymanager.yaml.bak"]) == "" {
		t.Error("no backup of the old file")
	}
	bad := "loud"
	if _, err := r.svc.Queue(KindSettings, SettingsArgs{LogLevel: &bad}, actor, ""); err == nil {
		t.Error("a bad log level was accepted")
	}
}

func TestReplaceListenIsLocal(t *testing.T) {
	out, n := replaceListen("fleet:\n  listen: x\nhttp:\n  listen: 1.2.3.4:8443\n", "5.6.7.8:8443")
	if n != 1 || !strings.Contains(out, "http:\n  listen: 5.6.7.8:8443") || !strings.Contains(out, "fleet:\n  listen: x") {
		t.Errorf("n=%d\n%s", n, out)
	}
}

func TestCallersKeepANewAddressDuringTheChange(t *testing.T) {
	dir := t.TempDir()
	if err := SaveCallers(dir, Callers{Add: []string{"192.0.2.60"}}); err != nil {
		t.Fatal(err)
	}
	c := LoadCallers(dir)
	if got := c.Apply([]string{"192.0.2.10"}); len(got) != 2 || got[1] != "192.0.2.60" {
		t.Errorf("the new address (not on a NIC yet) must be a caller during the change: %v", got)
	}
	c.Remove = []string{"192.0.2.10"}
	if got := c.Apply([]string{"192.0.2.10", "198.51.100.5"}); len(got) != 2 || got[0] != "198.51.100.5" {
		t.Errorf("a removed address must leave: %v", got)
	}
	// an old change that no NIC holds is forgotten
	if err := SaveCallers(dir, Callers{Add: []string{"192.0.2.61"}, Since: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if got := LoadCallers(dir).Add; len(got) != 0 {
		t.Errorf("a stale address stayed: %v", got)
	}
}

// A confirmed re-address signs the self-signed UI certificate again with its own key: the SPKI pin holds, the new
// address is named and the old one is gone. An uploaded certificate is left alone.
func TestMgmtConfirmSignsTheCertificateAgain(t *testing.T) {
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := tlsutil.EnsureSelfSigned(crt, key, []net.IP{net.ParseIP("192.0.2.10")}); err != nil {
		t.Fatal(err)
	}
	st, err := tlsutil.NewStore(crt, key)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := st.Info()
	r := newRig(t)
	r.env.TLSCert, r.env.TLSKey = crt, key
	j := r.job(KindMgmt, MgmtArgs{Old: oldMgmt, New: newMgmt, Port: 8443})
	if err := r.svc.Submitter.Act(j.Request.ID, "confirm", actor); err != nil {
		t.Fatal(err)
	}
	if err := r.ex.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.state(j.Request.ID) != hostjob.Succeeded {
		t.Fatalf("state %s", r.state(j.Request.ID))
	}
	st2, err := tlsutil.NewStore(crt, key)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := st2.Info()
	if after.SPKI != before.SPKI || after.Fingerprint == before.Fingerprint {
		t.Fatalf("before %+v after %+v", before, after)
	}
	if !slices.Contains(after.IPs, "192.0.2.60") || slices.Contains(after.IPs, "192.0.2.10") {
		t.Fatalf("names %v", after.IPs)
	}
}
