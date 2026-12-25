package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/settingsver"
	"github.com/danielgtaylor/huma/v2"
)

// Version history of EasyManager's structured settings (settings_versions):
// in this phase the sign-in policy. Any version can be rolled back to, at
// once, after the same checks as saving it. The cluster plan joins it when
// EasyManager owns one.

// History kinds.
const histAuth = settingsver.KindAuth

var historyTitles = map[string]string{
	histAuth: "Sign-in policy",
}

// HistoryVersion is one version of a history.
type HistoryVersion struct {
	ID        uint64    `json:"id"`
	Created   time.Time `json:"created"`
	Source    string    `json:"source" doc:"How the version came about: initial, save, apply, rollback"`
	ActorName string    `json:"actor_name"`
	Summary   string    `json:"summary"`
	JobID     uint64    `json:"job_id,omitempty" required:"false"`
	// Current marks the version in force.
	Current bool `json:"current"`
}

// HistoryList is a history, newest first.
type HistoryList struct {
	Kind     string           `json:"kind"`
	Title    string           `json:"title"`
	Versions []HistoryVersion `json:"versions"`
	// CanRollback: the caller may roll back.
	CanRollback bool `json:"can_rollback"`
	// Confirm: a rollback waits for confirmation and is reverted otherwise.
	Confirm bool `json:"confirm"`
}

// HistoryDetail is a version's settings, as formatted JSON with secrets
// redacted, with the version before it and what is in force now.
type HistoryDetail struct {
	Version  HistoryVersion `json:"version"`
	Value    string         `json:"value"`
	Previous string         `json:"previous" doc:"The version before it (empty for the first)"`
	Current  string         `json:"current"`
}

// HistoryFile is a configuration file a rollback writes.
type HistoryFile struct {
	Path     string `json:"path"`
	Status   string `json:"status" enum:"changed,added,removed"`
	Language string `json:"language"`
	Before   string `json:"before"`
	After    string `json:"after"`
	// External: changed outside EasyManager since the history recorded it.
	External bool `json:"external"`
}

// HistoryCheck is a native check of the configuration a rollback writes.
type HistoryCheck struct {
	Title   string `json:"title"`
	OK      bool   `json:"ok"`
	Command string `json:"command"`
	Output  string `json:"output"`
}

// HistoryPreview is what rolling back to a version would do.
type HistoryPreview struct {
	Kind    string         `json:"kind"`
	Version HistoryVersion `json:"version"`
	Current string         `json:"current" doc:"The settings in force (formatted JSON)"`
	Target  string         `json:"target" doc:"The version's settings (formatted JSON)"`
	// Unchanged: the version is what is in force.
	Unchanged bool `json:"unchanged"`
	// Changes lists the settings that change.
	Changes []string `json:"changes"`
	// Effects is what else happens (services restarted, keys, …).
	Effects []string       `json:"effects"`
	Files   []HistoryFile  `json:"files"`
	Checks  []HistoryCheck `json:"checks"`
	// Problems: the version's settings don't pass today's checks.
	Problems []string `json:"problems"`
	// Warnings must be acknowledged.
	Warnings []string `json:"warnings"`
	// Blockers: other reasons the rollback can't run now.
	Blockers   []string `json:"blockers"`
	Confirm    bool     `json:"confirm"`
	TimeoutSec int      `json:"timeout_sec"`
	// DraftDiffers: a draft holds unsaved settings; the rollback must be
	// told to keep or replace them.
	DraftDiffers bool `json:"draft_differs"`
	// Secrets the version uses (their current values are used);
	// MissingSecrets have none.
	Secrets        []string `json:"secrets"`
	MissingSecrets []string `json:"missing_secrets"`
	Expect         string   `json:"expect" doc:"Pass to the rollback: it is refused if anything changed since this preview"`
}

// HistoryRollbackRequest starts a rollback.
type HistoryRollbackRequest struct {
	Expect      string `json:"expect" doc:"The preview's expect"`
	Reason      string `json:"reason,omitempty" required:"false" maxLength:"300"`
	Acknowledge bool   `json:"acknowledge,omitempty" required:"false" doc:"The preview's warnings were shown and accepted"`
	Draft       string `json:"draft,omitempty" required:"false" enum:"keep,replace" doc:"Keep the unsaved draft, or replace it with the version's settings"`
	TimeoutSec  int    `json:"timeout_sec,omitempty" required:"false" minimum:"30" maximum:"900" doc:"Seconds to confirm before the rollback is reverted (settings that need a confirmation)"`
}

