package hapair

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/Easy5GCore/EasyCore-HA/ospfview"
)

// ReqID is a request id made from the clock and some randomness.
func ReqID(now time.Time) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%d-%s", now.Unix(), hex.EncodeToString(b[:]))
}

// NewWireGuardKey returns a new WireGuard private key (base64, clamped as
// `wg genkey` makes it) and its public key.
func NewWireGuardKey() (private, public string, err error) {
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		return "", "", err
	}
	k[0] &= 248
	k[31] = (k[31] & 127) | 64
	private = base64.StdEncoding.EncodeToString(k[:])
	public, err = WireGuardPublic(private)
	return private, public, err
}

// ParseWireGuardKey decodes a WireGuard key (32 bytes, base64).
func ParseWireGuardKey(s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != 32 {
		return nil, errors.New("want 32 bytes in base64 (44 characters), as `wg pubkey` prints")
	}
	return b, nil
}

// WireGuardPublic is the public key of a private key (base64 both).
func WireGuardPublic(private string) (string, error) {
	b, err := ParseWireGuardKey(private)
	if err != nil {
		return "", err
	}
	k, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// NewPairKey returns a new heartbeat key: 32 random bytes as 64 hex characters.
func NewPairKey() (string, error) {
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(k[:]), nil
}

// Node is own's node identity with peer as its peer.
func Node(own, peer Identity) hanode.Node {
	return hanode.Node{
		ID: hanode.ID(own.ID), Hostname: own.Hostname, Management: own.Management, Transit: own.Transit,
		Loopback: own.Loopback, Link: own.Link,
		Peer: hanode.Peer{ID: hanode.ID(peer.ID), Hostname: peer.Hostname, Management: peer.Management, Transit: peer.Transit,
			Loopback: peer.Loopback, Link: peer.Link, WireGuardKey: peer.WireGuardKey},
	}
}

// Identity is one node of the pair with typed addresses.
type Identity struct {
	ID           string
	Hostname     string
	Management   netip.Addr
	Transit      netip.Addr
	Loopback     netip.Addr
	Link         netip.Addr
	WireGuardKey string
}

// marshalNode is node.yaml's content.
func marshalNode(n hanode.Node) ([]byte, error) {
	if err := n.Validate(); err != nil {
		return nil, err
	}
	b, err := yaml.Marshal(n)
	if err != nil {
		return nil, err
	}
	return append([]byte("# EasyManager high availability: this node's identity in its pair.\n"+
		"# Written by easymanagerctl ha; the authority for this node's own addresses.\n"), b...), nil
}

// wireGuardKey makes sure this node has its WireGuard key and returns the
// public key. given is the key to install when none is there (a private key
// made earlier, with the join code).
func (r *run) wireGuardKey(given string) (string, error) {
	if b, err := r.read(hanode.WireGuardKeyFile); err == nil && given == "" {
		pub, err := WireGuardPublic(string(b))
		if err != nil {
			return "", fmt.Errorf("%s: %w", hanode.WireGuardKeyFile, err)
		}
		if _, err := r.write(file{path: hanode.WireGuardKeyFile, data: b, mode: 0o640, group: WireGuardGroup}); err != nil {
			return "", err
		}
		return pub, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	priv := given
	if priv == "" {
		var err error
		if priv, _, err = NewWireGuardKey(); err != nil {
			return "", err
		}
	}
	if _, err := r.write(file{path: hanode.WireGuardKeyFile, data: []byte(strings.TrimSpace(priv) + "\n"), mode: 0o640, group: WireGuardGroup}); err != nil {
		return "", err
	}
	return WireGuardPublic(priv)
}

// nodeYAML writes the node identity. An existing, different identity is
// refused: the node belongs to another pair.
func (r *run) nodeYAML(n hanode.Node) (bool, error) {
	b, err := marshalNode(n)
	if err != nil {
		return false, err
	}
	if cur, err := hanode.Load(r.path(hanode.Path)); err == nil {
		if !sameNode(cur, n) {
			return false, fmt.Errorf("%s already holds another identity (node %s, peer %s): this node belongs to a pair already", hanode.Path, cur.ID, cur.Peer.Management)
		}
	} else if !errors.Is(err, hanode.ErrNotPaired) {
		return false, fmt.Errorf("%s: %w", hanode.Path, err)
	}
	// Readable by the API (its group owns /etc/easymanager): no secrets.
	return r.write(file{path: hanode.Path, data: b, mode: 0o644})
}

func sameNode(a, b hanode.Node) bool {
	ab, _ := yaml.Marshal(a)
	bb, _ := yaml.Marshal(b)
	return string(ab) == string(bb)
}

// pairKey makes sure the pair key exists (a new one, or the given one).
func (r *run) pairKey(given string) error {
	if given != "" {
		_, err := r.write(secretFile(ha.PairKeyFile, []byte(given+"\n")))
		return err
	}
	if b, err := r.read(ha.PairKeyFile); err == nil && len(strings.TrimSpace(string(b))) == 64 {
		_, err := r.write(secretFile(ha.PairKeyFile, b))
		return err
	}
	k, err := NewPairKey()
	if err != nil {
		return err
	}
	_, err = r.write(secretFile(ha.PairKeyFile, []byte(k+"\n")))
	return err
}

// secretFile is a root-only file under /etc/easymanager/ha.
func secretFile(path string, data []byte) file {
	return file{path: path, data: data, mode: 0o600, dirMode: 0o700}
}

// hostSettings writes the softdog and unattended-upgrades files and loads the
// softdog (it arms only once the controller opens it).
func (r *run) hostSettings(ctx context.Context) error {
	for _, f := range []file{
		{path: SoftdogLoadFile, data: []byte(softdogLoad), mode: 0o644},
		{path: SoftdogOptionsFile, data: []byte(softdogOptions), mode: 0o644},
		{path: NoAutoUpgradeFile, data: []byte(noAutoUpgrade), mode: 0o644},
	} {
		if _, err := r.write(f); err != nil {
			return err
		}
	}
	if r.exists("/sys/module/softdog") {
		r.note("the softdog is loaded")
		return nil
	}
	if _, err := r.cmd(ctx, "modprobe", "softdog"); err != nil {
		r.note("the softdog is not loaded yet (%v): the HA controller's unit loads it when it starts", err)
	}
	return nil
}

// waitAddrs waits until iface carries every address of want.
func (r *run) waitAddrs(ctx context.Context, iface string, want []netip.Addr) error {
	return r.until(ctx, r.env.wait(r.env.LinkWait, 20*time.Second), func() (bool, string, error) {
		have, err := r.env.LinkAddrs(iface)
		if err != nil {
			return false, fmt.Sprintf("%s: %v", iface, err), nil
		}
		for _, a := range want {
			if !slices.Contains(have, a) {
				return false, fmt.Sprintf("%s lacks %s", iface, a), nil
			}
		}
		return true, "", nil
	})
}

// startController enables the controller and starts it when it is not running
// (a running controller is left alone: it reads its state at start).
func (r *run) startController(ctx context.Context) error {
	if _, err := r.cmd(ctx, "systemctl", "enable", ControllerUnit); err != nil {
		return err
	}
	if out, _ := r.query(ctx, "systemctl", "is-active", ControllerUnit); strings.TrimSpace(out) == "active" {
		r.note("%s is running", ControllerUnit)
		return nil
	}
	_, err := r.cmd(ctx, "systemctl", "start", ControllerUnit)
	return err
}

// waitRole waits until the controller publishes one of roles.
func (r *run) waitRole(ctx context.Context, roles ...ha.Role) (ha.Status, error) {
	var st ha.Status
	err := r.until(ctx, r.env.wait(r.env.ControllerWait, 45*time.Second), func() (bool, string, error) {
		s, fresh, err := r.env.Status()
		if err != nil || !fresh {
			return false, "the controller's status (" + ha.StatusFile + ") is not published yet", nil
		}
		st = s
		if slices.Contains(roles, s.Role) {
			return true, "", nil
		}
		why := "role " + string(s.Role)
		if s.Detail != "" {
			why += ": " + s.Detail
		}
		return false, why, nil
	})
	return st, err
}

// errNoLSDB: the OSPF database could not be read.
var errNoLSDB = errors.New("cannot read the OSPF database (the pair decides from it: FRR must run)")

// routingCheck reads this node's OSPF database and walks it from this node.
// It fails on a floating /32 that a router outside the pair announces: such a
// router would hold the pair's address whatever the pair does. attached
// reports whether the walk reaches n's upstream router.
func (r *run) routingCheck(ctx context.Context, n hanode.Node, floating []netip.Addr) (attached bool, err error) {
	rj, err := r.query(ctx, "vtysh", "-c", "show ip ospf database router json")
	if err != nil {
		return false, fmt.Errorf("%w: %v", errNoLSDB, err)
	}
	nj, err := r.query(ctx, "vtysh", "-c", "show ip ospf database network json")
	if err != nil {
		return false, fmt.Errorf("%w: %v", errNoLSDB, err)
	}
	db, err := ospfview.ParseLSDB(rj, nj)
	if err != nil {
		return false, fmt.Errorf("%w: %v", errNoLSDB, err)
	}
	set := make(map[netip.Addr]bool, len(floating))
	for _, a := range floating {
		set[a] = true
	}
	a := ha.Assess(db, n.Transit, n.Peer.Transit, n.UpstreamRID, set)
	if len(a.Foreign) > 0 {
		var b strings.Builder
		for i, h := range a.Foreign {
			if i > 0 {
				b.WriteString("; ")
			}
			fmt.Fprintf(&b, "router %s announces %v", h.Router, h.Addrs)
		}
		return false, fmt.Errorf("a router outside the pair announces the pair's floating address (%s): remove it there first (the pair never takes over an address another router holds)", b.String())
	}
	return a.Attached, nil
}
