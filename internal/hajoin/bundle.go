package hajoin

import (
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
)

// Identity is one node of the pair as the pairing knows it.
type Identity struct {
	ID           string `json:"id" enum:"a,b"`
	Hostname     string `json:"hostname"`
	Management   string `json:"management" doc:"The node's own management address (its web UI and API)"`
	Transit      string `json:"transit" doc:"The node's address on the OSPF transit network (its router ID)"`
	Loopback     string `json:"loopback" doc:"The node's own /32 on loop0, announced into OSPF"`
	Link         string `json:"link" doc:"The node's address inside the pair link (ha0), never announced"`
	WireGuardKey string `json:"wireguard_public_key"`
}

// Bundle is what node a seals for the joining node b: the pair's shared
// secrets and everything b needs to be its own node.
type Bundle struct {
	Created time.Time `json:"created"`
	// PairKey authenticates the heartbeats (64 hex characters).
	PairKey string `json:"pair_key"`
	// KEK is the key-encryption key that opens the secrets in the replicated
	// database (hex); node b seals it for itself (systemd-creds).
	KEK string `json:"kek"`
	// ReplPassword and AdminPassword are the MariaDB replication and
	// administration accounts' passwords.
	ReplPassword  string   `json:"repl_password"`
	AdminPassword string   `json:"admin_password"`
	A             Identity `json:"a"`
	B             Identity `json:"b"`
	// UpstreamRID is the router ID of the upstream router both nodes attach to.
	UpstreamRID string `json:"upstream_rid"`
	// Network is node b's own network settings (its transit address and
	// loopback; the same service /32 and service networks).
	Network appconfig.Network `json:"network"`
	// PeerFingerprint is node a's HTTPS certificate fingerprint (node b records it as the pin of its peer).
	PeerFingerprint string `json:"peer_fingerprint,omitempty"`
	// WebPort is the port both nodes serve the web UI and API on.
	WebPort int `json:"web_port"`
}

// Validate checks a bundle.
func (b Bundle) Validate() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if len(b.PairKey) != 64 {
		bad("pair_key: want 64 hex characters")
	}
	if len(b.KEK) < 32 {
		bad("kek is missing")
	}
	if b.ReplPassword == "" || b.AdminPassword == "" {
		bad("the database passwords are missing")
	}
	if b.A.ID != "a" || b.B.ID != "b" {
		bad("the bundle is for a pair of a and b")
	}
	for name, a := range map[string]string{"a.management": b.A.Management, "a.transit": b.A.Transit, "a.loopback": b.A.Loopback, "a.link": b.A.Link,
		"b.management": b.B.Management, "b.transit": b.B.Transit, "b.loopback": b.B.Loopback, "b.link": b.B.Link, "upstream_rid": b.UpstreamRID} {
		if x, err := netip.ParseAddr(a); err != nil || !x.Is4() {
			bad("%s %q is not an IPv4 address", name, a)
		}
	}
	if b.A.WireGuardKey == "" || b.B.WireGuardKey == "" {
		bad("both nodes' WireGuard public keys are required")
	}
	if b.Network.Mode != appconfig.NetworkL3 {
		bad("the pair needs the L3 network (network.mode l3)")
	}
	return errors.Join(errs...)
}
