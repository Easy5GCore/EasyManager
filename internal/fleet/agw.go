package fleet

// The Wi-Fi gateway pair (EasyAGW's management API, easyagw-api): each node is claimed with its own owner code and held
// with its own owner token, exactly like the ePDG, and EasyManager then drives it through its API: status, the site
// settings, the gateway's own config (review, then apply), RadSec certificates, services, logs, backups, HA and upgrade.
// The gateway is EasyManager's to own: nothing of it goes through the packet core (the core may report the pair in its
// cluster view; EasyManager's own reading of the nodes wins while it holds them).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// ErrAgwNodeNotOwned: a Wi-Fi gateway call names a node EasyManager has not claimed.
var ErrAgwNodeNotOwned = errors.New("EasyManager has not claimed this Wi-Fi gateway node: add it on Adopt and Own (Add Product: Wi-Fi Gateway) first")

// agwOwnershipLocked fills the gateway's ownership from its two nodes' claims (s.mu is held). expect is how many nodes
// the gateway has (agwExpected): a single node, once claimed, is the whole gateway.
func (s *Service) agwOwnershipLocked(o *Ownership, expect int) {
	n := 0
	allOK := true
	for i, l := range []string{"a", "b"} {
		if i >= expect {
			break
		}
		on := OwnedNode{Letter: l}
		if st := s.owners[AgwKey(l)]; st != nil {
			n++
			c := st.claimed
			on.Owned, on.Node, on.TokenPrefix, on.Since = true, st.nodeURL, st.prefix, &c
			on.RecordOK, on.RecordError = st.recordErr == "" && st.recordHash != "", st.recordErr
			allOK = allOK && on.RecordOK
			if o.Since == nil {
				o.Since = &c
			}
		}
		o.Nodes = append(o.Nodes, on)
	}
	switch {
	case n >= expect:
		o.State, o.Label, o.RecordOK = OwnerStateOwned, "Owned", allOK
		for _, x := range o.Nodes {
			if x.RecordError != "" {
				o.RecordError = x.RecordError
			}
		}
	case n >= 1:
		o.State, o.Label = OwnerStatePartly, "Partly Owned"
	default:
		o.State, o.Label = OwnerStateNotOwned, "Not Owned"
	}
}

// agwExpected is how many gateway nodes the cluster has: one when the gateway is a single node (the pair is not paired
// and lists one node), else two (also when it is not known yet: a pair is claimed node by node).
func agwExpected(pairs []Pair) int {
	for _, p := range pairs {
		if p.Kind == cluster.KindAGW && !p.Paired && len(p.Nodes) == 1 && p.State != "absent" {
			return 1
		}
	}
	return 2
}

// AgwOwnedNodes are the gateway nodes EasyManager holds, a before b.
func (s *Service) AgwOwnedNodes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, l := range []string{"a", "b"} {
		if s.owners[AgwKey(l)] != nil {
			out = append(out, l)
		}
	}
	return out
}

