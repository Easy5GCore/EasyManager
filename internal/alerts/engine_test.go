package alerts

import (
	"strings"
	"testing"
	"time"
)

func rule(id string, mod func(*Rule)) Rule {
	r := Rule{ID: id, Enabled: true, Severity: SevCritical, NotifyResolved: true}
	if mod != nil {
		mod(&r)
	}
	return r
}

func cond(rule, key string) Condition {
	return Condition{Rule: rule, Key: key, Title: key + " is down", Detail: "detail of " + key}
}

func states(ns []Notice) []string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Msg.State+":"+n.Msg.Key)
	}
	return out
}

func TestHoldDownRepeatAndResolve(t *testing.T) {
	rules := []Rule{rule("node_down", func(r *Rule) { r.HoldMinutes = 5; r.RepeatMinutes = 30 })}
	st := &State{}
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	obs := Observation{Conditions: []Condition{cond("node_down", "scscf")}, Known: map[string]bool{"node_down": true}}

	if got := Step(st, t0, obs, rules); len(got) != 0 {
		t.Fatalf("fired before the hold-down: %v", states(got))
	}
	if got := Step(st, t0.Add(4*time.Minute), obs, rules); len(got) != 0 {
		t.Fatalf("fired before the hold-down: %v", states(got))
	}
	got := Step(st, t0.Add(5*time.Minute), obs, rules)
	if len(got) != 1 || got[0].Msg.State != StateFiring || got[0].Msg.Severity != SevCritical {
		t.Fatalf("want one firing alert, got %v", states(got))
	}
	if got := Step(st, t0.Add(20*time.Minute), obs, rules); len(got) != 0 {
		t.Fatalf("repeated too early: %v", states(got))
	}
	got = Step(st, t0.Add(35*time.Minute), obs, rules)
	if len(got) != 1 || got[0].Msg.State != StateReminder {
		t.Fatalf("want a reminder, got %v", states(got))
	}
	got = Step(st, t0.Add(40*time.Minute), Observation{Known: map[string]bool{"node_down": true}}, rules)
	if len(got) != 1 || got[0].Msg.State != StateResolved || !strings.Contains(got[0].Msg.Detail, "Cleared after") {
		t.Fatalf("want a resolved message, got %v", states(got))
	}
	if len(st.Active) != 0 {
		t.Fatal("state not cleared")
	}
}

func TestFlapWithinHoldDownNeverAlerts(t *testing.T) {
	rules := []Rule{rule("node_down", func(r *Rule) { r.HoldMinutes = 5 })}
	st := &State{}
	t0 := time.Now().UTC()
	known := map[string]bool{"node_down": true}
	Step(st, t0, Observation{Conditions: []Condition{cond("node_down", "hss")}, Known: known}, rules)
	// It clears before the hold-down ends: nothing was sent, so no resolved message either.
	if got := Step(st, t0.Add(2*time.Minute), Observation{Known: known}, rules); len(got) != 0 {
		t.Fatalf("got %v", states(got))
	}
	// Coming back restarts the hold-down.
	Step(st, t0.Add(3*time.Minute), Observation{Conditions: []Condition{cond("node_down", "hss")}, Known: known}, rules)
	if got := Step(st, t0.Add(7*time.Minute), Observation{Conditions: []Condition{cond("node_down", "hss")}, Known: known}, rules); len(got) != 0 {
		t.Fatalf("hold-down did not restart: %v", states(got))
	}
}

func TestUnreadableSourceKeepsAlert(t *testing.T) {
	rules := []Rule{rule("backup_failed", nil)}
	st := &State{}
	t0 := time.Now().UTC()
	Step(st, t0, Observation{Conditions: []Condition{cond("backup_failed", "full.t1")}, Known: map[string]bool{"backup_failed": true}}, rules)
	// The source can't be read: not a recovery.
	if got := Step(st, t0.Add(time.Minute), Observation{}, rules); len(got) != 0 || len(st.Active) != 1 {
		t.Fatalf("an unreadable source resolved the alert: %v", states(got))
	}
}

