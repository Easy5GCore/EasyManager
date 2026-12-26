package api

// EasyManager's own node's OS settings (Batch 4 of the API coverage plan): the same contract every Easy5GCore node offers.
//
//	GET/PUT  /system/host                      host name, domain, time zone
//	GET/PUT  /system/time                      chrony sources, zone;  POST /system/time/set, /system/time/sync
//	GET      /system/os-updates                what apt would upgrade; POST /apply, /restart; GET/PUT /policy
//	POST     /system/reboot, /system/shutdown  switch_first on the active node of a pair
//	GET      /system/storage                   disks and file systems; POST /storage/grow
//	GET/PUT  /system/swap, /system/sysctl
//	GET/PUT  /system/access                    SSH and operator accounts (120 s confirm, reverts alone)
//	GET/PUT  /system/firewall                  nftables (120 s confirm, reverts alone)
//	GET/PUT  /system/network/management        the management NIC and resolvers (120 s confirm, listen-follow, re-addressing order)
//	GET/PUT  /system/settings                  easymanager.yaml: owner.*, log, fleet
//	GET      /services; POST /services/{name}/{action};  GET /logs;  GET/PUT /logs/destinations
//	GET      /system/hostjobs, /system/hostjobs/{id};  POST /system/hostjobs/{id}/confirm|revert|cancel
//
// The API is unprivileged: every change is a typed hostjob request (internal/oshost) that the root helper runs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/oscfgx"
	"github.com/Easy5GCore/EasyManager/internal/oshost"
)

// HostJobRef is the answer to every OS-settings change: the job the root helper runs.
type HostJobRef struct {
	JobID string `json:"job_id" doc:"Read it with GET /system/hostjobs/{id}"`
	Kind  string `json:"kind"`
	State string `json:"state"`
	// ConfirmRequired: the change waits for POST /system/hostjobs/{id}/confirm and reverts on its own after ConfirmSeconds.
	ConfirmRequired bool     `json:"confirm_required"`
	ConfirmSeconds  int      `json:"confirm_seconds,omitempty"`
	ConfirmOn       []string `json:"confirm_on,omitempty" doc:"The addresses the confirm must arrive on (a re-addressing: the NEW management address)"`
}

type idemHeader struct {
	Idem string `header:"Idempotency-Key" required:"false" maxLength:"128" doc:"A retried request with the same key returns the first job"`
}

func (s *Server) osOrErr() (*oshost.Service, error) {
	if s.d.OS == nil {
		return nil, huma.Error503ServiceUnavailable("this node's OS-settings helper is not set up")
	}
	return s.d.OS, nil
}

func hostjobErr(err error) error {
	switch {
	case errors.Is(err, hostjob.ErrInvalid):
		return problem(http.StatusUnprocessableEntity, "os.invalid", err.Error())
	case errors.Is(err, hostjob.ErrConflict):
		return problem(http.StatusConflict, "os.busy", err.Error())
	case errors.Is(err, hostjob.ErrIdempotency):
		return problem(http.StatusConflict, "os.idempotency", "that Idempotency-Key was used for a different request")
	case errors.Is(err, hostjob.ErrNotFound):
		return huma.Error404NotFound("no such job")
	case errors.Is(err, hostjob.ErrState):
		return problem(http.StatusConflict, "os.state", err.Error())
	}
	return err
}

func refOf(j *hostjob.Job, confirm bool, on ...string) HostJobRef {
	st := string(j.State.Status)
	if st == "" {
		st = string(hostjob.Queued)
	}
	r := HostJobRef{JobID: j.Request.ID, Kind: j.Request.Kind, State: st, ConfirmRequired: confirm, ConfirmOn: on}
	if confirm {
		r.ConfirmSeconds = int(oshost.ConfirmWindow.Seconds())
	}
	return r
}

func (s *Server) hostjobActor(p *auth.Principal, via string) hostjob.Actor {
	return hostjob.Actor{Type: "user", ID: p.Username, Via: via}
}

