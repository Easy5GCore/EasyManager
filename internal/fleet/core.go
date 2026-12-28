package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// PathCluster is the core's cluster view, under its API base.
const PathCluster = "/api/v1/ha/cluster"

// maxModel caps the core's answer.
const maxModel = 4 << 20

// CoreError is an error answer of the core (its problem document's detail).
type CoreError struct {
	Status int
	Detail string
	// Code is the problem document's code (ha.standby, ha.cluster_switchover...).
	Code string
	// Need is the permission the call needs, for the 403 message.
	Need string
	// Result is the problem document's "result" member, when it has one (the ePDG kit's bucket commands put the
	// controller's own JSON there on a refusal).
	Result json.RawMessage
}

func (e *CoreError) Error() string {
	need := e.Need
	if need == "" {
		need = "ha.read"
	}
	switch e.Status {
	case http.StatusUnauthorized:
		return "the core refused the API token (401): check it is a valid token of the core (a service account token with read access, such as the automation-readonly role)" + detailSuffix(e.Detail)
	case http.StatusForbidden:
		return "the core's token lacks the permission for this call (403: it needs " + need + ")" + detailSuffix(e.Detail)
	case http.StatusNotFound:
		return "the core has no such endpoint (404): is this an EasyOpen5GS core with high availability support?" + detailSuffix(e.Detail)
	case http.StatusServiceUnavailable:
		if e.Code == "ha.standby" {
			return "this core node is the standby of its pair (503): the active node serves it" + detailSuffix(e.Detail)
		}
	}
	return fmt.Sprintf("the core answered %d%s", e.Status, detailSuffix(e.Detail))
}

func detailSuffix(d string) string {
	if d == "" {
		return ""
	}
	return ": " + d
}

// Core reads one core's API through a pinned client.
type Core struct {
	Base  string // https://host:port
	Token string
	HTTP  *http.Client
}

// NewCore returns a client for the core at base, pinned to fingerprint.
func NewCore(base, fingerprint, token string, timeout time.Duration) (*Core, error) {
	hc, err := PinnedClient(fingerprint, timeout)
	if err != nil {
		return nil, err
	}
	return &Core{Base: strings.TrimSuffix(base, "/"), Token: token, HTTP: hc}, nil
}

// do sends one request with the token and decodes a 200 answer into out.
func (c *Core) do(ctx context.Context, method, path string, in, out any, max int64, need string) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if errors.Is(err, ErrFingerprint) {
			return ErrFingerprint
		}
		return fmt.Errorf("reaching the core: %w", scrubURLError(err))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return fmt.Errorf("reading the core's answer: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		var p struct {
			Detail string          `json:"detail"`
			Code   string          `json:"code"`
			Result json.RawMessage `json:"result"`
		}
		_ = json.Unmarshal(raw, &p)
		return &CoreError{Status: resp.StatusCode, Detail: truncate(p.Detail, 200), Code: p.Code, Need: need, Result: p.Result}
	}
	if int64(len(raw)) > max {
		return fmt.Errorf("the core's answer is larger than %d MiB", max>>20)
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("the core's answer is not JSON: %w", err)
	}
	return nil
}

// Cluster reads the core's cluster view (GET /api/v1/ha/cluster).
func (c *Core) Cluster(ctx context.Context) (*cluster.Model, error) {
	var m cluster.Model
	if err := c.do(ctx, http.MethodGet, PathCluster, nil, &m, maxModel, "ha.read"); err != nil {
		return nil, err
	}
	if err := checkModel(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

// PathSwitchover is the core's switchover of any pair.
const PathSwitchover = "/api/v1/ha/cluster/switchover"

// SwitchResult is the core's answer to a switchover (HASwitchoverResult).
type SwitchResult struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason"`
}

// Switchover asks the core to make a node of a pair active
// (POST /api/v1/ha/cluster/switchover, needs ha.write there).
func (c *Core) Switchover(ctx context.Context, pair, node string) (*SwitchResult, error) {
	var r SwitchResult
	in := map[string]string{"pair": pair, "node": node}
	if err := c.do(ctx, http.MethodPost, PathSwitchover, in, &r, 1<<20, "ha.write: the admin role"); err != nil {
		return nil, err
	}
	return &r, nil
}

// PathEpdgSwitchoverKey is where the core keeps the ePDG pair's switchover key, which lets the core's diagrams Make
// Active the ePDG.
const PathEpdgSwitchoverKey = "/api/v1/ha/cluster/epdg/switchover-key"

// PutEpdgSwitchoverKey gives the core the ePDG pair's switchover key (PUT /api/v1/ha/cluster/epdg/switchover-key,
// needs ha.write there): 64 hex characters, the key an ePDG node's GET /api/v1/ha/switchover-key returns.
func (c *Core) PutEpdgSwitchoverKey(ctx context.Context, key string) error {
	return c.do(ctx, http.MethodPut, PathEpdgSwitchoverKey, map[string]string{"key": key}, nil, 1<<20, "ha.write: the admin role")
}

// PathStatus is one core node's HA status.
const PathStatus = "/api/v1/ha/status"

// CoreAlert is one alert of a core node's HA status (HAAlert).
type CoreAlert struct {
	Key   string    `json:"key"`
	Level string    `json:"level"`
	Text  string    `json:"text"`
	Since time.Time `json:"since"`
}

// HAStatus is the part of a core node's HA status EasyManager reads: its
// letter and the alerts it raises.
type HAStatus struct {
	Node   string      `json:"node"`
	Role   string      `json:"role"`
	Alerts []CoreAlert `json:"alerts"`
}

// Status reads the core node's HA status (GET /api/v1/ha/status).
func (c *Core) Status(ctx context.Context) (*HAStatus, error) {
	var s HAStatus
	if err := c.do(ctx, http.MethodGet, PathStatus, nil, &s, maxModel, "ha.read"); err != nil {
		return nil, err
	}
	return &s, nil
}

// checkModel accepts a cluster view of the version EasyManager reads.
func checkModel(m *cluster.Model) error {
	if m.SchemaID != cluster.Schema {
		return fmt.Errorf("the core's cluster view has schema %q; EasyManager reads %s", m.SchemaID, cluster.Schema)
	}
	seen := map[string]bool{}
	for _, p := range m.Pairs {
		if !validKind(p.Kind) {
			return fmt.Errorf("the core's cluster view has a pair of unknown kind %q", p.Kind)
		}
		if seen[p.Kind] {
			return fmt.Errorf("the core's cluster view lists the %s pair twice", p.Kind)
		}
		seen[p.Kind] = true
		for _, n := range p.Nodes {
			if n.ID != "a" && n.ID != "b" {
				return fmt.Errorf("the core's cluster view has a %s node %q (a or b expected)", p.Kind, n.ID)
			}
		}
	}
	if !seen[cluster.KindCore] {
		return errors.New("the core's cluster view has no core pair")
	}
	return nil
}

func validKind(k string) bool {
	for _, x := range cluster.Kinds {
		if k == x {
			return true
		}
	}
	return false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// scrubURLError drops the method and URL net/http wraps a transport error
// in (the URL is shown elsewhere; the error reads better without it).
func scrubURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}
