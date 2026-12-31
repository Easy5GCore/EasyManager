// Package alerts sends notifications when something EasyManager watches goes
// wrong and when it recovers . Channels (email, webhook, Slack,
// ntfy, Telegram) and rules are settings; a background evaluator in the API
// server turns what the health checks, backups, test phone and jobs report
// into alerts, with a hold-down, repeat reminders and a resolved message.
package alerts

import (
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Channel kinds.
const (
	KindEmail    = "email"
	KindWebhook  = "webhook"
	KindSlack    = "slack"
	KindNtfy     = "ntfy"
	KindTelegram = "telegram"
)

// Email transport security.
const (
	SecSTARTTLS = "starttls"
	SecTLS      = "tls"
	SecNone     = "none"
)

// Severities.
const (
	SevInfo     = "info"
	SevWarning  = "warning"
	SevCritical = "critical"
)

// Alert states: what a message says about the condition.
const (
	StateFiring   = "firing"
	StateReminder = "reminder"
	StateResolved = "resolved"
	StateTest     = "test"
	// StateEvent is a one-off notice (a job failed): it has no resolved
	// message.
	StateEvent = "event"
)

// Channel is a place alerts are delivered to. Its secret (SMTP password,
// webhook or Slack URL, ntfy token, Telegram bot token) is in the secret
// store and never part of this value.
type Channel struct {
	ID      string `json:"id" doc:"Assigned when created"`
	Name    string `json:"name" minLength:"1" maxLength:"64"`
	Type    string `json:"type" enum:"email,webhook,slack,ntfy,telegram"`
	Enabled bool   `json:"enabled" doc:"Disabled channels receive nothing (a test can still be sent)"`

	// Email.
	Host       string   `json:"host,omitempty" maxLength:"255" doc:"Email: the SMTP server"`
	Port       int      `json:"port,omitempty" minimum:"0" maximum:"65535" doc:"Email: the SMTP port (587 for starttls, 465 for tls, 25 for none when 0)"`
	Security   string   `json:"security,omitempty" enum:"starttls,tls,none," doc:"Email: starttls (upgrade the connection), tls (TLS from the start) or none"`
	Username   string   `json:"username,omitempty" maxLength:"256" doc:"Email: the SMTP account (empty: no sign-in); its password is the channel's secret"`
	From       string   `json:"from,omitempty" maxLength:"256" doc:"Email: the sender address"`
	To         []string `json:"to,omitempty" doc:"Email: the recipients"`
	SkipVerify bool     `json:"skip_verify,omitempty" doc:"Email: don't check the server's certificate (self-signed servers)"`

	// ntfy.
	Server string `json:"server,omitempty" maxLength:"255" doc:"ntfy: the server URL (https://ntfy.sh when empty); an access token, if any, is the channel's secret"`
	Topic  string `json:"topic,omitempty" maxLength:"64" doc:"ntfy: the topic"`

	// Telegram.
	ChatID string `json:"chat_id,omitempty" maxLength:"64" doc:"Telegram: the chat ID (or @channelname); the bot token is the channel's secret"`
}

var (
	topicRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	chatRe  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{3,64})$`)
	tokenRe = regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{20,128}$`)
)

// SecretName is the secret-store name of a channel's secret.
func SecretName(channelID string) string { return "alerts.channel." + channelID + ".secret" }

// ValidateURL checks an http(s) URL.
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("must be an http:// or https:// URL")
	}
	return nil
}

// Validate checks a channel's settings. secret is the new secret ("" when
// it is kept); hadSecret says one is stored already.
func (c Channel) Validate(secret string, hadSecret bool) error {
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("the channel needs a name")
	}
	have := secret != "" || hadSecret
	switch c.Type {
	case KindEmail:
		if strings.TrimSpace(c.Host) == "" {
			return fmt.Errorf("enter the SMTP server")
		}
		switch c.Security {
		case SecSTARTTLS, SecTLS, SecNone:
		default:
			return fmt.Errorf("choose starttls, tls or none for the connection security")
		}
		if _, err := mail.ParseAddress(c.From); err != nil {
			return fmt.Errorf("the sender address is not valid")
		}
		if len(c.To) == 0 {
			return fmt.Errorf("enter at least one recipient")
		}
		for _, t := range c.To {
			if _, err := mail.ParseAddress(t); err != nil {
				return fmt.Errorf("recipient %q is not a valid address", t)
			}
		}
		if c.Username != "" && !have {
			return fmt.Errorf("enter the SMTP password")
		}
	case KindWebhook, KindSlack:
		if !have {
			return fmt.Errorf("enter the webhook URL")
		}
		if secret != "" {
			if err := ValidateURL(secret); err != nil {
				return fmt.Errorf("the webhook URL %w", err)
			}
		}
	case KindNtfy:
		if c.Server != "" {
			if err := ValidateURL(c.Server); err != nil {
				return fmt.Errorf("the ntfy server %w", err)
			}
		}
		if !topicRe.MatchString(c.Topic) {
			return fmt.Errorf("the ntfy topic may contain letters, digits, - and _ (up to 64)")
		}
	case KindTelegram:
		if !chatRe.MatchString(c.ChatID) {
			return fmt.Errorf("the chat ID is a number (negative for groups) or @channelname")
		}
		if !have {
			return fmt.Errorf("enter the bot token")
		}
		if secret != "" && !tokenRe.MatchString(secret) {
			return fmt.Errorf("the bot token looks like 123456789:AA... (from @BotFather)")
		}
	default:
		return fmt.Errorf("unknown channel type %q", c.Type)
	}
	return nil
}