// HistoryRollbackResult is a rollback that ran or waits for confirmation.
type HistoryRollbackResult struct {
	Kind   string `json:"kind"`
	Status string `json:"status" enum:"done,pending"`
	// VersionID is the version the rollback recorded (done).
	VersionID uint64 `json:"version_id,omitempty" required:"false"`
	// JobID is the job of a rollback that runs as one (pending).
	JobID uint64   `json:"job_id,omitempty" required:"false"`
	Notes []string `json:"notes"`
}

var errHistoryStale = errors.New("the settings changed since the preview; review the rollback again")

// historyRead checks the caller may read a history: the permission of the
// page showing those settings.
func historyRead(ctx context.Context, kind string) (*auth.Principal, error) {
	switch kind {
	case histAuth:
		return require(ctx, auth.PermUsersManage)
	}
	return nil, huma.Error404NotFound("unknown history " + kind)
}

// historyWrite checks the caller may roll a history back: the permission
// that saving those settings needs.
func historyWrite(ctx context.Context, kind string) (*auth.Principal, error) {
	switch kind {
	case histAuth:
		return require(ctx, auth.PermUsersManage)
	}
	return nil, huma.Error404NotFound("unknown history " + kind)
}

func historyCan(p *auth.Principal, kind string) bool {
	switch kind {
	case histAuth:
		return p.Can(auth.PermUsersManage)
	}
	return false
}

func (s *Server) settingsHistory() *settingsver.Store { return settingsver.New(s.d.DB) }

// recordSetting records a saved setting in its history. A failure is
// logged: the setting is saved either way.
func (s *Server) recordSetting(ctx context.Context, kind string, before, after any, source string, actor audit.Actor, summary string) uint64 {
	if s.d.DB == nil {
		return 0
	}
	if summary == "" {
		summary = changeSummary(before, after)
	}
	id, err := s.settingsHistory().Record(context.WithoutCancel(ctx), kind, before, after, source, actor, summary)
	if err != nil {
		s.d.Log.Warn("settings history: not recorded", "kind", kind, "err", err)
	}
	return id
}

// changeSummary describes a change in a line.
func changeSummary(before, after any) string {
	if before == nil {
		return "saved"
	}
	a, _ := json.Marshal(before)
	b, _ := json.Marshal(after)
	ch := jsonChanges(a, b)
	if len(ch) == 0 {
		return "saved (no change)"
	}
	if len(ch) > 4 {
		return strings.Join(ch[:4], "; ") + fmt.Sprintf("; and %d more", len(ch)-4)
	}
	return strings.Join(ch, "; ")
}

// currentSetting returns the value in force of a settings kind.
func (s *Server) currentSetting(ctx context.Context, kind string) (any, error) {
	switch kind {
	case histAuth:
		return s.d.Auth.Policy(ctx), nil
	}
	return nil, huma.Error404NotFound("unknown history " + kind)
}

// historyList returns a kind's versions.
func (s *Server) historyList(ctx context.Context, kind string) ([]HistoryVersion, error) {
	out := []HistoryVersion{}
	cur, err := s.currentSetting(ctx, kind)
	if err != nil {
		return nil, err
	}
	_, sum, err := settingsver.Encode(cur)
	if err != nil {
		return nil, err
	}
	vs, err := s.settingsHistory().List(ctx, kind, 200)
	if err != nil {
		return nil, err
	}
	found := false
	for _, v := range vs {
		hv := HistoryVersion{ID: v.ID, Created: v.Created, Source: v.Source, ActorName: v.ActorName, Summary: v.Summary}
		if !found && v.SHA256 == sum {
			hv.Current, found = true, true
		}
		out = append(out, hv)
	}
	return out, nil
}

// historyDetail returns a version's settings with the one before it.
func (s *Server) historyDetail(ctx context.Context, kind string, id uint64) (*HistoryDetail, error) {
	list, err := s.historyList(ctx, kind)
	if err != nil {
		return nil, err
	}
	idx := -1
	for i, v := range list {
		if v.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return nil, huma.Error404NotFound(fmt.Sprintf("version %d not found", id))
	}
	out := &HistoryDetail{Version: list[idx]}
	value := func(id uint64) (string, error) {
		v, err := s.settingsHistory().Get(ctx, kind, id)
		if err != nil {
			return "", err
		}
		return prettyRedacted(v.Value), nil
	}
	if out.Value, err = value(id); err != nil {
		return nil, err
	}
	if idx+1 < len(list) {
		if out.Previous, err = value(list[idx+1].ID); err != nil {
			return nil, err
		}
	}
	cur, err := s.currentSetting(ctx, kind)
	if err != nil {
		return nil, err
	}
	out.Current = prettyRedacted(cur)
	return out, nil
}

