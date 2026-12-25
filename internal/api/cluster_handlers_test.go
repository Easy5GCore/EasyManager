package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// The cluster operations are in the spec with their permissions, and the
// core's token is write-only.
func TestClusterOperations(t *testing.T) {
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
		{"/cluster", "get", "getCluster", "cluster.read"},
		{"/cluster/adopt", "post", "adoptCluster", "cluster.write"},
		{"/cluster", "delete", "forgetCluster", "cluster.write"},
	} {
		op, ok := spec.Paths[want.path][want.method]
		if !ok || op.OperationID != want.id {
			t.Errorf("%s %s missing: %+v", want.method, want.path, spec.Paths[want.path])
			continue
		}
		if op.Permission != want.perm {
			t.Errorf("%s: permission %q, want %q", want.id, op.Permission, want.perm)
		}
	}
	if !spec.Components.Schemas["AdoptRequest"].Properties["token"].WriteOnly {
		t.Error("AdoptRequest.token is not writeOnly")
	}
	for _, n := range []string{"FleetView", "ClusterModel", "FleetCertificate"} {
		if _, ok := spec.Components.Schemas[n]; !ok {
			t.Errorf("schema %s missing", n)
		}
	}
}

func TestClusterErrors(t *testing.T) {
	s := &Server{}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		&fleet.InputError{Msg: "bad"}:              {http.StatusUnprocessableEntity, "cluster.invalid"},
		fleet.ErrAdopted:                           {http.StatusConflict, "cluster.adopted"},
		fleet.ErrNotAdopted:                        {http.StatusNotFound, "cluster.not_adopted"},
		fleet.ErrPinChanged:                        {http.StatusConflict, "cluster.fingerprint_changed"},
		&fleet.ReachError{Err: errors.New("down")}: {http.StatusBadGateway, "cluster.core_unreachable"},
	} {
		var pd *ProblemDetails
		if !errors.As(s.clusterErr(err), &pd) || pd.Status != want.status || pd.Code != want.code {
			t.Errorf("%v: %+v", err, pd)
		}
	}
}
