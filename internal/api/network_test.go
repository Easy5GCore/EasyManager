package api

import (
	"encoding/json"
	"testing"
)

// The network operations are in the spec with their permissions.
func TestNetworkOperations(t *testing.T) {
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
	for _, want := range []struct{ path, method, id, perm string }{
		{"/system/network", "get", "getNetwork", "system.read"},
		{"/system/network", "put", "putNetwork", "system.write"},
		{"/system/network/apply", "post", "applyNetwork", "system.write"},
		{"/system/network/confirm", "post", "confirmNetwork", "system.write"},
		{"/system/network/revert", "post", "revertNetwork", "system.write"},
	} {
		op, ok := spec.Paths[want.path][want.method]
		if !ok || op.OperationID != want.id || op.Permission != want.perm {
			t.Errorf("%s %s = %+v, want %s (%s)", want.method, want.path, op, want.id, want.perm)
		}
	}
}