func TestDisabledRuleAndNoResolvedMessage(t *testing.T) {
	st := &State{}
	t0 := time.Now().UTC()
	known := map[string]bool{"a": true, "b": true}
	rules := []Rule{rule("a", func(r *Rule) { r.Enabled = false }), rule("b", func(r *Rule) { r.NotifyResolved = false })}
	got := Step(st, t0, Observation{Conditions: []Condition{cond("a", "x"), cond("b", "y")}, Known: known}, rules)
	if len(got) != 1 || got[0].Msg.Key != "y" {
		t.Fatalf("got %v", states(got))
	}
	if got := Step(st, t0.Add(time.Minute), Observation{Known: known}, rules); len(got) != 0 {
		t.Fatalf("resolved message sent although it is off: %v", states(got))
	}
}

func TestEventsAndJobCursor(t *testing.T) {
	rules := []Rule{rule("upgrade_failed", nil)}
	st := &State{}
	obs := Observation{Events: []Condition{cond("upgrade_failed", "job.7")}, JobCursor: 7, JobCursorSet: true}
	got := Step(st, time.Now(), obs, rules)
	if len(got) != 1 || got[0].Msg.State != StateEvent {
		t.Fatalf("got %v", states(got))
	}
	if !st.JobCursorSet || st.JobCursor != 7 {
		t.Fatalf("cursor %+v", st)
	}
	rules[0].Enabled = false
	if got := Step(st, time.Now(), obs, rules); len(got) != 0 {
		t.Fatal("a disabled event rule sent")
	}
}

func TestValidate(t *testing.T) {
	good := Channel{Name: "ops", Type: KindEmail, Host: "smtp.example.test", Security: SecSTARTTLS, From: "a@example.test", To: []string{"b@example.test"}, Username: "u"}
	if err := good.Validate("pw", false); err != nil {
		t.Fatal(err)
	}
	if err := good.Validate("", false); err == nil {
		t.Fatal("a username without a password passed")
	}
	if err := good.Validate("", true); err != nil {
		t.Fatal(err)
	}
	bad := good
	bad.To = []string{"nope"}
	if bad.Validate("pw", false) == nil {
		t.Fatal("bad recipient passed")
	}
	if (Channel{Name: "w", Type: KindWebhook}).Validate("", false) == nil {
		t.Fatal("webhook without URL passed")
	}
	if (Channel{Name: "w", Type: KindWebhook}).Validate("ftp://x", false) == nil {
		t.Fatal("ftp URL passed")
	}
	if (Channel{Name: "t", Type: KindTelegram, ChatID: "-100123"}).Validate("123456:"+strings.Repeat("a", 30), false) != nil {
		t.Fatal("good telegram rejected")
	}
	if (Channel{Name: "t", Type: KindTelegram, ChatID: "x"}).Validate("123456:"+strings.Repeat("a", 30), false) == nil {
		t.Fatal("bad chat id passed")
	}
	if (Channel{Name: "n", Type: KindNtfy, Topic: "bad topic"}).Validate("", false) == nil {
		t.Fatal("bad topic passed")
	}
}

func TestRuleValidation(t *testing.T) {
	for _, r := range DefaultRules() {
		if err := ValidateRule(r); err != nil {
			t.Errorf("default %s: %v", r.ID, err)
		}
	}
	if ValidateRule(Rule{ID: "nope", Severity: SevInfo}) == nil {
		t.Fatal("unknown rule passed")
	}
}

func TestSeverityOverrideAckAndSilence(t *testing.T) {
	rules := []Rule{rule("node_alert", func(r *Rule) { r.Severity = SevWarning; r.RepeatMinutes = 10 })}
	st := &State{}
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	c := cond("node_alert", "core-a/disk_low/root")
	c.Severity = SevCritical
	obs := Observation{Conditions: []Condition{c}, Known: map[string]bool{"node_alert": true}}
	got := Step(st, t0, obs, rules)
	if len(got) != 1 || got[0].Msg.Severity != SevCritical {
		t.Fatalf("the alert's own severity must win: %v", got)
	}
	// Acknowledged: no reminder.
	st.Active["node_alert|core-a/disk_low/root"].Acked = true
	if got := Step(st, t0.Add(30*time.Minute), obs, rules); len(got) != 0 {
		t.Fatalf("an acknowledged alert reminded: %v", states(got))
	}
	// The same alert is not sent twice (de-duplication).
	st.Active["node_alert|core-a/disk_low/root"].Acked = false
	if got := Step(st, t0.Add(31*time.Minute), obs, rules); len(got) != 1 || got[0].Msg.State != StateReminder {
		t.Fatalf("want one reminder: %v", states(got))
	}
	if got := Step(st, t0.Add(32*time.Minute), obs, rules); len(got) != 0 {
		t.Fatalf("sent again at once: %v", states(got))
	}
	// Silenced: tracked, listed, nothing sent, not even resolved.
	quiet := func(rule, key string) bool { return rule == "node_alert" }
	if got := StepWith(st, t0.Add(60*time.Minute), obs, rules, quiet); len(got) != 0 || !st.Active["node_alert|core-a/disk_low/root"].Silenced {
		t.Fatalf("a silenced alert sent: %v", states(got))
	}
	if got := StepWith(st, t0.Add(61*time.Minute), Observation{Known: map[string]bool{"node_alert": true}}, rules, quiet); len(got) != 0 || len(st.Active) != 0 {
		t.Fatalf("a silenced alert sent a resolved message: %v", states(got))
	}
}

