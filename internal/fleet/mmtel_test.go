package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

const (
	mmOld = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	mmNew = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

type fakeMMTelNode struct {
	role, running, previous string
	service                 string
	jobFail                 bool
	jobPolls                int
	jobBusy                 bool
	jobsForbidden           bool // a standby that does not serve the job list
	noPrevious              bool
	pending                 bool
}

type fakeMMTelIms struct {
	mu      sync.Mutex
	clk     *fakeClock
	nodes   map[string]*fakeMMTelNode
	letters []string
	calls   []string
	tags    []MMTelTag
}

func newFakeMMTelIms() *fakeMMTelIms {
	return &fakeMMTelIms{clk: &fakeClock{t: time.Unix(1000, 0)}, letters: []string{"a", "b"},
		nodes: map[string]*fakeMMTelNode{
			"a": {role: "active", running: mmOld, previous: "cccccccccccccccccccccccccccccccccccccccc", service: "active"},
			"b": {role: "standby", running: mmOld, previous: "cccccccccccccccccccccccccccccccccccccccc", service: "inactive"},
		},
		tags: []MMTelTag{{Tag: "v0.1.1", Commit: mmNew, Schema: 1, Compatible: true}, {Tag: "v0.2.0", Commit: mmNew, Schema: 2}, {Tag: "v0.1.0", Commit: mmOld, Schema: 1, Compatible: true}}}
}

func (f *fakeMMTelIms) ImsLetters(context.Context) []string { return f.letters }
func (f *fakeMMTelIms) ImsRole(_ context.Context, l string) (string, error) {
	if len(f.letters) == 1 {
		return "single", nil
	}
	return f.nodes[l].role, nil
}

func (f *fakeMMTelIms) ImsNodeCall(_ context.Context, l, method, path string, in, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.nodes[l]
	put := func(v any) error {
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, out)
	}
	switch method + " " + path {
	case "GET /api/v1/system/mmtel":
		var job any
		if n.jobsForbidden && n.pending {
			n.jobPolls++
			if n.jobPolls > 1 {
				n.pending, n.running = false, mmNew
			}
		}
		if n.jobBusy {
			job = map[string]any{"id": 7, "kind": "mmtel.upgrade", "state": "running"}
		} else if n.pending {
			job = map[string]any{"id": 9, "kind": "mmtel.upgrade", "state": "running"}
		}
		var prev any
		if !n.noPrevious {
			prev = map[string]any{"tag": "v0.1.0", "commit": n.previous, "schema": 1}
		}
		// n.running is the installed build; the daemon runs it only where the service is active (the active node)
		var run any
		if n.service == "active" {
			run = map[string]any{"version": "x", "commit": n.running}
		}
		return put(map[string]any{"installed": map[string]any{"tag": "v0.1.0", "commit": n.running, "schema": 1}, "previous": prev,
			"pinned":  map[string]any{"repo": MMTelRepo, "tag": "v0.1.0", "commit": mmOld, "schema": 1},
			"running": run, "service": n.service, "job": job})
	case "GET /api/v1/system/mmtel/tags":
		return put(map[string]any{"repo": MMTelRepo, "fetched_at": "x", "tags": f.tags})
	case "POST /api/v1/system/mmtel/upgrade", "POST /api/v1/system/mmtel/rollback":
		f.calls = append(f.calls, strings.TrimPrefix(method+" "+path, "POST /api/v1/system/mmtel/")+" "+l)
		n.pending, n.jobPolls = true, 0
		return put(map[string]any{"job_id": 9})
	case "GET /api/v1/jobs/9":
		if n.jobsForbidden {
			return &NodeError{Status: 403}
		}
		n.jobPolls++
		if n.jobPolls == 1 {
			return put(map[string]any{"status": "running"})
		}
		n.pending = false
		if n.jobFail {
			return put(map[string]any{"status": "failed", "error": "go build failed"})
		}
		if strings.Contains(strings.Join(f.calls, ","), "rollback "+l) {
			n.running = n.previous
		} else {
			n.running = mmNew
		}
		return put(map[string]any{"status": "succeeded"})
	}
	return fmt.Errorf("fake: unexpected %s %s", method, path)
}

func (f *fakeMMTelIms) run(t *testing.T, rollback bool, ref, commit string) error {
	t.Helper()
	u := NewMMTelJob(f, rollback, ref, commit)
	u.Clock = f.clk
	for _, st := range u.Steps() {
		if err := st.Do(&jobs.StepContext{Context: context.Background(), Detail: func(string) {}}); err != nil {
			return fmt.Errorf("%s: %w", st.Name, err)
		}
	}
	return nil
}

func TestMMTelUpgradeStandbyFirst(t *testing.T) {
	f := newFakeMMTelIms()
	if err := f.run(t, false, "v0.1.1", mmNew); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, ","); got != "upgrade b,upgrade a" {
		t.Fatalf("order: %s", got)
	}
	if f.nodes["a"].running != mmNew || f.nodes["b"].running != mmNew {
		t.Fatal("not both upgraded")
	}
}