// osQueue queues one kind and audits it.
func (s *Server) osQueue(ctx context.Context, p *auth.Principal, kind, action string, args any, idem string, confirm bool, details map[string]any, on ...string) (*struct{ Body HostJobRef }, error) {
	svc, err := s.osOrErr()
	if err != nil {
		return nil, err
	}
	j, err := svc.Queue(kind, args, s.hostjobActor(p, "api"), idem)
	if err != nil {
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "system", Result: audit.ResultFailure, Error: err.Error()})
		return nil, hostjobErr(err)
	}
	if details == nil {
		details = map[string]any{}
	}
	details["by"], details["job"] = p.Username, j.Request.ID
	s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "system", TargetID: j.Request.ID, Result: audit.ResultSuccess, Details: details})
	return &struct{ Body HostJobRef }{Body: refOf(j, confirm, on...)}, nil
}

type bodyIn[T any] struct {
	idemHeader
	Body T
}

type getOut[T any] = struct{ Body T }

// opGet registers GET path returning f().
func opGet[T any](s *Server, id, path, summary string, perm auth.Permission, f func(ctx context.Context, svc *oshost.Service) (T, error)) {
	huma.Register(s.api, huma.Operation{OperationID: id, Method: http.MethodGet, Path: path, Summary: summary, Tags: []string{"system"}},
		func(ctx context.Context, _ *struct{}) (*getOut[T], error) {
			if _, err := require(ctx, perm); err != nil {
				return nil, err
			}
			svc, err := s.osOrErr()
			if err != nil {
				return nil, err
			}
			v, err := f(ctx, svc)
			if err != nil {
				return nil, err
			}
			return &getOut[T]{Body: v}, nil
		})
}

// opSet registers a change that queues kind with args built from the body. confirm: the kind waits for a confirm.
func opSet[T any](s *Server, id, method, path, summary, desc, kind, action string, perm auth.Permission, confirm bool, build func(in T) (any, map[string]any)) {
	huma.Register(s.api, huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Description: desc, Tags: []string{"system"}, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *bodyIn[T]) (*struct{ Body HostJobRef }, error) {
			p, err := require(ctx, perm)
			if err != nil {
				return nil, err
			}
			args, det := build(in.Body)
			return s.osQueue(ctx, p, kind, action, args, in.Idem, confirm, det)
		})
}

// opQueue registers a body-less POST that queues one kind.
func opQueue(s *Server, id, path, summary, kind, action string, perm auth.Permission) {
	huma.Register(s.api, huma.Operation{OperationID: id, Method: http.MethodPost, Path: path, Summary: summary, Tags: []string{"system"}, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *idemHeader) (*struct{ Body HostJobRef }, error) {
			p, err := require(ctx, perm)
			if err != nil {
				return nil, err
			}
			return s.osQueue(ctx, p, kind, action, oshost.Empty{}, in.Idem, false, nil)
		})
}

type powerIn struct {
	idemHeader
	Body struct {
		SwitchFirst bool `json:"switch_first" required:"false" doc:"The active node of a pair hands over first and waits until its peer is active"`
		Force       bool `json:"force" required:"false" doc:"Act on an active node without handing over (a service gap)"`
	}
}

// opPower registers reboot or shutdown.
func opPower(s *Server, id, path, summary, kind, action string, perm auth.Permission) {
	huma.Register(s.api, huma.Operation{OperationID: id, Method: http.MethodPost, Path: path, Summary: summary, Tags: []string{"system"}, DefaultStatus: http.StatusAccepted,
		Description: "A single or standby node acts at once. The active node of a pair needs switch_first (hand over, wait for the peer) or force."},
		func(ctx context.Context, in *powerIn) (*struct{ Body HostJobRef }, error) {
			p, err := require(ctx, perm)
			if err != nil {
				return nil, err
			}
			d, err := oscfg.CheckPower(s.haRoleForPower(), oscfg.PowerRequest{Action: action, SwitchFirst: in.Body.SwitchFirst, Force: in.Body.Force})
			if err != nil {
				return nil, problem(http.StatusConflict, "os.power", err.Error())
			}
			if d.SwitchOverFirst {
				if err := s.switchBeforePower(ctx); err != nil {
					return nil, problem(http.StatusConflict, "os.power_switch", err.Error())
				}
			}
			return s.osQueue(ctx, p, kind, "system."+action, oshost.Empty{}, in.Idem, false, map[string]any{"switch_first": d.SwitchOverFirst})
		})
}

