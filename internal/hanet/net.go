// Package hanet is the network part of an EasyManager HA pair: it reads the
// node's routing view and makes its host match a role (EasyCore-HA's ha
// package decides which). The active node holds the floating service /32 on
// svc0 and announces it into OSPF; the standby does not, and its egress guard
// drops anything sent from the service address. EasyManager has no service to
// start or stop: both nodes run the API (the standby serves only its standby
// page), so a role change is the address, the OSPF cost and the marker.
// Everything that makes a node active lives under /run, so a node that boots
// is never active. Every side effect passes the controller's gate
// (ha.Permit): an abandoned action changes nothing more.
package hanet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/Easy5GCore/EasyCore-HA/ospfview"

	_ "github.com/Easy5GCore/EasyManager/internal/haprod" // the HA module's EasyManager names, before DefaultPaths
)

// Link is the floating address's interface: its networkd file is
// 10-svc0.network.
const (
	Link       = "svc0"
	linkFile   = "10-svc0.network"
	dropinName = "ha.conf"
)

// Paths are the files the node's activation touches (tests change them).
type Paths struct {
	// Marker exists only while the node is active.
	Marker string
	// DropinDir holds 10-svc0.network.d/ha.conf with the floating address.
	DropinDir string
	// Applied records the role the network matches.
	Applied string
	// GuardFile is the nftables script of the egress guard.
	GuardFile string
}

// DefaultPaths are the production paths.
func DefaultPaths() Paths {
	return Paths{Marker: hanode.ActiveMarker, DropinDir: hanode.NetworkDropinDir, Applied: hanode.AppliedFile,
		GuardFile: hanode.RunDir + "/guard.nft"}
}

// Net implements ha.Network for one node.
type Net struct {
	node    hanode.Node
	service netip.Addr
	run     Runner
	paths   Paths
	log     *slog.Logger
	now     func() time.Time
	// probe answers whether this node's API answers (nil: not checked).
	probe func(ctx context.Context) error
	// addrs lists the addresses of a link; allAddrs every interface's.
	addrs    func(iface string) ([]netip.Addr, error)
	allAddrs func() (map[string][]netip.Prefix, error)
	// settle is how long a link may take to take or lose an address.
	settle time.Duration

	mu    sync.Mutex
	since map[string]time.Time // check -> first seen failing
}

// Option configures a Net.
type Option func(*Net)

// WithRunner runs host commands through r.
func WithRunner(r Runner) Option { return func(n *Net) { n.run = r } }

// WithPaths changes the activation paths.
func WithPaths(p Paths) Option { return func(n *Net) { n.paths = p } }

// WithLogger logs the steps to l.
func WithLogger(l *slog.Logger) Option { return func(n *Net) { n.log = l } }

// WithClock replaces the clock.
func WithClock(now func() time.Time) Option { return func(n *Net) { n.now = now } }

// WithAddrs replaces the reading of a link's addresses.
func WithAddrs(f func(iface string) ([]netip.Addr, error)) Option {
	return func(n *Net) { n.addrs = f }
}

// WithAllAddrs replaces the listing of every interface's addresses.
func WithAllAddrs(f func() (map[string][]netip.Prefix, error)) Option {
	return func(n *Net) { n.allAddrs = f }
}

// WithSettle sets how long a link may take to take or lose an address.
func WithSettle(d time.Duration) Option { return func(n *Net) { n.settle = d } }

// WithProbe sets the API health probe (an error: the API does not answer).
func WithProbe(f func(ctx context.Context) error) Option { return func(n *Net) { n.probe = f } }

// New returns the network part of the node; service is the floating /32.
func New(node hanode.Node, service netip.Addr, opts ...Option) *Net {
	n := &Net{node: node, service: service, run: execRunner{}, paths: DefaultPaths(), log: slog.Default(), now: time.Now,
		addrs: linkAddrs, allAddrs: hostAddrs, settle: 15 * time.Second, since: map[string]time.Time{}}
	for _, o := range opts {
		o(n)
	}
	return n
}

var _ ha.Network = (*Net)(nil)

func linkAddrs(iface string) ([]netip.Addr, error) {
	ifc, err := net.InterfaceByName(iface)
	if err != nil {
		return nil, err
	}
	as, err := ifc.Addrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr())
		}
	}
	return out, nil
}

// hostAddrs lists every interface's addresses.
func hostAddrs() (map[string][]netip.Prefix, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := map[string][]netip.Prefix{}
	for _, ifc := range ifs {
		as, err := ifc.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range as {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				out[ifc.Name] = append(out[ifc.Name], p)
			}
		}
	}
	return out, nil
}

// DropinPath is where the floating address lives while the node is active
// (dir: Paths.DropinDir).
func DropinPath(dir string) string { return filepath.Join(dir, linkFile+".d", dropinName) }

