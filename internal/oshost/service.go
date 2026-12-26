package oshost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/Easy5GCore/EasyManager/internal/oscfgx"
)

// Service is the API's side: it reads the settings back and queues jobs.
type Service struct {
	Env       *Env
	Submitter *hostjob.Submitter
	// Reader runs read-only commands (nil: the host's). A test replaces it.
	Reader func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// NewService returns the API side over a job store.
func NewService(env *Env, fs hostjob.FS, dir string, reg *hostjob.Registry) *Service {
	return &Service{Env: env, Submitter: &hostjob.Submitter{Store: &hostjob.Store{FS: fs, Dir: dir}, Registry: reg, Clock: hostjob.SystemClock{}}}
}

func (s *Service) read(ctx context.Context, name string, args ...string) ([]byte, error) {
	if s.Reader != nil {
		return s.Reader(ctx, name, args...)
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return exec.CommandContext(cctx, name, args...).Output()
}

// Queue validates and queues a job.
func (s *Service) Queue(kind string, args any, actor hostjob.Actor, idem string) (*hostjob.Job, error) {
	j, _, err := s.Submitter.Submit(hostjob.Submission{Kind: kind, Args: args, Actor: actor, IdempotencyKey: idem})
	return j, err
}

// Model reads a settings model the root side kept (os/<name>.json) into v; false when there is none yet.
func (s *Service) Model(name string, v any) (bool, error) {
	b, err := s.Env.Sys.Read(s.Env.modelPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

// HostView is GET /system/host.
type HostView struct {
	Hostname string     `json:"hostname"`
	FQDN     string     `json:"fqdn"`
	Timezone string     `json:"timezone"`
	Host     oscfg.Host `json:"host" doc:"The saved host settings (domain and extra /etc/hosts lines)"`
}

// Host reads the host name and zone now.
func (s *Service) Host(ctx context.Context) HostView {
	var saved struct {
		Host oscfg.Host `json:"host"`
	}
	_, _ = s.Model("host", &saved)
	h, _ := os.Hostname()
	v := HostView{Hostname: h, FQDN: h, Host: saved.Host}
	if saved.Host.Domain != "" {
		v.FQDN = saved.Host.FQDN()
	}
	if out, err := s.read(ctx, "timedatectl", "show", "-p", "Timezone", "--value"); err == nil {
		v.Timezone = strings.TrimSpace(string(out))
	}
	if v.Host.Hostname == "" {
		v.Host.Hostname = h
	}
	return v
}

// TimeView is GET /system/time.
type TimeView struct {
	Now          time.Time  `json:"now"`
	Zone         string     `json:"zone"`
	Synchronized bool       `json:"synchronized"`
	NTP          bool       `json:"ntp_service"`
	Source       string     `json:"source,omitempty"`
	OffsetMS     *float64   `json:"offset_ms,omitempty"`
	Settings     oscfg.Time `json:"settings" doc:"The saved chrony sources (ubuntu pools, servers, networks served)"`
}

// Time reads the clock and chrony's state now.
func (s *Service) Time(ctx context.Context) TimeView {
	v := TimeView{Now: time.Now().UTC(), Settings: oscfg.Time{UbuntuPools: true, Servers: []oscfg.TimeServer{}}}
	_, _ = s.Model("time", &v.Settings)
	if v.Settings.Servers == nil {
		v.Settings.Servers = []oscfg.TimeServer{}
	}
	if out, err := s.read(ctx, "timedatectl", "show"); err == nil {
		kv := parseKV(string(out))
		v.Zone, v.Synchronized, v.NTP = kv["Timezone"], kv["NTPSynchronized"] == "yes", kv["NTP"] == "yes"
	}
	if out, err := s.read(ctx, "chronyc", "-c", "tracking"); err == nil {
		f := strings.Split(strings.TrimSpace(string(out)), ",")
		if len(f) > 4 {
			v.Source = f[1]
			if o, err := strconv.ParseFloat(f[4], 64); err == nil {
				ms := o * 1000
				v.OffsetMS = &ms
			}
		}
	}
	return v
}

func parseKV(s string) map[string]string {
	m := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			m[k] = v
		}
	}
	return m
}

// UpdatesView is GET /system/os-updates.
type UpdatesView struct {
	Upgradable     int           `json:"upgradable" doc:"Packages with a newer version in the configured sources (as of the last apt update)"`
	Packages       []string      `json:"packages"`
	Held           []string      `json:"held" doc:"The product's pinned packages: an update never touches them"`
	RebootRequired bool          `json:"reboot_required"`
	Policy         oscfg.Updates `json:"policy"`
}

// Updates lists what apt would upgrade (from its cache: no network call).
func (s *Service) Updates(ctx context.Context) UpdatesView {
	v := UpdatesView{Packages: []string{}, Held: append([]string{}, s.Env.Held...)}
	_, _ = s.Model("updates", &v.Policy)
	_, err := s.Env.Sys.Read("/var/run/reboot-required")
	v.RebootRequired = err == nil
	if out, err := s.read(ctx, "apt", "list", "--upgradable"); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			if i := strings.Index(l, "/"); i > 0 && strings.Contains(l, "upgradable") {
				v.Packages = append(v.Packages, l[:i])
			}
		}
	}
	v.Upgradable = len(v.Packages)
	return v
}

// SwapView is GET /system/swap.
type SwapView struct {
	Settings oscfgx.Swap `json:"settings"`
	LiveMB   int         `json:"live_mb" doc:"The swap in use by the kernel now (all swap areas)"`
	UsedMB   int         `json:"used_mb"`
}

