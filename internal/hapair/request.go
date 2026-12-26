package hapair

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/hajoin"
)

// Actions of a Request.
const (
	ActionPair  = "pair"
	ActionJoin  = "join"
	ActionLeave = "leave"
)

// PairRequest is the form of "Add Second Node" as the API queues it.
type PairRequest struct {
	PeerAddress   string `json:"peer_address" doc:"The new node's management address"`
	PeerPort      int    `json:"peer_port,omitempty" doc:"The new node's web UI port (default 8443)"`
	Code          string `json:"code" doc:"The join code the new node shows"`
	OwnHostname   string `json:"own_hostname,omitempty" doc:"This node's host name (default: the host name)"`
	OwnManagement string `json:"own_management,omitempty" doc:"This node's management address (default: the address the web UI listens on)"`
	OwnTransit    string `json:"own_transit,omitempty" doc:"This node's transit address (default: the network setting)"`
	OwnLoopback   string `json:"own_loopback" doc:"This node's own /32 on loop0, announced into OSPF (not the service /32)"`
	OwnLink       string `json:"own_link,omitempty" doc:"This node's address inside the pair link (default 169.254.59.1)"`
	PeerTransit   string `json:"peer_transit" doc:"The new node's transit address (same transit network, its OSPF router ID)"`
	PeerLoopback  string `json:"peer_loopback" doc:"The new node's own /32 on loop0"`
	PeerLink      string `json:"peer_link,omitempty" doc:"The new node's address inside the pair link (default 169.254.59.2)"`
	Upstream      string `json:"upstream_rid" doc:"The router ID of the pair's upstream router (an OSPF neighbour on the transit)"`
	WebPort       int    `json:"web_port,omitempty" doc:"The web UI port of both nodes (default 8443)"`
}

// JoinRequest is what the joining node's API queues after it opened the
// sealed bundle.
type JoinRequest struct {
	Bundle           hajoin.Bundle `json:"bundle"`
	WireGuardPrivate string        `json:"wireguard_private"`
}

// Request is what the API asks the helper to do.
type Request struct {
	ID     string       `json:"id"`
	Action string       `json:"action"`
	By     string       `json:"by,omitempty"`
	At     time.Time    `json:"at"`
	Pair   *PairRequest `json:"pair,omitempty"`
	Join   *JoinRequest `json:"join,omitempty"`
	Force  bool         `json:"force,omitempty"`
}

// Exchange is the directory the API and the root helper meet in
// (/var/lib/easymanager/ha): the request in, the progress out.
type Exchange struct{ Dir string }

// ErrBusy: a request waits for the helper or one is running.
var ErrBusy = errors.New("a high-availability request is already waiting for the helper or running")

// RequestPath, ProgressPath and the join record's directory.
func (x Exchange) RequestPath() string  { return filepath.Join(x.Dir, "request.json") }
func (x Exchange) ProgressPath() string { return filepath.Join(x.Dir, "progress.json") }

// Submit queues a request (the path unit starts the helper). A request is
// refused while another waits or the last progress is still running.
func (x Exchange) Submit(r Request, now time.Time) (Request, error) {
	if err := os.MkdirAll(x.Dir, 0o750); err != nil {
		return r, err
	}
	if _, err := os.Lstat(x.RequestPath()); err == nil {
		return r, ErrBusy
	}
	if p, ok, _ := ReadProgress(x.ProgressPath()); ok && p.State == StateRunning && now.Sub(p.Updated) < 10*time.Minute {
		return r, ErrBusy
	}
	var id [6]byte
	_, _ = rand.Read(id[:])
	r.ID, r.At = hex.EncodeToString(id[:]), now.UTC()
	b, _ := json.Marshal(r)
	tmp := x.RequestPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return r, err
	}
	return r, os.Rename(tmp, x.RequestPath())
}

// Take reads and removes the waiting request (the helper).
func (x Exchange) Take() (*Request, error) {
	f, err := os.Open(x.RequestPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b, rerr := io.ReadAll(io.LimitReader(f, 4<<20))
	f.Close()
	_ = os.Remove(x.RequestPath())
	if rerr != nil {
		return nil, rerr
	}
	var r Request
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("request.json: %w", err)
	}
	return &r, nil
}

// Waiting reports a request the helper has not taken yet.
func (x Exchange) Waiting() bool {
	_, err := os.Lstat(x.RequestPath())
	return err == nil
}

// Progress is the progress of the last command.
func (x Exchange) Progress() (Progress, bool, error) { return ReadProgress(x.ProgressPath()) }

func parse(what, s string) (netip.Addr, error) {
	a, err := netip.ParseAddr(s)
	if err != nil || !a.Is4() {
		return a, fmt.Errorf("%s %q is not an IPv4 address", what, s)
	}
	return a, nil
}

// PairInput turns the form into the pairing's input.
func (p PairRequest) Input() (PairInput, error) {
	var in PairInput
	var errs []error
	get := func(what, s string) netip.Addr {
		a, err := parse(what, s)
		errs = append(errs, err)
		return a
	}
	pm := get("the new node's management address", p.PeerAddress)
	in.Own = Identity{ID: "a", Hostname: p.OwnHostname, Management: get("this node's management address", p.OwnManagement),
		Transit: get("this node's transit address", p.OwnTransit), Loopback: get("this node's loopback", p.OwnLoopback), Link: get("this node's pair-link address", p.OwnLink)}
	in.Peer = Identity{ID: "b", Management: pm, Transit: get("the new node's transit address", p.PeerTransit),
		Loopback: get("the new node's loopback", p.PeerLoopback), Link: get("the new node's pair-link address", p.PeerLink)}
	in.Upstream = get("the upstream router's ID", p.Upstream)
	in.Code, in.WebPort = p.Code, p.WebPort
	in.PeerBase = PeerBase(p.PeerAddress, p.PeerPort)
	return in, joinErrs(errs)
}

func joinErrs(errs []error) error {
	var out []error
	for _, e := range errs {
		if e != nil {
			out = append(out, e)
		}
	}
	return errors.Join(out...)
}

// Process runs the request the API queued: it takes it, runs it with env
// (whose Sink writes the progress file) and returns its error.
func Process(ctx context.Context, x Exchange, env *Env) error {
	rq, err := x.Take()
	if err != nil || rq == nil {
		return err
	}
	env.Sink = FileSink{Path: x.ProgressPath()}
	switch rq.Action {
	case ActionPair:
		if rq.Pair == nil {
			return errors.New("a pair request without its form")
		}
		in, err := rq.Pair.Input()
		if err != nil {
			env.Sink.Put(failed(rq, ActionPair, err, env))
			return err
		}
		return env.Pair(ctx, in)
	case ActionJoin:
		if rq.Join == nil {
			return errors.New("a join request without its bundle")
		}
		return env.Join(ctx, JoinInput{Bundle: rq.Join.Bundle, WireGuardPrivate: rq.Join.WireGuardPrivate})
	case ActionLeave:
		return env.Leave(ctx, LeaveInput{Force: rq.Force})
	}
	return fmt.Errorf("unknown action %q", rq.Action)
}

// failed is a progress for a request that could not even start.
func failed(rq *Request, kind string, err error, env *Env) Progress {
	now := env.now()
	return Progress{ID: rq.ID, Kind: kind, Title: "Not started", State: StateFailed, Error: err.Error(), Started: now, Updated: now, Steps: []StepState{}, Log: []string{err.Error()}}
}
