package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/centrallog"
)

// The central log's operations are in the spec with their permissions, the TLS material is write-only, the topics
// need system.read, and without the service they answer 503.
func TestCentralLogOperations(t *testing.T) {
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
		{"/logs/central", "get", "queryCentralLogs", "system.read"},
		{"/logs/central/export", "get", "exportCentralLogs", "system.read"},
		{"/logs/central/facets", "get", "getCentralLogFacets", "system.read"},
		{"/logs/central/sources", "get", "listCentralLogSources", "system.read"},
		{"/logs/central/sources/{id}/repair", "post", "repairCentralLogSource", "system.write"},
		{"/logs/central/settings", "get", "getCentralLogSettings", "system.read"},
		{"/logs/central/settings", "put", "putCentralLogSettings", "system.write"},
		{"/logs/shipping", "get", "listLogShipping", "system.read"},
		{"/logs/shipping", "post", "createLogShipping", "system.write"},
		{"/logs/shipping/{id}", "get", "getLogShipping", "system.read"},
		{"/logs/shipping/{id}", "put", "updateLogShipping", "system.write"},
		{"/logs/shipping/{id}", "delete", "deleteLogShipping", "system.write"},
		{"/logs/shipping/{id}/test", "post", "testLogShipping", "system.write"},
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
	for _, f := range []string{"ca_pem", "client_cert_pem", "client_key_pem"} {
		if !spec.Components.Schemas["LogShippingInput"].Properties[f].WriteOnly {
			t.Errorf("LogShippingInput.%s is not writeOnly", f)
		}
		if _, ok := spec.Components.Schemas["LogShippingDestination"].Properties[f]; ok {
			t.Errorf("LogShippingDestination serves %s", f)
		}
	}
	reader := &auth.Principal{Permissions: map[auth.Permission]bool{auth.PermSystemRead: true}}
	other := &auth.Principal{Permissions: map[auth.Permission]bool{auth.PermClusterRead: true}}
	for _, topic := range []string{"logs.central:?product=ims&q=REGISTER", "logs.sources", "logs.shipping"} {
		if !topicAllowed(reader, topic) || topicAllowed(other, topic) {
			t.Errorf("topic %s: allowed for system.read only", topic)
		}
	}
	h := NewServer(Deps{Config: appconfig.Defaults(), Log: slog.New(slog.DiscardHandler)}).Handler()
	if rec := as(h, nil, "GET", "/api/v1/logs/central", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous %d", rec.Code)
	}
	if rec := as(h, []auth.Permission{auth.PermSystemRead}, "GET", "/api/v1/logs/central", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no service: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, []auth.Permission{auth.PermSystemRead}, "POST", "/api/v1/logs/shipping", map[string]any{"name": "x", "host": "h"}); rec.Code != http.StatusForbidden {
		t.Fatalf("a reader added a destination: %d", rec.Code)
	}
}

func TestCentralLogHandlers(t *testing.T) {
	svc, err := centrallog.New(centrallog.Options{Dir: t.TempDir(), NoJournal: true, SyslogListen: "-"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; svc.Close() })
	h := NewServer(Deps{Config: appconfig.Defaults(), Log: slog.New(slog.DiscardHandler), CentralLogs: svc}).Handler()
	read := []auth.Permission{auth.PermSystemRead}
	write := []auth.Permission{auth.PermSystemRead, auth.PermSystemWrite}

	rec := as(h, read, "GET", "/api/v1/logs/central?product=core,ims&prio=3&since=1h&q=REGISTER", nil)
	var page centrallog.Page
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil || page.Entries == nil {
		t.Fatalf("query: %d %s", rec.Code, rec.Body)
	}
	for _, q := range []string{"product=pbx", "node=c", "re=1&q=(", "since=yesterday", "before=x", "before=5&after=6"} {
		if rec := as(h, read, "GET", "/api/v1/logs/central?"+q, nil); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", q, rec.Code, rec.Body)
		}
	}
	rec = as(h, read, "GET", "/api/v1/logs/central/export?format=jsonl", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/x-ndjson" || !strings.Contains(rec.Header().Get("Content-Disposition"), ".jsonl") {
		t.Fatalf("export: %d %v", rec.Code, rec.Header())
	}
	rec = as(h, read, "GET", "/api/v1/logs/central/sources", nil)
	var sources []centrallog.Source
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &sources) != nil || len(sources) != 1 || sources[0].Product != "easymanager" {
		t.Fatalf("sources: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, read, "GET", "/api/v1/logs/central/facets", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"units":[]`) {
		t.Fatalf("facets: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, write, "PUT", "/api/v1/logs/central/settings", map[string]any{"max_size_mb": 1, "max_age_days": 7}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("settings below the minimum: %d %s", rec.Code, rec.Body)
	}

	// a destination: the omitted options get their defaults, an explicit false or 0 is kept
	rec = as(h, write, "POST", "/api/v1/logs/shipping", map[string]any{"name": "siem", "host": "siem.example.net", "transport": "tls", "tls_verify": false, "max_priority": 0})
	var d centrallog.ShipDestination
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &d) != nil {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if d.TLSVerify || d.MaxPriority != 0 || d.Facility != -1 || d.Port != 514 || d.Format != "rfc5424" || d.Enabled || d.Status.State != "disabled" {
		t.Fatalf("created: %+v", d)
	}
	rec = as(h, write, "PUT", "/api/v1/logs/shipping/"+d.ID, map[string]any{"name": "siem", "host": "siem.example.net", "enabled": false})
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &d) != nil || !d.TLSVerify || d.MaxPriority != 7 || d.Transport != "tcp" {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, write, "POST", "/api/v1/logs/shipping", map[string]any{"name": "siem", "host": "other.example.net"}); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, write, "POST", "/api/v1/logs/shipping", map[string]any{"name": "loop", "host": "127.0.0.1", "port": 5514}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("shipping into itself: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, read, "GET", "/api/v1/logs/shipping", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"siem"`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, write, "DELETE", "/api/v1/logs/shipping/"+d.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, read, "GET", "/api/v1/logs/shipping/"+d.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("after delete: %d", rec.Code)
	}
	if rec := as(h, write, "POST", "/api/v1/logs/central/sources/core-a/repair", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("repair of an unknown source: %d %s", rec.Code, rec.Body)
	}
}