const confirmDoc = " The change waits for POST /system/hostjobs/{id}/confirm for 120 s and reverts on its own when nobody confirms (also after a crash or a reboot)."

func (s *Server) registerOS() {
	// ---- host, time
	type hostBody struct {
		oscfg.Host
		Timezone string `json:"timezone,omitempty" doc:"IANA zone, for example Europe/Berlin (empty keeps the current one)"`
	}
	opGet(s, "getSystemHost", "/system/host", "Host name, domain and time zone", auth.PermSystemRead, func(ctx context.Context, svc *oshost.Service) (oshost.HostView, error) {
		return svc.Host(ctx), nil
	})
	opSet(s, "putSystemHost", http.MethodPut, "/system/host", "Set the host name, the domain, the extra /etc/hosts lines and the time zone", "", oshost.KindHost, "system.host", auth.PermSystemWrite, false,
		func(in hostBody) (any, map[string]any) {
			return oshost.HostArgs{Host: in.Host, Timezone: in.Timezone}, map[string]any{"hostname": in.Hostname, "timezone": in.Timezone}
		})
	opGet(s, "getSystemTime", "/system/time", "The clock, its source and the saved chrony settings", auth.PermSystemRead, func(ctx context.Context, svc *oshost.Service) (oshost.TimeView, error) {
		return svc.Time(ctx), nil
	})
	opSet(s, "putSystemTime", http.MethodPut, "/system/time", "Set the time zone and the chrony sources", "Writes chrony's source file and restarts chrony.", oshost.KindTime, "system.time", auth.PermSystemWrite, false,
		func(in oscfg.Time) (any, map[string]any) {
			return oshost.TimeArgs{Time: in}, map[string]any{"zone": in.Zone, "servers": len(in.Servers)}
		})
	type setTime struct {
		Time time.Time `json:"time" doc:"RFC 3339; the NTP client is switched off for a moment and on again"`
	}
	opSet(s, "setSystemTime", http.MethodPost, "/system/time/set", "Set the clock by hand", "", oshost.KindTimeSet, "system.time_set", auth.PermSystemWrite, false,
		func(in setTime) (any, map[string]any) { return oshost.TimeSetArgs{Time: in.Time}, nil })
	opQueue(s, "syncSystemTime", "/system/time/sync", "Step the clock to the NTP sources now", oshost.KindTimeSync, "system.time_sync", auth.PermSystemWrite)

	// ---- OS updates
	opGet(s, "getSystemOSUpdates", "/system/os-updates", "What apt would upgrade, the held packages and the policy", auth.PermSystemRead, func(ctx context.Context, svc *oshost.Service) (oshost.UpdatesView, error) {
		return svc.Updates(ctx), nil
	})
	opQueue(s, "applySystemOSUpdates", "/system/os-updates/apply", "Install the OS updates (apt-get upgrade, non-interactive; the product's pinned packages are held; never reboots)", oshost.KindUpdates, "system.os_updates", auth.PermSystemWrite)
	opQueue(s, "restartSystemOSUpdateServices", "/system/os-updates/restart", "Restart the services that run outdated libraries (needrestart)", oshost.KindRestart, "system.os_updates_restart", auth.PermSystemWrite)
	opGet(s, "getSystemOSUpdatePolicy", "/system/os-updates/policy", "The OS update policy", auth.PermSystemRead, func(_ context.Context, svc *oshost.Service) (oscfg.Updates, error) {
		return svc.Updates(context.Background()).Policy, nil
	})
	opSet(s, "putSystemOSUpdatePolicy", http.MethodPut, "/system/os-updates/policy", "Set the OS update policy", "A reboot is never automatic.", oshost.KindPolicy, "system.os_updates_policy", auth.PermSystemWrite, false,
		func(in oscfg.Updates) (any, map[string]any) { return oshost.PolicyArgs{Updates: in}, nil })

	// ---- reboot, shutdown
	opPower(s, "rebootSystem", "/system/reboot", "Reboot this node", oshost.KindReboot, oscfg.Reboot, auth.PermSystemPower)
	opPower(s, "shutdownSystem", "/system/shutdown", "Shut this node down (only its hypervisor can start it again)", oshost.KindShutdown, oscfg.Shutdown, auth.PermSystemPower)

	// ---- storage, swap, sysctl
	opGet(s, "getSystemStorage", "/system/storage", "Disks and file systems", auth.PermSystemRead, func(ctx context.Context, svc *oshost.Service) (StorageView, error) {
		return s.storageView(ctx, svc), nil
	})
	opSet(s, "growSystemStorage", http.MethodPost, "/system/storage/grow", "Grow the root file system into the free space of its disk", "growpart, then resize2fs (ext4) or xfs_growfs.",
		oshost.KindGrow, "system.storage_grow", auth.PermSystemWrite, false, func(in oscfgx.Grow) (any, map[string]any) { return oshost.GrowArgs{Grow: in}, nil })
	opGet(s, "getSystemSwap", "/system/swap", "The swap file", auth.PermSystemRead, func(_ context.Context, svc *oshost.Service) (oshost.SwapView, error) { return svc.Swap(), nil })
	opSet(s, "putSystemSwap", http.MethodPut, "/system/swap", "Create, resize or remove the swap file", "", oshost.KindSwap, "system.swap", auth.PermSystemWrite, false,
		func(in oscfgx.Swap) (any, map[string]any) { return oshost.SwapArgs{Swap: in}, nil })
	opGet(s, "getSystemSysctl", "/system/sysctl", "The operator's kernel parameters", auth.PermSystemRead, func(_ context.Context, svc *oshost.Service) (oshost.SysctlView, error) { return svc.Sysctl(), nil })
	opSet(s, "putSystemSysctl", http.MethodPut, "/system/sysctl", "Set the operator's kernel parameters", "Only net., vm., fs. and kernel. keys; the ones that run a program (kernel.core_pattern, ...) are refused.",
		oshost.KindSysctl, "system.sysctl", auth.PermSystemWrite, false, func(in oscfgx.Sysctl) (any, map[string]any) { return oshost.SysctlArgs{Sysctl: in}, nil })

	// ---- access, firewall
	opGet(s, "getSystemAccess", "/system/access", "SSH and the operator accounts", auth.PermSystemRead, func(_ context.Context, svc *oshost.Service) (oscfgx.Access, error) { return svc.Access(), nil })
	opSet(s, "putSystemAccess", http.MethodPut, "/system/access", "Set SSH (password login, root login, port) and the accounts with their keys",
		"Refused when password login is off and no account would hold a key. sshd -t runs before the reload."+confirmDoc,
		oshost.KindAccess, "system.access", auth.PermSystemWrite, true, func(in oscfgx.Access) (any, map[string]any) {
			return oshost.AccessArgs{Access: in}, map[string]any{"users": len(in.Users), "password_auth": in.SSH.PasswordAuth}
		})
	opGet(s, "getSystemFirewall", "/system/firewall", "The firewall", auth.PermSystemRead, func(_ context.Context, svc *oshost.Service) (FirewallView, error) {
		return FirewallView{Firewall: svc.Firewall(), Base: svc.Env.FirewallBase}, nil
	})
	opSet(s, "putSystemFirewall", http.MethodPut, "/system/firewall", "Set the firewall: off, appliance (this node's own ports) or scoped (management ports only from the given networks)",
		"One nftables table (easycore_fw); nothing else on the host is touched."+confirmDoc,
		oshost.KindFirewall, "system.firewall", auth.PermSystemWrite, true, func(in oscfgx.Firewall) (any, map[string]any) {
			return oshost.FirewallArgs{Firewall: in}, map[string]any{"mode": in.Mode}
		})

	// ---- services, logs
	opGet(s, "listServices", "/services", "The units this node lets an operator manage", auth.PermSystemRead, func(ctx context.Context, svc *oshost.Service) ([]oshost.ServiceState, error) {
		return svc.Services(ctx), nil
	})
	type svcIn struct {
		idemHeader
		Name   string `path:"name"`
		Action string `path:"action" enum:"start,stop,restart,enable,disable"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "serviceAction", Method: http.MethodPost, Path: "/services/{name}/{action}", Summary: "Start, stop, restart, enable or disable a managed unit", Tags: []string{"system"}, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *svcIn) (*struct{ Body HostJobRef }, error) {
			p, err := require(ctx, auth.PermSystemWrite)
			if err != nil {
				return nil, err
			}
			return s.osQueue(ctx, p, oshost.KindService, "system.service", oshost.ServiceArgs{Unit: in.Name, Action: in.Action}, in.Idem, false, map[string]any{"unit": in.Name, "action": in.Action})
		})
	type logsIn struct {
		Unit     string `query:"unit" doc:"A managed unit (empty: all)"`
		Lines    int    `query:"lines" default:"200" minimum:"1" maximum:"2000"`
		Priority int    `query:"priority" default:"7" minimum:"0" maximum:"7" doc:"The worst level to include: 3 errors, 4 warnings, 6 info, 7 debug"`
		Since    string `query:"since" maxLength:"40" pattern:"^[0-9A-Za-z :.+-]*$" doc:"journalctl --since, for example '1 hour ago'"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getLogs", Method: http.MethodGet, Path: "/logs", Summary: "The journal of the managed units", Tags: []string{"system"}},
		func(ctx context.Context, in *logsIn) (*struct{ Body []oshost.LogLine }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.osOrErr()
			if err != nil {
				return nil, err
			}
			l, err := svc.Logs(ctx, in.Unit, in.Lines, in.Priority, in.Since)
			if err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "os.logs", err.Error())
			}
			return &struct{ Body []oshost.LogLine }{Body: l}, nil
		})
	opGet(s, "getLogDestinations", "/logs/destinations", "Where the logs are shipped (syslog)", auth.PermSystemRead, func(_ context.Context, svc *oshost.Service) (oscfgx.LogShip, error) { return svc.LogShip(), nil })
	opSet(s, "putLogDestinations", http.MethodPut, "/logs/destinations", "Ship the logs to syslog servers", "rsyslog forwards everything to each destination.",
		oshost.KindLogShip, "system.logship", auth.PermSystemWrite, false, func(in oscfgx.LogShip) (any, map[string]any) {
			return oshost.LogShipArgs{LogShip: in}, map[string]any{"destinations": len(in.Destinations)}
		})

	// ---- easymanager.yaml
	opGet(s, "getSystemSettings", "/system/settings", "The operator keys of easymanager.yaml", auth.PermSystemRead, func(_ context.Context, _ *oshost.Service) (SettingsView, error) {
		c := s.d.Config
		return SettingsView{OwnerWebURL: c.Owner.WebURL, OwnerCallerAddrs: append([]string{}, c.Owner.CallerAddresses...), LogLevel: c.Log.Level, LogJSON: c.Log.JSON,
			FleetServiceSeconds: int(c.Fleet.ServiceInterval.Seconds()), Listen: c.HTTP.Listen}, nil
	})
	opSet(s, "putSystemSettings", http.MethodPut, "/system/settings", "Change operator keys of easymanager.yaml (owner.web_url, owner.caller_addresses, log, fleet)",
		"Only the keys you send change; the API restarts to read them. The listen address is changed through /system/network/management, not here.",
		oshost.KindSettings, "system.settings", auth.PermSystemWrite, false, func(in oshost.SettingsArgs) (any, map[string]any) { return in, nil })

	s.registerHostJobs()
	s.registerMgmt()
}