// DropinContent is the drop-in of the floating address, exactly as activation
// writes it (so a drop-in written by the pairing is not rewritten by the
// controller).
func DropinContent(service netip.Addr) string {
	return "# Managed by EasyManager HA: the floating service /32 of the active node. Lives under /run: gone after a reboot.\n" +
		"[Network]\nAddress=" + netip.PrefixFrom(service, 32).String() + "\n"
}

// step runs one side effect through the gate: refused (and nothing done) once
// the controller abandoned the action it belongs to.
func step(ctx context.Context, what string, f func() error) error {
	if err := ha.Permit(ctx); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return f()
}

// Activate makes the host active with the given floating cost (60000 - term):
// the OSPF cost, the floating address, the marker. The controller turned the
// guard off just before. It can be called again and again (the active node's
// reconcile, which also restores a wrong cost).
func (n *Net) Activate(ctx context.Context, cost int) error {
	if cost < 1 || cost > ha.FloatingCost(0) {
		return fmt.Errorf("floating cost %d is not an active node's (1-%d)", cost, ha.FloatingCost(0))
	}
	if err := step(ctx, "record the role", func() error {
		return hanode.WriteApplied(n.paths.Applied, hanode.Applied{Active: true, Cost: cost})
	}); err != nil {
		return err
	}
	if err := n.setCost(ctx, cost); err != nil {
		return err
	}
	if _, err := n.syncDropin(ctx, true); err != nil {
		return err
	}
	return step(ctx, "create the active marker", func() error {
		if _, err := os.Stat(n.paths.Marker); err == nil {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(n.paths.Marker), 0o755); err != nil {
			return err
		}
		n.log.Info("ha network: activating", "cost", cost)
		return os.WriteFile(n.paths.Marker, []byte(n.now().UTC().Format(time.RFC3339)+"\n"), 0o644)
	})
}

// setCost sets the OSPF cost of svc0 in the running FRR (frr.conf carries the
// same value for the role the network was last applied in). No restart, no
// reload: the adjacency stays.
func (n *Net) setCost(ctx context.Context, cost int) error {
	return step(ctx, "set the OSPF cost", func() error {
		_, err := n.run.Run(ctx, vtysh, "-c", "configure terminal", "-c", "interface "+Link, "-c", fmt.Sprintf("ip ospf cost %d", cost))
		if err != nil {
			return fmt.Errorf("set the OSPF cost %d on %s: %w", cost, Link, err)
		}
		return nil
	})
}

// Standby makes a node that holds nothing match its role (standby or fault):
// guard on first, then no marker, no floating drop-in or address, the standby
// cost. Every step runs; the error reports what failed, so a caller never
// takes a half release for a clean one. Idempotent.
func (n *Net) Standby(ctx context.Context, role ha.Role) error {
	if role != ha.RoleStandby && role != ha.RoleFault {
		return fmt.Errorf("role %q holds the service: not a standby role", role)
	}
	var errs []error
	if err := n.Guard(ctx, true); err != nil {
		if errors.Is(err, ha.ErrAbandoned) {
			return err
		}
		errs = append(errs, err)
	}
	errs = append(errs, n.giveBack(ctx))
	return errors.Join(errs...)
}

// Release gives the service up in release mode: the guard on, the address off
// and the standby cost. No service stops: the API runs on both nodes and its
// own watcher switches it to the standby page when the role changes. The
// controller makes the database read-only after it.
func (n *Net) Release(ctx context.Context) error {
	n.log.Info("ha network: releasing")
	var errs []error
	if err := n.Guard(ctx, true); err != nil {
		if errors.Is(err, ha.ErrAbandoned) {
			return err
		}
		errs = append(errs, err)
	}
	errs = append(errs, n.giveBack(ctx))
	return errors.Join(errs...)
}

