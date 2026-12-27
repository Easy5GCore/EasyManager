package alerts

import (
	"fmt"
	"slices"
	"sort"
	"time"
)

// Condition is something that is wrong now.
type Condition struct {
	Rule   string
	Key    string // unique within the rule
	Title  string
	Detail string
	// Severity, when set, replaces the rule's severity (a node alert carries its own).
	Severity string
	// Source says what the condition is about, for the list: "EasyOpen5GS node A", "EasyManager".
	Source string
}

// Observation is what the sources report in one round.
type Observation struct {
	// Conditions are the problems present now, for the state rules.
	Conditions []Condition
	// Known lists the state rules whose source could be read. A rule that
	// is not listed keeps its alerts as they are: an unreadable source is
	// not a recovery.
	Known map[string]bool
	// Events are one-off occurrences (a job failed), for the event rules.
	Events []Condition
	// JobCursor is how far failed jobs have been looked at (Unix
	// milliseconds); JobCursorSet says it was read.
	JobCursor    uint64
	JobCursorSet bool
	// Marks are values the sources want remembered between rounds (the active node of each pair); nil leaves them as they are.
	Marks map[string]string
}

// Tracked is a condition the evaluator has seen.
type Tracked struct {
	Rule     string    `json:"rule"`
	Key      string    `json:"key"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail"`
	Severity string    `json:"severity"`
	Source   string    `json:"source" doc:"What the alert is about: a product node, a pair, EasyManager"`
	Since    time.Time `json:"since" doc:"When the condition was first seen"`
	Firing   bool      `json:"firing" doc:"The hold-down has passed and an alert was sent"`
	LastSent time.Time `json:"last_sent"`
	Acked    bool      `json:"acked" doc:"Someone acknowledged it: no reminders until it clears (a resolved message is still sent)"`
	AckedBy  string    `json:"acked_by,omitempty" required:"false"`
	AckedAt  time.Time `json:"acked_at,omitempty" required:"false"`
	Silenced bool      `json:"silenced" doc:"A silence covers it: nothing is sent for it until the silence ends"`
}

// State is the evaluator's memory; it survives restarts.
type State struct {
	Active       map[string]*Tracked `json:"active"`
	JobCursor    uint64              `json:"job_cursor"`
	JobCursorSet bool                `json:"job_cursor_set"`
	Marks        map[string]string   `json:"marks,omitempty"`
}

// Notice is a message to send, with the rule that raised it.
type Notice struct {
	Msg  Message
	Rule Rule
}

func trackKey(c Condition) string { return c.Rule + "|" + c.Key }

// Step moves the state on by one observation and returns the messages to
// send: firing once the hold-down has passed, a reminder every repeat
// interval while it lasts, resolved when it clears.
func Step(st *State, now time.Time, obs Observation, rules []Rule) []Notice {
	return StepWith(st, now, obs, rules, nil)
}

// StepWith is Step with silences: silenced says whether a silence covers
// the rule and key now. A silenced condition is tracked and listed but sends
// nothing (no firing, reminder or resolved message), and an acknowledged one
// sends no reminders.
func StepWith(st *State, now time.Time, obs Observation, rules []Rule, silenced func(rule, key string) bool) []Notice {
	byID := map[string]Rule{}
	for _, r := range rules {
		byID[r.ID] = r
	}
	if st.Active == nil {
		st.Active = map[string]*Tracked{}
	}
	var out []Notice
	notice := func(r Rule, t Tracked, state string) {
		sev := r.Severity
		if t.Severity != "" {
			sev = t.Severity
		}
		out = append(out, Notice{Rule: r, Msg: Message{Title: t.Title, Detail: t.Detail, Severity: sev, State: state, Rule: r.ID, Key: t.Key, At: now}})
	}
	quiet := func(rule, key string) bool { return silenced != nil && silenced(rule, key) }
	present := map[string]bool{}
	conds := slices.Clone(obs.Conditions)
	sort.SliceStable(conds, func(i, j int) bool { return trackKey(conds[i]) < trackKey(conds[j]) })
	for _, c := range conds {
		r, ok := byID[c.Rule]
		if !ok || !r.Enabled {
			continue
		}
		k := trackKey(c)
		present[k] = true
		t := st.Active[k]
		if t == nil {
			t = &Tracked{Rule: c.Rule, Key: c.Key, Since: now}
			st.Active[k] = t
		}
		t.Title, t.Detail, t.Severity, t.Source = c.Title, c.Detail, r.Severity, c.Source
		if c.Severity != "" {
			t.Severity = c.Severity
		}
		t.Silenced = quiet(c.Rule, c.Key)
		switch {
		case !t.Firing && now.Sub(t.Since) >= time.Duration(r.HoldMinutes)*time.Minute:
			t.Firing, t.LastSent = true, now
			if !t.Silenced {
				notice(r, *t, StateFiring)
			}
		case t.Firing && !t.Acked && !t.Silenced && r.RepeatMinutes > 0 && now.Sub(t.LastSent) >= time.Duration(r.RepeatMinutes)*time.Minute:
			t.LastSent = now
			notice(r, *t, StateReminder)
		}
	}
	keys := make([]string, 0, len(st.Active))
	for k := range st.Active {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t := st.Active[k]
		if present[k] {
			continue
		}
		r, ok := byID[t.Rule]
		if ok && r.Enabled && !obs.Known[t.Rule] {
			continue
		}
		if t.Firing && ok && r.Enabled && r.NotifyResolved && !quiet(t.Rule, t.Key) {
			done := *t
			done.Detail = fmt.Sprintf("Cleared after %s. It was: %s", now.Sub(t.Since).Round(time.Minute), t.Detail)
			notice(r, done, StateResolved)
		}
		delete(st.Active, k)
	}
	for _, c := range obs.Events {
		if r, ok := byID[c.Rule]; ok && r.Enabled && !quiet(c.Rule, c.Key) {
			notice(r, Tracked{Key: c.Key, Title: c.Title, Detail: c.Detail, Severity: c.Severity}, StateEvent)
		}
	}
	if obs.Marks != nil {
		st.Marks = obs.Marks
	}
	if obs.JobCursorSet && (obs.JobCursor > st.JobCursor || !st.JobCursorSet) {
		st.JobCursor, st.JobCursorSet = obs.JobCursor, true
	}
	return out
}