// settingVersion loads a settings version into v.
func (s *Server) settingVersion(ctx context.Context, kind string, id uint64, v any) (*settingsver.Version, error) {
	ver, err := s.settingsHistory().Get(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(ver.Value, v); err != nil {
		return nil, fmt.Errorf("version %d can't be read: %w", id, err)
	}
	return ver, nil
}

func histVersion(m settingsver.Meta) HistoryVersion {
	return HistoryVersion{ID: m.ID, Created: m.Created, Source: m.Source, ActorName: m.ActorName, Summary: m.Summary}
}

// expectOf identifies the state a preview showed.
func expectOf(id uint64, current any) string {
	b, _ := json.Marshal(current)
	h := sha256.Sum256(append([]byte(fmt.Sprintf("%d\n", id)), b...))
	return hex.EncodeToString(h[:16])
}

// historyPreview shows what rolling back to a version would do.
func (s *Server) historyPreview(ctx context.Context, kind string, id uint64) (*HistoryPreview, error) {
	pv := &HistoryPreview{Kind: kind, Changes: []string{}, Effects: []string{}, Files: []HistoryFile{}, Checks: []HistoryCheck{},
		Problems: []string{}, Warnings: []string{}, Blockers: []string{}, Secrets: []string{}, MissingSecrets: []string{}}
	var target any
	var check func() []string
	switch kind {
	case histAuth:
		var pol auth.Policy
		ver, err := s.settingVersion(ctx, kind, id, &pol)
		if err != nil {
			return nil, err
		}
		pv.Version, target = histVersion(ver.Meta), pol
		check = func() []string {
			if !pol.Require2FA {
				return nil
			}
			pr := principalFrom(ctx)
			if pr == nil {
				return nil
			}
			sec, err := s.d.Auth.Security(ctx, pr.UserID)
			if err != nil {
				return []string{err.Error()}
			}
			if !sec.TOTPEnabled && len(sec.Passkeys) == 0 {
				return []string{auth.ErrNoFactor.Error() + " (the version requires two-factor sign-in)"}
			}
			return nil
		}
		if pol.Require2FA {
			pv.Effects = append(pv.Effects, "Users without a passkey or an authenticator app must set one up at their next sign-in.")
		}
	default:
		return nil, huma.Error404NotFound("unknown history " + kind)
	}
	cur, err := s.currentSetting(ctx, kind)
	if err != nil {
		return nil, err
	}
	pv.Current, pv.Target = prettyRedacted(cur), prettyRedacted(target)
	a, _ := json.Marshal(cur)
	b, _ := json.Marshal(target)
	pv.Changes = jsonChanges(a, b)
	pv.Unchanged = len(pv.Changes) == 0
	pv.Expect = expectOf(id, cur)
	if check != nil && !pv.Unchanged {
		pv.Problems = append(pv.Problems, check()...)
	}
	return pv, nil
}

// historyRollback rolls back to a version, after checking it again exactly
// as previewed.
func (s *Server) historyRollback(ctx context.Context, kind string, id uint64, in HistoryRollbackRequest, p *auth.Principal) (*HistoryRollbackResult, error) {
	actor := actorOf(ctx)
	res := &HistoryRollbackResult{Kind: kind, Status: "done", Notes: []string{}}
	pv, err := s.historyPreview(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	if in.Expect != pv.Expect {
		return nil, errHistoryStale
	}
	if pv.Unchanged {
		return nil, huma.Error409Conflict(fmt.Sprintf("version %d is already in force", id))
	}
	if len(pv.Blockers) > 0 {
		return nil, huma.Error409Conflict(strings.Join(pv.Blockers, " "))
	}
	if len(pv.Problems) > 0 {
		return nil, huma.Error422UnprocessableEntity("the version doesn't pass today's checks: " + strings.Join(pv.Problems, "; "))
	}
	if len(pv.Warnings) > 0 && !in.Acknowledge {
		return nil, huma.Error409Conflict("the rollback has risks that must be acknowledged: " + strings.Join(pv.Warnings, "; "))
	}
	summary := fmt.Sprintf("Rolled back to version %d", id)
	if in.Reason != "" {
		summary += ": " + in.Reason
	}
	before, err := s.currentSetting(ctx, kind)
	if err != nil {
		return nil, err
	}
	var applyErr error
	switch kind {
	case histAuth:
		var pol auth.Policy
		if _, err := s.settingVersion(ctx, kind, id, &pol); err != nil {
			return nil, err
		}
		applyErr = s.d.Auth.SetPolicy(ctx, p.UserID, pol)
	}
	// Record what is in force now.
	after, err := s.currentSetting(ctx, kind)
	if err == nil {
		res.VersionID = s.recordSetting(ctx, kind, before, after, settingsver.SourceRollback, actor, summary)
	}
	s.auditWrite(ctx, historyAudit(kind+".rollback", kind, id, in, applyErr, map[string]any{"version": res.VersionID}))
	if applyErr != nil {
		return nil, applyErr
	}
	return res, nil
}

func historyAudit(action, target string, id uint64, in HistoryRollbackRequest, err error, result any) audit.Entry {
	e := audit.Entry{Action: action, TargetType: target, TargetID: fmt.Sprint(id), Result: audit.ResultSuccess,
		Details: map[string]any{"version": id, "reason": in.Reason, "acknowledged": in.Acknowledge, "draft": in.Draft, "result": result}}
	if err != nil {
		e.Result, e.Error = audit.ResultFailure, err.Error()
	}
	return e
}

// Formatting and comparing settings.

// secretKey reports whether a JSON key names a secret value.
func secretKey(k string) bool {
	k = strings.ToLower(k)
	switch k {
	case "k", "ki", "op", "opc", "amf_key":
		return true
	}
	for _, w := range []string{"password", "passwd", "secret", "private_key", "privatekey", "token"} {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

func redactJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if s, ok := val.(string); ok && s != "" && secretKey(k) {
				x[k] = "«redacted»"
				continue
			}
			x[k] = redactJSON(val)
		}
	case []any:
		for i := range x {
			x[i] = redactJSON(x[i])
		}
	}
	return v
}

// prettyRedacted formats a value as indented JSON with secret-like fields
// redacted (none should be there; this is a second line of defence).
func prettyRedacted(v any) string {
	var raw []byte
	switch x := v.(type) {
	case json.RawMessage:
		raw = x
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		raw = b
	}
	var g any
	if err := json.Unmarshal(raw, &g); err != nil {
		return ""
	}
	out, _ := json.MarshalIndent(redactJSON(g), "", "  ")
	return string(out)
}

// jsonChanges lists the differences between two JSON documents, one line
// per changed leaf ("path: old → new").
func jsonChanges(a, b []byte) []string {
	var x, y any
	_ = json.Unmarshal(a, &x)
	_ = json.Unmarshal(b, &y)
	x, y = redactJSON(x), redactJSON(y)
	fa, fb := map[string]string{}, map[string]string{}
	flattenJSON("", x, fa)
	flattenJSON("", y, fb)
	keys := map[string]bool{}
	for k := range fa {
		keys[k] = true
	}
	for k := range fb {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	out := []string{}
	for _, k := range sorted {
		va, ina := fa[k]
		vb, inb := fb[k]
		switch {
		case ina && inb && va != vb:
			out = append(out, fmt.Sprintf("%s: %s → %s", k, va, vb))
		case ina && !inb:
			out = append(out, fmt.Sprintf("%s: %s → (none)", k, va))
		case !ina && inb:
			out = append(out, fmt.Sprintf("%s: (none) → %s", k, vb))
		}
	}
	return out
}

func flattenJSON(prefix string, v any, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 && prefix != "" {
			out[prefix] = "{}"
		}
		for k, val := range x {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			flattenJSON(p, val, out)
		}
	case []any:
		if len(x) == 0 && prefix != "" {
			out[prefix] = "[]"
		}
		for i, val := range x {
			flattenJSON(fmt.Sprintf("%s[%d]", prefix, i), val, out)
		}
	default:
		b, _ := json.Marshal(x)
		s := string(b)
		if len(s) > 80 {
			s = s[:77] + "…"
		}
		out[prefix] = s
	}
}
