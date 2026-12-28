package oshost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/oscfg"
)

// KindLogSources opens the central log's syslog receiver (TCP 5514) in
// EasyManager's own firewall to the cluster's ePDG nodes, and to nothing
// else. The central log queues it when the ePDG nodes' addresses change.
// It only adds an allow rule from the listed addresses, so it needs no
// confirm window; with the firewall off nothing is rendered (the port is
// open anyway).
const KindLogSources = "os.logsources"

// MaxLogSources bounds the addresses of os.logsources.
const MaxLogSources = 64

// LogSources is the saved os.logsources model.
type LogSources struct {
	// Port is the receiver's TCP port.
	Port int `json:"port"`
	// From are the senders (CIDR, a /32 or /128 each).
	From []string `json:"from"`
}

// LogSourcesArgs is os.logsources.
type LogSourcesArgs struct {
	LogSources LogSources `json:"log_sources"`
}

// Validate checks the arguments.
func (a *LogSourcesArgs) Validate() error {
	l := a.LogSources
	if l.Port < 1 || l.Port > 65535 {
		return errors.New("port is 1 to 65535")
	}
	if len(l.From) > MaxLogSources {
		return fmt.Errorf("at most %d sources", MaxLogSources)
	}
	for _, f := range l.From {
		if _, err := netip.ParsePrefix(f); err != nil {
			return fmt.Errorf("source %q is not a network (CIDR)", f)
		}
	}
	return nil
}

// logSourcesRule is the base rule the model adds (none without senders).
func logSourcesRule(l LogSources) (oscfg.BaseRule, bool) {
	if len(l.From) == 0 || l.Port == 0 {
		return oscfg.BaseRule{}, false
	}
	from := slices.Clone(l.From)
	slices.Sort(from)
	return oscfg.BaseRule{Rule: oscfg.Rule{Name: "central log syslog", Proto: "tcp", Ports: []string{strconv.Itoa(l.Port)}, From: from}}, true
}

func (e *Env) readModel(name string, v any) bool {
	b, err := e.Sys.Read(e.modelPath(name))
	if err != nil {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

// EffectiveFirewallBase are EasyManager's own ports and, when the central
// log has senders, its syslog receiver from them.
func (e *Env) EffectiveFirewallBase() []oscfg.BaseRule {
	base := slices.Clone(e.FirewallBase)
	var l LogSources
	if e.readModel("logsources", &l) {
		if r, ok := logSourcesRule(l); ok {
			base = append(base, r)
		}
	}
	return base
}

func (e *Env) runLogSources(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := decode[LogSourcesArgs, *LogSourcesArgs](c)
	if err != nil {
		return nil, err
	}
	if err := e.saveModel("logsources", a.LogSources); err != nil {
		return nil, err
	}
	f := oscfg.Firewall{Mode: oscfg.FirewallOff}
	if !e.readModel("firewall", &f) || f.Mode == oscfg.FirewallOff {
		return nil, nil // no firewall: nothing to open
	}
	files, err := f.Render(e.EffectiveFirewallBase())
	if err != nil {
		return nil, err
	}
	if err := e.writeFiles(files); err != nil {
		return nil, err
	}
	return nil, e.run(ctx, c, "systemctl", "restart", "easycore-firewall.service")
}

func registerLogSources(r *hostjob.Registry, e *Env) {
	r.MustRegister(hostjob.Kind{Name: KindLogSources, Validate: hostjob.Typed[LogSourcesArgs, *LogSourcesArgs](), Run: e.runLogSources,
		Timeout: time.Minute, Lock: "os.lockout"})
}

// LogSources reads the saved os.logsources model.
func (s *Service) LogSources() LogSources {
	var l LogSources
	_, _ = s.Model("logsources", &l)
	return l
}
