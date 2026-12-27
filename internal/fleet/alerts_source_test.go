package fleet

import (
	"context"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/alerts"
	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

func ruleKeys(obs alerts.Observation) map[string]string {
	out := map[string]string{}
	for _, c := range obs.Conditions {
		out[c.Rule+"|"+c.Key] = c.Severity
	}
	return out
}

// The cluster rules: what the cluster view, the pins and the owner records say become conditions of the right rule,
// a split is found, a switchover is an event, and nothing is read when no cluster is adopted.
func TestAlertObservationClusterRules(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	obs, err := s.AlertObservation(ctx, nil, alerts.GatherInput{})
	if err != nil || len(obs.Conditions) != 0 || !obs.Known[alerts.RuleManagerAlert] || obs.Known[alerts.RuleNodeDown] {
		t.Fatalf("nothing adopted: %+v %v", obs, err)
	}

	now := time.Now().UTC()
	s.cur = &adoption{coreURL: "https://192.0.2.10:8443"}
	s.live = Live{OK: true, Model: &cluster.Model{
		Pairs: []cluster.Pair{
			{Kind: cluster.KindIMS, State: "degraded", Active: "b", Nodes: []cluster.Node{{ID: "a", Role: "standby"}, {ID: "b", Role: "active"}}},
			{Kind: cluster.KindDNS, State: "ok", Active: "a", Nodes: []cluster.Node{{ID: "a", Role: "active"}, {ID: "b", Role: "active"}}},
		},
	}}
	s.alerts = Alerts{Items: []Alert{
		{Key: "pair:ims:degraded", Severity: SeverityWarning, Product: "EasyIMS", Text: "The EasyIMS pair is degraded"},
		{Key: "pair:ims:versions", Severity: SeverityInfo, Product: "EasyIMS", Text: "different versions"},
		{Key: "node:ims:a:silent", Severity: SeverityCritical, Product: "EasyIMS", Node: "a", Text: "EasyIMS node A does not answer"},
		{Key: "bgp:core-a:epdg-a", Severity: SeverityWarning, Product: "EasyCore-ePDG", Text: "BGP down"},
		{Key: "core:a:ha-peer", Severity: SeverityWarning, Product: "EasyOpen5GS", Node: "a", Text: "HA alert of the core"},
	}, PolledAt: &now}
	s.peerNotes["core-b"] = "its certificate changed"
	s.owners["ims"] = &ownState{recordErr: "token refused"}

	obs, err = s.AlertObservation(ctx, nil, alerts.GatherInput{Marks: map[string]string{"active:ims": "a", "active:dns": "a"}})
	if err != nil {
		t.Fatal(err)
	}
	got := ruleKeys(obs)
	for _, want := range []string{
		"pair_split|pair:ims:degraded", "node_down|node:ims:a:silent", "bgp_down|bgp:core-a:epdg-a", "pair_split|pair:dns:split",
		"pin_mismatch|pin:core-b", "owner_record_failing|owner:ims", "node_alert|core:a:ha-peer",
	} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	if _, ok := got["pair_split|pair:ims:versions"]; ok {
		t.Error("mixed versions during an upgrade became an alert")
	}
	if len(obs.Events) != 1 || obs.Events[0].Rule != alerts.RuleSwitchover || obs.Events[0].Key != "switchover:ims:b" {
		t.Fatalf("switchover events %+v", obs.Events)
	}
	if obs.Marks["active:ims"] != "b" {
		t.Fatalf("marks %v", obs.Marks)
	}
	if !obs.Known[alerts.RuleNodeDown] || !obs.Known[alerts.RuleBackupFailed] {
		t.Fatalf("known %v", obs.Known)
	}
	// The core cannot be read: the cluster rules keep their alerts (not known), the marks are kept.
	s.live = Live{OK: false, Failures: 3}
	obs, _ = s.AlertObservation(ctx, nil, alerts.GatherInput{Marks: map[string]string{"active:ims": "b"}})
	if obs.Known[alerts.RulePairSplit] || obs.Marks["active:ims"] != "b" {
		t.Fatalf("unreadable core: %+v", obs)
	}
}

// Failed backups and upgrades come from the jobs table: a backup alert stands until a later backup succeeds, an upgrade
// failure is one event, and the first read only sets the cursor.
func TestJobSources(t *testing.T) {
	s, db := newService(t)
	ctx := context.Background()
	ins := func(kind, status, errText string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO jobs (kind, title, status, error, finished_at) VALUES (?,?,?,NULLIF(?, ''),?)`, kind, kind+" job", status, errText, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	_, _, failed, err := latestBackupFailed(ctx, s.o.DB)
	if err != nil || failed {
		t.Fatalf("no backup yet: %v %v", failed, err)
	}
	ins("backup.cluster", "failed", "core refused")
	title, detail, failed, err := latestBackupFailed(ctx, s.o.DB)
	if err != nil || !failed || title == "" || detail != "core refused" {
		t.Fatalf("failed backup: %q %q %v %v", title, detail, failed, err)
	}
	ins("backup.cluster", "succeeded", "")
	if _, _, failed, _ := latestBackupFailed(ctx, s.o.DB); failed {
		t.Fatal("a later good backup must clear the alert")
	}
	evs, cur, err := failedUpgrades(ctx, s.o.DB, 0, false)
	if err != nil || len(evs) != 0 || cur == 0 {
		t.Fatalf("first read: %v %d %v", evs, cur, err)
	}
	time.Sleep(10 * time.Millisecond)
	ins("cluster.upgrade", "failed", "the standby did not come back")
	ins("cluster.upgrade", "succeeded", "")
	ins("backup.cluster", "failed", "not an upgrade")
	evs, cur2, err := failedUpgrades(ctx, s.o.DB, cur, true)
	if err != nil || len(evs) != 1 || evs[0].Rule != alerts.RuleUpgradeFailed || cur2 <= cur {
		t.Fatalf("upgrades: %+v %d %v", evs, cur2, err)
	}
	if evs, _, _ := failedUpgrades(ctx, s.o.DB, cur2, true); len(evs) != 0 {
		t.Fatalf("announced twice: %+v", evs)
	}
}