func TestSilenceMatches(t *testing.T) {
	now := time.Now()
	s := Silence{Rule: "node_alert", KeyPrefix: "core-a/", EndsAt: now.Add(time.Hour)}
	if !s.Matches("node_alert", "core-a/disk_low/root", now) || s.Matches("node_alert", "core-b/x", now) || s.Matches("node_down", "core-a/x", now) {
		t.Fatal("silence matching")
	}
	if s.Matches("node_alert", "core-a/x", now.Add(2*time.Hour)) {
		t.Fatal("an ended silence matched")
	}
	if !(Silence{EndsAt: now.Add(time.Hour)}).Matches("anything", "key", now) {
		t.Fatal("an open silence must match everything")
	}
}

func TestLocalConditions(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := LocalSources{
		Disks: func() []Usage {
			return []Usage{{"/", 100 << 20, 10 << 20}, {"/var/lib", 100 << 20, 3 << 20}, {"/var/log", 100 << 20, 60 << 20}}
		},
		CertNotAfter: func() (time.Time, error) { return now.AddDate(0, 0, 5), nil },
	}
	got := l.Conditions(now)
	if len(got) != 3 {
		t.Fatalf("got %+v", got)
	}
	sev := map[string]string{}
	for _, c := range got {
		sev[c.Key] = c.Severity
	}
	if sev["manager:disk:/"] != SevWarning || sev["manager:disk:/var/lib"] != SevCritical || sev["manager:cert"] != SevCritical {
		t.Fatalf("severities %v", sev)
	}
}

func TestMetricRulesHaveThresholdsAndValidate(t *testing.T) {
	rules := DefaultRules()
	n := 0
	for _, r := range rules {
		if err := ValidateRule(r); err != nil {
			t.Errorf("default %s: %v", r.ID, err)
		}
		for _, c := range Catalog {
			if c.Info.ID == r.ID && c.Info.ThresholdUnit != "" {
				n++
				if r.Threshold == 0 {
					t.Errorf("%s has a threshold unit but no default", r.ID)
				}
			}
		}
	}
	if n != 7 { // 4 metric rules, 3 Wi-Fi gateway rules
		t.Errorf("%d rules with a threshold", n)
	}
	disk := Rule{ID: RuleMetricDiskFull, Severity: SevWarning, Threshold: 120}
	if ValidateRule(disk) == nil {
		t.Error("a disk threshold of 120 percent was accepted")
	}
	disk.Threshold = 80
	if err := ValidateRule(disk); err != nil {
		t.Error(err)
	}
	if ValidateRule(Rule{ID: RuleNodeDown, Severity: SevWarning, Threshold: 5}) == nil {
		t.Error("a threshold on a rule without one was accepted")
	}
	if got := WithDefaultThreshold(Rule{ID: RuleMetricMemFull}).Threshold; got != 90 {
		t.Errorf("default memory threshold %v", got)
	}
	// Every metric rule of the catalog has queries, and every query rule is in the catalog.
	for _, d := range MetricDefs() {
		if !KnownRule(d.Rule) || len(d.Queries) == 0 {
			t.Errorf("metric def %s", d.Rule)
		}
		for _, q := range d.Queries {
			if e := q.Expr(50); e == "" || strings.Count(e, "(") != strings.Count(e, ")") || strings.Count(e, "{") != strings.Count(e, "}") {
				t.Errorf("%s: expression %q", d.Rule, e)
			}
		}
	}
}
