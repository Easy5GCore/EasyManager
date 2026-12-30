package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/auth"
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
		{"/cluster/switchover", "post", "switchoverCluster", "cluster.control"},
		{"/cluster/core-node", "post", "confirmCoreNode", "cluster.write"},
		{"/cluster/alerts", "get", "listClusterAlerts", "cluster.read"},
		{"/epdg/upgrade", "get", "getEpdgUpgrade", "cluster.read"},
		{"/epdg/upgrade", "post", "upgradeEpdgPair", "cluster.control"},
		{"/ims/mmtel", "get", "getImsMMTel", "cluster.read"},
		{"/ims/mmtel/upgrade", "post", "upgradeImsMMTel", "cluster.control"},
		{"/ims/mmtel/rollback", "post", "rollbackImsMMTel", "cluster.control"},
		{"/cluster/pairs/epdg/bootstrap", "get", "getEpdgBootstrap", "cluster.read"},
		{"/cluster/pairs/epdg/bootstrap", "post", "bootstrapEpdgPair", "cluster.control"},
		{"/epdg/buckets", "get", "getEpdgBuckets", "cluster.read"},
		{"/epdg/buckets/move", "post", "moveEpdgBucket", "cluster.control"},
		{"/epdg/buckets/drain", "post", "drainEpdgNode", "cluster.control"},
		{"/epdg/buckets/undrain", "post", "undrainEpdgNode", "cluster.control"},
		{"/epdg/buckets/handback", "post", "handbackEpdgBuckets", "cluster.control"},
		{"/epdg/buckets/rebalance", "post", "rebalanceEpdgBuckets", "cluster.control"},
		{"/epdg/restart", "post", "restartEpdg", "cluster.control"},
		{"/epdg/mode", "get", "getEpdgMode", "cluster.read"},
		{"/epdg/mode", "post", "switchEpdgMode", "cluster.control"},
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

// cluster.control is a permission of its own: the admin and operator roles
// have it, the viewer and the read-only automation role do not.
func TestClusterControlPermission(t *testing.T) {
	if !auth.ValidPermission(auth.PermClusterControl) {
		t.Fatal("cluster.control is not a permission")
	}
	for _, r := range auth.BuiltinRoles {
		has := false
		for _, p := range r.Permissions {
			has = has || p == auth.PermClusterControl
		}
		if want := r.Name == "admin" || r.Name == "operator"; has != want {
			t.Errorf("role %s: cluster.control %v, want %v", r.Name, has, want)
		}
	}
}

// A refusal of the pair is an answer; a bad or unauthorised token is not.
func TestSwitchoverRefusal(t *testing.T) {
	for status, want := range map[int]bool{409: true, 422: true, 400: true, 401: false, 403: false, 404: false, 500: false, 503: false} {
		if got := refusal(&fleet.CoreError{Status: status}); got != want {
			t.Errorf("%d: %v", status, got)
		}
	}
}

// The ownership operations are in the spec with their permissions: the
// claim, rotate and release change the cluster (cluster.write), Open only
// needs a signed-in user, and the owner code is write-only.
func TestClusterOwnOperations(t *testing.T) {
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
		{"/cluster/own", "post", "ownProduct", "cluster.write"},
		{"/cluster/own/dns/transfer", "post", "transferDNS", "cluster.write"},
		{"/cluster/preseeds", "post", "makePreseed", "cluster.write"},
		{"/cluster/preseeds", "get", "listPreseeds", "cluster.read"},
		{"/cluster/preseeds/{product}", "delete", "dropPreseed", "cluster.write"},
		{"/cluster/own/{product}/rotate", "post", "rotateOwnerToken", "cluster.write"},
		{"/cluster/own/{product}", "delete", "releaseProduct", "cluster.write"},
		{"/cluster/open", "post", "openProduct", ""},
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
	if !spec.Components.Schemas["OwnRequest"].Properties["code"].WriteOnly {
		t.Error("OwnRequest.code is not writeOnly")
	}
}

func TestOwnErrors(t *testing.T) {
	s := &Server{}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		fleet.ErrOwned:     {http.StatusConflict, "cluster.owned"},
		fleet.ErrNotOwned:  {http.StatusNotFound, "cluster.not_owned"},
		fleet.ErrNoPreseed: {http.StatusNotFound, "cluster.no_preseed"},
		&fleet.OwnerRefused{Claim: true, Status: 403, Code: "owner.bad_proof", Msg: "wrong"}: {http.StatusUnprocessableEntity, "cluster.owner_refused"},
		&fleet.OwnerRefused{Status: 401, Msg: "token refused"}:                               {http.StatusBadGateway, "cluster.owner_refused"},
		&fleet.OwnerRefused{Claim: true, Status: 404, Msg: "no owner endpoints"}:             {http.StatusBadGateway, "cluster.owner_refused"},
	} {
		var pd *ProblemDetails
		if !errors.As(s.ownErr(err), &pd) || pd.Status != want.status || pd.Code != want.code {
			t.Errorf("%v: %+v", err, pd)
		}
	}
}

// The bucket actions' refusals are answers with their own codes.
func TestEpdgBucketErrors(t *testing.T) {
	s := &Server{}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		fleet.ErrNotDualActive:                        {http.StatusConflict, "cluster.epdg_not_dual_active"},
		fleet.ErrModeRunning:                          {http.StatusConflict, "cluster.epdg_mode_running"},
		fleet.ErrUpgradeRunning:                       {http.StatusConflict, "cluster.epdg_upgrade_running"},
		&fleet.EpdgError{Status: 409, Detail: "no"}:   {http.StatusConflict, "cluster.epdg_node_refused"},
		&fleet.EpdgError{Status: 500, Detail: "boom"}: {http.StatusBadGateway, "cluster.epdg"},
		fleet.ErrEpdgNodeNotOwned:                     {http.StatusConflict, "cluster.epdg_not_owned"},
		&fleet.InputError{Msg: "bad"}:                 {http.StatusUnprocessableEntity, "cluster.invalid"},
	} {
		var pd *ProblemDetails
		if !errors.As(s.epdgBucketErr(err), &pd) || pd.Status != want.status || pd.Code != want.code {
			t.Errorf("%v: %+v", err, pd)
		}
	}
}

// Force needs the typed word before anything is sent; a bucket action without the cluster service is a 503.
func TestEpdgBucketForceNeedsTheTypedWord(t *testing.T) {
	s := &Server{}
	p := &auth.Principal{}
	for _, word := range []string{"", "force", "yes"} {
		_, err := s.runBucketAction(context.Background(), p, fleet.BucketMove, EpdgBucketBody{Address: "192.0.2.30", To: "b", Force: true, ConfirmText: word})
		var pd *ProblemDetails
		if !errors.As(err, &pd) || pd.Code != "cluster.epdg_force_confirm" {
			t.Errorf("%q: %v", word, err)
		}
	}
	if _, err := s.runBucketAction(context.Background(), p, fleet.BucketMove, EpdgBucketBody{Address: "192.0.2.30", To: "b", Force: true, ConfirmText: ForceWord}); err == nil || !strings.Contains(err.Error(), "cluster service is not running") {
		t.Errorf("FORCE passes the check and reaches the missing service: %v", err)
	}
}