func TestMMTelStandbyOnB(t *testing.T) {
	f := newFakeMMTelIms()
	f.nodes["a"].role, f.nodes["b"].role = "standby", "active"
	if err := f.run(t, false, "v0.1.1", mmNew); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, ","); got != "upgrade a,upgrade b" {
		t.Fatalf("order: %s", got)
	}
}

func TestMMTelFailedStandbyLeavesActive(t *testing.T) {
	f := newFakeMMTelIms()
	f.nodes["b"].jobFail = true
	err := f.run(t, false, "v0.1.1", mmNew)
	if err == nil || !strings.Contains(err.Error(), "go build failed") || !strings.Contains(err.Error(), "was not touched") {
		t.Fatalf("err: %v", err)
	}
	if got := strings.Join(f.calls, ","); got != "upgrade b" {
		t.Fatalf("calls: %s", got)
	}
	if f.nodes["a"].running != mmOld {
		t.Fatal("active node changed")
	}
}

func TestMMTelRefusedBeforeAnythingChanges(t *testing.T) {
	for name, tc := range map[string]struct{ ref, commit, want string }{
		"other commit": {"v0.1.1", strings.Repeat("d", 40), "resolves to"},
		"incompatible": {"v0.2.0", mmNew, "another schema"},
		"unknown tag":  {"v9.9.9", mmNew, "not in the repository"},
		"short commit": {"v0.1.1", "abc", "40-character"},
	} {
		f := newFakeMMTelIms()
		err := f.run(t, false, tc.ref, tc.commit)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", name, err)
		}
		if len(f.calls) != 0 {
			t.Fatalf("%s: changed %v", name, f.calls)
		}
	}
}

func TestMMTelBusyNodeRefused(t *testing.T) {
	f := newFakeMMTelIms()
	f.nodes["a"].jobBusy = true
	if err := f.run(t, false, "v0.1.1", mmNew); err == nil || !strings.Contains(err.Error(), "job running") || len(f.calls) != 0 {
		t.Fatalf("%v %v", err, f.calls)
	}
}

func TestMMTelRollbackOrderAndCommit(t *testing.T) {
	f := newFakeMMTelIms()
	f.nodes["a"].running, f.nodes["b"].running = mmNew, mmNew
	if err := f.run(t, true, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, ","); got != "rollback b,rollback a" {
		t.Fatalf("order: %s", got)
	}
	if f.nodes["a"].running != f.nodes["a"].previous {
		t.Fatal("not rolled back")
	}
}

func TestMMTelRollbackNeedsPrevious(t *testing.T) {
	f := newFakeMMTelIms()
	f.nodes["b"].noPrevious = true
	if err := f.run(t, true, "", ""); err == nil || !strings.Contains(err.Error(), "no previous") || len(f.calls) != 0 {
		t.Fatalf("%v %v", err, f.calls)
	}
}

func TestMMTelSingleNode(t *testing.T) {
	f := newFakeMMTelIms()
	f.letters = []string{"a"}
	if err := f.run(t, false, "v0.1.1", mmNew); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, ","); got != "upgrade a" {
		t.Fatalf("calls: %s", got)
	}
}

func TestMMTelStandbyWithoutJobList(t *testing.T) {
	f := newFakeMMTelIms()
	f.nodes["b"].jobsForbidden = true
	// the component reports its job: running first, then gone (the commit check decides)
	if err := f.run(t, false, "v0.1.1", mmNew); err != nil {
		t.Fatal(err)
	}
}

func TestMMTelWrongCommitAfterJobFails(t *testing.T) {
	f := newFakeMMTelIms()
	f.nodes["b"].service = "failed"
	u := NewMMTelJob(f, false, "v0.1.1", mmNew)
	u.Clock = f.clk
	u.order, u.want = []string{"b"}, map[string]string{"b": mmNew}
	f.nodes["b"].running = mmNew
	if err := u.verify(context.Background(), "b"); err == nil || !strings.Contains(err.Error(), "service is failed") {
		t.Fatalf("%v", err)
	}
}

var _ = http.StatusOK

// easyims-mmtel runs on the active node only: a stopped standby passes on its
// installed build; where the service runs, the running daemon must be the target.
func TestMMTelStandbyIsCheckedOnItsInstalledBuild(t *testing.T) {
	f := newFakeMMTelIms()
	u := NewMMTelJob(f, false, "v0.1.1", mmNew)
	u.CheckTimeout = 0
	u.Clock = f.clk
	u.want = map[string]string{"a": mmNew, "b": mmNew}
	f.nodes["a"].running, f.nodes["b"].running = mmNew, mmNew
	if running, err := u.checkNode(context.Background(), "b"); err != nil || running {
		t.Fatalf("stopped standby: running %v, %v", running, err)
	}
	if running, err := u.checkNode(context.Background(), "a"); err != nil || !running {
		t.Fatalf("active: running %v, %v", running, err)
	}
	// a standby with the old build installed fails, stopped or not
	f.nodes["b"].running = mmOld
	if _, err := u.checkNode(context.Background(), "b"); err == nil || !strings.Contains(err.Error(), "is installed, not") {
		t.Fatalf("old build on the standby: %v", err)
	}
}