// FirewallView is GET /system/firewall.
type FirewallView struct {
	Firewall oscfgx.Firewall   `json:"firewall"`
	Base     []oscfgx.BaseRule `json:"base" doc:"This node's own ports, always open; scoped mode limits the ones marked management to management_from"`
}

// SettingsView is GET /system/settings.
type SettingsView struct {
	OwnerWebURL         string   `json:"owner_web_url"`
	OwnerCallerAddrs    []string `json:"owner_caller_addresses"`
	LogLevel            string   `json:"log_level"`
	LogJSON             bool     `json:"log_json"`
	FleetServiceSeconds int      `json:"fleet_service_interval_seconds"`
	Listen              string   `json:"listen" doc:"http.listen; read only here"`
}

// StorageView is GET /system/storage.
type StorageView struct {
	Disks []StorageDisk `json:"disks"`
	// Grow is what POST /system/storage/grow would run for the root file system (empty when it cannot be worked out).
	Grow *oscfgx.Grow `json:"grow,omitempty" required:"false"`
}

// StorageDisk is one file system.
type StorageDisk struct {
	Path    string `json:"path"`
	Device  string `json:"device,omitempty"`
	TotalMB int64  `json:"total_mb"`
	FreeMB  int64  `json:"free_mb"`
}

func (s *Server) storageView(ctx context.Context, svc *oshost.Service) StorageView {
	v := StorageView{Disks: []StorageDisk{}}
	for _, d := range readHost().Disks {
		v.Disks = append(v.Disks, StorageDisk{Path: d.Mount, TotalMB: int64(d.Total >> 20), FreeMB: int64(d.Free >> 20)})
	}
	if out, err := svc.ReadCmd(ctx, "findmnt", "-n", "-o", "SOURCE,FSTYPE,TARGET", "/"); err == nil {
		f := strings.Fields(string(out))
		if len(f) == 3 && strings.HasPrefix(f[0], "/dev/") {
			if g := oshost.GrowFor(ctx, svc, f[0], f[1], f[2]); g != nil {
				v.Grow = g
			}
		}
	}
	return v
}

