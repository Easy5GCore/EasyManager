package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/alerts"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
)

// The cluster alert engine: notification channels (email, webhook, Slack,
// ntfy, Telegram), rules, the active alerts, what was sent, acknowledgements
// and silences. Reading needs cluster.read; changing, testing, acknowledging
// and silencing need cluster.write. A channel's secret is write-only and is
// never part of an answer, the audit or a log.

// AlertChannelInput is a channel to create or change. The secret is
// write-only: empty keeps what is stored.
type AlertChannelInput struct {
	alerts.Channel
	Secret string `json:"secret,omitempty" maxLength:"2048" writeOnly:"true" doc:"Write-only. email: the SMTP password. webhook and slack: the webhook URL. ntfy: an access token (optional). telegram: the bot token"`
}

// AlertChannel is a channel as the page shows it; its secret is never returned.
type AlertChannel struct {
	alerts.Channel
	SecretSet bool `json:"secret_set" doc:"A secret is stored (read only)"`
}

// AlertRule is a rule's settings with what it watches.
type AlertRule struct {
	alerts.Rule
	Title       string `json:"title"`
	Description string `json:"description"`
	Event       bool   `json:"event" doc:"One message per occurrence: no hold-down, repeat or resolved message"`
	// A metric rule has a threshold: its unit and the range the setting may take.
	ThresholdUnit string  `json:"threshold_unit,omitempty" doc:"The unit of the rule's threshold (percent, per minute); absent on a rule without one"`
	ThresholdMin  float64 `json:"threshold_min,omitempty" doc:"The lowest threshold"`
	ThresholdMax  float64 `json:"threshold_max,omitempty" doc:"The highest threshold"`
}

// AlertRulesBody holds the rules.
type AlertRulesBody struct {
	Rules []AlertRule `json:"rules"`
}

// AlertRulesInput is the rules to save.
type AlertRulesInput struct {
	Rules []alerts.Rule `json:"rules" maxItems:"50"`
}

// AlertHistory is a page of delivery records.
type AlertHistory struct {
	Items []alerts.Delivery `json:"items"`
	Total int               `json:"total"`
}

// ActiveAlert is a condition the evaluator is tracking.
type ActiveAlert struct {
	alerts.Tracked
	RuleTitle string `json:"rule_title"`
}

// AlertAckInput names the alert to acknowledge.
type AlertAckInput struct {
	Rule string `json:"rule" minLength:"1" maxLength:"48"`
	Key  string `json:"key" minLength:"1" maxLength:"255" doc:"The alert's key, as GET /alerts/active lists it"`
	Ack  bool   `json:"ack" default:"true" doc:"true: acknowledge; false: take the acknowledgement back"`
}

// AlertSilenceInput is a silence to create.
type AlertSilenceInput struct {
	Rule      string `json:"rule,omitempty" required:"false" maxLength:"48" doc:"The rule's ID; empty: every rule"`
	KeyPrefix string `json:"key_prefix,omitempty" required:"false" maxLength:"255" doc:"Alerts whose key starts with this; empty: every alert of the rule"`
	Reason    string `json:"reason,omitempty" required:"false" maxLength:"255"`
	Minutes   int    `json:"minutes" minimum:"1" maximum:"43200" doc:"How long the silence lasts, from now (up to 30 days)"`
}

type alertChannelPath struct {
	ID string `path:"id" maxLength:"16" pattern:"^c[0-9a-f]{8}$"`
}

func randomChannelID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "c" + hex.EncodeToString(b)
}

func (s *Server) alertChannels(ctx context.Context) ([]AlertChannel, error) {
	cs, err := s.d.Alerts.Store.Channels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AlertChannel, 0, len(cs))
	for _, c := range cs {
		_, e := s.d.Secrets.Get(ctx, alerts.SecretName(c.ID))
		out = append(out, AlertChannel{Channel: c, SecretSet: e == nil})
	}
	return out, nil
}

