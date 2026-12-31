package fleet

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/alerts"
	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// The alert engine's sources (internal/alerts): what every node says about
// itself (GET /api/v1/alerts/active on core, IMS, DNS and ePDG nodes) and the
// cluster-level conditions EasyManager works out itself: a pair split or
// degraded, a node silent, a BGP session down, an owner record failing, a pin
// mismatch, a failed backup, a failed upgrade, a switchover.

// NodeAlertsPath is the node API path every product serves (the standby scope).
const NodeAlertsPath = "/api/v1/alerts/active"

// nodeAlert is one alert of a node, as GET /alerts/active serves it.
type nodeAlert struct {
	Rule      string    `json:"rule"`
	Key       string    `json:"key"`
	Title     string    `json:"title"`
	Detail    string    `json:"detail"`
	Severity  string    `json:"severity"`
	Since     time.Time `json:"since"`
	Firing    bool      `json:"firing"`
	RuleTitle string    `json:"rule_title"`
}

// nodeRead is what reading one node's alerts gave.
type nodeRead struct {
	prefix string // "core-a"
	title  string // "EasyOpen5GS node A"
	alerts []nodeAlert
	err    error
	// skip: the node cannot be read (EasyManager does not own it): not an error to alert about.
	skip bool
}

const (
	nodeReadTimeout = 4 * time.Second
	maxNodeAlerts   = 2 << 20
)

func nodeSeverity(s string) string {
	switch s {
	case alerts.SevCritical, alerts.SevWarning, alerts.SevInfo:
		return s
	}
	return alerts.SevWarning
}

// readNodeAlerts reads one node's active alerts.
func (s *Service) readNodeAlerts(ctx context.Context, product, letter string) nodeRead {
	r := nodeRead{prefix: product + "-" + letter, title: fmt.Sprintf("%s node %s", cluster.Products[product], strings.ToUpper(letter))}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	var resp *http.Response
	var err error
	if product == cluster.KindEPDG {
		resp, err = s.epdgStreamH(ctx, letter, http.MethodGet, NodeAlertsPath, "", "", -1, nil, nil)
	} else {
		resp, err = s.StandbyStream(ctx, product, letter, http.MethodGet, NodeAlertsPath, "", "", nil)
	}
	if err != nil {
		var ne *NotOwnedError
		if errors.As(err, &ne) || errors.Is(err, ErrNotAdopted) {
			r.skip = true
		}
		r.err = err
		return r
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
		// A node that does not serve it yet (an older release): nothing to read, nothing to alert about.
		r.skip = true
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return r
	case resp.StatusCode/100 != 2:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		r.err = fmt.Errorf("the node answered %d", resp.StatusCode)
		return r
	}
	if e := json.NewDecoder(io.LimitReader(resp.Body, maxNodeAlerts)).Decode(&r.alerts); e != nil {
		r.err = fmt.Errorf("the node's alert list is not readable: %w", e)
	}
	return r
}

