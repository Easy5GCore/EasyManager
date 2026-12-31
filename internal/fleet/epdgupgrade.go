package fleet

// The ePDG pair upgrade as one EasyManager job. The order is the kit's own (EasyCore-ePDG deploy/README.md, Upgrade):
//
//  1. the ACTIVE node is upgraded first: install.sh builds the new image and writes the files, nothing restarts;
//  2. the standby receives the files and the image by sync (it shows Image Missing and cannot take over until then);
//  3. Make Active moves service to the standby, which starts on the new image;
//  4. the old active node (now the standby) is upgraded last, and the pair is checked again.
//
// The kit needs no maintenance mode for this order, so none is set. Every step is checked; the first failure stops
// the job and says why. Nothing here stops a container: before the switchover the old active keeps serving, and
// after it the new active is verified before the second node is touched, so both nodes are never down.
//
// A single node (a valid managed setup: one ePDG node, no standby) has nothing to switch to, so it is upgraded in place:
// the node is upgraded, the node API restarts itself and the commit is checked, the health checks run, and the job waits
// for the clients to reconnect. Wi-Fi Calling is down for the duration; the Upgrade page warns and asks for a confirm.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
)

// EpdgKitRepo is the only repository an ePDG node fetches its kit from.
const EpdgKitRepo = "github.com/Easy5GCore/EasyCore-ePDG"

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ErrUpgradeRunning: one pair upgrade runs at a time.
var ErrUpgradeRunning = errors.New("an ePDG pair upgrade is running already: wait for it to finish")

// Clock is the time the orchestration waits with (a fake in tests).
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// DefaultSyncSettle is 40 s: one file sync pass (30 s) plus one health read (5 s), and a margin.
const DefaultSyncSettle = 40 * time.Second

// EpdgUpgrade is one pair upgrade. API is the nodes' management API (the Service; a fake in tests).
type EpdgUpgrade struct {
	API   EpdgCaller
	Clock Clock
	// Ref and Commit: the ref the nodes fetch and the full commit it must resolve to.
	Ref, Commit string

	Poll          time.Duration // how often a wait looks again
	JobTimeout    time.Duration // a node's upgrade job
	RestartSettle time.Duration // the node API restarts itself a few seconds after its upgrade job
	SyncTimeout   time.Duration // the standby receives files and image (the bound of the whole wait)
	// SyncSettle: the standby must be eligible without a break for this long before the switchover. Its eligibility
	// can come from a health reading taken before the file sync wrote the new files, and a pass of the file sync
	// runs every 30 s (filesync.DefaultInterval) plus one 5 s health read: so the window is longer than both.
	SyncSettle       time.Duration
	SwitchTimeout    time.Duration // the standby becomes active
	ReconnectTimeout time.Duration // the clients come back to the new active node
	CheckTimeout     time.Duration // a health check settles

	// Single: one node, upgraded in place (no standby, no switchover).
	Single bool

	// Dual: the pair runs in dual-active mode: each node is drained, upgraded and undrained in turn (epdgupgrade_dual.go).
	Dual           bool
	DrainTimeout   time.Duration // a node's buckets move to the other node
	ReadyTimeout   time.Duration // an upgraded node serves again
	BalanceTimeout time.Duration // the buckets return to their preferred nodes
	ctl, sby       string        // the node that holds the control role, and the other

	// Bundle: an offline release bundle from the release store (the kit as a git bundle, the images as docker save
	// tarballs, the API and controller binaries) instead of a ref the node fetches from GitHub. Commit is then the
	// bundle's own commit and Ref its version. Push uploads it to a node (POST /releases): nil without a bundle.
	Bundle *relstore.Release
	Push   func(ctx context.Context, node string, rel *relstore.Release) error
	// RestartController: after the final checks the controller (easycore-ha) of the node that is the standby is
	// restarted, when the bundle carries a new one (a running controller keeps its old binary until it is restarted).
	RestartController bool

	first, second string // the node upgraded first (the active one), and the other (empty for a single node)
	clients       int    // the connected clients before the switchover
}

// NewEpdgUpgrade has the production timings.
func NewEpdgUpgrade(api EpdgCaller, ref, commit string) *EpdgUpgrade {
	return &EpdgUpgrade{API: api, Clock: realClock{}, Ref: ref, Commit: commit, Single: len(api.EpdgOwnedNodes()) == 1,
		Poll: 3 * time.Second, JobTimeout: 30 * time.Minute, RestartSettle: 10 * time.Second, SyncTimeout: 15 * time.Minute, SyncSettle: DefaultSyncSettle,
		SwitchTimeout: 3 * time.Minute, ReconnectTimeout: 5 * time.Minute, CheckTimeout: 2 * time.Minute,
		DrainTimeout: 10 * time.Minute, ReadyTimeout: 5 * time.Minute, BalanceTimeout: 5 * time.Minute}
}

// Steps are the job's steps, in the kit's order.
func (u *EpdgUpgrade) Steps() []jobs.Step {
	st := func(name string, f func(context.Context, func(string)) error) jobs.Step {
		return jobs.Step{Name: name, Do: func(sc *jobs.StepContext) error { return f(sc, sc.Detail) }}
	}
	if u.Dual {
		return u.dualSteps()
	}
	if u.Single {
		return []jobs.Step{
			st("Check the node and the target commit", u.preflight),
			st("Upgrade the node in place", func(ctx context.Context, d func(string)) error { return u.upgradeNode(ctx, d, u.first) }),
			st("Check the upgraded node", u.verifySingle),
			st("Wait for the clients to reconnect", u.waitClients),
		}
	}
	return []jobs.Step{
		st("Check both nodes and the target commit", u.preflight),
		st("Upgrade the active node first", func(ctx context.Context, d func(string)) error { return u.upgradeNode(ctx, d, u.first) }),
		st("Check the upgraded node", func(ctx context.Context, d func(string)) error { return u.verifyNode(ctx, d, u.first) }),
		st("Wait for the standby to receive the files and the image", u.waitSync),
		st("Check the pair before the switchover", u.checkBefore),
		st("Make Active: the standby takes over", u.switchover),
		st("Check the new active node", u.checkAfter),
		st("Wait for the clients to reconnect", u.waitClients),
		st("Upgrade the other node", func(ctx context.Context, d func(string)) error { return u.upgradeNode(ctx, d, u.second) }),
		st("Final checks on both nodes", u.finalChecks),
		st("Restart the controller on the standby node", u.restartController),
		st("Refresh the controllers that are stale", u.refreshControllers),
	}
}