// giveBack is the end of every demotion: no marker, the standby role recorded,
// no floating drop-in (networkd takes the address off), the standby cost.
func (n *Net) giveBack(ctx context.Context) error {
	var errs []error
	do := func(what string, f func() error) bool {
		err := step(ctx, what, f)
		switch {
		case errors.Is(err, ha.ErrAbandoned):
			errs = append(errs, err)
			return false
		case err != nil:
			n.log.Error("ha network: "+what+" failed", "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
		return true
	}
	if !do("remove the active marker", func() error { return removeIfExists(n.paths.Marker) }) {
		return errors.Join(errs...)
	}
	if !do("record the standby role", func() error {
		return hanode.WriteApplied(n.paths.Applied, hanode.Applied{Active: false, Cost: ha.CostStandby})
	}) {
		return errors.Join(errs...)
	}
	if !do("remove the floating address", func() error { _, err := n.syncDropin(ctx, false); return err }) {
		return errors.Join(errs...)
	}
	if err := n.setCost(ctx, ha.CostStandby); err != nil {
		if errors.Is(err, ha.ErrAbandoned) {
			errs = append(errs, err)
		} else {
			// FRR may be down: the address is gone, so nothing is announced.
			n.log.Warn("ha network: the standby cost was not set", "err", err)
		}
	}
	return errors.Join(errs...)
}

// Kill gives the service up in kill mode: guard on, marker removed, the
// floating drop-in removed and the address deleted by netlink. It returns once
// this node's own router-LSA carries no floating stub; the rest is the next
// reconcile's.
func (n *Net) Kill(ctx context.Context) error {
	n.log.Warn("ha network: killing")
	var errs []error
	keep := func(err error) bool {
		if err == nil {
			return true
		}
		errs = append(errs, err)
		return !errors.Is(err, ha.ErrAbandoned)
	}
	if !keep(n.Guard(ctx, true)) {
		return errors.Join(errs...)
	}
	if !keep(step(ctx, "remove the active marker", func() error { return removeIfExists(n.paths.Marker) })) {
		return errors.Join(errs...)
	}
	if !keep(step(ctx, "remove the floating drop-in", func() error { return removeIfExists(DropinPath(n.paths.DropinDir)) })) {
		return errors.Join(errs...)
	}
	if !keep(n.deleteFloating(ctx)) {
		return errors.Join(errs...)
	}
	if !keep(step(ctx, "record the standby role", func() error {
		return hanode.WriteApplied(n.paths.Applied, hanode.Applied{Active: false, Cost: ha.CostStandby})
	})) {
		return errors.Join(errs...)
	}
	for n.ownStubs(ctx) {
		select {
		case <-ctx.Done():
			return errors.Join(append(errs, fmt.Errorf("kill not complete (own floating stubs left): %w", ctx.Err()))...)
		case <-time.After(200 * time.Millisecond):
		}
	}
	if !keep(step(ctx, "networkd reload", func() error { _, err := n.run.Run(ctx, "networkctl", "reload"); return err })) {
		return errors.Join(errs...)
	}
	return errors.Join(errs...)
}

// deleteFloating deletes the floating address from any interface that holds it.
func (n *Net) deleteFloating(ctx context.Context) error {
	all, err := n.allAddrs()
	if err != nil {
		return fmt.Errorf("list the addresses: %w", err)
	}
	var errs []error
	for _, iface := range sortedKeys(all) {
		for _, p := range all[iface] {
			if !n.isFloating(p.Addr()) {
				continue
			}
			err := step(ctx, "delete "+p.String()+" from "+iface, func() error {
				_, err := n.run.Run(ctx, "ip", "-4", "addr", "del", p.String(), "dev", iface)
				return err
			})
			if errors.Is(err, ha.ErrAbandoned) {
				return err
			}
			if err != nil {
				errs = append(errs, err)
			} else {
				n.log.Warn("ha network: deleted a floating address", "address", p.String(), "interface", iface)
			}
		}
	}
	return errors.Join(errs...)
}

// ownStubs: this node's own router-LSA still carries a floating stub. A failed
// reading (ospfd down: nothing it announced is routed) counts as no.
func (n *Net) ownStubs(ctx context.Context) bool {
	rj, err := n.run.Run(ctx, vtysh, "-c", "show ip ospf database router self-originate json")
	if err != nil {
		n.log.Warn("ha network: reading the own router-LSA during a kill", "err", err)
		return false
	}
	rs, err := ospfview.ParseRouterLSAs(rj)
	if err != nil {
		n.log.Warn("ha network: reading the own router-LSA during a kill", "err", err)
		return false
	}
	for _, r := range rs {
		if r.Router != n.node.Transit {
			continue
		}
		for _, l := range r.Links {
			if l.Type == ha.LinkStub && l.Bits == 32 && n.isFloating(l.ID) {
				return true
			}
		}
	}
	return false
}

// syncDropin makes the drop-in of the floating address present (on) or absent
// and has networkd take the change: a reload, then a reconfigure of svc0. moved
// reports that the file was written or removed.
func (n *Net) syncDropin(ctx context.Context, on bool) (moved bool, _ error) {
	if err := ha.Permit(ctx); err != nil {
		return false, err
	}
	p := DropinPath(n.paths.DropinDir)
	if on {
		want := DropinContent(n.service)
		if old, err := os.ReadFile(p); err == nil && string(old) == want {
			if n.addrMismatch(true) == "" {
				return false, nil
			}
		} else {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return false, err
			}
			if err := os.WriteFile(p, []byte(want), 0o644); err != nil {
				return false, err
			}
			n.log.Info("ha network: wrote the floating-address drop-in", "address", n.service)
			moved = true
		}
	} else {
		if _, err := os.Stat(p); err == nil {
			if err := os.Remove(p); err != nil {
				return false, err
			}
			_ = os.Remove(filepath.Dir(p))
			n.log.Info("ha network: removed the floating-address drop-in")
			moved = true
		} else if n.addrMismatch(false) == "" {
			return false, nil
		}
	}
	if err := ha.Permit(ctx); err != nil {
		return moved, err
	}
	if _, err := n.run.Run(ctx, "networkctl", "reload"); err != nil {
		return moved, err
	}
	if _, err := n.run.Run(ctx, "networkctl", "reconfigure", Link); err != nil {
		return moved, err
	}
	// The address is really there (or gone) before anything goes on.
	deadline := n.now().Add(n.settle)
	for {
		bad := n.addrMismatch(on)
		if bad == "" {
			return moved, nil
		}
		if n.now().After(deadline) {
			return moved, fmt.Errorf("networkd did not settle: %s", bad)
		}
		select {
		case <-ctx.Done():
			return moved, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// addrMismatch says what svc0 holds that differs from want ("" when it
// matches).
func (n *Net) addrMismatch(want bool) string {
	have, err := n.addrs(Link)
	if err != nil {
		return fmt.Sprintf("%s: %v", Link, err)
	}
	has := slices.Contains(have, n.service)
	switch {
	case want && !has:
		return fmt.Sprintf("%s lacks %s", Link, n.service)
	case !want && has:
		return fmt.Sprintf("%s still has %s", Link, n.service)
	}
	return ""
}

func removeIfExists(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ---------------------------------------------------------------- health

// Check names of the failure windows.
const (
	checkDB  = "database"
	checkAPI = "api"
)

// Health reports MariaDB and the API on this node, the HA invariants (no
// graceful-restart under router ospf; the egress guard matching the role) and
// the guard's state. On the active node a failing check counts after
// failWindow, over any number of calls; on a node that does not hold the
// service, OK means it is ready to take it over: MariaDB and FRR are running.
func (n *Net) Health(ctx context.Context, role ha.Role, failWindow time.Duration) (ha.Health, error) {
	h := ha.Health{OK: true}
	var bad []string
	failing := func(check, why string) {
		h.OK = false
		bad = append(bad, why)
		if role != ha.RoleActive {
			n.resetFailure(check)
			return
		}
		now := n.now()
		n.mu.Lock()
		first, ok := n.since[check]
		if !ok {
			first = now
			n.since[check] = first
		}
		n.mu.Unlock()
		if now.Sub(first) > failWindow {
			h.Failing = append(h.Failing, check)
		}
	}
	if out, _ := n.run.Run(ctx, "systemctl", "is-active", "mariadb.service"); strings.TrimSpace(out) != "active" {
		failing(checkDB, "MariaDB is not running")
	} else {
		n.resetFailure(checkDB)
	}
	if n.probe != nil {
		if err := n.probe(ctx); err != nil {
			failing(checkAPI, "the API does not answer on this node: "+err.Error())
		} else {
			n.resetFailure(checkAPI)
		}
	}
	if role != ha.RoleActive {
		if out, _ := n.run.Run(ctx, "systemctl", "is-active", "frr.service"); strings.TrimSpace(out) != "active" {
			h.OK = false
			bad = append(bad, "not ready to take the service over: FRR is not running")
		}
	}
	if len(bad) > 0 {
		h.Detail = strings.Join(bad, "; ")
	}
	h.Guard = n.guardState(ctx)
	h.Invariants = n.invariants(ctx, role, h.Guard)
	return h, nil
}

func (n *Net) resetFailure(check string) {
	n.mu.Lock()
	delete(n.since, check)
	n.mu.Unlock()
}

// invariants are the HA invariants that do not hold.
func (n *Net) invariants(ctx context.Context, role ha.Role, guard string) []string {
	var out []string
	if cfg, err := n.run.Run(ctx, vtysh, "-c", "show running-config"); err == nil && GracefulRestartOn(cfg) {
		out = append(out, "graceful-restart is configured under router ospf (grace-LSAs would keep a dead node routed)")
	}
	switch {
	case holds(role) && guard != "off" && guard != "unknown":
		out = append(out, "the egress guard is "+guard+" on a node that holds the service")
	case !holds(role) && guard != "on" && guard != "unknown":
		out = append(out, "the egress guard is "+guard+" on a node that does not hold the service")
	}
	return out
}

func holds(r ha.Role) bool {
	return r == ha.RoleActive || r == ha.RolePromoting || r == ha.RoleDemoting
}

// GracefulRestartOn reports whether a running configuration has
// graceful-restart under router ospf (or ospf6).
func GracefulRestartOn(cfg string) bool {
	in := false
	for _, l := range strings.Split(cfg, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "router ospf"):
			in = true
		case in && (t == "exit" || t == "!" || (l != "" && l[0] != ' ')):
			in = false
		case in && strings.HasPrefix(t, "graceful-restart"):
			return true
		}
	}
	return false
}
