package selfupgrade

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/hostjob/hostjobtest"
)

const jobDir = "/var/lib/easymanager/hostjobs"

// rig is a host with EasyManager "1.0.0" installed, a staged "1.1.0", and the fake path unit (hostjobtest).
type rig struct {
	t        *testing.T
	env      *Env
	svc      *Service
	ex       *hostjob.Executor
	fs       *hostjobtest.MemFS
	clock    *hostjobtest.Clock
	sd       *hostjobtest.Systemd
	running  string // the version the API reports
	down     int    // Health fails this many times (the API is restarting)
	installs []string
	restarts int
	fail     string // "install": install.sh fails; "health": the new API never answers
	dbDump   bool
	restored bool
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	r := &rig{t: t, running: "1.0.0", fs: hostjobtest.NewMemFS()}
	r.clock = hostjobtest.NewClock(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	r.sd = hostjobtest.NewSystemd(r.clock)
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"easymanager-api", "easymanagerctl"} {
		if err := os.WriteFile(filepath.Join(bin, b), []byte("old "+b), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rel := filepath.Join(root, "releases")
	staged := filepath.Join(rel, "manager", "1.1.0")
	if err := os.MkdirAll(staged, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staged, "install.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.env = &Env{BinDir: bin, StateDir: filepath.Join(root, "upgrade"), Releases: rel, Database: "easymanager",
		HealthTimeout: 20 * time.Second, Poll: time.Second, Sleep: func(d time.Duration) { r.clock.Advance(d) }}
	r.env.Exec = func(_ context.Context, dir string, stdin io.Reader, name string, args ...string) ([]byte, error) {
		switch name {
		case "./install.sh":
			r.installs = append(r.installs, dir+" "+strings.Join(args, " "))
			if r.fail == "install" {
				return []byte("step: copying\nerror: disk full\n"), errors.New("exit status 1")
			}
			for _, b := range r.env.bins() {
				_ = os.WriteFile(filepath.Join(bin, b), []byte("new "+b), 0o755)
			}
			if r.fail == "health" {
				r.running, r.down = "1.1.0", 1000
			} else {
				r.running, r.down = "1.1.0", 2
			}
			return []byte("installed\n"), nil
		case "mariadb-dump":
			r.dbDump = true
			return []byte("-- dump\n"), nil
		case "mariadb":
			b, _ := io.ReadAll(stdin)
			r.restored = strings.Contains(string(b), "dump")
			return nil, nil
		}
		return nil, errors.New("unexpected " + name)
	}
	r.env.Health = func(context.Context) error {
		if r.down > 0 {
			r.down--
			return errors.New("connection refused")
		}
		return nil
	}
	r.env.Version = func(context.Context) (string, error) { return r.running, nil }
	r.env.Restart = func(context.Context) error {
		r.restarts++
		// the old binaries are back: the API runs the version of the file
		b, _ := os.ReadFile(filepath.Join(bin, "easymanager-api"))
		if strings.HasPrefix(string(b), "old") {
			r.running, r.down = "1.0.0", 1
		}
		return nil
	}
	r.svc = &Service{Env: r.env, Version: "1.0.0", Submitter: &hostjob.Submitter{Store: &hostjob.Store{FS: r.fs, Dir: jobDir}, Registry: r.env.Registry(), Clock: r.clock}}
	r.ex = &hostjob.Executor{Product: ProductName, Store: &hostjob.Store{FS: r.fs, Dir: jobDir}, Registry: r.env.Registry(), Systemd: r.sd, Clock: r.clock,
		Command: []string{"/usr/bin/easymanagerctl", "hostjob"}}
	return r
}

// process is the path unit: sweep, then run the detached unit's job.
func (r *rig) process(id string) *hostjob.Job {
	r.t.Helper()
	if err := r.ex.Sweep(context.Background()); err != nil {
		r.t.Fatal(err)
	}
	if err := r.ex.Run(context.Background(), id); err != nil {
		r.t.Fatal(err)
	}
	j, err := r.svc.Submitter.Get(id)
	if err != nil {
		r.t.Fatal(err)
	}
	return j
}

func (r *rig) read(bin string) string {
	b, _ := os.ReadFile(filepath.Join(r.env.BinDir, bin))
	return string(b)
}

var actor = hostjob.Actor{Type: "user", ID: "admin", Via: "api"}

func TestInstallSucceedsAcrossTheAPIRestart(t *testing.T) {
	r := newRig(t)
	j, err := r.svc.Start("1.1.0", true, actor, "")
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := r.svc.Last(); u == nil || u.State != "queued" {
		t.Fatalf("last: %+v", u)
	}
	j = r.process(j.Request.ID)
	if j.State.Status != hostjob.Succeeded {
		t.Fatalf("state %s: %s", j.State.Status, j.State.Error)
	}
	if len(r.installs) != 1 || !strings.HasSuffix(strings.Fields(r.installs[0])[0], "releases/manager/1.1.0") || !strings.Contains(r.installs[0], "--yes --upgrade --offline --job "+j.Request.ID) {
		t.Fatalf("install.sh ran as %v", r.installs)
	}
	if r.read("easymanager-api") != "new easymanager-api" || !r.dbDump {
		t.Fatalf("api=%q dump=%v", r.read("easymanager-api"), r.dbDump)
	}
	if r.env.PreviousVersion() != "1.0.0" {
		t.Fatalf("previous %q", r.env.PreviousVersion())
	}
	u, _ := r.svc.Last()
	if u.State != "succeeded" || u.Result == nil || u.Result.From != "1.0.0" || u.Result.To != "1.1.0" {
		t.Fatalf("last after: %+v", u)
	}
}

func TestInstallFailureRollsBackByItself(t *testing.T) {
	for _, mode := range []string{"install", "health"} {
		t.Run(mode, func(t *testing.T) {
			r := newRig(t)
			r.fail = mode
			j, _ := r.svc.Start("1.1.0", false, actor, "")
			j = r.process(j.Request.ID)
			if j.State.Status != hostjob.Failed || !strings.Contains(j.State.Error, "the node is back on 1.0.0") {
				t.Fatalf("state %s: %s", j.State.Status, j.State.Error)
			}
			if r.read("easymanager-api") != "old easymanager-api" || r.restarts != 1 || r.running != "1.0.0" {
				t.Fatalf("not restored: api=%q restarts=%d running=%s", r.read("easymanager-api"), r.restarts, r.running)
			}
		})
	}
}

func TestStaleRequestsAreRefused(t *testing.T) {
	r := newRig(t)
	if _, err := r.svc.Start("9.9.9", false, actor, ""); !errors.Is(err, ErrNoRelease) {
		t.Fatalf("a release that is not in the store: %v", err)
	}
	// a request for a directory outside the release store never validates
	_, _, err := r.svc.Submitter.Submit(hostjob.Submission{Kind: KindInstall, Actor: actor, Args: InstallArgs{Version: "1.1.0", Dir: "/tmp/evil"}})
	if err == nil {
		t.Fatal("a request for another directory was queued")
	}
	// the running version moved on since the request was made
	r.svc.Version = "0.9.0"
	j, err := r.svc.Start("1.1.0", false, actor, "")
	if err != nil {
		t.Fatal(err)
	}
	j = r.process(j.Request.ID)
	if j.State.Status != hostjob.Failed || !strings.Contains(j.State.Error, "expected") || len(r.installs) != 0 {
		t.Fatalf("state %s: %s installs=%v", j.State.Status, j.State.Error, r.installs)
	}
}

func TestSecondUpgradeWhileOneRuns(t *testing.T) {
	r := newRig(t)
	if _, err := r.svc.Start("1.1.0", false, actor, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Start("1.1.0", false, actor, ""); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v", err)
	}
}

func TestRollbackPutsThePreviousBack(t *testing.T) {
	r := newRig(t)
	if _, err := r.svc.StartRollback(false, actor, ""); !errors.Is(err, ErrNoPrevious) {
		t.Fatalf("nothing to roll back: %v", err)
	}
	j, _ := r.svc.Start("1.1.0", true, actor, "")
	r.process(j.Request.ID)
	r.svc.Version = "1.1.0"
	rb, err := r.svc.StartRollback(true, actor, "")
	if err != nil {
		t.Fatal(err)
	}
	rj := r.process(rb.Request.ID)
	if rj.State.Status != hostjob.Succeeded {
		t.Fatalf("rollback %s: %s", rj.State.Status, rj.State.Error)
	}
	if r.read("easymanager-api") != "old easymanager-api" || r.running != "1.0.0" || !r.restored {
		t.Fatalf("api=%q running=%s restored=%v", r.read("easymanager-api"), r.running, r.restored)
	}
}

// The detached unit is gone (a reboot in the middle): Settle reads the version the API runs.
func TestSettleAfterTheUnitIsGone(t *testing.T) {
	r := newRig(t)
	j, _ := r.svc.Start("1.1.0", false, actor, "")
	if err := r.ex.Sweep(context.Background()); err != nil { // dispatched: running, unit started
		t.Fatal(err)
	}
	r.sd.Reboot()
	r.running = "1.1.0"
	if _, err := r.ex.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := r.svc.Submitter.Get(j.Request.ID)
	if got.State.Status != hostjob.Succeeded {
		t.Fatalf("state %s: %s", got.State.Status, got.State.Error)
	}
	// and when the version did not move, it failed
	r2 := newRig(t)
	j2, _ := r2.svc.Start("1.1.0", false, actor, "")
	_ = r2.ex.Sweep(context.Background())
	r2.sd.Reboot()
	_, _ = r2.ex.Reconcile(context.Background())
	got2, _ := r2.svc.Submitter.Get(j2.Request.ID)
	if got2.State.Status != hostjob.Failed {
		t.Fatalf("state %s", got2.State.Status)
	}
}
