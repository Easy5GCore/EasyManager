package hapair

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/hajoin"
	"github.com/Easy5GCore/EasyManager/internal/hanet"
)

// PairInput adds a second node to this live single node: it becomes node a.
type PairInput struct {
	// Own is this node (id a); Peer the node that joins (id b), reached at PeerBase.
	Own, Peer Identity
	// OwnHostname and PeerHostname are the nodes' host names (the peer's is
	// what it reports).
	// PeerBase is https://host:port of the joining node's web UI.
	PeerBase string
	// Code is the join code the new node shows.
	Code string
	// Upstream is the router ID of the pair's upstream router (the router the
	// OSPF walk must reach).
	Upstream netip.Addr
	// WebPort is the port both nodes serve their web UI on.
	WebPort int
}

// PairSteps are the names of Pair's steps, in order.
var PairSteps = []string{
	"Check both nodes and the routers",
	"Identity, keys and host settings",
	"The service /32 to /run (before anything removes it)",
	"Network for the pair (node loopback, pair link, OSPF cost)",
	"Database for the pair (MariaDB binary log)",
	"HA controller, resuming as active",
	"Send the pair's secrets to the new node",
	"Wait for the new node (join and first seed)",
	"Summary",
}

// Check is one pre-flight check and its outcome.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// serviceAddr is the floating service /32 of the network settings.
func serviceAddr(n appconfig.Network) (netip.Addr, error) {
	p, err := netip.ParsePrefix(n.Normalized().ServiceAddress)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("network.service_address: %w", err)
	}
	return p.Addr(), nil
}

// validateInput checks the addresses of a pairing against this node's network.
func validateInput(in PairInput, n appconfig.Network) error {
	n = n.Normalized()
	if n.Mode != appconfig.NetworkL3 {
		return errors.New("a pair needs the L3 network: set it up first (System > Network): the nodes decide from their OSPF database")
	}
	svc, err := serviceAddr(n)
	if err != nil {
		return err
	}
	tp, err := n.TransitPrefix()
	if err != nil {
		return fmt.Errorf("network.transit.address: %w", err)
	}
	if !tp.Contains(in.Peer.Transit) {
		return fmt.Errorf("the new node's transit address %s is not in the transit network %s: both nodes sit on the same one", in.Peer.Transit, tp.Masked())
	}
	own := Node(in.Own, in.Peer)
	own.UpstreamRID = in.Upstream
	if err := own.Validate(); err != nil {
		return err
	}
	for name, a := range map[string]netip.Addr{"loopback": in.Own.Loopback, "peer loopback": in.Peer.Loopback} {
		if a == svc {
			return fmt.Errorf("the %s address is the service /32 %s: a node's own loopback differs from the address that floats", name, svc)
		}
		if tp.Contains(a) {
			return fmt.Errorf("the %s address %s is inside the transit network: use an address from the service network", name, a)
		}
	}
	if in.Peer.Transit == in.Upstream || in.Own.Transit == in.Upstream {
		return errors.New("the upstream router is another router, not one of the pair's nodes")
	}
	if in.Own.Management == in.Peer.Management {
		return errors.New("the new node has the same management address as this node")
	}
	return nil
}