// Message is what a channel delivers.
type Message struct {
	Title    string
	Detail   string
	Severity string
	State    string
	Rule     string
	Key      string
	At       time.Time
}

// Heading is the one-line form: "[CRITICAL] title", "[RESOLVED] title".
func (m Message) Heading() string {
	switch m.State {
	case StateResolved:
		return "[RESOLVED] " + m.Title
	case StateTest:
		return "[TEST] " + m.Title
	case StateReminder:
		return "[" + strings.ToUpper(m.Severity) + ", still active] " + m.Title
	}
	return "[" + strings.ToUpper(m.Severity) + "] " + m.Title
}

// Text is the plain-text body.
func (m Message) Text() string {
	s := m.Heading()
	if m.Detail != "" {
		s += "\n" + m.Detail
	}
	return s + "\nEasyIMS, " + m.At.UTC().Format("2006-01-02 15:04:05 UTC")
}

// Rule is one rule's settings. The Catalog says what each rule watches.
type Rule struct {
	ID             string   `json:"id"`
	Enabled        bool     `json:"enabled"`
	Severity       string   `json:"severity" enum:"info,warning,critical" doc:"The severity of the rule's alerts; node and EasyManager alerts keep the severity they came with"`
	HoldMinutes    int      `json:"hold_minutes" minimum:"0" maximum:"1440" doc:"The condition must last this long before an alert is sent (0: at once)"`
	RepeatMinutes  int      `json:"repeat_minutes" minimum:"0" maximum:"10080" doc:"Send a reminder this often while the condition lasts (0: never); an acknowledged alert gets none"`
	NotifyResolved bool     `json:"notify_resolved" doc:"Send a message when the condition clears"`
	Channels       []string `json:"channels" doc:"IDs of the channels that receive this rule's alerts (none listed: every enabled channel)"`
	// Threshold is the limit of a metric rule (the unit and range are in the rule's catalog entry); 0 on a rule without one.
	Threshold float64 `json:"threshold,omitempty" doc:"The limit of a metric rule, in the rule's threshold_unit (0 and left out on a rule without one); the condition must exceed it for the hold-down before an alert is sent"`
}

// RuleInfo describes a rule for the page.
type RuleInfo struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Event rules send one message per occurrence: no hold-down, repeat or resolved message.
	Event bool `json:"event"`
	// ThresholdUnit names the unit of the rule's threshold ("percent"); empty: the rule has none.
	ThresholdUnit string `json:"threshold_unit,omitempty"`
	// ThresholdMin and ThresholdMax bound the threshold.
	ThresholdMin float64 `json:"threshold_min,omitempty"`
	ThresholdMax float64 `json:"threshold_max,omitempty"`
}

// Rule IDs.
const (
	RuleNodeAlert     = "node_alert"
	RuleNodeDown      = "node_down"
	RulePairSplit     = "pair_split"
	RuleBGPDown       = "bgp_down"
	RuleOwnerRecord   = "owner_record_failing"
	RulePinMismatch   = "pin_mismatch"
	RuleBackupFailed  = "backup_failed"
	RuleUpgradeFailed = "upgrade_failed"
	RuleSwitchover    = "switchover"
	RuleManagerAlert  = "manager_alert"

	// Metric rules: thresholds over the core's Prometheus (see metric.go).
	RuleMetricNFDown      = "metric_nf_down"
	RuleMetricRANLost     = "metric_ran_lost"
	RuleMetricAttachDrop  = "metric_attach_drop"
	RuleMetricDiskFull    = "metric_disk_full"
	RuleMetricMemFull     = "metric_mem_full"
	RuleMetricDNSServfail = "metric_dns_servfail"

	// The Wi-Fi gateway's own rules (EasyManager reads the gateway nodes it owns).
	RuleAgwSTaDown      = "agw_sta_down"
	RuleAgwS2aDown      = "agw_s2a_down"
	RuleAgwAuthFailures = "agw_auth_failures"
	RuleAgwNoAPTraffic  = "agw_no_ap_traffic"
	RuleAgwRadSecExpiry = "agw_radsec_cert_expiry"
)

