package fleet

// The Wi-Fi gateway's alert conditions: EasyManager reads the gateway it owns (its last poll, the nodes' RadSec
// certificates, the daemon's RADIUS counters and the gateway history's authentications) and raises the gateway rules
// of the alert catalog. The pair's own state (down, degraded, no standby, a node that does not answer, a split) comes
// from the cluster model like every pair's.

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/alerts"
)

// AgwAuthStats reads the authentications since a time (the gateway history; nil: no history).
type AgwAuthStats func(ctx context.Context, since time.Time) (ok, failed int, err error)

// SetAgwAuthStats installs the history reader the authentication failure rule uses.
func (s *Service) SetAgwAuthStats(f AgwAuthStats) {
	s.mu.Lock()
	s.agwAuth = f
	s.mu.Unlock()
}

// agwAPWatch remembers when the access points' RADIUS counter last moved.
type agwAPWatch struct {
	mu      sync.Mutex
	total   float64
	changed time.Time
	seen    bool
}

// note records a counter reading and answers how long it has been still (0: it moved) and whether the access points
// sent anything since the daemon started (a counter at 0 raises nothing).
func (w *agwAPWatch) note(total float64, now time.Time) (still time.Duration, ever bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.seen || total != w.total {
		w.changed, w.total, w.seen = now, total, true
		return 0, total > 0
	}
	return now.Sub(w.changed), total > 0
}

func ruleThreshold(rules []alerts.Rule, id string, def float64) float64 {
	for _, r := range rules {
		if r.ID == id && r.Threshold > 0 {
			return r.Threshold
		}
	}
	return def
}

// agwConditions adds the gateway's conditions to an observation (nothing when EasyManager holds no gateway node).
func (s *Service) agwConditions(ctx context.Context, rules []alerts.Rule, obs *alerts.Observation) {
	owned := s.AgwOwnedNodes()
	if len(owned) == 0 {
		for _, r := range []string{alerts.RuleAgwSTaDown, alerts.RuleAgwS2aDown, alerts.RuleAgwAuthFailures, alerts.RuleAgwNoAPTraffic, alerts.RuleAgwRadSecExpiry} {
			obs.Known[r] = true
		}
		return
	}
	const src = "Wi-Fi Gateway"
	cond := func(rule, key, title, detail string) {
		obs.Conditions = append(obs.Conditions, alerts.Condition{Rule: rule, Key: key, Title: title, Detail: detail, Source: src})
	}
	s.mu.Lock()
	b := s.agwLast
	auth := s.agwAuth
	s.mu.Unlock()
	now := s.o.Now()

	// STa and S2a: the serving node's daemon, from the last poll.
	if b != nil && b.Active != "" {
		obs.Known[alerts.RuleAgwSTaDown], obs.Known[alerts.RuleAgwS2aDown] = true, true
		for _, r := range b.Nodes {
			if r.letter != b.Active || !r.ok || r.status.Twag == nil {
				continue
			}
			d := r.status.Twag
			if !d.staUp() {
				cond(alerts.RuleAgwSTaDown, "agw:sta", "Wi-Fi gateway: STa to the AAA is down on node "+up(r.letter),
					fmt.Sprintf("Diameter STa to %s is %s%s. Wi-Fi subscribers cannot authenticate.", firstNonEmpty(d.STa.PeerAddr, "the AAA"), firstNonEmpty(d.STa.State, "not open"), reasonOf(d.STa.LastError)))
			}
			if d.S2a.Echo == "unhealthy" {
				cond(alerts.RuleAgwS2aDown, "agw:s2a", "Wi-Fi gateway: S2a to the core is unreachable from node "+up(r.letter),
					fmt.Sprintf("The GTP-C echo to %s fails (%d in a row). New Wi-Fi sessions cannot be created.", firstNonEmpty(d.S2a.PeerIP, "the SMF"), d.S2a.ConsecutiveFailures))
			}
		}
	}

	// Authentication failure rate: the history's last 15 minutes.
	if auth != nil {
		if ok, failed, err := auth(ctx, now.Add(-15*time.Minute)); err == nil {
			obs.Known[alerts.RuleAgwAuthFailures] = true
			th := ruleThreshold(rules, alerts.RuleAgwAuthFailures, 50)
			if n := ok + failed; n >= 5 && float64(failed)*100/float64(n) > th {
				cond(alerts.RuleAgwAuthFailures, "agw:auth", fmt.Sprintf("Wi-Fi gateway: %d of %d authentications failed in 15 minutes", failed, n),
					"See the Wi-Fi Gateway's Authentication page for the causes (AAA rejected, timeouts, STa or S2a errors).")
			}
		}
	} else {
		obs.Known[alerts.RuleAgwAuthFailures] = true
	}

	// The access points' RADIUS traffic and the RadSec certificate: read from the nodes.
	serving := ""
	if b != nil {
		serving = b.Active
	}
	if serving != "" {
		cctx, cancel := context.WithTimeout(ctx, agwReadTimeout)
		text, err := s.AgwText(cctx, serving, "/api/v1/metrics")
		cancel()
		if err == nil {
			obs.Known[alerts.RuleAgwNoAPTraffic] = true
			total := 0.0
			for _, x := range parseProm(text) {
				if x.Name == "easyagw_radius_ap_requests_total" {
					total += x.Value
				}
			}
			still, ever := s.agwAPs.note(total, now)
			th := time.Duration(ruleThreshold(rules, alerts.RuleAgwNoAPTraffic, 60)) * time.Minute
			if ever && still > th {
				cond(alerts.RuleAgwNoAPTraffic, "agw:aps", fmt.Sprintf("Wi-Fi gateway: no access point traffic for %d minutes", int(still.Minutes())),
					"The access points sent no RADIUS request to the gateway's address. Check that they reach it (routing, AP_SUBNETS, the RADIUS secret).")
			}
		}
	}
	radsecKnown := true
	days := ruleThreshold(rules, alerts.RuleAgwRadSecExpiry, 30)
	for _, n := range owned {
		var rv struct {
			Enabled bool `json:"enabled"`
			Server  struct {
				Cert *struct {
					NotAfter time.Time `json:"not_after"`
					DaysLeft int       `json:"days_left"`
					Subject  string    `json:"subject"`
				} `json:"certificate"`
			} `json:"server"`
		}
		cctx, cancel := context.WithTimeout(ctx, agwReadTimeout)
		err := s.AgwCall(cctx, n, http.MethodGet, "/api/v1/radsec", nil, &rv)
		cancel()
		if err != nil {
			radsecKnown = false
			continue
		}
		if rv.Enabled && rv.Server.Cert != nil && float64(rv.Server.Cert.DaysLeft) < days {
			cond(alerts.RuleAgwRadSecExpiry, "agw:radsec:"+n, fmt.Sprintf("Wi-Fi gateway node %s: the RadSec certificate expires in %d days", up(n), rv.Server.Cert.DaysLeft),
				fmt.Sprintf("%s expires on %s. Stage a new one on the RadSec page and activate it.", firstNonEmpty(rv.Server.Cert.Subject, "The certificate"), rv.Server.Cert.NotAfter.UTC().Format("2006-01-02")))
		}
	}
	obs.Known[alerts.RuleAgwRadSecExpiry] = radsecKnown
}