// ---- pair role for reboot and shutdown

func (s *Server) haRoleForPower() oscfg.Role {
	if s.d.HA == nil || s.d.HA.Control == nil {
		return oscfg.RoleSingle
	}
	switch r := s.d.HA.role(); {
	case !r.Paired:
		return oscfg.RoleSingle
	case r.Role == "active":
		return oscfg.RoleActive
	}
	return oscfg.RoleStandby
}

// switchBeforePower hands the pair over and waits until this node is no longer the active one.
func (s *Server) switchBeforePower(ctx context.Context) error {
	r, err := s.d.HA.Control.Switchover(ctx)
	if err != nil {
		return fmt.Errorf("the HA controller: %w", err)
	}
	if !r.Accepted {
		return errors.New(r.Reason)
	}
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if s.d.HA.role().Role != "active" {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return errors.New("the peer did not become active within 90 s; nothing was done")
}

// ---- jobs

// HostJobView is a job as the root helper keeps it.
type HostJobView struct {
	ID              string          `json:"id"`
	Kind            string          `json:"kind"`
	State           string          `json:"state" enum:"queued,running,awaiting_confirm,succeeded,failed,reverted,canceled"`
	Step            string          `json:"step,omitempty"`
	Progress        int             `json:"progress"`
	Log             []string        `json:"log_tail,omitempty"`
	Result          json.RawMessage `json:"result,omitempty" required:"false" type:"object"`
	Error           string          `json:"error,omitempty"`
	ConfirmDeadline *time.Time      `json:"confirm_deadline,omitempty"`
	SecondsLeft     int             `json:"seconds_left,omitempty"`
	ConfirmOn       []string        `json:"confirm_on,omitempty" doc:"A re-addressing: the confirm must arrive on one of these addresses"`
	Actor           string          `json:"actor"`
	Created         time.Time       `json:"created"`
	Started         *time.Time      `json:"started,omitempty"`
	Finished        *time.Time      `json:"finished,omitempty"`
}

func (s *Server) hostjobView(j hostjob.Job) HostJobView {
	st := string(j.State.Status)
	if st == "" {
		st = string(hostjob.Queued)
	}
	v := HostJobView{ID: j.Request.ID, Kind: j.Request.Kind, State: st, Step: j.State.Step, Progress: j.State.Progress, Log: j.State.LogTail,
		Result: j.State.Result, Error: j.State.Error, ConfirmDeadline: j.State.ConfirmDeadline, Actor: j.Request.Actor.ID, Created: j.Request.Created,
		Started: j.State.Started, Finished: j.State.Finished}
	if len(v.Result) == 0 {
		v.Result = nil
	}
	if j.State.ConfirmDeadline != nil {
		if d := int(time.Until(*j.State.ConfirmDeadline).Seconds()); d > 0 {
			v.SecondsLeft = d
		}
	}
	if j.Request.Kind == oshost.KindMgmt && st == string(hostjob.AwaitingConfirm) {
		if a, err := hostjob.DecodeArgs[oshost.MgmtArgs, *oshost.MgmtArgs](j.Request.Args); err == nil {
			if ch, err := oscfg.PlanChange(a.Old, a.New); err == nil && ch.Readdressed() {
				for _, x := range ch.Added {
					v.ConfirmOn = append(v.ConfirmOn, x.String())
				}
			}
		}
	}
	return v
}

func (s *Server) registerHostJobs() {
	tags := []string{"system"}
	huma.Register(s.api, huma.Operation{OperationID: "listHostJobs", Method: http.MethodGet, Path: "/system/hostjobs", Summary: "This node's OS-settings jobs (newest first)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []HostJobView }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.osOrErr()
			if err != nil {
				return nil, err
			}
			all, err := svc.Submitter.List()
			if err != nil {
				return nil, s.internal(err)
			}
			out := []HostJobView{}
			for i := len(all) - 1; i >= 0 && len(out) < 100; i-- {
				out = append(out, s.hostjobView(all[i]))
			}
			return &struct{ Body []HostJobView }{Body: out}, nil
		})
	type idIn = hostJobID
	huma.Register(s.api, huma.Operation{OperationID: "getHostJob", Method: http.MethodGet, Path: "/system/hostjobs/{id}", Summary: "One OS-settings job", Tags: tags},
		func(ctx context.Context, in *idIn) (*struct{ Body HostJobView }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.osOrErr()
			if err != nil {
				return nil, err
			}
			j, err := svc.Submitter.Get(in.ID)
			if err != nil {
				return nil, hostjobErr(err)
			}
			return &struct{ Body HostJobView }{Body: s.hostjobView(*j)}, nil
		})
	opJobAction(s, "confirmHostJob", "confirm", "Keep the change (cancels the automatic revert)", auth.PermSystemWrite)
	opJobAction(s, "revertHostJob", "revert", "Undo the change now", auth.PermSystemWrite)
	opJobAction(s, "cancelHostJob", "cancel", "Cancel a job that has not started", auth.PermSystemWrite)
}

type hostJobID struct {
	ID string `path:"id" pattern:"^[0-9A-Za-z]{26}$"`
}

// opJobAction registers POST /system/hostjobs/{id}/<action>.
func opJobAction(s *Server, id, action, summary string, perm auth.Permission) {
	huma.Register(s.api, huma.Operation{OperationID: id, Method: http.MethodPost, Path: "/system/hostjobs/{id}/" + action, Summary: summary, Tags: []string{"system"}, DefaultStatus: http.StatusAccepted,
		Description: "A re-addressing of the management NIC is confirmed only by a request that arrives on the NEW address: it proves the new path works."},
		func(ctx context.Context, in *hostJobID) (*struct{ Body HostJobView }, error) {
			p, err := require(ctx, perm)
			if err != nil {
				return nil, err
			}
			svc, err := s.osOrErr()
			if err != nil {
				return nil, err
			}
			j, err := svc.Submitter.Get(in.ID)
			if err != nil {
				return nil, hostjobErr(err)
			}
			if action == "confirm" && j.Request.Kind == oshost.KindMgmt {
				if err := s.checkMgmtConfirm(ctx, j); err != nil {
					s.auditWrite(ctx, audit.Entry{Action: "system.hostjob_confirm", TargetType: "system", TargetID: in.ID, Result: audit.ResultFailure, Error: err.Error()})
					return nil, err
				}
			}
			if action == "confirm" && j.Request.Kind == oshost.KindMgmt {
				s.dropOldCallers(svc, j) // the new address works: the old one leaves the callers
			}
			if err := svc.Submitter.Act(in.ID, action, s.hostjobActor(p, "api")); err != nil {
				return nil, hostjobErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "system.hostjob_" + action, TargetType: "system", TargetID: in.ID, Result: audit.ResultSuccess, Details: map[string]any{"kind": j.Request.Kind, "by": p.Username}})
			return &struct{ Body HostJobView }{Body: s.hostjobView(*j)}, nil
		})
}