// Preflight runs the checks of a pairing without changing anything: the
// addresses, the new node's proof of the join code (no secret is sent), its
// version and the routers.
func (e *Env) Preflight(ctx context.Context, in PairInput) []Check {
	r := &run{env: e, rep: newReporter(e, "pair", "check", nil)}
	var out []Check
	add := func(name string, err error, ok string) bool {
		c := Check{Name: name, OK: err == nil, Detail: ok}
		if err != nil {
			c.Detail = err.Error()
		}
		out = append(out, c)
		return err == nil
	}
	n, err := e.Net.Effective()
	if !add("This node's network", err, "L3: transit and service /32 are set") {
		return out
	}
	if err := validateInput(in, n); !add("The addresses", err, "node a, node b, the pair link and the upstream router are consistent") {
		return out
	}
	add("This node's addresses", errors.Join(r.mustBeLocal("management", in.Own.Management), r.mustBeLocal("transit", in.Own.Transit)), "management and transit are on this host")
	if h, err := e.Peer(in.PeerBase, in.Code).Hello(ctx); add("The new node and its join code", err, "the new node proved it knows the code") {
		if h.Version != e.Version && e.Version != "" {
			add("Same version", fmt.Errorf("the new node runs %s, this node %s: install the same version on both", h.Version, e.Version), "")
		} else {
			add("Same version", nil, "both run "+e.Version)
		}
	}
	peer := in.Peer
	peer.WireGuardKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	node := Node(in.Own, peer)
	node.UpstreamRID = in.Upstream
	svc, _ := serviceAddr(n)
	attached, err := r.routingCheck(ctx, node, []netip.Addr{svc})
	switch {
	case err != nil:
		add("The routers", err, "")
	case !attached:
		add("The routers", fmt.Errorf("the OSPF walk from this node does not reach the upstream router %s: check its router ID and the adjacency", in.Upstream), "")
	default:
		add("The routers", nil, "attached to the upstream router "+in.Upstream.String()+"; no router outside the pair announces the service /32")
	}
	return out
}

