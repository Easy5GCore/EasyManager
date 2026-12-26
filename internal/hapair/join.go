package hapair

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/Easy5GCore/EasyManager/internal/hajoin"
)

// JoinInput makes this freshly installed node node b of a pair.
type JoinInput struct {
	Bundle hajoin.Bundle
	// WireGuardPrivate is the pair-link key made with the join code (its public
	// half is in the bundle as node b's).
	WireGuardPrivate string
}

// JoinSteps are the names of Join's steps, in order.
var JoinSteps = []string{
	"Check the bundle and this host",
	"Identity, keys and host settings",
	"Network for the pair (transit address, node loopback, pair link)",
	"Database for the pair (MariaDB replica)",
	"HA controller as standby",
	"Data from the active node (first seed)",
	"Summary",
}

func ident(i hajoin.Identity) (Identity, error) {
	p := func(s string) (netip.Addr, error) { return netip.ParseAddr(s) }
	var err error
	out := Identity{ID: i.ID, Hostname: i.Hostname, WireGuardKey: i.WireGuardKey}
	for _, f := range []struct {
		dst *netip.Addr
		s   string
	}{{&out.Management, i.Management}, {&out.Transit, i.Transit}, {&out.Loopback, i.Loopback}, {&out.Link, i.Link}} {
		if *f.dst, err = p(f.s); err != nil {
			return out, err
		}
	}
	return out, nil
}