func (s *Server) alertRules(ctx context.Context) ([]AlertRule, error) {
	rs, err := s.d.Alerts.Store.Rules(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AlertRule, len(rs))
	for i, r := range rs {
		out[i] = AlertRule{Rule: r}
		for _, c := range alerts.Catalog {
			if c.Info.ID == r.ID {
				inf := c.Info
				out[i].Title, out[i].Description, out[i].Event = inf.Title, inf.Description, inf.Event
				out[i].ThresholdUnit, out[i].ThresholdMin, out[i].ThresholdMax = inf.ThresholdUnit, inf.ThresholdMin, inf.ThresholdMax
			}
		}
	}
	return out, nil
}

func normalizeChannel(c *alerts.Channel) {
	c.Name = strings.TrimSpace(c.Name)
	c.Host = strings.TrimSpace(c.Host)
	c.Username = strings.TrimSpace(c.Username)
	c.From = strings.TrimSpace(c.From)
	c.Server = strings.TrimSpace(c.Server)
	c.Topic = strings.TrimSpace(c.Topic)
	c.ChatID = strings.TrimSpace(c.ChatID)
	to := []string{}
	for _, t := range c.To {
		if t = strings.TrimSpace(t); t != "" {
			to = append(to, t)
		}
	}
	c.To = to
	// Fields of other types are not kept.
	if c.Type != alerts.KindEmail {
		c.Host, c.Port, c.Security, c.Username, c.From, c.To, c.SkipVerify = "", 0, "", "", "", nil, false
	}
	if c.Type != alerts.KindNtfy {
		c.Server, c.Topic = "", ""
	}
	if c.Type != alerts.KindTelegram {
		c.ChatID = ""
	}
}

func (s *Server) alertsReady() error {
	if s.d.Alerts == nil || s.d.Secrets == nil {
		return huma.Error503ServiceUnavailable("alerts are not available")
	}
	return nil
}