// Pair adds the second node: this live single node becomes node a of the
// pair while it keeps serving. The service /32 is written under /run (and
// the active marker created) before anything takes it out of the persistent
// file, so it never flaps; MariaDB restarts once; the controller then resumes
// as active (a node a with no peer stays active: every rule that demotes an
// active node needs a live, healthy peer); last, the new node gets the pair's
// secrets and joins.
func (e *Env) Pair(ctx context.Context, in PairInput) error {
	own, peer := in.Own, in.Peer
	own.ID, peer.ID = "a", "b"
	in.Own, in.Peer = own, peer
	var (
		node  hanode.Node
		net0  appconfig.Network
		svc   netip.Addr
		hello hajoin.HelloResponse
	)
	client := e.Peer(in.PeerBase, in.Code)
	steps := []step{
		{name: PairSteps[0], do: func(ctx context.Context, r *run) (err error) {
			if net0, err = e.Net.Effective(); err != nil {
				return err
			}
			if err = validateInput(in, net0); err != nil {
				return err
			}
			if svc, err = serviceAddr(net0); err != nil {
				return err
			}
			if err := errors.Join(r.mustBeLocal("management", own.Management), r.mustBeLocal("transit", own.Transit)); err != nil {
				return err
			}
			if r.exists(hanode.Path) {
				if st, fresh, err := e.Status(); err == nil && fresh && st.Role != ha.RoleActive {
					return fmt.Errorf("this node is %s in its pair: adding a node converts a single node that serves", st.Role)
				}
				r.note("this node already has an identity: a re-run goes on from where it stopped")
			}
			if hello, err = client.Hello(ctx); err != nil {
				return fmt.Errorf("the new node at %s: %w", in.PeerBase, err)
			}
			if e.Version != "" && hello.Version != e.Version {
				return fmt.Errorf("the new node runs EasyManager %s and this node %s: install the same version on both", hello.Version, e.Version)
			}
			peer.WireGuardKey, peer.Hostname = hello.PublicKey, hello.Hostname
			in.Peer = peer
			node = Node(own, peer)
			node.UpstreamRID = in.Upstream
			attached, err := r.routingCheck(ctx, node, []netip.Addr{svc})
			if err != nil {
				return err
			}
			if !attached {
				return fmt.Errorf("the walk from this node's router-LSA does not reach the upstream router %s: check its router ID and the adjacency", in.Upstream)
			}
			r.note("the new node %s (%s) proved the join code; attached to the upstream router %s; no router outside the pair announces %s", hello.Hostname, hello.Version, in.Upstream, svc)
			return nil
		}},
		{name: PairSteps[1], do: func(ctx context.Context, r *run) error {
			pub, err := r.wireGuardKey("")
			if err != nil {
				return err
			}
			own.WireGuardKey = pub
			node = Node(own, peer)
			node.UpstreamRID = in.Upstream
			if err := r.hostSettings(ctx); err != nil {
				return err
			}
			if err := r.pairKey(""); err != nil {
				return err
			}
			if _, err = r.nodeYAML(node); err != nil {
				return err
			}
			return r.writePin(hello.Fingerprint)
		}},
		{name: PairSteps[2], disrupts: "nothing: the address stays on svc0 (the drop-in carries exactly the address the file carries)", do: func(ctx context.Context, r *run) error {
			return r.markActive(svc)
		}},
		{name: PairSteps[3], disrupts: "the transit link and OSPF restart once (a few seconds of lost routes); the service /32 stays on svc0", do: func(ctx context.Context, r *run) error {
			n := net0
			n.Loopback = netip.PrefixFrom(own.Loopback, 32).String()
			if err := e.Net.Apply(ctx, n); err != nil {
				return fmt.Errorf("apply the network for the pair: %w", err)
			}
			if err := r.waitAddrs(ctx, "loop0", []netip.Addr{own.Loopback}); err != nil {
				return err
			}
			if err := r.waitAddrs(ctx, hanode.LinkInterface, []netip.Addr{own.Link}); err != nil {
				return err
			}
			return r.waitAddrs(ctx, hanet.Link, []netip.Addr{svc})
		}},
		{name: PairSteps[4], disrupts: "MariaDB restarts once (a few seconds): the web UI retries", do: func(ctx context.Context, r *run) error {
			d := e.Data(node)
			if err := d.EnsureSecrets(ctx); err != nil {
				return err
			}
			changed, err := d.Install(ctx)
			if err != nil {
				return err
			}
			r.note("database configuration for the pair: changed %t", changed)
			if err := d.ProvisionUsers(ctx); err != nil {
				return err
			}
			r.note("replication accounts for the new node's link address %s", peer.Link)
			if err := d.Promote(ctx, true); err != nil {
				return err
			}
			r.note("MariaDB writable (this node alone until the new node is seeded)")
			return nil
		}},
		{name: PairSteps[5], disrupts: "nothing goes down: the controller finds the active marker and resumes as active", do: func(ctx context.Context, r *run) error {
			if changed, err := ha.InitAdopted(r.path(ha.StateFile)); err != nil {
				return err
			} else if changed {
				r.note("wrote %s (term 1, last active)", ha.StateFile)
			}
			if err := r.startController(ctx); err != nil {
				return err
			}
			st, err := r.waitRole(ctx, ha.RoleActive)
			if err != nil {
				return err
			}
			r.note("the controller publishes role %s, term %d", st.Role, st.Term)
			return nil
		}},
		{name: PairSteps[6], do: func(ctx context.Context, r *run) error {
			b, err := e.bundle(ctx, r, in, own, peer, net0)
			if err != nil {
				return err
			}
			if _, err := client.HelloAccept(ctx, b); err != nil {
				return fmt.Errorf("send the pair to the new node: %w", err)
			}
			r.note("the new node accepted the sealed bundle (the join code works once)")
			return nil
		}},
		{name: PairSteps[7], do: func(ctx context.Context, r *run) error {
			last := ""
			return r.until(ctx, e.wait(e.PeerWait, 45*time.Minute), func() (bool, string, error) {
				var p Progress
				if err := client.Progress(ctx, &p); err != nil {
					return false, "the new node does not answer yet: " + err.Error(), nil
				}
				if p.State == StateFailed {
					return false, "", fmt.Errorf("the new node failed: %s (see its System > High Availability page)", p.Error)
				}
				step := "starting"
				for _, s := range p.Steps {
					if s.State == StateRunning {
						step = s.Name
					}
				}
				if p.State == StateDone {
					return true, "", nil
				}
				if step != last {
					last = step
				}
				return false, "the new node: " + step, nil
			})
		}},
		{name: PairSteps[8], do: func(ctx context.Context, r *run) error {
			r.note("this node is node a, active; node b (%s) is the standby", peer.Management)
			r.note("the owned products get both nodes' addresses at the next poll: check the cluster page")
			return nil
		}},
	}
	return e.runSteps(ctx, "pair", "Add the second node: convert this node into node a of a pair", steps)
}

