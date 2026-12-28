package oshost

import (
	"context"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/oscfg"
)

// The central log's receiver is opened to the ePDG nodes only, in the firewall's own table; with the firewall off
// nothing is rendered, and a later firewall change keeps the rule.
func TestLogSources(t *testing.T) {
	r := newRig(t)
	args := LogSourcesArgs{LogSources: LogSources{Port: 5514, From: []string{"192.0.2.41/32", "192.0.2.40/32"}}}
	// the firewall is off: the model is saved, nothing is rendered or restarted
	j := r.job(KindLogSources, args)
	if j.State.Status != hostjob.Succeeded {
		t.Fatalf("off: %s %v", j.State.Status, j.State.Error)
	}
	if _, ok := r.sys.files[oscfg.PathFirewall]; ok || strings.Contains(r.sys.log(), "easycore-firewall") {
		t.Fatalf("rendered with the firewall off:\n%s", r.sys.log())
	}
	if got := r.svc.LogSources(); got.Port != 5514 || len(got.From) != 2 {
		t.Fatalf("model: %+v", got)
	}
	// turning the firewall on renders the rule with it
	fj := r.job(KindFirewall, FirewallArgs{Firewall: oscfg.Firewall{Mode: oscfg.FirewallAppliance}})
	if err := r.svc.Submitter.Act(fj.Request.ID, "confirm", actor); err != nil {
		t.Fatal(err)
	}
	if err := r.ex.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	rules := string(r.sys.files[oscfg.PathFirewall])
	if !strings.Contains(rules, "ip saddr { 192.0.2.40/32, 192.0.2.41/32 } tcp dport { 5514 } accept comment \"central log syslog\"") {
		t.Fatalf("rule missing:\n%s", rules)
	}
	// new senders re-render at once, without a confirm window
	j = r.job(KindLogSources, LogSourcesArgs{LogSources: LogSources{Port: 5514, From: []string{"198.51.100.40/32"}}})
	if j.State.Status != hostjob.Succeeded {
		t.Fatalf("on: %s %v", j.State.Status, j.State.Error)
	}
	rules = string(r.sys.files[oscfg.PathFirewall])
	if !strings.Contains(rules, "198.51.100.40/32") || strings.Contains(rules, "192.0.2.40/32") || !strings.Contains(r.sys.log(), "systemctl restart easycore-firewall.service") {
		t.Fatalf("re-render:\n%s\n%s", rules, r.sys.log())
	}
	if base := r.env.EffectiveFirewallBase(); len(base) != len(r.env.FirewallBase)+1 {
		t.Fatalf("effective base: %+v", base)
	}
	// no senders: no rule
	r.job(KindLogSources, LogSourcesArgs{LogSources: LogSources{Port: 5514}})
	if strings.Contains(string(r.sys.files[oscfg.PathFirewall]), "5514") {
		t.Fatal("rule kept without senders")
	}
}

func TestLogSourcesRefusals(t *testing.T) {
	r := newRig(t)
	many := make([]string, MaxLogSources+1)
	for i := range many {
		many[i] = "192.0.2.1/32"
	}
	for name, a := range map[string]LogSources{
		"no port":     {From: []string{"192.0.2.1/32"}},
		"not a CIDR":  {Port: 5514, From: []string{"192.0.2.1; drop"}},
		"too many":    {Port: 5514, From: many},
		"port beyond": {Port: 70000},
	} {
		if _, err := r.svc.Queue(KindLogSources, LogSourcesArgs{LogSources: a}, actor, ""); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