// Swap reads /proc/swaps.
func (s *Service) Swap() SwapView {
	var v SwapView
	_, _ = s.Model("swap", &v.Settings)
	if b, err := os.ReadFile("/proc/swaps"); err == nil {
		for i, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(l)
			if i == 0 || len(f) < 4 {
				continue
			}
			sz, _ := strconv.Atoi(f[2])
			us, _ := strconv.Atoi(f[3])
			v.LiveMB += sz / 1024
			v.UsedMB += us / 1024
		}
	}
	return v
}

// SysctlView is GET /system/sysctl.
type SysctlView struct {
	Values map[string]string `json:"values"`
}

// Sysctl reads the saved operator parameters.
func (s *Service) Sysctl() SysctlView {
	v := SysctlView{Values: map[string]string{}}
	var m oscfgx.Sysctl
	if ok, _ := s.Model("sysctl", &m); ok && m.Values != nil {
		v.Values = m.Values
	}
	return v
}

// Access reads the saved access settings (an unmanaged node has a default: password login on, key only for root).
func (s *Service) Access() oscfgx.Access {
	a := oscfgx.Access{SSH: oscfgx.SSH{PasswordAuth: true, RootLogin: "prohibit-password"}, Users: []oscfgx.User{}}
	_, _ = s.Model("access", &a)
	if a.Users == nil {
		a.Users = []oscfgx.User{}
	}
	return a
}

// Firewall reads the saved firewall.
func (s *Service) Firewall() oscfgx.Firewall {
	f := oscfgx.Firewall{Mode: oscfgx.FirewallOff}
	_, _ = s.Model("firewall", &f)
	return f
}

// LogShip reads the saved log destinations.
func (s *Service) LogShip() oscfgx.LogShip {
	l := oscfgx.LogShip{Destinations: []oscfgx.LogDestination{}}
	_, _ = s.Model("logship", &l)
	if l.Destinations == nil {
		l.Destinations = []oscfgx.LogDestination{}
	}
	return l
}

// ServiceState is one unit in GET /services.
type ServiceState struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Active      string   `json:"active"`
	Sub         string   `json:"sub"`
	Enabled     string   `json:"enabled"`
	Since       string   `json:"since,omitempty"`
	Actions     []string `json:"actions" doc:"What an operator may do to the unit through POST /services/{name}/{action}"`
}

// Services reads the managed units.
func (s *Service) Services(ctx context.Context) []ServiceState {
	var out []ServiceState
	for _, n := range sortedKeys(s.Env.Units) {
		st := ServiceState{Name: n, Actions: s.Env.Units[n]}
		b, err := s.read(ctx, "systemctl", "show", n+".service", "-p", "Description,ActiveState,SubState,UnitFileState,ActiveEnterTimestamp")
		if err != nil && len(b) == 0 {
			st.Active, st.Sub = "unknown", "unknown"
		}
		kv := parseKV(string(b))
		st.Description, st.Active, st.Sub, st.Enabled, st.Since = kv["Description"], kv["ActiveState"], kv["SubState"], kv["UnitFileState"], kv["ActiveEnterTimestamp"]
		out = append(out, st)
	}
	return out
}

// LogLine is one journal entry.
type LogLine struct {
	Time     string `json:"time"`
	Unit     string `json:"unit"`
	Priority int    `json:"priority"`
	Message  string `json:"message"`
}

// Logs reads the journal. unit "" is every unit; priority is the worst level to include (0-7, 7 all).
func (s *Service) Logs(ctx context.Context, unit string, lines, priority int, since string) ([]LogLine, error) {
	args := []string{"--no-pager", "-o", "json", "-n", strconv.Itoa(lines), "-p", strconv.Itoa(priority)}
	if unit != "" {
		if _, ok := s.Env.Units[unit]; !ok {
			return nil, errors.New("not a unit this node manages")
		}
		args = append(args, "-u", unit+".service")
	}
	if since != "" {
		args = append(args, "--since", since)
	}
	b, err := s.read(ctx, "journalctl", args...)
	if err != nil && len(b) == 0 {
		return nil, err
	}
	out := []LogLine{}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var e map[string]any
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		str := func(k string) string { v, _ := e[k].(string); return v }
		ts, _ := strconv.ParseInt(str("__REALTIME_TIMESTAMP"), 10, 64)
		p, _ := strconv.Atoi(str("PRIORITY"))
		out = append(out, LogLine{Time: time.UnixMicro(ts).UTC().Format(time.RFC3339), Unit: strings.TrimSuffix(str("_SYSTEMD_UNIT"), ".service"), Priority: p, Message: str("MESSAGE")})
	}
	return out, nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// ReadCmd runs a read-only command (findmnt, ip) as the API user.
func (s *Service) ReadCmd(ctx context.Context, name string, args ...string) ([]byte, error) {
	return s.read(ctx, name, args...)
}

// GrowFor works out the growth of the root file system: the whole disk behind the partition (lsblk).
func GrowFor(ctx context.Context, s *Service, device, fstype, mount string) *oscfgx.Grow {
	out, err := s.read(ctx, "lsblk", "-no", "PKNAME,PARTN", device)
	if err != nil {
		return nil
	}
	f := strings.Fields(string(out))
	if len(f) != 2 {
		return nil
	}
	part, err := strconv.Atoi(f[1])
	if err != nil {
		return nil
	}
	g := oscfgx.Grow{Disk: "/dev/" + f[0], Part: part, Device: device, FSType: fstype, Mount: mount}
	if g.Validate() != nil {
		return nil
	}
	return &g
}
