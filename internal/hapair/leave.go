package hapair

import (
	"context"
	"errors"
	"fmt"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/Easy5GCore/EasyManager/internal/hanet"
)

// LeaveInput turns this node back into a single node.
type LeaveInput struct {
	// Force leaves although the peer is still heard.
	Force bool
}

// LeaveSteps are the names of Leave's steps, in order.
var LeaveSteps = []string{
	"Check that the peer is gone",
	"Stop the HA controller",
	"Give the database a single node's settings (the data stays)",
	"Remove the pair's identity and keys",
	"Network for a single node (the service /32 back on svc0)",
	"Restart the web UI as a single node",
}

// Leave dissolves the pair on this node: it keeps its data, becomes a single
// node and, from then on, serves on its own. Run it on the node that should
// keep serving, while the other node is powered off (or has left too): two
// single nodes would both announce the service /32.
func (e *Env) Leave(ctx context.Context, in LeaveInput) error {
	var node *hanode.Node
	steps := []step{
		{name: LeaveSteps[0], do: func(ctx context.Context, r *run) error {
			n, err := hanode.LoadOrNil(r.path(hanode.Path))
			if err != nil {
				return err
			}
			if n == nil {
				return errors.New("this node is not part of a pair")
			}
			node = n
			if st, fresh, err := e.Status(); err == nil && fresh && !st.Peer.Lost && !in.Force {
				return fmt.Errorf("the peer %s is still heard (role %s): power it off, or leave on it first, or force this (two single nodes would announce the same service /32)", n.Peer.Management, st.Peer.Role)
			}
			r.note("node %s leaves; its peer %s is not heard (or this was forced)", n.ID, n.Peer.Management)
			return nil
		}},
		{name: LeaveSteps[1], disrupts: "the service /32 stays: it is moved to the persistent file below", do: func(ctx context.Context, r *run) error {
			if _, err := r.cmd(ctx, "systemctl", "disable", "--now", ControllerUnit); err != nil {
				return err
			}
			return nil
		}},
		{name: LeaveSteps[2], disrupts: "MariaDB restarts once", do: func(ctx context.Context, r *run) error {
			return e.Data(*node).Release(ctx)
		}},
		{name: LeaveSteps[3], do: func(ctx context.Context, r *run) error {
			for _, p := range []string{hanode.Path, ha.PairKeyFile, ha.StateFile, hanode.WireGuardKeyFile} {
				if _, err := r.remove(p); err != nil {
					return err
				}
			}
			return nil
		}},
		{name: LeaveSteps[4], disrupts: "the transit link and OSPF restart once", do: func(ctx context.Context, r *run) error {
			n, err := e.Net.Effective()
			if err != nil {
				return err
			}
			// Without node.yaml the files render for a single node: the service
			// /32 in svc0's persistent file again, no pair link.
			if err := e.Net.Apply(ctx, n); err != nil {
				return fmt.Errorf("apply the single node's network: %w", err)
			}
			for _, p := range []string{hanet.DropinPath(hanode.NetworkDropinDir), hanode.ActiveMarker, hanode.AppliedFile} {
				if _, err := r.remove(p); err != nil {
					return err
				}
			}
			return nil
		}},
		{name: LeaveSteps[5], do: func(ctx context.Context, r *run) error {
			_, err := r.cmd(ctx, "systemctl", "restart", APIUnit)
			return err
		}},
	}
	return e.runSteps(ctx, "leave", "Leave the pair: this node becomes a single node", steps)
}