// ---- node reads

type epdgNodeStatus struct {
	Role string `json:"role"`
	// Mode is the pair mode the kit renders: "dual-active", or "active-standby" (an older kit says nothing).
	Mode string `json:"mode"`
	Kit  struct {
		Commit string `json:"commit"`
		Dirty  bool   `json:"dirty"`
	} `json:"kit"`
	Units []struct {
		Name   string `json:"name"`
		Active string `json:"active"`
	} `json:"units"`
}

type epdgNodeHA struct {
	Paired bool `json:"paired"`
	Status struct {
		Role        string `json:"role"`
		Maintenance bool   `json:"maintenance"`
		Eligible    bool   `json:"eligible"`
		NotEligible string `json:"not_eligible"`
		// Peer is what this node last heard from its peer (EasyCore-HA v0.6.0-aa.2 and later send mode and identity_ok).
		Peer struct {
			Role       string `json:"role"`
			Mode       string `json:"mode"`
			Eligible   bool   `json:"eligible"`
			CaughtUp   bool   `json:"caught_up"`
			Released   bool   `json:"released"`
			IdentityOK bool   `json:"identity_ok"`
		} `json:"peer"`
	} `json:"status"`
	Check struct {
		OK     bool   `json:"ok"`
		Output string `json:"output"`
	} `json:"check"`
	// Controller is the kit's view of its controller process: nil from a kit that predates it. Stale means the
	// process runs a binary that an upgrade replaced on disk.
	Controller *struct {
		Stale            bool   `json:"stale"`
		Running          bool   `json:"running"`
		InstalledVersion string `json:"installed_version"`
	} `json:"controller"`
}

func (u *EpdgUpgrade) get(ctx context.Context, node, path string, out any) error {
	return u.API.EpdgCall(ctx, node, http.MethodGet, path, nil, out)
}