// dropOldCallers is the last step of re-addressing: after the confirm the removed addresses are no longer callers.
func (s *Server) dropOldCallers(svc *oshost.Service, j *hostjob.Job) {
	a, err := hostjob.DecodeArgs[oshost.MgmtArgs, *oshost.MgmtArgs](j.Request.Args)
	if err != nil {
		return
	}
	ch, err := oscfg.PlanChange(a.Old, a.New)
	if err != nil || !ch.Readdressed() {
		return
	}
	c := oshost.LoadCallers(svc.Env.StateDir)
	for _, x := range ch.Removed {
		c.Remove = append(c.Remove, x.String())
	}
	if err := oshost.SaveCallers(svc.Env.StateDir, c); err != nil {
		s.d.Log.Warn("os: saving the callers after a management change", "err", err)
	}
}

// checkMgmtConfirm accepts a management confirm only on the new address (oscfg.Window).
func (s *Server) checkMgmtConfirm(ctx context.Context, j *hostjob.Job) error {
	if j.State.Status != hostjob.AwaitingConfirm || j.State.ConfirmDeadline == nil {
		return problem(http.StatusConflict, "os.not_waiting", "no management change is waiting for a confirm")
	}
	a, err := hostjob.DecodeArgs[oshost.MgmtArgs, *oshost.MgmtArgs](j.Request.Args)
	if err != nil {
		return hostjobErr(err)
	}
	ch, err := oscfg.PlanChange(a.Old, a.New)
	if err != nil {
		return hostjobErr(err)
	}
	local, ok := localAddrFrom(ctx)
	if !ok {
		return problem(http.StatusConflict, "os.confirm_address", "the address this request arrived on is not known")
	}
	w := oscfg.OpenWindow(ch, j.State.ConfirmDeadline.Add(-oshost.ConfirmWindow), oshost.ConfirmWindow)
	if err := w.Confirm(local, s.netNow()); err != nil {
		code := "os.confirm_address"
		if errors.Is(err, oscfg.ErrExpired) {
			code = "os.expired"
		}
		return problem(http.StatusConflict, code, err.Error()+": "+confirmOnHint(ch))
	}
	return nil
}

func confirmOnHint(ch oscfg.Change) string {
	var l []string
	for _, a := range ch.Added {
		l = append(l, a.String())
	}
	if len(l) == 0 {
		return "send the confirm to the node"
	}
	return "send the confirm to " + strings.Join(l, " or ")
}

func localAddrFrom(ctx context.Context) (netip.Addr, bool) {
	ri, _ := ctx.Value(requestInfoKey).(requestInfo)
	if ri.local == nil {
		return netip.Addr{}, false
	}
	ap, perr := netip.ParseAddrPort(ri.local.String())
	if perr != nil {
		return netip.Addr{}, false
	}
	return ap.Addr().Unmap(), true
}
