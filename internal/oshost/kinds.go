package oshost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"path"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/diag"
	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/oscfg"
)

// Kind names.
const (
	KindHost        = "os.host"
	KindTime        = "os.time"
	KindTimeSet     = "os.time.set"
	KindTimeSync    = "os.time.sync"
	KindUpdates     = "os.updates.apply"
	KindPolicy      = "os.updates.policy"
	KindRestart     = "os.updates.restart"
	KindReboot      = "os.reboot"
	KindShutdown    = "os.shutdown"
	KindGrow        = "storage.grow"
	KindSwap        = "os.swap"
	KindSysctl      = "os.sysctl"
	KindAccess      = "os.access"
	KindFirewall    = "os.firewall"
	KindMgmt        = "net.mgmt"
	KindPeerAddr    = "ha.peer-address"
	KindService     = "svc.action"
	KindLogShip     = "os.logship"
	KindSettings    = "cfg.settings"
	ConfirmWindow   = 120 * time.Second
	stateModelDir   = "os"
	rollbackDirName = "rollback"
)

// Env is what the kinds need besides Sys.
type Env struct {
	Sys Sys
	// StateDir is /var/lib/easymanager: the settings models are kept in <StateDir>/os, the rollback snapshots in
	// <StateDir>/os/rollback/<job id>, the listen override in <StateDir>/listen.json.
	StateDir string
	// ConfigPath is /etc/easymanager/easymanager.yaml.
	ConfigPath string
	// Held are the packages an OS update never touches (the product's pinned components).
	Held []string
	// FirewallBase are EasyManager's own ports.
	FirewallBase []oscfg.BaseRule
	// Units are the units svc.action may act on (name to the actions allowed).
	Units map[string][]string
	// Now is the clock (nil: the wall clock).
	Now func() time.Time
	// NodeFile is the HA node file (hanode); on a pair the management address in it follows a re-addressing.
	NodeFile string
	// TLSCert and TLSKey are the UI certificate's files (empty: not followed); a confirmed re-address signs the certificate
	// again for the new listen address, keeping the key (tlsfollow.go).
	TLSCert, TLSKey string
	// Sleep is time.Sleep (a test replaces it).
	Sleep func(time.Duration)
	// Diag is the diagnostics' configuration (the diag.* and support.bundle kinds); nil registers none.
	Diag *diag.Config
}

func (e *Env) modelPath(name string) string {
	return path.Join(e.StateDir, stateModelDir, name+".json")
}
func (e *Env) rollDir(id string) string {
	return path.Join(e.StateDir, stateModelDir, rollbackDirName, id)
}

// ListenFile is the file the API reads its extra listen addresses from during and after a management change.
func (e *Env) ListenFile() string { return path.Join(e.StateDir, "listen.json") }

// DefaultUnits are the units EasyManager lets an operator start, stop or restart. The API and the database are not
// stoppable (the API could not start them again), and ssh is never stopped.
func DefaultUnits() map[string][]string {
	all := []string{"start", "stop", "restart", "enable", "disable"}
	return map[string][]string{
		"easymanager-api": {"restart"}, "easymanager-ha": {"restart"}, "mariadb": {"restart"},
		"frr": {"start", "stop", "enable", "disable"}, "chrony": all, "rsyslog": all, "ssh": {"restart"},
		"easycore-firewall": {"restart"},
	}
}

func (e *Env) saveModel(name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return e.Sys.Write(e.modelPath(name), append(b, '\n'), 0o644)
}

func (e *Env) writeFiles(files []oscfg.File) error {
	for _, f := range files {
		if err := e.Sys.Write(f.Path, []byte(f.Content), fs.FileMode(f.Mode)); err != nil {
			return fmt.Errorf("writing %s: %w", f.Path, err)
		}
	}
	return nil
}