// markActive records the active role (term 1: cost 60000 - 1) and creates the
// marker and the drop-in with the service /32, as the controller's
// activation does. A marker in place is left alone (the controller owns both
// once it runs).
func (r *run) markActive(svc netip.Addr) error {
	if _, err := r.write(file{path: hanet.DropinPath(hanode.NetworkDropinDir), data: []byte(hanet.DropinContent(svc)), mode: 0o644}); err != nil {
		return err
	}
	if r.exists(hanode.ActiveMarker) {
		r.note("unchanged %s (the node is marked active)", hanode.ActiveMarker)
		return nil
	}
	b, _ := json.Marshal(hanode.Applied{Active: true, Cost: ha.FloatingCost(1)})
	if _, err := r.write(file{path: hanode.AppliedFile, data: append(b, '\n'), mode: 0o644}); err != nil {
		return err
	}
	_, err := r.write(file{path: hanode.ActiveMarker, data: []byte(r.env.now().Format(time.RFC3339) + "\n"), mode: 0o644})
	return err
}

// bundle makes the joining node's bundle from this node's secrets.
func (e *Env) bundle(ctx context.Context, r *run, in PairInput, own, peer Identity, n appconfig.Network) (hajoin.Bundle, error) {
	pk, err := r.read(ha.PairKeyFile)
	if err != nil {
		return hajoin.Bundle{}, fmt.Errorf("the pair key: %w", err)
	}
	repl, err := r.read(hadb.SecretPath(hadb.SecretRepl))
	if err != nil {
		return hajoin.Bundle{}, fmt.Errorf("the replication password: %w", err)
	}
	adm, err := r.read(hadb.SecretPath(hadb.SecretAdmin))
	if err != nil {
		return hajoin.Bundle{}, fmt.Errorf("the administration password: %w", err)
	}
	kek, err := e.KEK.Read(ctx)
	if err != nil {
		return hajoin.Bundle{}, fmt.Errorf("the key-encryption key: %w", err)
	}
	defer clear(kek)
	nb := n.Normalized()
	fp := ""
	if e.Fingerprint != nil {
		fp, _ = e.Fingerprint()
	}
	tp, _ := nb.TransitPrefix()
	nb.Transit.Address = netip.PrefixFrom(peer.Transit, tp.Bits()).String()
	nb.Loopback = netip.PrefixFrom(peer.Loopback, 32).String()
	ident := func(i Identity) hajoin.Identity {
		return hajoin.Identity{ID: i.ID, Hostname: i.Hostname, Management: i.Management.String(), Transit: i.Transit.String(),
			Loopback: i.Loopback.String(), Link: i.Link.String(), WireGuardKey: i.WireGuardKey}
	}
	port := in.WebPort
	if port == 0 {
		port = DefaultWebPort
	}
	return hajoin.Bundle{Created: e.now(), PairKey: strings.TrimSpace(string(pk)), KEK: normalizeKEK(kek),
		ReplPassword: strings.TrimSpace(string(repl)), AdminPassword: strings.TrimSpace(string(adm)),
		A: ident(own), B: ident(peer), UpstreamRID: in.Upstream.String(), Network: nb, WebPort: port, PeerFingerprint: fp}, nil
}

// normalizeKEK is the key-encryption key as hex text.
func normalizeKEK(b []byte) string {
	s := strings.TrimSpace(string(b))
	if _, err := hex.DecodeString(s); err == nil {
		return s
	}
	return hex.EncodeToString(b)
}

// PeerBase builds https://host:port for a management address.
func PeerBase(host string, port int) string {
	if port == 0 {
		port = DefaultWebPort
	}
	return "https://" + net.JoinHostPort(host, fmt.Sprint(port))
}