// agwNode is the owner state of a gateway node (a copy: the token is read under the lock).
func (s *Service) agwNode(letter string) (*ownState, error) {
	if letter != "a" && letter != "b" {
		return nil, &InputError{"the Wi-Fi gateway node is a or b"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.owners[AgwKey(letter)]
	if st == nil {
		return nil, ErrAgwNodeNotOwned
	}
	cp := *st
	return &cp, nil
}

// AgwPathAllowed are the node API paths EasyManager forwards for the console: everything under /api/v1 the node serves
// for its owner, except the owner calls EasyManager makes itself. DELETE only drops a staged certificate (TLS, RadSec).
func AgwPathAllowed(method, path string) bool {
	if !strings.HasPrefix(path, "/api/v1/") || strings.Contains(path, "..") || strings.ContainsAny(path, "?#\\") {
		return false
	}
	rest := strings.TrimPrefix(path, "/api/v1/")
	switch {
	case rest == "owner" || strings.HasPrefix(rest, "owner/") || rest == "health":
		return false
	case method == http.MethodGet, method == http.MethodPost, method == http.MethodPut:
		return true
	case method == http.MethodDelete:
		return rest == "tls/stage" || rest == "radsec/stage" || strings.HasPrefix(rest, "releases/")
	}
	return false
}

// AgwCall calls a gateway node's API with its owner token and decodes a JSON answer.
func (s *Service) AgwCall(ctx context.Context, letter, method, path string, in, out any) error {
	return s.AgwCallTimeout(ctx, letter, method, path, in, out, coreCallTimeout)
}

// AgwCallTimeout is AgwCall for a call the node answers only when its work is done (the pairing's checks and dry run).
func (s *Service) AgwCallTimeout(ctx context.Context, letter, method, path string, in, out any, timeout time.Duration) error {
	st, err := s.agwNode(letter)
	if err != nil {
		return err
	}
	cl, err := st.client(timeout)
	if err != nil {
		return &ReachError{err}
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := cl.do(cctx, method, path, in, out, 16<<20, "the owner token"); err != nil {
		return agwError(err)
	}
	return nil
}

func agwError(err error) error {
	var ce *CoreError
	if errors.As(err, &ce) {
		return &AgwError{Status: ce.Status, Code: ce.Code, Detail: ce.Detail}
	}
	if errors.Is(err, ErrFingerprint) {
		return &ReachError{errors.New("the Wi-Fi gateway node presented another TLS certificate than the one in its owner code: its API certificate was renewed? Release it on the node and claim it again with a new code")}
	}
	return &ReachError{err}
}

// AgwError is an error answer of a gateway node (its problem document).
type AgwError struct {
	Status int
	Code   string
	Detail string
}

func (e *AgwError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("the Wi-Fi gateway node answered %d", e.Status)
	}
	return e.Detail
}

// HTTPStatus and ProblemCode let other packages read the node's answer without importing this one.
func (e *AgwError) HTTPStatus() int     { return e.Status }
func (e *AgwError) ProblemCode() string { return e.Code }

// agwStatusIs says whether err is a node answer with one of the statuses.
func agwStatusIs(err error, codes ...int) bool {
	var ae *AgwError
	if !errors.As(err, &ae) {
		return false
	}
	for _, c := range codes {
		if ae.Status == c {
			return true
		}
	}
	return false
}

// AgwStream sends a request to a gateway node and returns the raw response (a backup is streamed, a log is text). The
// caller closes the body; the status is the node's.
func (s *Service) AgwStream(ctx context.Context, letter, method, path, rawQuery, contentType string, body io.Reader) (*http.Response, error) {
	st, err := s.agwNode(letter)
	if err != nil {
		return nil, err
	}
	cl, err := st.client(0)
	if err != nil {
		return nil, &ReachError{err}
	}
	cl.HTTP.Timeout = 0 // a backup takes as long as it takes; the request context bounds it
	u := cl.Base + path
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cl.Token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return nil, agwError(scrubURLError(err))
	}
	return resp, nil
}

// agwHA is what the switchover needs from a node's GET /api/v1/ha: its role (top level, or the controller's status).
type agwHA struct {
	Paired bool   `json:"paired"`
	Role   string `json:"role"`
	Status struct {
		Role        string `json:"role"`
		Eligible    *bool  `json:"eligible"`
		NotEligible string `json:"not_eligible"`
		Maintenance bool   `json:"maintenance"`
	} `json:"status"`
}

func (h agwHA) role() string {
	if h.Status.Role != "" {
		return h.Status.Role
	}
	return h.Role
}

// agwSwitchover makes node (a or b) the active gateway node through the nodes' own API: the active node's controller
// is asked to hand over (POST /api/v1/ha/switchover, the ePDG kit's call). handled is false when EasyManager holds no
// gateway node (there is no other path: the core does not switch the gateway).
func (s *Service) agwSwitchover(ctx context.Context, node string) (out *SwitchOutcome, handled bool, err error) {
	owned := s.AgwOwnedNodes()
	if len(owned) == 0 {
		return &SwitchOutcome{Accepted: false, Reason: "EasyManager does not own the Wi-Fi gateway: add it on Adopt and Own first", Via: "EasyManager"}, true, nil
	}
	active, roles := "", map[string]string{}
	for _, l := range owned {
		var h agwHA
		if e := s.AgwCall(ctx, l, http.MethodGet, "/api/v1/ha", nil, &h); e != nil {
			continue
		}
		roles[l] = h.role()
		if h.role() == "active" {
			active = l
		}
	}
	if active == node {
		return &SwitchOutcome{Accepted: true, Reason: "node " + node + " is the active Wi-Fi gateway node already", Via: "Wi-Fi gateway node " + active}, true, nil
	}
	// The target's own controller can take the role when the active node does not answer; else the active node hands over.
	via := active
	if via == "" {
		via = node
	}
	if _, ok := roles[via]; !ok && via != node {
		return &SwitchOutcome{Accepted: false, Reason: "the active Wi-Fi gateway node cannot be read", Via: "EasyManager"}, true, nil
	}
	var r SwitchResult
	e := s.AgwCall(ctx, via, http.MethodPost, "/api/v1/ha/switchover", map[string]any{"target": node}, &r)
	switch {
	case agwStatusIs(e, http.StatusNotFound, http.StatusMethodNotAllowed):
		return &SwitchOutcome{Accepted: false, Reason: "the gateway kit on node " + strings.ToUpper(via) + " has no pair controller with a switchover yet (upgrade the kit, then pair the nodes)", Via: "Wi-Fi gateway node " + via}, true, nil
	case agwStatusIs(e, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusServiceUnavailable):
		var ae *AgwError
		errors.As(e, &ae)
		return &SwitchOutcome{Accepted: false, Reason: ae.Detail, Via: "Wi-Fi gateway node " + via}, true, nil
	case e != nil:
		return &SwitchOutcome{Via: "Wi-Fi gateway node " + via}, true, e
	}
	s.mu.Lock()
	s.fastUntil = s.o.Now().Add(followWindow)
	s.mu.Unlock()
	s.PollSoon()
	reason := r.Reason
	if reason == "" {
		reason = "node " + strings.ToUpper(node) + " takes the gateway's address"
	}
	return &SwitchOutcome{Accepted: true, Reason: reason, Via: "Wi-Fi gateway node " + via}, true, nil
}

// decodeLoose decodes raw JSON into out and ignores an error (a node answer missing a field is not fatal here).
func decodeLoose(raw json.RawMessage, out any) {
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, out)
	}
}
