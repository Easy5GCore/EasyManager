package fleet

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// The central log reads every owned core, EasyIMS and EasyDNS node's own
// log through its API about once a second (GET /api/v1/logs?after=cursor),
// standby nodes included, and keeps the ePDG nodes' log shipping pointed at
// EasyManager. These calls serve it.

// productLogTimeout bounds one read of a node's log.
const productLogTimeout = 20 * time.Second

// logClients keeps one pinned client per certificate pin, so the reads
// every second reuse their connection instead of a TLS handshake each.
var logClients sync.Map // pin -> *http.Client

func logClient(pin string) (*http.Client, error) {
	if c, ok := logClients.Load(pin); ok {
		return c.(*http.Client), nil
	}
	c, err := PinnedClient(pin, productLogTimeout)
	if err != nil {
		return nil, err
	}
	got, _ := logClients.LoadOrStore(pin, c)
	return got.(*http.Client), nil
}

// ProductLogs reads a page of a core, EasyIMS or EasyDNS node's own log
// (GET /api/v1/logs?rawQuery) with EasyManager's owner token, on the active
// or the standby node, and returns the node's status and body (at most 32 MiB).
func (s *Service) ProductLogs(ctx context.Context, product, letter, rawQuery string) (int, []byte, error) {
	if letter != "a" && letter != "b" {
		return 0, nil, &InputError{"the node is a or b"}
	}
	seg := product + "-" + letter
	t, err := s.ConsoleTarget(ctx, seg)
	if err != nil {
		return 0, nil, err
	}
	if !t.Known || t.Base == "" || t.Pin == "" {
		return 0, nil, &ReachError{fmt.Errorf("the address and certificate of %s node %s are not known yet", productName(product), strings.ToUpper(letter))}
	}
	s.mu.Lock()
	st := s.owners[product]
	var tok string
	if st != nil {
		tok = st.token
	}
	s.mu.Unlock()
	if tok == "" {
		return 0, nil, &NotOwnedError{Product: product, Needs: product}
	}
	hc, err := logClient(t.Pin)
	if err != nil {
		return 0, nil, &ReachError{err}
	}
	u := strings.TrimSuffix(t.Base, "/") + "/api/v1/logs"
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, &ReachError{scrubURLError(err)}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return resp.StatusCode, nil, &ReachError{scrubURLError(err)}
	}
	return resp.StatusCode, b, nil
}

// OnRelease registers a function called before EasyManager releases a
// product's owner token (product: core, ims, dns, epdg-a, epdg-b), while
// the token still works.
func (s *Service) OnRelease(fn func(ctx context.Context, product string)) {
	s.mu.Lock()
	s.beforeRelease = append(s.beforeRelease, fn)
	s.mu.Unlock()
}

func (s *Service) runBeforeRelease(ctx context.Context, product string) {
	s.mu.Lock()
	fns := slices.Clone(s.beforeRelease)
	s.mu.Unlock()
	for _, fn := range fns {
		fn(ctx, product)
	}
}
