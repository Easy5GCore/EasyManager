package fleet

// The ePDG pair (EasyCore-ePDG's management API, easycore-epdg-api): each node
// is claimed with its own owner code and held with its own owner token, like
// the core and EasyIMS, and EasyManager then drives it through its API:
// status, settings, services, logs, backups, HA, upgrade, certificates.
// Make Active runs the node's own switchover; an ePDG that is not (fully)
// owned keeps going through the packet core, which holds the switchover key.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
)

// ErrEpdgNodeNotOwned: an ePDG call names a node EasyManager has not claimed.
var ErrEpdgNodeNotOwned = errors.New("EasyManager has not claimed this ePDG node: adopt it on the Adopt and Own page first")

// epdgOwnershipLocked fills the ePDG's ownership from its two nodes' claims (s.mu is held).
//
// expect is how many nodes the ePDG has (epdgExpected): one node, once
// claimed, is the whole ePDG, so it reads Owned, not Partly Owned.
func (s *Service) epdgOwnershipLocked(o *Ownership, expect int) {
	n := 0
	allOK := true
	for i, l := range []string{"a", "b"} {
		if i >= expect {
			break
		}
		on := OwnedNode{Letter: l}
		if st := s.owners[EpdgKey(l)]; st != nil {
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
		o.State, o.Label = OwnerStateThroughCore, "Through Core"
	}
}

// epdgExpected is how many ePDG nodes the cluster has: one for a single
// node (the pair is not paired and lists one node), else two (also when the
// ePDG is not known yet: a pair is claimed node by node).
func epdgExpected(pairs []Pair) int {
	for _, p := range pairs {
		if p.Kind == cluster.KindEPDG && !p.Paired && len(p.Nodes) == 1 && p.State != "absent" {
			return 1
		}
	}
	return 2
}

// ownersOnly keeps the owner states whose key keep accepts.
func ownersOnly(m map[string]*ownState, keep func(string) bool) map[string]*ownState {
	out := map[string]*ownState{}
	for k, v := range m {
		if keep(k) {
			out[k] = v
		}
	}
	return out
}

// epdgNode is the owner state of an ePDG node (a copy: the token is read under the lock).
func (s *Service) epdgNode(letter string) (*ownState, error) {
	if letter != "a" && letter != "b" {
		return nil, &InputError{"the ePDG node is a or b"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.owners[EpdgKey(letter)]
	if st == nil {
		return nil, ErrEpdgNodeNotOwned
	}
	cp := *st
	return &cp, nil
}

// epdgAllowed are the node API paths EasyManager forwards for the console (GET reads, POST/PUT writes).
// Everything under /api/v1 the node serves for its owner, except the owner calls EasyManager makes itself.
func EpdgPathAllowed(method, path string) bool {
	if !strings.HasPrefix(path, "/api/v1/") || strings.Contains(path, "..") || strings.ContainsAny(path, "?#\\") {
		return false
	}
	rest := strings.TrimPrefix(path, "/api/v1/")
	switch {
	case rest == "owner" || strings.HasPrefix(rest, "owner/") || rest == "health":
		return false
	case method == http.MethodGet:
		return true
	case method == http.MethodPost || method == http.MethodPut:
		return true
	case method == http.MethodDelete:
		// a staged release bundle is deleted (the node refuses its installed and previous ones)
		return strings.HasPrefix(rest, "releases/")
	}
	return false
}

// EpdgCall calls an ePDG node's API with its owner token and decodes a JSON answer.
func (s *Service) EpdgCall(ctx context.Context, letter, method, path string, in, out any) error {
	st, err := s.epdgNode(letter)
	if err != nil {
		return err
	}
	cl, err := st.client(coreCallTimeout)
	if err != nil {
		return &ReachError{err}
	}
	cctx, cancel := context.WithTimeout(ctx, coreCallTimeout)
	defer cancel()
	if err := cl.do(cctx, method, path, in, out, 8<<20, "the owner token"); err != nil {
		return epdgError(err)
	}
	return nil
}

func epdgError(err error) error {
	var ce *CoreError
	if errors.As(err, &ce) {
		return &EpdgError{Status: ce.Status, Code: ce.Code, Detail: ce.Detail, Result: ce.Result}
	}
	if errors.Is(err, ErrFingerprint) {
		return &ReachError{errors.New("the ePDG node presented another TLS certificate than the one in its owner code: its API certificate was renewed? Release it on the node and claim it again with a new code")}
	}
	return &ReachError{err}
}

// EpdgError is an error answer of an ePDG node (its problem document).
type EpdgError struct {
	Status int
	Code   string
	Detail string
	// Result is the node's "result" member of the problem document (a refused bucket command's controller JSON).
	Result json.RawMessage
}

func (e *EpdgError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("the ePDG node answered %d", e.Status)
	}
	return e.Detail
}

// EpdgStream sends a request to an ePDG node and returns the raw response (a backup is streamed, an upload is
// forwarded). The caller closes the body. The status is returned as it is: it is the node's answer.
func (s *Service) EpdgStream(ctx context.Context, letter, method, path, rawQuery, contentType string, body io.Reader) (*http.Response, error) {
	return s.epdgStreamH(ctx, letter, method, path, rawQuery, contentType, -1, body, nil)
}

// epdgStreamH is EpdgStream with a known length and extra request headers (a release upload carries its sha256).
func (s *Service) epdgStreamH(ctx context.Context, letter, method, path, rawQuery, contentType string, length int64, body io.Reader, hdr http.Header) (*http.Response, error) {
	st, err := s.epdgNode(letter)
	if err != nil {
		return nil, err
	}
	cl, err := st.client(0)
	if err != nil {
		return nil, &ReachError{err}
	}
	cl.HTTP.Timeout = 0 // a backup or an upload takes as long as it takes; the request context bounds it
	u := cl.Base + path
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if body != nil && length >= 0 {
		req.ContentLength = length
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+cl.Token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return nil, epdgError(scrubURLError(err))
	}
	return resp, nil
}

// epdgPush uploads a release bundle from the store to an ePDG node (POST /api/v1/releases): the node checks the
// sha256 (and a signature, when the bundle has one) before it stages it. A bundle staged by an earlier run is fine.
func (s *Service) epdgPush(ctx context.Context, node string, rel *relstore.Release, store *relstore.Store) error {
	f, _, err := store.Open(rel.ID)
	if err != nil {
		return err
	}
	defer f.Close()
	hdr := http.Header{}
	hdr.Set("X-Release-SHA256", rel.SHA256)
	resp, err := s.epdgStreamH(ctx, node, http.MethodPost, "/api/v1/releases", "", "application/gzip", rel.Size, f, hdr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 == 2 {
		return nil
	}
	var pd struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(raw, &pd)
	if resp.StatusCode == http.StatusConflict && strings.Contains(strings.ToLower(pd.Detail), "already") {
		return nil
	}
	return &EpdgError{Status: resp.StatusCode, Detail: truncate(pd.Detail, 300)}
}

type epdgRole struct {
	Role   string `json:"role"`
	Paired bool   `json:"paired"`
}

// epdgSwitchover makes node (a or b) the active ePDG node through the nodes' own API. handled is false when EasyManager
// does not hold the active node (the caller goes through the core, which holds the switchover key).
func (s *Service) epdgSwitchover(ctx context.Context, node string) (out *SwitchOutcome, handled bool, err error) {
	active := ""
	for _, l := range []string{"a", "b"} {
		var r epdgRole
		if e := s.EpdgCall(ctx, l, http.MethodGet, "/api/v1/status", nil, &r); e != nil {
			continue
		}
		if r.Role == "active" {
			active = l
		}
	}
	if active == "" {
		return nil, false, nil
	}
	if active == node {
		return &SwitchOutcome{Accepted: true, Reason: "node " + node + " is the active ePDG node already", Via: "ePDG node " + active}, true, nil
	}
	var r SwitchResult
	if e := s.EpdgCall(ctx, active, http.MethodPost, "/api/v1/ha/switchover", map[string]any{}, &r); e != nil {
		var ee *EpdgError
		if errors.As(e, &ee) && ee.Status == http.StatusConflict {
			return &SwitchOutcome{Accepted: false, Reason: ee.Detail, Via: "ePDG node " + active}, true, nil
		}
		return &SwitchOutcome{Via: "ePDG node " + active}, true, e
	}
	s.mu.Lock()
	s.fastUntil = s.o.Now().Add(followWindow)
	s.mu.Unlock()
	s.PollSoon()
	return &SwitchOutcome{Accepted: true, Reason: r.Reason, Via: "ePDG node " + active}, true, nil
}

// HTTPStatus and ProblemCode let the history service read the node's answer without importing this package.
func (e *EpdgError) HTTPStatus() int     { return e.Status }
func (e *EpdgError) ProblemCode() string { return e.Code }
