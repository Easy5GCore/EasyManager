package fleet

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// Alert severities, most serious first.
const (
	SeverityCritical = "critical"
	SeverityWarning  = "warning"
	SeverityInfo     = "info"
)

// Alert is one thing that needs attention in the cluster: what the core
// reports (its nodes' HA alerts) and what the cluster view shows
// (a pair degraded or down, a node not answering, a BGP session not up).
type Alert struct {
	Key      string    `json:"key" doc:"A stable key: the same condition has the same key from poll to poll"`
	Severity string    `json:"severity" enum:"critical,warning,info"`
	Product  string    `json:"product" example:"EasyOpen5GS" doc:"The product the alert is about (EasyManager for its own)"`
	Pair     string    `json:"pair" enum:",core,ims,epdg,dns,agw" doc:"The pair the alert is about; empty for EasyManager's own"`
	Node     string    `json:"node" enum:",a,b" doc:"The node the alert is about; empty when it concerns the pair or EasyManager"`
	Text     string    `json:"text" doc:"What is wrong, in words"`
	Source   string    `json:"source" enum:"core,cluster,manager" doc:"core: an alert a core node raised (GET /ha/status); cluster: read from the core's cluster view; manager: EasyManager's own"`
	Since    time.Time `json:"since" doc:"When it began: the core's own time for its alerts; otherwise when EasyManager first saw it"`
	URL      string    `json:"url" doc:"The product's own page for it (its HA page); a path of EasyManager for its own alerts"`
}

// Alerts is the alert list as of the last poll.
type Alerts struct {
	Items    []Alert    `json:"items" doc:"The active alerts, most serious first, oldest first within a severity"`
	PolledAt *time.Time `json:"polled_at,omitempty" required:"false" doc:"When they were last worked out"`
	Adopted  bool       `json:"adopted" doc:"A cluster is adopted: without one there is nothing to watch"`
	Telegram string     `json:"telegram" doc:"Where notifications are set up: the Alerts page (the cluster alert engine)"`
}

// TelegramNote is what the list says about notifications.
const TelegramNote = "Notification channels (Telegram, email, webhook, Slack, ntfy), rules, acknowledge and silence are the cluster alert engine: see GET /alerts/active and the Alerts page."

// severityOf maps a core alert level to a severity.
func severityOf(level string) string {
	l := strings.ToLower(level)
	switch {
	case strings.Contains(l, "crit"), strings.Contains(l, "err"), strings.Contains(l, "fatal"), strings.Contains(l, "page"):
		return SeverityCritical
	case strings.Contains(l, "warn"):
		return SeverityWarning
	}
	return SeverityInfo
}

// haPage is a product's HA page on a node's API URL.
func haPage(base string) string {
	if base == "" {
		return ""
	}
	return strings.TrimSuffix(base, "/") + "/ha"
}

