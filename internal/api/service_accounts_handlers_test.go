package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/auth"
)

func TestRotationKeepsTheTokenShape(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	exp := now.Add(48 * time.Hour)
	old := auth.APIToken{ID: 7, Name: "crm", Prefix: "1a2b3c4d", Permissions: []string{"cluster.read"},
		AllowedSources: []string{"198.51.100.10/32"}, ExpiresAt: &exp}

	o, until, err := rotation(old, now, 0)
	if err != nil || until != nil {
		t.Fatalf("no grace: %v %v", until, err)
	}
	if len(o.Perms) != 1 || o.Perms[0] != auth.PermClusterRead || o.Expires == nil || !o.Expires.Equal(exp) ||
		len(o.AllowedSources) != 1 || o.AllowedSources[0] != "198.51.100.10/32" {
		t.Errorf("options: %+v", o)
	}

	// Grace: the old token works 10 more minutes.
	_, until, err = rotation(old, now, 10)
	if err != nil || until == nil || !until.Equal(now.Add(10*time.Minute)) {
		t.Errorf("grace: %v %v", until, err)
	}
	// ...but never past its own expiry.
	soon := now.Add(time.Minute)
	old.ExpiresAt = &soon
	if _, until, _ = rotation(old, now, 10); until == nil || !until.Equal(soon) {
		t.Errorf("grace past expiry: %v", until)
	}

	// Anywhere stays anywhere (an empty list is not a binding); all
	// permissions stay all.
	any := auth.APIToken{ID: 8, Name: "mon", AllowedSources: []string{}}
	o, _, _ = rotation(any, now, 0)
	if o.AllowedSources != nil || o.Perms != nil || o.Expires != nil {
		t.Errorf("unbound token: %+v", o)
	}
}

func TestRotationRefusesInactiveTokens(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	past := now.Add(-time.Minute)
	for name, tok := range map[string]auth.APIToken{
		"revoked": {ID: 1, Revoked: true},
		"expired": {ID: 2, ExpiresAt: &past},
	} {
		_, _, err := rotation(tok, now, 0)
		var pd *ProblemDetails
		if !errors.As(err, &pd) || pd.Status != http.StatusConflict || pd.Code != "service_account.token_inactive" {
			t.Errorf("%s: %v", name, err)
		}
	}
	var pd *ProblemDetails
	if _, _, err := rotation(auth.APIToken{ID: 3}, now, 61); !errors.As(err, &pd) || pd.Status != http.StatusUnprocessableEntity {
		t.Errorf("grace 61: %v", err)
	}
}

// The rotate and update operations are in the spec with users.manage.
func TestServiceAccountOperations(t *testing.T) {
	b, err := OpenAPISpec()
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Permission  string `json:"x-permission"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][2]string{
		"/service-accounts/{id}/tokens/{token_id}/rotate": {"post", "rotateServiceAccountToken"},
		"/service-accounts/{id}":                          {"patch", "updateServiceAccount"},
	} {
		op, ok := spec.Paths[path][want[0]]
		if !ok || op.OperationID != want[1] {
			t.Errorf("%s %s missing: %+v", want[0], path, spec.Paths[path])
			continue
		}
		if op.Permission != string(auth.PermUsersManage) {
			t.Errorf("%s: permission %q", want[1], op.Permission)
		}
	}
}