func (s *Server) registerAlerts() {
	tags := []string{"alerts"}
	type chBody struct{ Body AlertChannel }

	huma.Register(s.api, huma.Operation{OperationID: "listAlertChannels", Method: http.MethodGet, Path: "/alerts/channels",
		Summary: "The notification channels (email, webhook, Slack, ntfy, Telegram); secrets are never returned", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []AlertChannel }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			cs, err := s.alertChannels(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []AlertChannel }{Body: cs}, nil
		})

	save := func(ctx context.Context, id string, in AlertChannelInput, create bool) (*chBody, error) {
		if _, err := require(ctx, auth.PermClusterWrite); err != nil {
			return nil, err
		}
		if err := s.alertsReady(); err != nil {
			return nil, err
		}
		st := s.d.Alerts.Store
		cs, err := st.Channels(ctx)
		if err != nil {
			return nil, s.internal(err)
		}
		idx := slices.IndexFunc(cs, func(c alerts.Channel) bool { return c.ID == id })
		if create {
			id, idx = randomChannelID(), -1
		} else if idx < 0 {
			return nil, huma.Error404NotFound("no such channel")
		}
		c := in.Channel
		c.ID = id
		if !create && cs[idx].Type != c.Type {
			return nil, huma.Error422UnprocessableEntity("a channel's type can't be changed: add a new channel")
		}
		normalizeChannel(&c)
		secret := strings.TrimSpace(in.Secret)
		had := false
		if !create {
			_, e := s.d.Secrets.Get(ctx, alerts.SecretName(id))
			had = e == nil
		}
		if err := c.Validate(secret, had); err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		if secret != "" {
			if _, err := s.d.Secrets.Put(ctx, alerts.SecretName(id), secret, "Alert channel "+c.Name); err != nil {
				return nil, s.internal(err)
			}
		}
		if create {
			cs = append(cs, c)
		} else {
			cs[idx] = c
		}
		if err := st.SaveChannels(ctx, cs); err != nil {
			return nil, s.internal(err)
		}
		action := "alerts.channel.update"
		if create {
			action = "alerts.channel.create"
		}
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "alert_channel", TargetID: id,
			Details: map[string]any{"name": c.Name, "type": c.Type, "enabled": c.Enabled, "secret_changed": secret != ""}})
		all, err := s.alertChannels(ctx)
		if err != nil {
			return nil, s.internal(err)
		}
		for _, a := range all {
			if a.ID == id {
				return &chBody{Body: a}, nil
			}
		}
		return nil, s.internal(errors.New("saved channel not found"))
	}

	huma.Register(s.api, huma.Operation{OperationID: "createAlertChannel", Method: http.MethodPost, Path: "/alerts/channels",
		Summary: "Add a notification channel. The secret (password, webhook URL, bot token) is write-only", Tags: tags},
		func(ctx context.Context, in *struct{ Body AlertChannelInput }) (*chBody, error) {
			return save(ctx, "", in.Body, true)
		})

	huma.Register(s.api, huma.Operation{OperationID: "updateAlertChannel", Method: http.MethodPut, Path: "/alerts/channels/{id}",
		Summary: "Change a channel. An empty secret keeps the stored one", Tags: tags},
		func(ctx context.Context, in *struct {
			ID   string `path:"id" maxLength:"16" pattern:"^c[0-9a-f]{8}$"`
			Body AlertChannelInput
		}) (*chBody, error) {
			return save(ctx, in.ID, in.Body, false)
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteAlertChannel", Method: http.MethodDelete, Path: "/alerts/channels/{id}",
		Summary: "Delete a channel and its stored secret; rules that named it fall back to every enabled channel when no other is named", Tags: tags},
		func(ctx context.Context, in *alertChannelPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermClusterWrite); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			st := s.d.Alerts.Store
			cs, err := st.Channels(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			idx := slices.IndexFunc(cs, func(c alerts.Channel) bool { return c.ID == in.ID })
			if idx < 0 {
				return nil, huma.Error404NotFound("no such channel")
			}
			name := cs[idx].Name
			if err := st.SaveChannels(ctx, slices.Delete(cs, idx, idx+1)); err != nil {
				return nil, s.internal(err)
			}
			if err := s.d.Secrets.Delete(ctx, alerts.SecretName(in.ID)); err != nil {
				return nil, s.internal(err)
			}
			// Rules drop the channel from their lists.
			if rules, err := st.Rules(ctx); err == nil {
				for i := range rules {
					rules[i].Channels = slices.DeleteFunc(rules[i].Channels, func(c string) bool { return c == in.ID })
				}
				_ = st.SaveRules(ctx, rules)
			}
			s.auditWrite(ctx, audit.Entry{Action: "alerts.channel.delete", TargetType: "alert_channel", TargetID: in.ID, Details: map[string]any{"name": name}})
			return &struct{}{}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "testAlertChannel", Method: http.MethodPost, Path: "/alerts/channels/{id}/test",
		Summary: "Send a test message through a saved channel and return what happened. The attempt is added to the history", Tags: tags},
		func(ctx context.Context, in *alertChannelPath) (*struct{ Body alerts.Delivery }, error) {
			if _, err := require(ctx, auth.PermClusterWrite); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			cs, err := s.d.Alerts.Store.Channels(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			idx := slices.IndexFunc(cs, func(c alerts.Channel) bool { return c.ID == in.ID })
			if idx < 0 {
				return nil, huma.Error404NotFound("no such channel")
			}
			e := s.d.Alerts.SendTest(ctx, cs[idx])
			res := audit.ResultSuccess
			if !e.OK {
				res = audit.ResultFailure
			}
			s.auditWrite(ctx, audit.Entry{Action: "alerts.channel.test", TargetType: "alert_channel", TargetID: in.ID, Result: res, Error: e.Error,
				Details: map[string]any{"name": cs[idx].Name, "type": cs[idx].Type}})
			return &struct{ Body alerts.Delivery }{Body: e}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getAlertRules", Method: http.MethodGet, Path: "/alerts/rules",
		Summary: "The alert rules: what each watches and its settings (enabled, severity, hold-down, repeat, resolved message, channels, and a threshold on the metric rules)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body AlertRulesBody }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			rs, err := s.alertRules(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body AlertRulesBody }{Body: AlertRulesBody{Rules: rs}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putAlertRules", Method: http.MethodPut, Path: "/alerts/rules",
		Summary: "Save the alert rules' settings", Tags: tags},
		func(ctx context.Context, in *struct{ Body AlertRulesInput }) (*struct{ Body AlertRulesBody }, error) {
			if _, err := require(ctx, auth.PermClusterWrite); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			st := s.d.Alerts.Store
			chans, err := st.Channels(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			before, err := st.Rules(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			seen := map[string]bool{}
			for i := range in.Body.Rules {
				r := &in.Body.Rules[i]
				if seen[r.ID] {
					return nil, huma.Error422UnprocessableEntity("rule " + r.ID + " is listed twice")
				}
				seen[r.ID] = true
				if err := alerts.ValidateRule(*r); err != nil {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				keep := []string{}
				for _, id := range r.Channels {
					if !slices.ContainsFunc(chans, func(c alerts.Channel) bool { return c.ID == id }) {
						return nil, huma.Error422UnprocessableEntity("rule " + r.ID + " names a channel that does not exist")
					}
					if !slices.Contains(keep, id) {
						keep = append(keep, id)
					}
				}
				r.Channels = keep
				// A rule saved without a threshold (an older client) keeps the one it has.
				if r.Threshold == 0 {
					if i := slices.IndexFunc(before, func(x alerts.Rule) bool { return x.ID == r.ID }); i >= 0 {
						r.Threshold = before[i].Threshold
					}
				}
			}
			// Rules not sent keep their settings.
			merged := before
			for _, r := range in.Body.Rules {
				if i := slices.IndexFunc(merged, func(x alerts.Rule) bool { return x.ID == r.ID }); i >= 0 {
					merged[i] = r
				}
			}
			if err := st.SaveRules(ctx, merged); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "alerts.rules", TargetType: "alert_rules", TargetID: "rules", Details: map[string]any{"rules": in.Body.Rules}})
			rs, err := s.alertRules(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body AlertRulesBody }{Body: AlertRulesBody{Rules: rs}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getActiveAlerts", Method: http.MethodGet, Path: "/alerts/active",
		Summary: "What the cluster alert engine tracks now: alerts that fired, and conditions waiting out their hold-down",
		Description: "The alerts every node reports about itself (GET /api/v1/alerts/active on each core, IMS, DNS and ePDG node), the cluster rules " +
			"(pair split, node down, BGP, owner record, pin mismatch, backup failed) and EasyManager's own. Read every 5 seconds; the websocket topic " +
			"status:alerts says when the list changed. Most serious first. An acknowledged alert sends no reminders; a silenced one sends nothing.",
		Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []ActiveAlert }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			ts, err := s.d.Alerts.Active(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			out := make([]ActiveAlert, len(ts))
			for i, t := range ts {
				out[i] = ActiveAlert{Tracked: t, RuleTitle: alerts.RuleTitle(t.Rule)}
			}
			rank := map[string]int{alerts.SevCritical: 0, alerts.SevWarning: 1, alerts.SevInfo: 2}
			sort.SliceStable(out, func(i, j int) bool {
				if out[i].Firing != out[j].Firing {
					return out[i].Firing
				}
				if rank[out[i].Severity] != rank[out[j].Severity] {
					return rank[out[i].Severity] < rank[out[j].Severity]
				}
				return out[i].Since.Before(out[j].Since)
			})
			return &struct{ Body []ActiveAlert }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "ackAlert", Method: http.MethodPost, Path: "/alerts/ack",
		Summary: "Acknowledge an active alert (no more reminders until it clears), or take the acknowledgement back",
		Tags:    tags},
		func(ctx context.Context, in *struct{ Body AlertAckInput }) (*struct{ Body ActiveAlert }, error) {
			p, err := require(ctx, auth.PermClusterWrite)
			if err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			found, err := s.d.Alerts.Ack(ctx, in.Body.Rule, in.Body.Key, p.Username, in.Body.Ack)
			if err != nil {
				return nil, s.internal(err)
			}
			if !found {
				return nil, huma.Error404NotFound("no such active alert (it may have cleared)")
			}
			action := "alerts.ack"
			if !in.Body.Ack {
				action = "alerts.unack"
			}
			s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "alert", TargetID: in.Body.Rule, Details: map[string]any{"rule": in.Body.Rule, "key": in.Body.Key}})
			ts, err := s.d.Alerts.Active(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			for _, t := range ts {
				if t.Rule == in.Body.Rule && t.Key == in.Body.Key {
					return &struct{ Body ActiveAlert }{Body: ActiveAlert{Tracked: t, RuleTitle: alerts.RuleTitle(t.Rule)}}, nil
				}
			}
			return nil, huma.Error404NotFound("no such active alert (it may have cleared)")
		})

	huma.Register(s.api, huma.Operation{OperationID: "listAlertSilences", Method: http.MethodGet, Path: "/alerts/silences",
		Summary: "The silences that have not ended", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []alerts.Silence }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			out, err := s.d.Alerts.Store.Silences(ctx, time.Now().UTC())
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []alerts.Silence }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "createAlertSilence", Method: http.MethodPost, Path: "/alerts/silences",
		Summary: "Hold back the notifications of the alerts a rule and key prefix match, for a while",
		Description: "rule empty: every rule. key_prefix empty: every alert of the rule (an alert's key starts with its node, for example core-a/ or epdg-b/). " +
			"The alerts stay listed, marked silenced; nothing is sent for them, not even the resolved message, until the silence ends or is deleted.",
		Tags: tags, DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *struct{ Body AlertSilenceInput }) (*struct{ Body alerts.Silence }, error) {
			p, err := require(ctx, auth.PermClusterWrite)
			if err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			b := in.Body
			if b.Rule != "" && !alerts.KnownRule(b.Rule) {
				return nil, huma.Error422UnprocessableEntity("unknown rule " + b.Rule)
			}
			now := time.Now().UTC()
			x := alerts.Silence{ID: randomChannelID(), Rule: b.Rule, KeyPrefix: strings.TrimSpace(b.KeyPrefix), Reason: strings.TrimSpace(b.Reason), CreatedBy: p.Username,
				CreatedAt: now, EndsAt: now.Add(time.Duration(b.Minutes) * time.Minute)}
			if err := s.d.Alerts.Store.AddSilence(ctx, x); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "alerts.silence.create", TargetType: "alert_silence", TargetID: x.ID,
				Details: map[string]any{"rule": x.Rule, "key_prefix": x.KeyPrefix, "minutes": b.Minutes, "reason": x.Reason}})
			return &struct{ Body alerts.Silence }{Body: x}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteAlertSilence", Method: http.MethodDelete, Path: "/alerts/silences/{id}",
		Summary: "End a silence now", Tags: tags},
		func(ctx context.Context, in *alertChannelPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermClusterWrite); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			ok, err := s.d.Alerts.Store.DeleteSilence(ctx, in.ID)
			if err != nil {
				return nil, s.internal(err)
			}
			if !ok {
				return nil, huma.Error404NotFound("no such silence")
			}
			s.auditWrite(ctx, audit.Entry{Action: "alerts.silence.delete", TargetType: "alert_silence", TargetID: in.ID})
			return &struct{}{}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listAlertHistory", Method: http.MethodGet, Path: "/alerts/history",
		Summary: "The alerts sent: what, when, to which channel and whether the channel accepted it (newest first)", Tags: tags},
		func(ctx context.Context, in *struct {
			Offset int    `query:"offset" minimum:"0" maximum:"1000000" default:"0"`
			Limit  int    `query:"limit" minimum:"1" maximum:"200" default:"50"`
			State  string `query:"state" enum:"firing,reminder,resolved,event,test," doc:"Only this kind of message"`
			Failed bool   `query:"failed" doc:"Only deliveries that failed"`
		}) (*struct{ Body AlertHistory }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			if err := s.alertsReady(); err != nil {
				return nil, err
			}
			items, total, err := s.d.Alerts.Store.History(ctx, in.Limit, in.Offset, in.State, in.Failed)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body AlertHistory }{Body: AlertHistory{Items: items, Total: total}}, nil
		})
}
