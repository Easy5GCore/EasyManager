package fleet

import (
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
}

func (e *CoreError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "the core refused the API token (401): check it is a valid token of the core (a service account token with read access, such as the automation-readonly role)" + detailSuffix(e.Detail)
	case http.StatusForbidden:
		return "the core's token lacks the permission to read the cluster view (403: it needs ha.read)" + detailSuffix(e.Detail)
	case http.StatusNotFound:
		return "the core has no cluster view (404 on " + PathCluster + "): is this an EasyOpen5GS core with high availability support?"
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

// Cluster reads the core's cluster view (GET /api/v1/ha/cluster).
func (c *Core) Cluster(ctx context.Context) (*cluster.Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+PathCluster, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if errors.Is(err, ErrFingerprint) {
			return nil, ErrFingerprint
		}
		return nil, fmt.Errorf("reaching the core: %w", scrubURLError(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModel+1))
	if err != nil {
		return nil, fmt.Errorf("reading the core's answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var p struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(body, &p)
		return nil, &CoreError{Status: resp.StatusCode, Detail: truncate(p.Detail, 200)}
	}
	if len(body) > maxModel {
		return nil, errors.New("the core's cluster view is larger than 4 MiB")
	}
	var m cluster.Model
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("the core's cluster view is not JSON: %w", err)
	}
	if err := checkModel(&m); err != nil {
		return nil, err
	}
	return &m, nil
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