// AlertObservation is the engine's source: it reads every node and works
// out the cluster rules. It never returns an error: a source that cannot be
// read is left out of Known and the engine keeps its alerts as they are.
func (s *Service) AlertObservation(ctx context.Context, rules []alerts.Rule, in alerts.GatherInput) (alerts.Observation, error) {
	obs := alerts.Observation{Known: map[string]bool{}, Marks: map[string]string{}}
	s.mu.Lock()
	a := s.cur
	live := s.live
	items := append([]Alert(nil), s.alerts.Items...)
	notes := map[string]string{}
	for k, v := range s.peerNotes {
		notes[k] = v
	}
	recErrs := map[string]string{}
	for k, o := range s.owners {
		if o != nil && o.recordErr != "" {
			recErrs[k] = o.recordErr
		}
	}
	s.mu.Unlock()
	// The Wi-Fi gateway is EasyManager's own (it is owned with or without an adopted cluster).
	s.agwConditions(ctx, rules, &obs)
	if a == nil {
		// Nothing adopted: no cluster to watch; EasyManager's own checks still run.
		obs.Known[alerts.RuleManagerAlert] = true
		return obs, nil
	}
	cond := func(rule, key, title, detail, sev, source string) {
		obs.Conditions = append(obs.Conditions, alerts.Condition{Rule: rule, Key: key, Title: title, Detail: detail, Severity: sev, Source: source})
	}

	// Nodes' own alerts, read in parallel.
	var reads []nodeRead
	if m := live.Model; m != nil {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for _, p := range m.Pairs {
			// The Wi-Fi gateway kit has no alert list of its own (GET /alerts/active): its conditions are agwConditions.
			if p.State == "absent" || p.Kind == cluster.KindAGW {
				continue
			}
			for _, n := range p.Nodes {
				if n.ID != "a" && n.ID != "b" {
					continue
				}
				wg.Add(1)
				go func(kind, letter string) {
					defer wg.Done()
					r := s.readNodeAlerts(ctx, kind, letter)
					mu.Lock()
					reads = append(reads, r)
					mu.Unlock()
				}(p.Kind, n.ID)
			}
		}
		wg.Wait()
	}
	sort.Slice(reads, func(i, j int) bool { return reads[i].prefix < reads[j].prefix })
	coreRead := false
	for _, r := range reads {
		switch {
		case r.skip:
		case r.err != nil:
			// Keep what this node had: not being able to read it is not a recovery (the node_down rule tells when it is silent).
			for _, t := range in.Active {
				if t.Rule == alerts.RuleNodeAlert && strings.HasPrefix(t.Key, r.prefix+"/") {
					cond(alerts.RuleNodeAlert, t.Key, t.Title, t.Detail, t.Severity, t.Source)
				}
			}
		default:
			if strings.HasPrefix(r.prefix, cluster.KindCore+"-") {
				coreRead = true
			}
			for _, na := range r.alerts {
				if !na.Firing {
					continue
				}
				cond(alerts.RuleNodeAlert, r.prefix+"/"+na.Rule+"/"+na.Key, r.title+": "+na.Title, na.Detail, nodeSeverity(na.Severity), r.title)
			}
		}
	}
	obs.Known[alerts.RuleNodeAlert] = true

	// The cluster view's alerts (this service's own list, rebuilt every poll).
	viewOK := live.OK && live.Model != nil
	for _, x := range items {
		src := x.Product
		if x.Node != "" {
			src += " node " + strings.ToUpper(x.Node)
		}
		switch {
		case strings.HasPrefix(x.Key, "pair:") && strings.HasSuffix(x.Key, ":versions"):
			// An upgrade in progress is not a fault.
		case strings.HasPrefix(x.Key, "pair:"):
			cond(alerts.RulePairSplit, x.Key, x.Text, "", "", src)
		case strings.HasPrefix(x.Key, "node:"):
			cond(alerts.RuleNodeDown, x.Key, x.Text, "", "", src)
		case strings.HasPrefix(x.Key, "bgp:"):
			cond(alerts.RuleBGPDown, x.Key, x.Text, "", "", src)
		case strings.HasPrefix(x.Key, "manager:"):
			cond(alerts.RuleManagerAlert, x.Key, x.Text, "", alerts.SevCritical, "EasyManager")
		case strings.HasPrefix(x.Key, "core:") && !coreRead:
			// A core release that does not serve /alerts/active yet: its HA alerts stand in.
			cond(alerts.RuleNodeAlert, x.Key, x.Text, "", severityOf(x.Severity), src)
		}
	}
	for _, r := range []string{alerts.RulePairSplit, alerts.RuleNodeDown, alerts.RuleBGPDown} {
		obs.Known[r] = viewOK
	}
	obs.Known[alerts.RuleManagerAlert] = true
	if live.Model != nil {
		for _, p := range live.Model.Pairs {
			if p.State == "absent" {
				continue
			}
			title := cluster.Products[p.Kind]
			active := 0
			for _, n := range p.Nodes {
				if n.Role == "active" {
					active++
				}
			}
			if active > 1 {
				cond(alerts.RulePairSplit, "pair:"+p.Kind+":split", fmt.Sprintf("Both %s nodes claim to be active (split)", title), "", alerts.SevCritical, title)
			}
			if live.OK {
				obs.Marks["active:"+p.Kind] = p.Active
			}
		}
	}
	if live.OK && live.Model != nil && in.Marks != nil {
		// A switchover: the active node of a pair changed from one known node to another.
		for _, p := range live.Model.Pairs {
			old, was := in.Marks["active:"+p.Kind]
			if was && old != "" && p.Active != "" && p.Active != old {
				obs.Events = append(obs.Events, alerts.Condition{Rule: alerts.RuleSwitchover, Key: fmt.Sprintf("switchover:%s:%s", p.Kind, p.Active),
					Title:  fmt.Sprintf("%s: node %s is now active", cluster.Products[p.Kind], strings.ToUpper(p.Active)),
					Detail: fmt.Sprintf("The active node of the %s pair changed from node %s to node %s.", cluster.Products[p.Kind], strings.ToUpper(old), strings.ToUpper(p.Active)), Source: cluster.Products[p.Kind]})
			}
		}
	}
	if !live.OK || live.Model == nil {
		// Keep the last marks while the core cannot be read.
		for k, v := range in.Marks {
			if _, ok := obs.Marks[k]; !ok {
				obs.Marks[k] = v
			}
		}
	}

	// Pins and owner records.
	keys := make([]string, 0, len(notes))
	for k, v := range notes {
		if strings.TrimSpace(v) != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		cond(alerts.RulePinMismatch, "pin:"+k, "The certificate of "+k+" does not match its pin", strings.TrimSpace(notes[k]), "", k)
	}
	obs.Known[alerts.RulePinMismatch] = true
	keys = keys[:0]
	for k := range recErrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		cond(alerts.RuleOwnerRecord, "owner:"+k, "The owner record of "+k+" cannot be written", recErrs[k], "", k)
	}
	obs.Known[alerts.RuleOwnerRecord] = true

	// Metric rules, over the core's Prometheus.
	s.metricObservation(ctx, rules, &obs, coreNodeTitle(live.Model))

	// Backups and upgrades, from the jobs table.
	if s.o.DB != nil {
		if title, detail, failed, err := latestBackupFailed(ctx, s.o.DB); err == nil {
			obs.Known[alerts.RuleBackupFailed] = true
			if failed {
				cond(alerts.RuleBackupFailed, "backup:cluster", title, detail, "", "EasyManager")
			}
		}
		if evs, cursor, err := failedUpgrades(ctx, s.o.DB, in.JobCursor, in.JobCursorSet); err == nil {
			obs.Events = append(obs.Events, evs...)
			obs.JobCursor, obs.JobCursorSet = cursor, true
		}
	}
	return obs, nil
}

