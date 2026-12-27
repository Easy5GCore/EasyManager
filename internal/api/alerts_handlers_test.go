package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// The alert operations are in the spec with their permissions; a channel's secret is write-only; without the engine they answer 503.
func TestAlertOperations(t *testing.T) {
	b, err := OpenAPISpec()
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Permission  string `json:"x-permission"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					WriteOnly bool `json:"writeOnly"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct{ path, method, id, perm string }{
		{"/alerts/active", "get", "getActiveAlerts", "cluster.read"},
		{"/alerts/history", "get", "listAlertHistory", "cluster.read"},
		{"/alerts/channels", "get", "listAlertChannels", "cluster.read"},
		{"/alerts/channels", "post", "createAlertChannel", "cluster.write"},
		{"/alerts/channels/{id}", "put", "updateAlertChannel", "cluster.write"},
		{"/alerts/channels/{id}", "delete", "deleteAlertChannel", "cluster.write"},
		{"/alerts/channels/{id}/test", "post", "testAlertChannel", "cluster.write"},
		{"/alerts/rules", "get", "getAlertRules", "cluster.read"},
		{"/alerts/rules", "put", "putAlertRules", "cluster.write"},
		{"/alerts/ack", "post", "ackAlert", "cluster.write"},
		{"/alerts/silences", "get", "listAlertSilences", "cluster.read"},
		{"/alerts/silences", "post", "createAlertSilence", "cluster.write"},
		{"/alerts/silences/{id}", "delete", "deleteAlertSilence", "cluster.write"},
	} {
		op, ok := spec.Paths[want.path][want.method]
		if !ok || op.OperationID != want.id {
			t.Errorf("%s %s missing", want.method, want.path)
			continue
		}
		if op.Permission != want.perm {
			t.Errorf("%s: permission %q, want %q", want.id, op.Permission, want.perm)
		}
	}
	if !spec.Components.Schemas["AlertChannelInput"].Properties["secret"].WriteOnly {
		t.Error("AlertChannelInput.secret is not writeOnly")
	}
	if _, ok := spec.Components.Schemas["AlertChannel"].Properties["secret"]; ok {
		t.Error("AlertChannel serves a secret")
	}
	h := NewServer(Deps{Config: appconfig.Defaults(), Log: slog.New(slog.DiscardHandler)}).Handler()
	if rec := as(h, nil, "GET", "/api/v1/alerts/active", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous %d", rec.Code)
	}
	if rec := as(h, []auth.Permission{auth.PermClusterRead}, "GET", "/api/v1/alerts/active", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no engine: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, []auth.Permission{auth.PermClusterRead}, "POST", "/api/v1/alerts/silences", map[string]any{"minutes": 5}); rec.Code != http.StatusForbidden {
		t.Fatalf("a reader silenced: %d", rec.Code)
	}
}

// Every product serves its own alerts to the owner token on a standby too: the engine reads them there.
func TestNodeAlertsAreInTheStandbyScope(t *testing.T) {
	if !fleet.StandbyPathAllowed(http.MethodGet, fleet.NodeAlertsPath) {
		t.Fatal("GET /alerts/active is not in the standby scope")
	}
	if fleet.StandbyPathAllowed(http.MethodPost, fleet.NodeAlertsPath) {
		t.Fatal("only reads are")
	}
}