// Join makes this node node b. The pair link comes up before the database
// restarts; the controller starts as standby, unseeded, and its heartbeats ask
// the active node for the first seed; once the data is here this node is a
// replica. Nothing else starts: the standby's API serves only its standby page.
func (e *Env) Join(ctx context.Context, in JoinInput) error {
	b := in.Bundle
	a, aerr := ident(b.A)
	own, berr := ident(b.B)
	if err := errors.Join(aerr, berr); err != nil {
		return err
	}
	node := Node(own, a)
	if up, err := netip.ParseAddr(b.UpstreamRID); err == nil {
		node.UpstreamRID = up
	}
	steps := []step{
		{name: JoinSteps[0], do: func(ctx context.Context, r *run) error {
			if err := b.Validate(); err != nil {
				return err
			}
			if err := node.Validate(); err != nil {
				return err
			}
			if err := r.mustBeLocal("management", own.Management); err != nil {
				return err
			}
			if pub, err := WireGuardPublic(in.WireGuardPrivate); err != nil || pub != own.WireGuardKey {
				return errors.New("this node's pair-link key is not the one the pair expects: make a new join code and pair again")
			}
			if r.exists(hanode.Path) {
				if cur, err := hanode.Load(r.path(hanode.Path)); err != nil || !sameNode(cur, node) {
					return errors.New("this node belongs to a pair already: leave it first (easymanagerctl ha leave)")
				}
			}
			r.note("node b %s joins node a %s; bundle made %s", own.Management, a.Management, b.Created.Format(time.RFC3339))
			return nil
		}},
		{name: JoinSteps[1], do: func(ctx context.Context, r *run) error {
			if _, err := r.wireGuardKey(in.WireGuardPrivate); err != nil {
				return err
			}
			if _, err := r.nodeYAML(node); err != nil {
				return err
			}
			if err := r.hostSettings(ctx); err != nil {
				return err
			}
			if err := r.pairKey(b.PairKey); err != nil {
				return err
			}
			for name, v := range map[string]string{hadb.SecretRepl: b.ReplPassword, hadb.SecretAdmin: b.AdminPassword} {
				if _, err := r.write(secretFile(hadb.SecretPath(name), []byte(v+"\n"))); err != nil {
					return err
				}
			}
			if err := r.writePin(b.PeerFingerprint); err != nil {
				return err
			}
			return r.kek(ctx, b.KEK)
		}},
		{name: JoinSteps[2], disrupts: "the transit link and OSPF restart once on this node (it serves nothing yet)", do: func(ctx context.Context, r *run) error {
			if err := e.Net.Apply(ctx, b.Network); err != nil {
				return fmt.Errorf("apply the network for the pair: %w", err)
			}
			if err := r.waitAddrs(ctx, "loop0", []netip.Addr{own.Loopback}); err != nil {
				return err
			}
			return r.waitAddrs(ctx, hanode.LinkInterface, []netip.Addr{own.Link})
		}},
		{name: JoinSteps[3], disrupts: "MariaDB restarts on this node (it serves nothing yet)", do: func(ctx context.Context, r *run) error {
			d := e.Data(node)
			changed, err := d.Install(ctx)
			if err != nil {
				return err
			}
			r.note("database configuration for the pair: changed %t", changed)
			if err := d.ProvisionUsers(ctx); err != nil {
				return err
			}
			r.note("replication accounts for node a's link address %s", a.Link)
			return nil
		}},
		{name: JoinSteps[4], do: func(ctx context.Context, r *run) error {
			if changed, err := ha.InitJoining(r.path(ha.StateFile)); err != nil {
				return err
			} else if changed {
				r.note("wrote %s (unseeded, seed requested)", ha.StateFile)
			}
			if err := r.startController(ctx); err != nil {
				return err
			}
			// The API restarts into the standby page (it started as a single
			// node; it also notices on its own, within seconds).
			if _, err := r.cmd(ctx, "systemctl", "restart", APIUnit); err != nil {
				return err
			}
			st, err := r.waitRole(ctx, ha.RoleStandby, ha.RoleFault)
			if err != nil {
				return err
			}
			r.note("the controller publishes role %s (%s)", st.Role, st.Detail)
			return nil
		}},
		{name: JoinSteps[5], do: func(ctx context.Context, r *run) error {
			if err := r.until(ctx, e.wait(e.SeedWait, 30*time.Minute), func() (bool, string, error) {
				s, err := ha.ReadState(r.path(ha.StateFile))
				if err != nil {
					return false, "", err
				}
				if !s.Unseeded {
					return true, "", nil
				}
				why := "node a has not seeded this node yet"
				if st, fresh, err := e.Status(); err == nil && fresh {
					switch {
					case st.Peer.Lost || (st.Peer.SeenLink.IsZero() && st.Peer.SeenMgmt.IsZero()):
						why += ": node a is not heard (pair link, firewall, pair key?)"
					case st.Peer.BadMAC:
						why += ": node a's heartbeats fail authentication (pair keys differ)"
					default:
						why += fmt.Sprintf(": node a is %s", st.Peer.Role)
					}
				}
				return false, why, nil
			}); err != nil {
				return err
			}
			// The pair's users are here now: the first-administrator token this
			// node wrote at its own install is stale.
			_, err := r.remove(SetupTokenFile)
			return err
		}},
		{name: JoinSteps[6], do: func(ctx context.Context, r *run) error {
			r.note("this node is node b of the pair, standby; node a %s is active", a.Management)
			r.note("sign in on the active node: this node serves its standby page only")
			return nil
		}},
	}
	return e.runSteps(ctx, "join", "Join this node to the pair as node b", steps)
}

// kek seals the pair's key-encryption key for this host (the replicated secret
// store is encrypted with it), unless it is the one in place.
func (r *run) kek(ctx context.Context, want string) error {
	if cur, err := r.env.KEK.Read(ctx); err == nil && normalizeKEK(cur) == want {
		clear(cur)
		r.note("the key-encryption key is already the pair's")
		return nil
	}
	if !isHex(want) {
		return errors.New("the bundle's key-encryption key is not hex")
	}
	if err := r.env.KEK.Write(ctx, []byte(want)); err != nil {
		return fmt.Errorf("seal the key-encryption key: %w", err)
	}
	r.note("sealed the pair's key-encryption key for this host")
	return nil
}

func isHex(s string) bool {
	if s == "" || strings.TrimLeft(s, "0123456789abcdefABCDEF") != "" {
		return false
	}
	return true
}