func (u *EpdgUpgrade) status(ctx context.Context, node string) (*epdgNodeStatus, error) {
	var s epdgNodeStatus
	if err := u.get(ctx, node, "/api/v1/status", &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func (u *EpdgUpgrade) ha(ctx context.Context, node string) (*epdgNodeHA, error) {
	var h epdgNodeHA
	if err := u.get(ctx, node, "/api/v1/ha", &h); err != nil {
		return nil, err
	}
	return &h, nil
}

// adminHealth reads the ePDG's admin API through the node: its health and the connected clients. Only the active
// node serves it; a standby answers 503.
func (u *EpdgUpgrade) adminHealth(ctx context.Context, node string) (clients int, err error) {
	var h struct {
		Status string `json:"status"`
	}
	if err := u.get(ctx, node, "/api/v1/epdg/health", &h); err != nil {
		return 0, fmt.Errorf("the admin API health of node %s: %w", up(node), err)
	}
	if h.Status != "" && h.Status != "ok" && h.Status != "healthy" {
		return 0, fmt.Errorf("the admin API of node %s reports %q", up(node), h.Status)
	}
	var st struct {
		ActiveClients int `json:"active_clients"`
	}
	if err := u.get(ctx, node, "/api/v1/epdg/status", &st); err != nil {
		return 0, fmt.Errorf("the admin API status of node %s: %w", up(node), err)
	}
	return st.ActiveClients, nil
}

func up(n string) string { return strings.ToUpper(n) }

// until calls f every Poll until it returns nil or the timeout passes; the last error is the reason.
func (u *EpdgUpgrade) until(ctx context.Context, timeout time.Duration, f func() error) error {
	deadline := u.Clock.Now().Add(timeout)
	for {
		err := f()
		if err == nil {
			return nil
		}
		var stop *stopError
		if errors.As(err, &stop) {
			return err
		}
		if !u.Clock.Now().Before(deadline) {
			return fmt.Errorf("gave up after %s: %w", timeout, err)
		}
		if serr := u.Clock.Sleep(ctx, u.Poll); serr != nil {
			return serr
		}
	}
}

// activeOnlyUnits run only on the node that holds the active role: the HA controller starts and stops them. On a
// standby a "failed" state is what a stop left behind (older units counted docker compose's exit 130, a stopped
// container, as a failure): nothing runs there, so it is no fault, and the kit's upgrade clears it.
var activeOnlyUnits = map[string]bool{"epdg-main.service": true, "epdg-aaa.service": true}

// pairHealthy is the check both before and after a step: the HA controller of the node answers, its check passes,
// no unit failed (a unit that runs only on the active node may show failed on the standby: see activeOnlyUnits).
func (u *EpdgUpgrade) nodeHealthy(ctx context.Context, node string) (*epdgNodeHA, error) {
	st, err := u.status(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("node %s: %w", up(node), err)
	}
	h, err := u.ha(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("node %s: %w", up(node), err)
	}
	standby := h.Paired && h.Status.Role == "standby"
	for _, un := range st.Units {
		// epdg-serve serves the SWu buckets in dual-active only: in active-standby nothing runs it on either node.
		unused := un.Name == "epdg-serve.service" && st.Mode != "dual-active"
		if un.Active == "failed" && !(standby && activeOnlyUnits[un.Name]) && !unused {
			return nil, fmt.Errorf("node %s: unit %s has failed", up(node), un.Name)
		}
	}
	if u.Single && !h.Paired {
		// a single node runs no HA controller pair: the unit states above are its health check
		return h, nil
	}
	if !h.Paired {
		return nil, fmt.Errorf("node %s: the HA controller does not answer", up(node))
	}
	if !h.Check.OK {
		return nil, fmt.Errorf("node %s: the HA check fails: %s", up(node), strings.TrimSpace(h.Check.Output))
	}
	return h, nil
}

// ---- steps

// checkBundle takes the ref and commit from the release bundle and checks it is an ePDG one.
func (u *EpdgUpgrade) checkBundle() error {
	if u.Bundle.Product != relstore.KindEPDG {
		return fmt.Errorf("release %s is for %s, not the ePDG", u.Bundle.ID, u.Bundle.Product)
	}
	u.Ref, u.Commit = u.Bundle.Version, u.Bundle.Manifest.Commit
	if !fullCommit.MatchString(u.Commit) {
		return errors.New("the release bundle names no full 40-character commit in its manifest: it cannot be checked after the install")
	}
	return nil
}

func (u *EpdgUpgrade) preflight(ctx context.Context, detail func(string)) error {
	if u.Bundle != nil {
		if err := u.checkBundle(); err != nil {
			return err
		}
	}
	if u.Ref == "" || !fullCommit.MatchString(u.Commit) {
		return errors.New("the upgrade needs a ref and the full 40-character commit it must resolve to")
	}
	if u.Single {
		return u.preflightSingle(ctx, detail)
	}
	roles := map[string]string{}
	for _, n := range []string{"a", "b"} {
		st, err := u.status(ctx, n)
		if err != nil {
			return fmt.Errorf("node %s cannot be read, so the pair is not upgraded: %w", up(n), err)
		}
		if st.Kit.Dirty {
			return fmt.Errorf("the kit checkout of node %s has local changes: the node refuses to move it", up(n))
		}
		h, err := u.nodeHealthy(ctx, n)
		if err != nil {
			return err
		}
		if h.Status.Maintenance {
			return fmt.Errorf("node %s is in maintenance: end it first", up(n))
		}
		roles[n] = st.Role
		if st.Kit.Commit == u.Commit {
			detail(fmt.Sprintf("Node %s is at the target commit already", up(n)))
		}
	}
	switch {
	case roles["a"] == "active" && roles["b"] == "standby":
		u.first, u.second = "a", "b"
	case roles["b"] == "active" && roles["a"] == "standby":
		u.first, u.second = "b", "a"
	default:
		return fmt.Errorf("the pair must have one active and one standby node (A is %q, B is %q)", roles["a"], roles["b"])
	}
	n, err := u.adminHealth(ctx, u.first)
	if err != nil {
		return err
	}
	u.clients = n
	detail(fmt.Sprintf("Active: Node %s, Standby: Node %s, Target: %s, Connected Clients: %d", up(u.first), up(u.second), u.Commit[:12], n))
	return nil
}

func (u *EpdgUpgrade) preflightSingle(ctx context.Context, detail func(string)) error {
	owned := u.API.EpdgOwnedNodes()
	if len(owned) != 1 {
		return errors.New("a single-node upgrade needs exactly one owned ePDG node")
	}
	n := owned[0]
	st, err := u.status(ctx, n)
	if err != nil {
		return fmt.Errorf("node %s cannot be read, so it is not upgraded: %w", up(n), err)
	}
	if st.Kit.Dirty {
		return fmt.Errorf("the kit checkout of node %s has local changes: the node refuses to move it", up(n))
	}
	h, err := u.nodeHealthy(ctx, n)
	if err != nil {
		return err
	}
	if h.Status.Maintenance {
		return fmt.Errorf("node %s is in maintenance: end it first", up(n))
	}
	u.first, u.second = n, ""
	clients, err := u.adminHealth(ctx, n)
	if err != nil {
		return err
	}
	u.clients = clients
	if st.Kit.Commit == u.Commit {
		detail(fmt.Sprintf("Node %s is at the target commit already", up(n)))
	}
	detail(fmt.Sprintf("Single Node: Wi-Fi Calling is down during the upgrade. Node %s, Target: %s, Connected Clients: %d", up(n), u.Commit[:12], clients))
	return nil
}

// verifySingle checks the upgraded single node: its units run, its admin API answers.
func (u *EpdgUpgrade) verifySingle(ctx context.Context, detail func(string)) error {
	err := u.until(ctx, u.CheckTimeout, func() error {
		if _, err := u.nodeHealthy(ctx, u.first); err != nil {
			return err
		}
		_, err := u.adminHealth(ctx, u.first)
		return err
	})
	if err != nil {
		return fmt.Errorf("%w (node %s runs the new kit but is not healthy: check it on the ePDG Overview)", err, up(u.first))
	}
	detail(fmt.Sprintf("Node %s: kit %s, units run, the admin API answers", up(u.first), u.Commit[:12]))
	return nil
}

// runJob posts the upgrade to the node and follows its job.
func (u *EpdgUpgrade) upgradeNode(ctx context.Context, detail func(string), node string) error {
	if node == "" {
		return errors.New("the first step did not choose the nodes")
	}
	cur, err := u.status(ctx, node)
	if err != nil {
		return fmt.Errorf("node %s: %w", up(node), err)
	}
	if cur.Kit.Commit == u.Commit {
		detail(fmt.Sprintf("Node %s is at %s already", up(node), u.Commit[:12]))
		return nil
	}
	var r struct {
		JobID string `json:"job_id"`
	}
	body := map[string]any{"ref": u.Ref, "expected_commit": u.Commit}
	if u.Bundle != nil {
		if u.Push == nil {
			return errors.New("no way to push the release bundle to the node")
		}
		if err := u.Push(ctx, node, u.Bundle); err != nil {
			return fmt.Errorf("node %s did not take the release bundle: %w", up(node), err)
		}
		detail(fmt.Sprintf("Node %s verified and staged the bundle %s", up(node), u.Bundle.Version))
		body = map[string]any{"release": u.Bundle.Version}
	}
	if err := u.API.EpdgCall(ctx, node, http.MethodPost, "/api/v1/upgrade", body, &r); err != nil {
		return fmt.Errorf("node %s refused the upgrade: %w", up(node), err)
	}
	detail(fmt.Sprintf("Node %s: job %s started", up(node), r.JobID))
	err = u.until(ctx, u.JobTimeout, func() error {
		var j struct {
			State string   `json:"state"`
			Error string   `json:"error"`
			Log   []string `json:"log"`
		}
		if err := u.get(ctx, node, "/api/v1/jobs/"+r.JobID, &j); err != nil {
			var ee *EpdgError
			if errors.As(err, &ee) && ee.Status == http.StatusNotFound {
				// the node API restarted: the job list is in memory; the kit's commit tells whether it finished
				return &stopError{errJobLost}
			}
			return err
		}
		switch j.State {
		case "done":
			return nil
		case "failed":
			if strings.HasPrefix(j.Error, epdgJobInterrupted) {
				// the kit keeps its jobs across a restart and marks the one the restart cut short: the upgrade
				// itself restarts the API, so the kit's commit tells whether it finished
				return &stopError{errJobLost}
			}
			return &stopError{fmt.Errorf("node %s: the upgrade job failed: %s", up(node), strings.TrimSpace(j.Error+" "+lastLines(j.Log, 3)))}
		}
		return errors.New("the upgrade job is " + j.State)
	})
	var stop *stopError
	switch {
	case errors.As(err, &stop) && errors.Is(stop.err, errJobLost):
		// fall through to the commit check below
	case errors.As(err, &stop) && u.Dual:
		// In dual-active the kit drains and undrains the node around its own upgrade; this job drained it before
		// and undrains it after it serves. A kit job that failed after the new kit went in (its undrain refused
		// while the controller restarted the daemon, the lab 2026-12-30) is an upgrade that finished: the commit
		// check below and the next steps decide.
		st, serr := u.status(ctx, node)
		if serr != nil || st.Kit.Commit != u.Commit {
			return stop.err
		}
		detail(fmt.Sprintf("Node %s is at %s; its kit reported: %s (this job undrains the node once it serves)", up(node), u.Commit[:12], stop.err))
	case errors.As(err, &stop):
		return stop.err
	case err != nil:
		return fmt.Errorf("node %s: %w", up(node), err)
	}
	// the node API reinstalls itself a few seconds after the job
	if serr := u.Clock.Sleep(ctx, u.RestartSettle); serr != nil {
		return serr
	}
	return u.until(ctx, u.CheckTimeout, func() error {
		st, err := u.status(ctx, node)
		if err != nil {
			return fmt.Errorf("node %s does not answer yet: %w", up(node), err)
		}
		if st.Kit.Commit != u.Commit {
			return fmt.Errorf("node %s is at %s, not %s", up(node), short(st.Kit.Commit), u.Commit[:12])
		}
		return nil
	})
}

var errJobLost = errors.New("the node's job list was reset by its restart")

// epdgJobInterrupted starts the error the kit's management API gives a job that was running when the API restarted
// (mgmt ErrInterrupted); its result is unknown, not failed.
const epdgJobInterrupted = "the API restarted while this job ran"

// stopError ends a wait at once: retrying cannot help.
type stopError struct{ err error }

func (e *stopError) Error() string { return e.err.Error() }

func short(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	if c == "" {
		return "no commit"
	}
	return c
}

func lastLines(l []string, n int) string {
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, " | ")
}

func (u *EpdgUpgrade) verifyNode(ctx context.Context, detail func(string), node string) error {
	var h *epdgNodeHA
	err := u.until(ctx, u.CheckTimeout, func() error {
		var err error
		h, err = u.nodeHealthy(ctx, node)
		return err
	})
	if err != nil {
		return err
	}
	if h.Status.Role != "active" {
		return fmt.Errorf("node %s lost the active role during its upgrade (now %q)", up(node), h.Status.Role)
	}
	detail(fmt.Sprintf("Node %s: kit %s, HA check passes, role active", up(node), u.Commit[:12]))
	return nil
}

func (u *EpdgUpgrade) waitSync(ctx context.Context, detail func(string)) error {
	var since time.Time // when the standby became eligible, without a break since
	err := u.until(ctx, u.SyncTimeout, func() error {
		h, err := u.ha(ctx, u.second)
		if err != nil {
			since = time.Time{}
			return fmt.Errorf("node %s: %w", up(u.second), err)
		}
		if !h.Status.Eligible {
			since = time.Time{}
			why := h.Status.NotEligible
			if why == "" {
				why = "not eligible to take over"
			}
			return fmt.Errorf("node %s cannot take over yet: %s", up(u.second), why)
		}
		now := u.Clock.Now()
		if since.IsZero() {
			since = now
		}
		if now.Sub(since) < u.SyncSettle {
			return fmt.Errorf("node %s is eligible; waiting until it stays eligible for %s (%s so far), as its eligibility may come from a reading taken before the files arrived",
				up(u.second), u.SyncSettle, now.Sub(since).Round(time.Second))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w (the old active node keeps serving)", err)
	}
	detail(fmt.Sprintf("Node %s has the files and the image and has stayed eligible for %s, so it can take over", up(u.second), u.SyncSettle))
	return nil
}

func (u *EpdgUpgrade) checkBefore(ctx context.Context, detail func(string)) error {
	err := u.until(ctx, u.CheckTimeout, func() error {
		for _, n := range []string{u.first, u.second} {
			if _, err := u.nodeHealthy(ctx, n); err != nil {
				return err
			}
		}
		n, err := u.adminHealth(ctx, u.first)
		if err != nil {
			return err
		}
		u.clients = n
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w (nothing was switched; the old active node keeps serving)", err)
	}
	detail(fmt.Sprintf("Both nodes pass the HA check and the admin API answers. Connected Clients: %d. The switchover drops their Wi-Fi Calling tunnels, which reconnect", u.clients))
	return nil
}

func (u *EpdgUpgrade) switchover(ctx context.Context, detail func(string)) error {
	var r struct {
		Accepted bool   `json:"accepted"`
		Reason   string `json:"reason"`
	}
	if err := u.API.EpdgCall(ctx, u.first, http.MethodPost, "/api/v1/ha/switchover", map[string]any{}, &r); err != nil {
		return fmt.Errorf("node %s refused to hand over, so it keeps serving: %w", up(u.first), err)
	}
	if !r.Accepted {
		return fmt.Errorf("node %s refused to hand over, so it keeps serving: %s", up(u.first), r.Reason)
	}
	err := u.until(ctx, u.SwitchTimeout, func() error {
		st, err := u.status(ctx, u.second)
		if err != nil {
			return fmt.Errorf("node %s: %w", up(u.second), err)
		}
		if st.Role != "active" {
			return fmt.Errorf("node %s is still %q", up(u.second), st.Role)
		}
		return nil
	})
	if err != nil {
		role := "unreachable"
		if st, serr := u.status(ctx, u.first); serr == nil {
			role = st.Role
		}
		return fmt.Errorf("%w (node %s is now %s: check the pair on the ePDG Overview before doing anything else)", err, up(u.first), role)
	}
	if u.Dual { // the switchover moves the control role (the AAA): the daemon serves on both nodes
		detail(fmt.Sprintf("Node %s holds the control role", up(u.second)))
	} else {
		detail(fmt.Sprintf("Node %s is active on the new image", up(u.second)))
	}
	return nil
}

func (u *EpdgUpgrade) checkAfter(ctx context.Context, detail func(string)) error {
	err := u.until(ctx, u.CheckTimeout, func() error {
		if _, err := u.nodeHealthy(ctx, u.second); err != nil {
			return err
		}
		_, err := u.adminHealth(ctx, u.second)
		return err
	})
	if err != nil {
		return fmt.Errorf("%w (node %s is the active node now and node %s is the standby on the new kit: the upgrade stops here)", err, up(u.second), up(u.first))
	}
	detail(fmt.Sprintf("Node %s: HA check passes, units run, the admin API answers", up(u.second)))
	return nil
}

func (u *EpdgUpgrade) waitClients(ctx context.Context, detail func(string)) error {
	if u.clients == 0 {
		detail("No clients were connected before the upgrade")
		return nil
	}
	want := u.clients
	var got int
	serving := u.second
	if u.Single {
		serving = u.first
	}
	err := u.until(ctx, u.ReconnectTimeout, func() error {
		n, err := u.adminHealth(ctx, serving)
		if err != nil {
			return err
		}
		got = n
		// the phones come back on their own schedule; most of them is enough to go on
		if n*10 < want*9 {
			return fmt.Errorf("%d of %d clients are back", n, want)
		}
		return nil
	})
	if err != nil && fewClients(want) {
		// One or two phones: a sleeping phone notices the lost tunnel only at its next keepalive, which can take
		// longer than the wait. The node serving now passed its own checks (HA check, units, admin API) before
		// this step, so it is checked again and the upgrade goes on.
		if _, herr := u.nodeHealthy(ctx, serving); herr == nil {
			if _, aerr := u.adminHealth(ctx, serving); aerr == nil {
				detail(fmt.Sprintf("%d of %d clients are back after %s; with this few clients a sleeping phone is the likely cause, and node %s passes its checks, so the upgrade goes on (the phones reconnect on their own schedule)", got, want, u.ReconnectTimeout, up(serving)))
				return nil
			}
		}
	}
	if err != nil {
		if u.Single {
			return fmt.Errorf("%w (node %s runs the new kit; the phones reconnect on their own schedule)", err, up(u.first))
		}
		return fmt.Errorf("%w (node %s serves; node %s is not upgraded yet)", err, up(u.second), up(u.first))
	}
	detail(fmt.Sprintf("%d of %d clients are connected again", got, want))
	return nil
}

// fewClients: too few phones for their return to prove anything within the wait (one asleep is half of them).
func fewClients(want int) bool { return want <= 2 }

func (u *EpdgUpgrade) finalChecks(ctx context.Context, detail func(string)) error {
	err := u.until(ctx, u.CheckTimeout, func() error {
		for _, n := range []string{u.first, u.second} {
			st, err := u.status(ctx, n)
			if err != nil {
				return fmt.Errorf("node %s: %w", up(n), err)
			}
			if st.Kit.Commit != u.Commit {
				return fmt.Errorf("node %s is at %s, not %s", up(n), short(st.Kit.Commit), u.Commit[:12])
			}
			if _, err := u.nodeHealthy(ctx, n); err != nil {
				return err
			}
		}
		h, err := u.ha(ctx, u.first)
		if err != nil {
			return err
		}
		if h.Status.Role != "standby" || !h.Status.Eligible {
			return fmt.Errorf("node %s is %q, eligible %v: it should be a standby that can take over", up(u.first), h.Status.Role, h.Status.Eligible)
		}
		_, err = u.adminHealth(ctx, u.second)
		return err
	})
	if err != nil {
		return err
	}
	detail(fmt.Sprintf("Both nodes run %s, node %s is active, node %s is a standby that can take over", u.Commit[:12], up(u.second), up(u.first)))
	return nil
}

// restartController restarts easycore-ha on the node that is the standby now: for a bundle when it carries a new one, for a
// ref upgrade when the kit reports the controller stale (or does not report it) (a
// running controller keeps its old binary until it is restarted). The active node's controller restarts at its next
// planned switchover: restarting it now would drop the service.
func (u *EpdgUpgrade) restartController(ctx context.Context, detail func(string)) error {
	if u.Single {
		detail("A single node runs no pair controller")
		return nil
	}
	node := u.first // the old active node is the standby now
	if u.Bundle != nil && !u.RestartController {
		detail("Nothing to restart: the controller is not part of this upgrade")
		return nil
	}
	if u.Bundle == nil {
		// A ref upgrade rebuilds the controller from the kit's pin, so the running one may be stale. The kit says
		// so when it can; a kit that does not report it gets the restart every time (harmless on a standby).
		if h, err := u.ha(ctx, node); err == nil && h.Controller != nil && h.Controller.Running && !h.Controller.Stale {
			detail(fmt.Sprintf("Node %s already runs the installed controller: nothing to restart%s", up(node), u.activeControllerNote(ctx)))
			return nil
		}
	}
	if err := u.restartControllerJob(ctx, node); err != nil {
		return err
	}
	detail(fmt.Sprintf("Node %s restarted its controller and is healthy%s", up(node), u.activeControllerNote(ctx)))
	return nil
}

// restartControllerJob restarts the controller of a standby node through the kit and waits for the job and the node's health.
func (u *EpdgUpgrade) restartControllerJob(ctx context.Context, node string) error {
	if u.Dual {
		// the kit refuses a controller restart while the node holds buckets (409 buckets.held): drain it, restart, hand back
		if err := u.drain(ctx, func(string) {}, node); err != nil {
			return err
		}
		if err := u.restartControllerNow(ctx, node); err != nil {
			_ = u.undrain(ctx, func(string) {}, node)
			return err
		}
		if err := u.undrain(ctx, func(string) {}, node); err != nil {
			return err
		}
		_ = u.handBackSoft(ctx, func(string) {}, node)
		return nil
	}
	return u.restartControllerNow(ctx, node)
}

func (u *EpdgUpgrade) restartControllerNow(ctx context.Context, node string) error {
	var r struct {
		JobID string `json:"job_id"`
	}
	if err := u.API.EpdgCall(ctx, node, http.MethodPost, "/api/v1/ha/restart-controller", map[string]any{"confirm": true}, &r); err != nil {
		return fmt.Errorf("node %s did not restart its controller: %w (the new controller runs after its next restart)", up(node), err)
	}
	err := u.until(ctx, u.JobTimeout, func() error {
		var j struct {
			State string `json:"state"`
			Error string `json:"error"`
		}
		if err := u.get(ctx, node, "/api/v1/jobs/"+r.JobID, &j); err != nil {
			return err
		}
		switch j.State {
		case "done":
			return nil
		case "failed":
			return &stopError{fmt.Errorf("node %s: the controller restart failed: %s", up(node), j.Error)}
		}
		return errors.New("the restart job is " + j.State)
	})
	if err != nil {
		return err
	}
	if _, err := u.nodeHealthy(ctx, node); err != nil {
		return err
	}
	return nil
}

// controllerStale: the kit reports the node's controller process as older than the installed binary (a kit that reports
// no controller is not judged).
func controllerStale(h *epdgNodeHA) bool {
	return h != nil && h.Controller != nil && h.Controller.Running && h.Controller.Stale
}

// handover makes `to` the control node: the node that holds the role is asked to hand over once it sees its peer standby,
// eligible, caught up and with the same identity, and the wait ends when `to` is active and the other node standby.
func (u *EpdgUpgrade) handover(ctx context.Context, to string, timeout time.Duration) error {
	from := peerOf(to)
	err := u.until(ctx, timeout, func() error {
		h, err := u.ha(ctx, from)
		if err != nil {
			return fmt.Errorf("node %s: %w", up(from), err)
		}
		p := h.Status.Peer
		switch {
		case p.Role != "standby":
			return fmt.Errorf("node %s sees node %s as %q, not standby", up(from), up(to), p.Role)
		case !p.Eligible:
			return fmt.Errorf("node %s sees node %s not eligible to take over", up(from), up(to))
		case !p.CaughtUp:
			return fmt.Errorf("node %s sees node %s not caught up yet", up(from), up(to))
		case !p.IdentityOK:
			return fmt.Errorf("node %s sees a different pair identity on node %s", up(from), up(to))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("node %s is not ready to hand over the control role: %w", up(from), err)
	}
	var r struct {
		Accepted bool   `json:"accepted"`
		Reason   string `json:"reason"`
	}
	if err := u.API.EpdgCall(ctx, from, http.MethodPost, "/api/v1/ha/switchover", map[string]any{}, &r); err != nil {
		return fmt.Errorf("node %s refused to hand over the control role: %w", up(from), err)
	}
	if !r.Accepted {
		return fmt.Errorf("node %s refused to hand over the control role: %s", up(from), r.Reason)
	}
	return u.until(ctx, timeout, func() error {
		st, err := u.status(ctx, to)
		if err != nil {
			return fmt.Errorf("node %s: %w", up(to), err)
		}
		if st.Role != "active" {
			return fmt.Errorf("node %s is still %q", up(to), st.Role)
		}
		fs, err := u.status(ctx, from)
		if err != nil {
			return fmt.Errorf("node %s: %w", up(from), err)
		}
		if fs.Role != "standby" {
			return fmt.Errorf("node %s is still %q", up(from), fs.Role)
		}
		return nil
	})
}

// freshController waits until a standby node runs the installed controller and can take over.
func (u *EpdgUpgrade) freshController(ctx context.Context, node string) error {
	return u.until(ctx, u.JobTimeout, func() error {
		h, err := u.nodeHealthy(ctx, node)
		if err != nil {
			return err
		}
		switch {
		case controllerStale(h):
			return fmt.Errorf("node %s still runs the old controller", up(node))
		case h.Controller != nil && !h.Controller.Running:
			return fmt.Errorf("node %s's controller is not running yet", up(node))
		case !h.Status.Eligible:
			return fmt.Errorf("node %s is not eligible to take over yet", up(node))
		}
		return nil
	})
}

// refreshControllers leaves both controllers on the installed binary without ever leaving the pair without a control
// node: a stale standby is restarted; a stale active node is restarted after Make Active to the standby (its restart would
// drop the service otherwise), and the role goes back to the node that held it when the job started when that is the
// node that was restarted. An upgrade installs the new controller on both nodes but restarts none on the control active.
func (u *EpdgUpgrade) refreshControllers(ctx context.Context, detail func(string)) error {
	if u.Single {
		detail("A single node runs no pair controller")
		return nil
	}
	var active, standby string
	has := map[string]*epdgNodeHA{}
	for _, n := range []string{"a", "b"} {
		st, err := u.status(ctx, n)
		if err != nil {
			return fmt.Errorf("node %s: %w", up(n), err)
		}
		h, err := u.ha(ctx, n)
		if err != nil {
			return fmt.Errorf("node %s: %w", up(n), err)
		}
		has[n] = h
		if st.Role == "active" {
			active = n
		} else {
			standby = n
		}
	}
	if active == "" || standby == "" {
		return errors.New("the pair must have one active and one standby node to refresh the controllers")
	}
	if !controllerStale(has[active]) && !controllerStale(has[standby]) {
		detail("Both controllers run the installed version")
		return nil
	}
	preferred := u.first
	if u.Dual {
		preferred = u.ctl
	}
	if controllerStale(has[standby]) {
		if err := u.restartControllerJob(ctx, standby); err != nil {
			return err
		}
		if err := u.freshController(ctx, standby); err != nil {
			return err
		}
		detail(fmt.Sprintf("Node %s (standby) restarted its controller", up(standby)))
	}
	if !controllerStale(has[active]) {
		return nil
	}
	if err := u.handover(ctx, standby, u.SwitchTimeout); err != nil {
		return fmt.Errorf("%w (node %s still holds the control role and runs the old controller)", err, up(active))
	}
	detail(fmt.Sprintf("Node %s holds the control role so that node %s can restart its controller", up(standby), up(active)))
	if err := u.restartControllerJob(ctx, active); err != nil {
		return fmt.Errorf("%w (node %s holds the control role now)", err, up(standby))
	}
	if err := u.freshController(ctx, active); err != nil {
		return fmt.Errorf("%w (node %s holds the control role now)", err, up(standby))
	}
	detail(fmt.Sprintf("Node %s restarted its controller", up(active)))
	if preferred == active {
		if err := u.handover(ctx, active, u.SwitchTimeout); err != nil {
			return fmt.Errorf("%w (node %s holds the control role; Make Active to node %s when you are ready)", err, up(standby), up(active))
		}
		detail(fmt.Sprintf("Node %s holds the control role again", up(active)))
	}
	return nil
}

// activeControllerNote says which node still runs the old controller: the new active node, whose controller cannot be
// restarted without dropping the service. The kit restarts it by itself the next time that node is the standby. It is
// empty when the kit reports that controller as current.
func (u *EpdgUpgrade) activeControllerNote(ctx context.Context) string {
	if h, err := u.ha(ctx, u.second); err == nil && h.Controller != nil && h.Controller.Running && !h.Controller.Stale {
		return ""
	}
	return fmt.Sprintf("; node %s (the active node now) still runs the old controller, which restarts at its next turn as standby (the kit does it itself)", up(u.second))
}

// ---- the service: start, version view

// EpdgNodeVersion is one node in the version view.
type EpdgNodeVersion struct {
	Node   string `json:"node"`
	Role   string `json:"role,omitempty"`
	Commit string `json:"commit,omitempty"`
	Dirty  bool   `json:"dirty,omitempty"`
	Error  string `json:"error,omitempty"`
}

// EpdgUpgradeView is what the Upgrade page shows before it asks.
type EpdgUpgradeView struct {
	Nodes        []EpdgNodeVersion `json:"nodes"`
	Latest       string            `json:"latest"`
	LatestError  string            `json:"latest_error,omitempty"`
	Repo         string            `json:"repo"`
	Clients      int               `json:"clients"`
	ClientsKnown bool              `json:"clients_known"`
	UpToDate     bool              `json:"up_to_date"`
	Single       bool              `json:"single" doc:"One ePDG node by design: the upgrade runs in place and Wi-Fi Calling is down during it"`
	DualActive   bool              `json:"dual_active" doc:"The pair runs in dual-active mode: each node is drained, upgraded and undrained in turn (no switchover of the whole service)"`
	RunningJob   uint64            `json:"running_job,omitempty"`
}

// EpdgLatestURL is where the newest commit of the kit's main branch is read (a test replaces it).
var EpdgLatestURL = "https://api.github.com/repos/Easy5GCore/EasyCore-ePDG/commits/main"

type latestCache struct {
	// url is the GitHub commits URL to read ("" : the ePDG kit's, EpdgLatestURL).
	url string
	mu  sync.Mutex
	at  time.Time
	sha string
	hc  *http.Client
}

func (c *latestCache) get(ctx context.Context, now time.Time) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sha != "" && now.Sub(c.at) < 60*time.Second {
		return c.sha, nil
	}
	hc := c.hc
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	src := c.url
	if src == "" {
		src = EpdgLatestURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github.sha")
	req.Header.Set("User-Agent", "easymanager")
	resp, err := hc.Do(req)
	if err != nil {
		return c.sha, fmt.Errorf("github.com could not be reached: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	sha := strings.TrimSpace(string(b))
	if resp.StatusCode != http.StatusOK || !fullCommit.MatchString(sha) {
		return c.sha, fmt.Errorf("github.com answered %d for the kit's main branch", resp.StatusCode)
	}
	c.sha, c.at = sha, now
	return sha, nil
}

// EpdgUpgradeView reads both nodes' kit commits, the newest commit of the kit's main branch and the connected clients.
func (s *Service) EpdgUpgradeView(ctx context.Context) *EpdgUpgradeView {
	v := &EpdgUpgradeView{Repo: EpdgKitRepo, Nodes: []EpdgNodeVersion{}}
	u := &EpdgUpgrade{API: s}
	for _, n := range s.EpdgOwnedNodes() {
		nv := EpdgNodeVersion{Node: n}
		if st, err := u.status(ctx, n); err != nil {
			nv.Error = err.Error()
		} else {
			nv.Role, nv.Commit, nv.Dirty = st.Role, st.Kit.Commit, st.Kit.Dirty
			if st.Role == "active" && !v.ClientsKnown {
				if c, err := u.adminHealth(ctx, n); err == nil {
					v.Clients, v.ClientsKnown = c, true
				}
			}
		}
		v.Nodes = append(v.Nodes, nv)
	}
	latest, err := s.latest.get(ctx, s.o.Now())
	v.Latest = latest
	if err != nil {
		v.LatestError = err.Error()
	}
	v.UpToDate = latest != "" && len(v.Nodes) > 0
	for _, n := range v.Nodes {
		v.UpToDate = v.UpToDate && n.Commit == latest
	}
	v.RunningJob = s.upgradeRunning(ctx)
	v.Single = s.epdgSingle(ctx)
	if !v.Single && len(v.Nodes) == 2 {
		if _, kb, ok, err := s.epdgBucketReader().ReadBuckets(ctx); err == nil && ok && kb.DualActive() {
			v.DualActive = true
		}
	}
	return v
}

// EpdgUpgradeRequest asks for the pair upgrade.
type EpdgUpgradeRequest struct {
	Ref    string
	Commit string
	// Release: the id of an ePDG release bundle in the release store (instead of Ref and Commit).
	Release *relstore.Release
	// Store holds the bundle to push (nil without Release).
	Store *relstore.Store
	By    uint64
}

// upgradeRunning is the id of the pair upgrade job that has not ended (0: none).
func (s *Service) upgradeRunning(ctx context.Context) uint64 {
	s.upgradeMu.Lock()
	id := s.upgradeJob
	s.upgradeMu.Unlock()
	if id == 0 || s.o.Jobs == nil {
		return 0
	}
	if j, err := s.o.Jobs.Get(ctx, id); err == nil && j.FinishedAt == nil {
		return id
	}
	return 0
}

// StartEpdgUpgrade starts the pair upgrade job and returns its id. Both nodes must be owned.
func (s *Service) StartEpdgUpgrade(ctx context.Context, in EpdgUpgradeRequest) (uint64, error) {
	if in.Release != nil {
		if in.Store == nil || in.Release.Product != relstore.KindEPDG {
			return 0, &InputError{"the release is not an ePDG release bundle"}
		}
		in.Commit, in.Ref = in.Release.Manifest.Commit, in.Release.Version
	}
	if !fullCommit.MatchString(in.Commit) {
		return 0, &InputError{"commit is the full 40-character commit the ref must resolve to"}
	}
	if in.Ref == "" {
		in.Ref = in.Commit
	}
	owned := len(s.EpdgOwnedNodes())
	single := s.epdgSingle(ctx)
	dual := false
	if !single && owned == 2 {
		if _, kb, supported, err := s.epdgBucketReader().ReadBuckets(ctx); err == nil && supported && kb.DualActive() {
			dual = true
		}
	}
	switch {
	case single && owned != 1:
		return 0, &InputError{"EasyManager must own the ePDG node to upgrade it: claim it on Adopt and Own"}
	case !single && owned != 2:
		return 0, &InputError{"EasyManager must own both ePDG nodes to upgrade the pair: claim the other node on Adopt and Own, or upgrade the single node on its own"}
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.upgradeRunning(ctx) != 0 {
		return 0, ErrUpgradeRunning
	}
	if s.modeRunning(ctx) != 0 {
		return 0, ErrModeRunning
	}
	u := NewEpdgUpgrade(s, in.Ref, in.Commit)
	u.Single, u.Dual = single, dual
	input := map[string]any{"ref": in.Ref, "commit": in.Commit}
	if in.Release != nil {
		u.Bundle, u.RestartController = in.Release, true
		u.Push = func(ctx context.Context, node string, rel *relstore.Release) error {
			return s.epdgPush(ctx, node, rel, in.Store)
		}
		input = map[string]any{"release": in.Release.ID, "commit": in.Commit}
	}
	title := "Upgrade the ePDG pair to " + short(in.Commit)
	if u.Dual {
		title = "Upgrade the dual-active ePDG pair to " + short(in.Commit)
	}
	if u.Single {
		title = "Upgrade the single ePDG node to " + short(in.Commit)
	}
	id, err := s.o.Jobs.Start(ctx, jobs.Spec{
		Kind: "epdg.upgrade", Title: title, CreatedBy: in.By, Trigger: "ePDG Upgrade page",
		Input: input, Steps: u.Steps(),
		Result: func(*jobs.StepContext) any { return map[string]any{"commit": in.Commit} },
	})
	if err != nil {
		return 0, err
	}
	s.upgradeMu.Lock()
	s.upgradeJob = id
	s.upgradeMu.Unlock()
	return id, nil
}

// epdgSingle: the cluster has one ePDG node by design (one node, not paired).
func (s *Service) epdgSingle(ctx context.Context) bool {
	_, pairs, err := loadModel(ctx, s.o.DB)
	if err != nil {
		return false
	}
	return epdgExpected(pairs) == 1
}