// latestBackupFailed says whether the newest finished cluster backup failed.
func latestBackupFailed(ctx context.Context, db *sql.DB) (title, detail string, failed bool, err error) {
	var status, jt string
	var e sql.NullString
	err = db.QueryRowContext(ctx, `SELECT status, title, error FROM jobs WHERE kind = 'backup.cluster' AND status IN ('succeeded','failed','partial','rolled_back') ORDER BY id DESC LIMIT 1`).Scan(&status, &jt, &e)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if status == "succeeded" {
		return "", "", false, nil
	}
	detail = strings.TrimSpace(e.String)
	if detail == "" {
		detail = "The backup finished as " + status + "."
	}
	return "The latest cluster backup failed", detail, true, nil
}

// failedUpgrades lists the upgrade jobs that failed after cursor (Unix
// microseconds of their end) and the new cursor. The first read only sets the
// cursor, so a restart does not announce old failures.
func failedUpgrades(ctx context.Context, db *sql.DB, cursor uint64, set bool) ([]alerts.Condition, uint64, error) {
	now := uint64(time.Now().UTC().UnixMicro())
	if !set {
		return nil, now, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT id, kind, title, status, error, finished_at FROM jobs
		WHERE finished_at > ? AND kind LIKE '%upgrade%' AND status IN ('failed','rolled_back','partial') ORDER BY finished_at`, time.UnixMicro(int64(cursor)).UTC())
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []alerts.Condition
	next := cursor
	for rows.Next() {
		var id uint64
		var kind, title, status string
		var e sql.NullString
		var fin time.Time
		if err := rows.Scan(&id, &kind, &title, &status, &e, &fin); err != nil {
			return nil, 0, err
		}
		if u := uint64(fin.UTC().UnixMicro()); u > next {
			next = u
		}
		if title == "" {
			title = kind
		}
		d := strings.TrimSpace(e.String)
		if d == "" {
			d = "The job ended as " + status + "."
		}
		out = append(out, alerts.Condition{Rule: alerts.RuleUpgradeFailed, Key: fmt.Sprintf("job.%d", id), Title: "Upgrade " + status + ": " + title, Detail: d + fmt.Sprintf(" (job %d)", id), Source: "EasyManager"})
	}
	return out, next, rows.Err()
}