// Catalog is every rule, in display order, with its default settings.
var Catalog = []struct {
	Info    RuleInfo
	Default Rule
}{
	{RuleInfo{ID: RuleNodeAlert, Title: "A node reports an alert", Description: "A core, IMS, DNS, ePDG or Wi-Fi gateway node raised an alert of its own (GET /alerts/active on the node): service down, health, HA, disk, certificate expiry, NF metrics, IKE or SWm errors. The alert keeps the severity the node gave it."},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 0, RepeatMinutes: 240, NotifyResolved: true}},
	{RuleInfo{ID: RuleNodeDown, Title: "Node does not answer", Description: "A node of a pair is in fault, or does not answer EasyManager."},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 1, RepeatMinutes: 60, NotifyResolved: true}},
	{RuleInfo{ID: RulePairSplit, Title: "Pair split, degraded or down", Description: "A pair is down, degraded or unreadable, or both of its nodes claim to be active (a split)."},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 1, RepeatMinutes: 60, NotifyResolved: true}},
	{RuleInfo{ID: RuleBGPDown, Title: "BGP session not up", Description: "A BGP session between the core and another product is not Established."},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 2, RepeatMinutes: 240, NotifyResolved: true}},
	{RuleInfo{ID: RuleOwnerRecord, Title: "Owner record failing", Description: "EasyManager cannot write its owner record to a product it owns (its address, pin or token no longer fit)."},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 5, RepeatMinutes: 240, NotifyResolved: true}},
	{RuleInfo{ID: RulePinMismatch, Title: "Certificate pin mismatch", Description: "A node presents a certificate other than the pin EasyManager holds for it. Roll the pin from Cluster if the change was planned."},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 1, RepeatMinutes: 120, NotifyResolved: true}},
	{RuleInfo{ID: RuleBackupFailed, Title: "Backup failed", Description: "The latest cluster backup (scheduled or manual) failed. It clears when a later backup succeeds."},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 0, RepeatMinutes: 720, NotifyResolved: true}},
	{RuleInfo{ID: RuleUpgradeFailed, Title: "Upgrade failed", Description: "A cluster, pair or ePDG upgrade job failed or was rolled back.", Event: true},
		Rule{Enabled: true, Severity: SevCritical}},
	{RuleInfo{ID: RuleSwitchover, Title: "Switchover happened", Description: "The active node of a pair changed (a Make Active, or a failover).", Event: true},
		Rule{Enabled: true, Severity: SevInfo}},
	{RuleInfo{ID: RuleManagerAlert, Title: "EasyManager's own alert", Description: "EasyManager cannot read the core, its disk is filling, or its own certificate is about to expire. The alert keeps the severity it was raised with."},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 1, RepeatMinutes: 240, NotifyResolved: true}},
	{RuleInfo{ID: RuleMetricNFDown, Title: "A network function is down (metrics)", Description: "Prometheus on the core cannot scrape a network function's metrics endpoint (up is 0 for an open5gs target): the function stopped, hangs or does not export metrics."},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 1, RepeatMinutes: 60, NotifyResolved: true}},
	{RuleInfo{ID: RuleMetricRANLost, Title: "Radio network lost", Description: "No gNB is connected to the AMF (or no eNB to the MME) although one was connected within the last hour."},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 2, RepeatMinutes: 60, NotifyResolved: true}},
	{RuleInfo{ID: RuleMetricAttachDrop, Title: "Registrations or sessions dropped", Description: "The AMF's registered UEs, or the SMF's PDU sessions, fell by more than the threshold within 5 minutes (at least 2 before the fall).", ThresholdUnit: "percent", ThresholdMin: 10, ThresholdMax: 99},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 1, RepeatMinutes: 60, NotifyResolved: true, Threshold: 50}},
	{RuleInfo{ID: RuleMetricDiskFull, Title: "A host's disk is nearly full (metrics)", Description: "A file system of an EasyIMS node is fuller than the threshold. The other products raise their own disk alert (see A node reports an alert, and EasyManager's own alert), so this rule does not repeat it.", ThresholdUnit: "percent", ThresholdMin: 50, ThresholdMax: 99},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 5, RepeatMinutes: 240, NotifyResolved: true, Threshold: 90}},
	{RuleInfo{ID: RuleMetricMemFull, Title: "A host's memory is nearly full", Description: "Available memory of a host the core's Prometheus scrapes (the core nodes, the ePDG nodes, EasyManager's host) is below 100 percent minus the threshold.", ThresholdUnit: "percent", ThresholdMin: 50, ThresholdMax: 99},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 5, RepeatMinutes: 240, NotifyResolved: true, Threshold: 90}},
	{RuleInfo{ID: RuleMetricDNSServfail, Title: "DNS answers SERVFAIL", Description: "The core's BIND answers SERVFAIL faster than the threshold, averaged over 5 minutes (needs the BIND exporter).", ThresholdUnit: "per minute", ThresholdMin: 1, ThresholdMax: 100000},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 5, RepeatMinutes: 240, NotifyResolved: true, Threshold: 30}},
	{RuleInfo{ID: RuleAgwSTaDown, Title: "Wi-Fi gateway: STa to the AAA down", Description: "The serving Wi-Fi gateway node has no open Diameter STa connection to the AAA: no Wi-Fi subscriber can authenticate."},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 1, RepeatMinutes: 60, NotifyResolved: true}},
	{RuleInfo{ID: RuleAgwS2aDown, Title: "Wi-Fi gateway: S2a to the core unreachable", Description: "The serving Wi-Fi gateway node's GTP-C echo to the core's SMF/PGW fails: new Wi-Fi sessions cannot be created."},
		Rule{Enabled: true, Severity: SevCritical, HoldMinutes: 1, RepeatMinutes: 60, NotifyResolved: true}},
	{RuleInfo{ID: RuleAgwAuthFailures, Title: "Wi-Fi gateway: authentication failures", Description: "More than the threshold of the Wi-Fi authentications in the last 15 minutes failed (at least 5 attempts), from the gateway's history.", ThresholdUnit: "percent", ThresholdMin: 5, ThresholdMax: 100},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 5, RepeatMinutes: 240, NotifyResolved: true, Threshold: 50}},
	{RuleInfo{ID: RuleAgwNoAPTraffic, Title: "Wi-Fi gateway: no access point traffic", Description: "The access points sent the Wi-Fi gateway no RADIUS request for longer than the threshold, although they did before.", ThresholdUnit: "minutes", ThresholdMin: 5, ThresholdMax: 1440},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 0, RepeatMinutes: 240, NotifyResolved: true, Threshold: 60}},
	{RuleInfo{ID: RuleAgwRadSecExpiry, Title: "Wi-Fi gateway: RadSec certificate expires", Description: "A Wi-Fi gateway node's RadSec server certificate expires within the threshold (RadSec on).", ThresholdUnit: "days", ThresholdMin: 1, ThresholdMax: 365},
		Rule{Enabled: true, Severity: SevWarning, HoldMinutes: 0, RepeatMinutes: 1440, NotifyResolved: true, Threshold: 30}},
}