// buildAlertsLocked works out the alert list (mu held).
func (s *Service) buildAlertsLocked(a *adoption, now time.Time, statuses map[string]*HAStatus) Alerts {
	out := Alerts{Items: []Alert{}, Adopted: true, PolledAt: &now, Telegram: TelegramNote}
	seen := map[string]bool{}
	first := func(key string) time.Time {
		seen[key] = true
		t, ok := s.firstSeen[key]
		if !ok {
			t = now
			s.firstSeen[key] = t
		}
		return t
	}
	eps := a.endpoints()
	// What the core nodes raise.
	for _, ep := range eps {
		st := statuses[ep.url]
		if st == nil {
			continue
		}
		for _, al := range st.Alerts {
			since := al.Since
			if since.IsZero() {
				since = first("core:" + ep.url + ":" + al.Key)
			}
			out.Items = append(out.Items, Alert{Key: "core:" + st.Node + ":" + al.Key, Severity: severityOf(al.Level), Product: cluster.Products[cluster.KindCore],
				Pair: cluster.KindCore, Node: st.Node, Text: al.Text, Source: "core", Since: since, URL: haPage(ep.url)})
		}
	}
	// EasyManager's own.
	if s.live.Failures > 0 {
		out.Items = append(out.Items, Alert{Key: "manager:core-unreachable", Severity: SeverityCritical, Product: "EasyManager", Source: "manager",
			Text: "EasyManager cannot read the packet core (" + orDash(s.live.Error) + "): the cluster below is the last view it stored", Since: first("manager:core-unreachable"), URL: "/cluster"})
	}
	if m := s.live.Model; m != nil && s.live.OK {
		coreURL := func() string {
			if ep, ok := activeEndpoint(a, m); ok {
				return haPage(ep.url)
			}
			return haPage(a.coreURL)
		}()
		for _, p := range m.Pairs {
			if p.State == "absent" {
				continue
			}
			title := cluster.Products[p.Kind]
			pairURL := func(mgmt string) string {
				if p.Kind == cluster.KindEPDG {
					return coreURL
				}
				if p.Kind == cluster.KindAGW {
					// the gateway has no web UI of its own: its pages are EasyManager's
					return "/c/agw/ha"
				}
				if mgmt == "" {
					for _, n := range p.Nodes {
						if n.ID == p.Active {
							mgmt = n.Management
						}
					}
				}
				u, _ := nodeAPI(p.Kind, mgmt, eps)
				if u == "" {
					return coreURL
				}
				return haPage(u)
			}
			add := func(key, sev, node, text, mgmt string) {
				k := key
				out.Items = append(out.Items, Alert{Key: k, Severity: sev, Product: title, Pair: p.Kind, Node: node, Text: text, Source: "cluster", Since: first(k), URL: pairURL(mgmt)})
			}
			// A single node is one by design: it is a node, never a pair, and having no standby is not a fault.
			single := !p.Paired && len(p.Nodes) == 1
			unit := "pair"
			if single {
				unit = "node"
			}
			switch p.State {
			case "down":
				add("pair:"+p.Kind+":down", SeverityCritical, "", fmt.Sprintf("The %s %s is down%s", title, unit, reasonOf(p.Reason)), "")
			case "degraded":
				if single && missingPeerReason(p.Reason) {
					break
				}
				add("pair:"+p.Kind+":degraded", SeverityWarning, "", fmt.Sprintf("The %s %s is degraded%s", title, unit, reasonOf(p.Reason)), "")
			case "unknown":
				add("pair:"+p.Kind+":unknown", SeverityWarning, "", fmt.Sprintf("The core cannot read the %s %s%s", title, unit, reasonOf(p.Reason)), "")
			}
			versions := map[string]bool{}
			for _, n := range p.Nodes {
				name := fmt.Sprintf("%s node %s", title, strings.ToUpper(n.ID))
				switch {
				case n.Role == "fault":
					add("node:"+p.Kind+":"+n.ID+":fault", SeverityCritical, n.ID, name+" is in fault"+reasonOf(n.Detail), n.Management)
				case n.Answering != nil && !*n.Answering:
					add("node:"+p.Kind+":"+n.ID+":silent", SeverityCritical, n.ID, name+" does not answer"+reasonOf(n.Detail), n.Management)
				}
				if n.Version != "" {
					versions[n.Version] = true
				}
			}
			if len(versions) > 1 && !single {
				add("pair:"+p.Kind+":versions", SeverityInfo, "", fmt.Sprintf("The two %s nodes run different versions (an upgrade in progress?)", title), "")
			}
		}
		for _, b := range m.BGP {
			if strings.EqualFold(b.State, "Established") {
				continue
			}
			key := fmt.Sprintf("bgp:%s-%s:%s-%s", b.From.Pair, b.From.Node, b.To.Pair, b.To.Node)
			out.Items = append(out.Items, Alert{Key: key, Severity: SeverityWarning, Product: cluster.Products[b.To.Pair], Pair: b.To.Pair, Node: b.To.Node,
				Text:   fmt.Sprintf("The BGP session of core node %s with %s node %s is %s", strings.ToUpper(b.From.Node), cluster.Products[b.To.Pair], strings.ToUpper(b.To.Node), orDash(b.State)),
				Source: "cluster", Since: first(key), URL: coreURL})
		}
	}
	for k := range s.firstSeen {
		if !seen[k] {
			delete(s.firstSeen, k)
		}
	}
	rank := map[string]int{SeverityCritical: 0, SeverityWarning: 1, SeverityInfo: 2}
	sort.SliceStable(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		if rank[a.Severity] != rank[b.Severity] {
			return rank[a.Severity] < rank[b.Severity]
		}
		return a.Since.Before(b.Since)
	})
	return out
}

// missingPeerReason: a reason that only says the pair has no second node, which a single node never has.
func missingPeerReason(r string) bool {
	l := strings.ToLower(r)
	for _, w := range []string{"standby", "peer", "partner", "second node", "other node", "no pair", "not paired", "unpaired"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

func reasonOf(r string) string {
	if strings.TrimSpace(r) == "" {
		return ""
	}
	return ": " + strings.TrimSpace(r)
}

// Alerts is the alert list as of the last poll (empty before the first, or
// with no cluster adopted).
func (s *Service) Alerts() Alerts {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil {
		return Alerts{Items: []Alert{}, Telegram: TelegramNote}
	}
	al := s.alerts
	if al.Items == nil {
		al.Items = []Alert{}
	}
	al.Adopted = true
	al.Telegram = TelegramNote
	return al
}
