// Package peeraddr keeps the other node of an EasyManager pair told about this node's management address.
//
// A node file holds the pair's addresses twice: management is this node's own, peer.management is the other node's.
// When a node is re-addressed (System > Network > Management) its own line follows, but the peer's copy stays stale, and
// everything the peer does by that address (the management path of the heartbeat, the links, the release push) goes to
// the old one. So after the confirm the re-addressed node tells its peer over the pair link, which is a WireGuard
// tunnel that only the peer's key can use (the same channel the peer's certificate pin is read over). The peer queues
// a root job that rewrites its peer.management line. Nothing is lost when the peer is down: the announcement is a file
// (Pending) that a loop retries until the peer has taken it, and the HA page lists it as an alert meanwhile.
package peeraddr

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hanode"
)

// Path is the pending announcement under the state directory: the directory the API owns (the root helper writes
// the file after a confirmed re-address; the API removes it once the peer has taken it).
func Path(stateDir string) string { return filepath.Join(stateDir, "ha", "peer-address.json") }

// Pending is an announcement the peer has not taken yet.
type Pending struct {
	// Management is this node's new management address.
	Management string    `json:"management"`
	Since      time.Time `json:"since"`
	Tries      int       `json:"tries"`
	LastTry    time.Time `json:"last_try,omitzero"`
	LastError  string    `json:"last_error,omitempty"`
}

// Read returns the pending announcement; ok is false when there is none.
func Read(stateDir string) (p Pending, ok bool, err error) {
	b, err := os.ReadFile(Path(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, false, fmt.Errorf("%s: %w", Path(stateDir), err)
	}
	return p, p.Management != "", nil
}

// Write replaces the pending announcement atomically.
func Write(stateDir string, p Pending) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	path := Path(stateDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Clear removes the pending announcement.
func Clear(stateDir string) error {
	if err := os.Remove(Path(stateDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Note is the text the HA page shows while the peer has not taken the address ("" when nothing is pending).
func Note(stateDir string) string {
	p, ok, _ := Read(stateDir)
	if !ok {
		return ""
	}
	s := "The other node has not been told this node's new management address " + p.Management + " yet"
	if p.LastError != "" {
		s += " (" + p.LastError + ")"
	}
	return s + ": it keeps trying until the other node answers"
}

// Announcement is what a re-addressed node sends to its peer over the pair link.
type Announcement struct {
	Node       string `json:"node" enum:"a,b" doc:"The sender's node id"`
	Management string `json:"management" format:"ipv4" doc:"The sender's new management address"`
}

// AnnouncementResult is the peer's answer.
type AnnouncementResult struct {
	State string `json:"state" enum:"queued,current" doc:"queued: the node file is being updated; current: it already held this address"`
	Job   string `json:"job,omitempty" required:"false" doc:"The root job that updates the node file"`
}

// Validate checks a request against this node's identity: it must come from the peer and carry a usable address.
func (r Announcement) Validate(n hanode.Node) (netip.Addr, error) {
	if r.Node != string(n.Peer.ID) {
		return netip.Addr{}, fmt.Errorf("node %q is not this node's peer (%s)", r.Node, n.Peer.ID)
	}
	a, err := netip.ParseAddr(r.Management)
	if err != nil || !a.Is4() {
		return a, fmt.Errorf("management %q is not an IPv4 address", r.Management)
	}
	if a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() {
		return a, fmt.Errorf("management %s is not a unicast address", a)
	}
	for _, own := range []netip.Addr{n.Management, n.Transit, n.Loopback, n.Link, n.Peer.Transit, n.Peer.Loopback, n.Peer.Link} {
		if a == own {
			return a, fmt.Errorf("management %s is another address of the pair", a)
		}
	}
	return a, nil
}

var peerBlockRe = regexp.MustCompile(`^peer:\s*(#.*)?$`)
var peerMgmtRe = regexp.MustCompile(`^(\s+management:\s*)\S+(.*)$`)

// SetPeerManagement rewrites the management line inside the "peer:" block of a node file (the one line; the rest and
// the comments stay) and reports whether it changed. An error: there is no such line.
func SetPeerManagement(src string, a netip.Addr) (out string, changed bool, err error) {
	lines := strings.Split(src, "\n")
	in := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t != "" && !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") && !strings.HasPrefix(t, "#") {
			in = peerBlockRe.MatchString(l)
			continue
		}
		if !in {
			continue
		}
		if m := peerMgmtRe.FindStringSubmatch(l); m != nil {
			next := m[1] + a.String() + m[2]
			if next == l {
				return src, false, nil
			}
			lines[i] = next
			return strings.Join(lines, "\n"), true, nil
		}
	}
	return src, false, errors.New("no peer.management line in the node file")
}

// Sender delivers a request to the peer's API over the pair link.
type Sender interface {
	Send(ctx context.Context, link netip.Addr, r Announcement) error
}

// Client is the HTTPS sender. The pair link is WireGuard, so the peer is authenticated by its key and its
// certificate is not checked (the same as the pin read in the node's endpoint record).
type Client struct {
	Port string
	// Insecure sends plain HTTP (development).
	Insecure bool
	// Base overrides the URL (tests): called with the link address.
	Base    func(link netip.Addr) string
	Timeout time.Duration
}

// Send posts the request.
func (c *Client) Send(ctx context.Context, link netip.Addr, r Announcement) error {
	to := c.Timeout
	if to == 0 {
		to = 5 * time.Second
	}
	cl := &http.Client{Timeout: to, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, //nolint:gosec // the pair link authenticates the peer
		DialContext:     (&net.Dialer{Timeout: to / 2}).DialContext,
	}}
	defer cl.CloseIdleConnections()
	base := ""
	switch {
	case c.Base != nil:
		base = c.Base(link)
	case c.Insecure:
		base = "http://" + net.JoinHostPort(link.String(), c.Port)
	default:
		base = "https://" + net.JoinHostPort(link.String(), c.Port)
	}
	body, _ := json.Marshal(r)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/ha/peer-address", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("the other node answered %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
}

// Reconciler retries a pending announcement until the peer has taken it.
type Reconciler struct {
	StateDir string
	// Node reads the node file (nil, nil: a single node).
	Node   func() (*hanode.Node, error)
	Sender Sender
	Now    func() time.Time
	// Interval is the time between tries (default 10 s: about three heartbeats).
	Interval time.Duration
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Step makes one try when an announcement is pending. It reports whether one was pending.
func (r *Reconciler) Step(ctx context.Context) bool {
	p, ok, err := Read(r.StateDir)
	if err != nil || !ok {
		return false
	}
	n, err := r.Node()
	if err != nil {
		return true
	}
	if n == nil { // the node left its pair: nobody to tell
		_ = Clear(r.StateDir)
		return false
	}
	// A node re-addressed again before the peer took the first one announces the address it holds now.
	p.Management = n.Management.String()
	p.Tries++
	p.LastTry = r.now()
	if p.Since.IsZero() {
		p.Since = p.LastTry
	}
	if err := r.Sender.Send(ctx, n.Peer.Link, Announcement{Node: string(n.ID), Management: p.Management}); err != nil {
		p.LastError = err.Error()
		_ = Write(r.StateDir, p)
		return true
	}
	_ = Clear(r.StateDir)
	return true
}

// Run tries every Interval until ctx ends.
func (r *Reconciler) Run(ctx context.Context) {
	d := r.Interval
	if d <= 0 {
		d = 10 * time.Second
	}
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		r.Step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
