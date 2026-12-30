package fleet

// The ePDG pair upgrade in dual-active mode: both nodes serve, so there is no standby to hand over to. Each node is
// taken in turn: its buckets are moved to the other node (call-free: a bucket with a call stays until the call ends),
// the kit is upgraded, the node serves again, and it is undrained and takes its preferred buckets back. A node that
// holds the control role (the AAA) gives it to the other node first. The node that does not hold it goes first.
// Kits with and without bucket support never mix in dual-active: the preflight refuses a node whose kit has none, and
// an upgrade to a kit without them fails at "Wait for the node to serve" with the node drained (the Buckets page undrains it).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

func (u *EpdgUpgrade) dualSteps() []jobs.Step {
	st := func(name string, do, undo func(context.Context, func(string)) error) jobs.Step {
		s := jobs.Step{Name: name, Do: func(sc *jobs.StepContext) error { return safeStep(do, undo)(sc, sc.Detail) }}
		if undo != nil {
			s.Undo = func(sc *jobs.StepContext) error { return undo(sc, sc.Detail) }
		}
		return s
	}
	steps := []jobs.Step{st("Check both nodes and the target commit", u.preflightDual, nil)}
	// the node steps are written for "first the control standby, then the control active"; the names carry no letter
	// because the order is only known after the preflight
	for i := 0; i < 2; i++ {
		i := i
		node := func() string {
			if i == 0 {
				return u.sby
			}
			return u.ctl
		}
		label := []string{"the node without the control role", "the node with the control role"}[i]
		if i == 1 {
			steps = append(steps, st("Move the control role to the upgraded node", func(ctx context.Context, d func(string)) error {
				u.first, u.second = u.ctl, u.sby
				return u.switchover(ctx, d)
			}, nil))
		}
		steps = append(steps,
			st("Drain "+label, func(ctx context.Context, d func(string)) error { return u.drain(ctx, d, node()) },
				func(ctx context.Context, d func(string)) error { return u.undrain(ctx, d, node()) }),
			st("Upgrade "+label, func(ctx context.Context, d func(string)) error { return u.upgradeNode(ctx, d, node()) }, nil),
			st("Wait for "+label+" to serve", func(ctx context.Context, d func(string)) error { return u.waitServing(ctx, d, node()) }, nil),
			st("Undrain "+label+" and hand its buckets back", func(ctx context.Context, d func(string)) error {
				if err := u.undrain(ctx, d, node()); err != nil {
					return err
				}
				return u.handBackSoft(ctx, d, node())
			}, nil),
		)
	}
	return append(steps, st("Final checks on both nodes", u.finalDual, nil), st("Refresh the controllers that are stale", u.refreshControllers, nil))
}

func (u *EpdgUpgrade) readBuckets(ctx context.Context, node string) (*KitBuckets, error) {
	var kb KitBuckets
	if err := u.API.EpdgCall(ctx, node, http.MethodGet, PathBuckets, nil, &kb); err != nil {
		return nil, err
	}
	return &kb, nil
}

func (u *EpdgUpgrade) preflightDual(ctx context.Context, detail func(string)) error {
	if u.Bundle != nil {
		if err := u.checkBundle(); err != nil {
			return err
		}
	}
	if u.Ref == "" || !fullCommit.MatchString(u.Commit) {
		return errors.New("the upgrade needs a ref and the full 40-character commit it must resolve to")
	}
	if len(u.API.EpdgOwnedNodes()) != 2 {
		return errors.New("EasyManager must own both ePDG nodes to upgrade the pair")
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
		kb, err := u.readBuckets(ctx, n)
		switch {
		case err != nil && IsNoBuckets(err):
			return fmt.Errorf("node %s runs a kit without buckets while the pair is dual-active: kits with and without buckets never mix", up(n))
		case err != nil:
			return fmt.Errorf("node %s: its buckets cannot be read: %w", up(n), err)
		case !kb.DualActive():
			return fmt.Errorf("node %s reports mode %q: the pair is not dual-active on both nodes (finish or undo the mode switch first)", up(n), kb.Mode)
		case !kb.Serving[n].Ready:
			return fmt.Errorf("node %s is not serving: fix it first", up(n))
		}
		roles[n] = st.Role
	}
	switch {
	case roles["a"] == "active" && roles["b"] == "standby":
		u.ctl, u.sby = "a", "b"
	case roles["b"] == "active" && roles["a"] == "standby":
		u.ctl, u.sby = "b", "a"
	default:
		return fmt.Errorf("the pair must have one control-active and one control-standby node (A is %q, B is %q)", roles["a"], roles["b"])
	}
	n, err := u.adminHealth(ctx, u.ctl)
	if err != nil {
		return err
	}
	u.clients = n
	detail(fmt.Sprintf("Dual-Active, Control: Node %s, First: Node %s, Target: %s, Connected Clients: %d", up(u.ctl), up(u.sby), u.Commit[:12], n))
	return nil
}