func (e *Env) run(ctx context.Context, c *hostjob.Call, name string, args ...string) error {
	out, err := e.Sys.Run(ctx, name, args...)
	if s := trim(out); s != "" {
		for _, l := range strings.Split(s, "\n") {
			c.Logf("%s", l)
		}
	}
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func (e *Env) runCmds(ctx context.Context, c *hostjob.Call, cmds []oscfg.Cmd) error {
	for _, x := range cmds {
		if err := e.run(ctx, c, x.Argv[0], x.Argv[1:]...); err != nil {
			return err
		}
	}
	return nil
}

// ---- arguments

// HostArgs is os.host.
type HostArgs struct {
	Host     oscfg.Host `json:"host"`
	Timezone string     `json:"timezone,omitempty"`
}

// Validate checks the arguments.
func (a *HostArgs) Validate() error {
	if err := a.Host.Validate(); err != nil {
		return err
	}
	if a.Timezone != "" {
		return oscfg.ValidZone(a.Timezone)
	}
	return nil
}

// TimeArgs is os.time.
type TimeArgs struct {
	Time oscfg.Time `json:"time"`
}

// Validate checks the arguments.
func (a *TimeArgs) Validate() error { return a.Time.Validate() }

// TimeSetArgs is os.time.set.
type TimeSetArgs struct {
	Time time.Time `json:"time"`
}

// Validate checks the arguments.
func (a *TimeSetArgs) Validate() error {
	if a.Time.IsZero() || a.Time.Year() < 2020 || a.Time.Year() > 2100 {
		return errors.New("time is an RFC 3339 time between 2020 and 2100")
	}
	return nil
}

// Empty is the argument of a kind with none.
type Empty struct{}

// Validate accepts it.
func (*Empty) Validate() error { return nil }

// PolicyArgs is os.updates.policy.
type PolicyArgs struct {
	Updates oscfg.Updates `json:"updates"`
}

// Validate accepts it.
func (*PolicyArgs) Validate() error { return nil }

// SwapArgs is os.swap.
type SwapArgs struct {
	Swap oscfg.Swap `json:"swap"`
}

// Validate checks it.
func (a *SwapArgs) Validate() error { return a.Swap.Validate() }

// GrowArgs is storage.grow.
type GrowArgs struct {
	Grow oscfg.Grow `json:"grow"`
}

// Validate checks it.
func (a *GrowArgs) Validate() error { return a.Grow.Validate() }

// SysctlArgs is os.sysctl.
type SysctlArgs struct {
	Sysctl oscfg.Sysctl `json:"sysctl"`
}

// Validate checks it.
func (a *SysctlArgs) Validate() error { return a.Sysctl.Validate() }

// AccessArgs is os.access.
type AccessArgs struct {
	Access oscfg.Access `json:"access"`
}

// Validate checks it.
func (a *AccessArgs) Validate() error { return a.Access.Validate() }

// FirewallArgs is os.firewall.
type FirewallArgs struct {
	Firewall oscfg.Firewall `json:"firewall"`
}

// Validate checks it.
func (a *FirewallArgs) Validate() error { return a.Firewall.Validate() }

// LogShipArgs is os.logship.
type LogShipArgs struct {
	LogShip oscfg.LogShip `json:"logship"`
}

// Validate checks it.
func (a *LogShipArgs) Validate() error { return a.LogShip.Validate() }

// ServiceArgs is svc.action.
type ServiceArgs struct {
	Unit   string `json:"unit"`
	Action string `json:"action"`
}

// MgmtArgs is net.mgmt: the old and the new management NIC settings (the API fills Old from the host), the resolvers
// and the port the API listens on.
type MgmtArgs struct {
	Old       oscfg.Management `json:"old"`
	New       oscfg.Management `json:"new"`
	Resolvers *oscfg.Resolvers `json:"resolvers,omitempty"`
	Port      int              `json:"port"`
}

// Validate checks it: both settings must validate and the change must be plannable.
func (a *MgmtArgs) Validate() error {
	if a.Port < 1 || a.Port > 65535 {
		return errors.New("port is 1-65535")
	}
	if a.Resolvers != nil {
		if err := a.Resolvers.Validate(); err != nil {
			return fmt.Errorf("resolvers: %w", err)
		}
	}
	_, err := oscfg.PlanChange(a.Old, a.New)
	return err
}

// PeerAddrArgs is ha.peer_address: the other node of the pair was re-addressed and tells this node its new management
// address (the API checked that it came over the pair link).
type PeerAddrArgs struct {
	Node       string `json:"node"`
	Management string `json:"management"`
}

// Validate checks it.
func (a *PeerAddrArgs) Validate() error {
	if a.Node != "a" && a.Node != "b" {
		return errors.New("node is a or b")
	}
	ip, err := netip.ParseAddr(a.Management)
	if err != nil || !ip.Is4() {
		return errors.New("management is an IPv4 address")
	}
	return nil
}

// SettingsArgs is cfg.settings: the easymanager.yaml keys an operator may change.
type SettingsArgs struct {
	OwnerWebURL         *string   `json:"owner_web_url,omitempty"`
	OwnerCallerAddrs    *[]string `json:"owner_caller_addresses,omitempty"`
	LogLevel            *string   `json:"log_level,omitempty"`
	LogJSON             *bool     `json:"log_json,omitempty"`
	FleetServiceSeconds *int      `json:"fleet_service_interval_seconds,omitempty"`
}

// Register adds the kinds to a registry (the release kinds are already there).
func Register(r *hostjob.Registry, e *Env) {
	reg := func(k hostjob.Kind) { r.MustRegister(k) }
	typed := func(name string, v func(json.RawMessage) error, run func(context.Context, *hostjob.Call) (json.RawMessage, error), to time.Duration) hostjob.Kind {
		return hostjob.Kind{Name: name, Validate: v, Run: run, Timeout: to}
	}
	reg(typed(KindHost, hostjob.Typed[HostArgs, *HostArgs](), e.runHost, 2*time.Minute))
	reg(typed(KindTime, hostjob.Typed[TimeArgs, *TimeArgs](), e.runTime, 2*time.Minute))
	reg(typed(KindTimeSet, hostjob.Typed[TimeSetArgs, *TimeSetArgs](), e.runTimeSet, time.Minute))
	reg(typed(KindTimeSync, hostjob.Typed[Empty, *Empty](), e.runTimeSync, time.Minute))
	reg(typed(KindPolicy, hostjob.Typed[PolicyArgs, *PolicyArgs](), e.runPolicy, time.Minute))
	reg(typed(KindRestart, hostjob.Typed[Empty, *Empty](), e.runNeedRestart, 10*time.Minute))
	reg(typed(KindGrow, hostjob.Typed[GrowArgs, *GrowArgs](), e.runGrow, 5*time.Minute))
	reg(typed(KindSwap, hostjob.Typed[SwapArgs, *SwapArgs](), e.runSwap, 10*time.Minute))
	reg(typed(KindSysctl, hostjob.Typed[SysctlArgs, *SysctlArgs](), e.runSysctl, time.Minute))
	reg(typed(KindLogShip, hostjob.Typed[LogShipArgs, *LogShipArgs](), e.runLogShip, time.Minute))
	reg(typed(KindSettings, e.validateSettings, e.runSettings, time.Minute))
	reg(typed(KindService, e.validateService, e.runService, 2*time.Minute))
	reg(hostjob.Kind{Name: KindUpdates, Validate: hostjob.Typed[Empty, *Empty](), Run: e.runUpdates, Timeout: time.Hour, Detach: true, Lock: "os.updates"})
	reg(hostjob.Kind{Name: KindReboot, Validate: hostjob.Typed[Empty, *Empty](), Run: e.runPower("reboot"), Settle: settleOK, Timeout: 5 * time.Minute, Detach: true, Lock: hostjob.LockAll})
	reg(hostjob.Kind{Name: KindShutdown, Validate: hostjob.Typed[Empty, *Empty](), Run: e.runPower("poweroff"), Settle: settleOK, Timeout: 5 * time.Minute, Detach: true, Lock: hostjob.LockAll})
	cf := &hostjob.ConfirmSpec{Window: ConfirmWindow}
	reg(hostjob.Kind{Name: KindAccess, Validate: hostjob.Typed[AccessArgs, *AccessArgs](), Run: e.runAccess, Revert: e.revertAccess, Commit: e.commitSnapshot, Confirm: cf, Timeout: 2 * time.Minute, Lock: "os.lockout"})
	reg(hostjob.Kind{Name: KindFirewall, Validate: hostjob.Typed[FirewallArgs, *FirewallArgs](), Run: e.runFirewall, Revert: e.revertFirewall, Commit: e.commitSnapshot, Confirm: cf, Timeout: 2 * time.Minute, Lock: "os.lockout"})
	if e.Diag != nil {
		if err := diag.Register(r, e.Diag); err != nil {
			panic(err)
		}
	}
	reg(hostjob.Kind{Name: KindPeerAddr, Validate: hostjob.Typed[PeerAddrArgs, *PeerAddrArgs](), Run: e.runPeerAddr, Timeout: time.Minute, Lock: "ha.node"})
	registerLogSources(r, e)
	reg(hostjob.Kind{Name: KindMgmt, Validate: hostjob.Typed[MgmtArgs, *MgmtArgs](), Run: e.runMgmt, Revert: e.revertMgmt, Commit: e.commitMgmt, Confirm: cf, Timeout: 3 * time.Minute, Lock: "os.lockout"})
}

func settleOK(context.Context, *hostjob.Call) (json.RawMessage, error) { return nil, nil }

func decode[T any, P interface {
	*T
	hostjob.Validator
}](c *hostjob.Call) (T, error) {
	return hostjob.DecodeArgs[T, P](c.Args)
}