// DefaultRules returns the rules with their default settings.
func DefaultRules() []Rule {
	out := make([]Rule, len(Catalog))
	for i, c := range Catalog {
		r := c.Default
		r.ID = c.Info.ID
		r.Channels = []string{}
		out[i] = r
	}
	return out
}

// RuleTitle is a rule's title (the ID when unknown).
func RuleTitle(id string) string {
	for _, c := range Catalog {
		if c.Info.ID == id {
			return c.Info.Title
		}
	}
	return id
}

// ValidateRule checks one rule's settings.
func ValidateRule(r Rule) error {
	known := false
	for _, c := range Catalog {
		if c.Info.ID == r.ID {
			known = true
		}
	}
	if !known {
		return fmt.Errorf("unknown rule %q", r.ID)
	}
	switch r.Severity {
	case SevInfo, SevWarning, SevCritical:
	default:
		return fmt.Errorf("rule %s: the severity must be info, warning or critical", r.ID)
	}
	if r.HoldMinutes < 0 || r.RepeatMinutes < 0 {
		return fmt.Errorf("rule %s: minutes can't be negative", r.ID)
	}
	for _, c := range Catalog {
		if c.Info.ID != r.ID {
			continue
		}
		in := c.Info
		switch {
		case in.ThresholdUnit == "" && r.Threshold != 0:
			return fmt.Errorf("rule %s has no threshold", r.ID)
		case in.ThresholdUnit != "" && r.Threshold != 0 && (r.Threshold < in.ThresholdMin || r.Threshold > in.ThresholdMax):
			return fmt.Errorf("rule %s: the threshold must be between %g and %g (%s)", r.ID, in.ThresholdMin, in.ThresholdMax, in.ThresholdUnit)
		}
	}
	return nil
}

// WithDefaultThreshold gives a metric rule saved without a threshold (0) the catalog's default.
func WithDefaultThreshold(r Rule) Rule {
	if r.Threshold == 0 {
		for _, c := range Catalog {
			if c.Info.ID == r.ID && c.Info.ThresholdUnit != "" {
				r.Threshold = c.Default.Threshold
			}
		}
	}
	return r
}

// KnownRule says whether id is a rule of the catalog.
func KnownRule(id string) bool {
	for _, c := range Catalog {
		if c.Info.ID == id {
			return true
		}
	}
	return false
}