// drain moves every bucket of node to the other node, call-free, and waits until the node holds none.
func (u *EpdgUpgrade) drain(ctx context.Context, detail func(string), node string) error {
	var r BucketResult
	if err := u.API.EpdgCall(ctx, peerOf(node), http.MethodPost, PathBuckets+"/drain", map[string]any{"node": node, "force": false}, &r); err != nil {
		return fmt.Errorf("drain of node %s was refused, so it is not upgraded: %w", up(node), err)
	}
	if !r.Accepted {
		return fmt.Errorf("drain of node %s was not accepted, so it is not upgraded: %s", up(node), r.Reason)
	}
	err := u.until(ctx, u.DrainTimeout, func() error {
		kb, err := u.readBuckets(ctx, peerOf(node))
		if err != nil {
			return err
		}
		if n := kb.held(node); n > 0 {
			return fmt.Errorf("node %s still holds %d bucket(s) (a bucket with a call stays until the call ends)", up(node), n)
		}
		if !kb.allHeld() {
			return errors.New("not every bucket is held yet")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w (node %s is not upgraded)", err, up(node))
	}
	detail(fmt.Sprintf("Node %s holds no bucket; node %s holds all of them", up(node), up(peerOf(node))))
	return nil
}

func (u *EpdgUpgrade) undrain(ctx context.Context, detail func(string), node string) error {
	// A controller refuses commands as busy while a job of its own runs, such as the drained restart of the serving
	// daemon that new files start right after an upgrade (the lab, 2026-12-30, job 48): ask again until it is free.
	err := u.until(ctx, u.CheckTimeout, func() error {
		var r BucketResult
		err := u.API.EpdgCall(ctx, peerOf(node), http.MethodPost, PathBuckets+"/undrain", map[string]any{"node": node}, &r)
		if err != nil && !busyRefusal(err) {
			return &stopError{err}
		}
		return err
	})
	var stop *stopError
	if errors.As(err, &stop) {
		err = stop.err
	}
	if err != nil {
		return fmt.Errorf("undrain of node %s failed: %w", up(node), err)
	}
	detail(fmt.Sprintf("Node %s is undrained", up(node)))
	return nil
}

// busyRefusal: the node or its controller is busy with a job of its own (kit 429 busy, or a controller refusal that
// starts with "busy"): asking again later can work.
func busyRefusal(err error) bool {
	var ee *EpdgError
	if !errors.As(err, &ee) {
		return false
	}
	return ee.Status == http.StatusTooManyRequests || strings.HasPrefix(ee.Detail, "busy")
}

// waitServing waits until the upgraded node is at the target commit, healthy and serving in dual-active mode.
func (u *EpdgUpgrade) waitServing(ctx context.Context, detail func(string), node string) error {
	restarted := false
	err := u.until(ctx, u.ReadyTimeout, func() error {
		st, err := u.status(ctx, node)
		if err != nil {
			return fmt.Errorf("node %s: %w", up(node), err)
		}
		if st.Kit.Commit != u.Commit {
			return fmt.Errorf("node %s is at %s, not %s", up(node), short(st.Kit.Commit), u.Commit[:12])
		}
		if _, err := u.nodeHealthy(ctx, node); err != nil {
			return err
		}
		// The ePDG daemon must run the kit's image: a kit before 8de64cc upgrades the files without restarting it.
		// The node is drained here, so a drained restart moves nothing; it is asked once.
		want := "easycore-epdg:" + u.Commit[:12]
		img, err := u.servingImage(ctx, node)
		if err != nil {
			return fmt.Errorf("node %s: %w", up(node), err)
		}
		if img != want {
			if !restarted && img != "" {
				restarted = true
				var r struct {
					JobID string `json:"job_id"`
				}
				if err := u.API.EpdgCall(ctx, node, http.MethodPost, "/api/v1/epdg/restart", map[string]any{"node": node}, &r); err != nil {
					return fmt.Errorf("node %s runs %s, not %s, and refused the restart: %w", up(node), img, want, err)
				}
				detail(fmt.Sprintf("Node %s ran %s: restarting it on %s", up(node), img, want))
				// the controller is busy until its drained restart is done: nothing else is asked of it before
				if r.JobID != "" {
					if err := u.waitKitJob(ctx, node, r.JobID, "the drained restart"); err != nil {
						return err
					}
				}
			}
			return fmt.Errorf("node %s runs the ePDG image %q, not %s", up(node), img, want)
		}
		kb, err := u.readBuckets(ctx, node)
		if err != nil {
			return fmt.Errorf("node %s runs a kit without buckets after the upgrade: kits with and without buckets never mix in dual-active: %w", up(node), err)
		}
		if !kb.DualActive() {
			return fmt.Errorf("node %s reports mode %q", up(node), kb.Mode)
		}
		if !kb.Serving[node].Ready {
			return fmt.Errorf("node %s is not serving yet", up(node))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w (node %s stays drained: the other node holds every bucket)", err, up(node))
	}
	detail(fmt.Sprintf("Node %s: kit %s, healthy, serving", up(node), u.Commit[:12]))
	return nil
}

// waitKitJob waits for a kit job on node to end; a failed job stops the step.
func (u *EpdgUpgrade) waitKitJob(ctx context.Context, node, id, what string) error {
	return u.until(ctx, u.JobTimeout, func() error {
		var j struct {
			State string `json:"state"`
			Error string `json:"error"`
		}
		if err := u.get(ctx, node, "/api/v1/jobs/"+id, &j); err != nil {
			return err
		}
		switch j.State {
		case "done":
			return nil
		case "failed":
			return &stopError{fmt.Errorf("node %s: %s failed: %s", up(node), what, j.Error)}
		}
		return fmt.Errorf("node %s: %s is %s", up(node), what, j.State)
	})
}

// servingImage is the image of the node's running ePDG container ("" when none runs).
func (u *EpdgUpgrade) servingImage(ctx context.Context, node string) (string, error) {
	var r struct {
		Containers []struct {
			Image string `json:"image"`
			State string `json:"state"`
		} `json:"containers"`
	}
	if err := u.API.EpdgCall(ctx, node, http.MethodGet, "/api/v1/services", nil, &r); err != nil {
		return "", err
	}
	for _, c := range r.Containers {
		if strings.HasPrefix(c.Image, "easycore-epdg:") && c.State == "running" {
			return c.Image, nil
		}
	}
	return "", nil
}

// handBackSoft asks for Hand Back Now and waits for the node to hold its preferred buckets. The upgraded node's
// controller restarts its serving daemon right after the upgrade (a drained restart) and does not answer meanwhile (the
// lab, 2026-12-30, jobs 50 and 52: "the bucket manager does not answer ... terminated"), so the hand-back is asked again
// every handBackRetry until the buckets are home; that restart also hands them back by itself. Calls and the hold-down
// time are a soft failure (the pair hands them back by itself).
func (u *EpdgUpgrade) handBackSoft(ctx context.Context, detail func(string), node string) error {
	var last time.Time
	reason := ""
	err := u.until(ctx, u.BalanceTimeout, func() error {
		kb, err := u.readBuckets(ctx, node)
		if err == nil && kb.balanced() {
			return nil
		}
		if now := u.Clock.Now(); last.IsZero() || now.Sub(last) >= handBackRetry {
			last = now
			var r BucketResult
			if err := u.API.EpdgCall(ctx, node, http.MethodPost, PathBuckets+"/handback", map[string]any{}, &r); err != nil {
				reason = "hand back was refused: " + err.Error()
			} else if !r.Accepted {
				reason = "hand back was not accepted: " + r.Reason
			} else {
				reason = ""
			}
		}
		if err != nil {
			return err
		}
		return errors.New("the buckets are not at their preferred nodes yet")
	})
	if err != nil {
		msg := fmt.Sprintf("Node %s is undrained but the buckets are not all at their preferred node yet (calls or the hold-down time): the pair hands them back by itself", up(node))
		if reason != "" {
			msg += " (" + reason + ")"
		}
		return jobs.Soft(jobs.StepFailed, msg)
	}
	detail("Every bucket is at its preferred node")
	return nil
}

func (u *EpdgUpgrade) finalDual(ctx context.Context, detail func(string)) error {
	ctl := ""
	err := u.until(ctx, u.CheckTimeout, func() error {
		ctl = ""
		for _, n := range []string{"a", "b"} {
			st, err := u.status(ctx, n)
			if err != nil {
				return fmt.Errorf("node %s: %w", up(n), err)
			}
			if st.Role == "active" {
				ctl = n // the control role (the AAA) moved with the switchover: read it, not the start's
			}
			if st.Kit.Commit != u.Commit {
				return fmt.Errorf("node %s is at %s, not %s", up(n), short(st.Kit.Commit), u.Commit[:12])
			}
			if _, err := u.nodeHealthy(ctx, n); err != nil {
				return err
			}
			kb, err := u.readBuckets(ctx, n)
			if err != nil {
				return err
			}
			if !kb.DualActive() || !kb.Serving[n].Ready || kb.Serving[n].Draining {
				return fmt.Errorf("node %s is not serving (ready %v, draining %v)", up(n), kb.Serving[n].Ready, kb.Serving[n].Draining)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if ctl == "" {
		detail(fmt.Sprintf("Both nodes run %s and serve", u.Commit[:12]))
		return nil
	}
	detail(fmt.Sprintf("Both nodes run %s and serve; Node %s holds the control role", u.Commit[:12], up(ctl)))
	return nil
}
