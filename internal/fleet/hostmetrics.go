package fleet

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
)

// Host metrics. The core's Prometheus scrapes its own host's node exporter; every
// other product node scrapes its own, which the core's Prometheus does not see.
// So EasyManager reads the node exporter of each ePDG, IMS and DNS node (each
// serves it as GET /api/v1/metrics/node behind the owner token, the standby node
// too) and its own (on loopback), and pushes the text to both core nodes
// (PUT /api/v1/observability/hosts/{host}, labelled product, pair and node); each
// core serves it to its Prometheus on loopback as the job cluster_hosts. No
// exporter is opened to the network, nothing is written on a host, and no SSH is used.

const (
	// HostMetricsInterval is how often the hosts are read and pushed; the core calls a host stale after 60 s.
	HostMetricsInterval = 10 * time.Second
	hostMetricsTimeout  = 5 * time.Second
	maxHostMetrics      = 8 << 20
	// NodeMetricsPath is the node-exporter relay of the ePDG kit, EasyIMS and EasyDNS.
	NodeMetricsPath = "/api/v1/metrics/node"
	// HostPushPath is the core's host feed.
	HostPushPath = "/api/v1/observability/hosts/"
	// DefaultNodeExporter is EasyManager's own exporter.
	DefaultNodeExporter = "http://127.0.0.1:9100/metrics"
)

// hostFeed is one host to push.
type hostFeed struct {
	name, product, pair, node string
	read                      func(ctx context.Context) ([]byte, error)
}

// feedHosts lists the hosts the core's Prometheus does not scrape: the ePDG, IMS and DNS nodes of the live
// view (each runs its own Prometheus, which the core does not see), and EasyManager itself.
func (s *Service) feedHosts() []hostFeed {
	var out []hostFeed
	s.mu.Lock()
	m := s.live.Model
	adopted := s.cur != nil
	s.mu.Unlock()
	if !adopted {
		return nil
	}
	if m != nil {
		for _, p := range m.Pairs {
			if p.State == "absent" {
				continue
			}
			var read func(letter string) func(ctx context.Context) ([]byte, error)
			switch p.Kind {
			case cluster.KindEPDG:
				read = func(letter string) func(ctx context.Context) ([]byte, error) {
					return func(ctx context.Context) ([]byte, error) {
						resp, err := s.epdgStreamH(ctx, letter, http.MethodGet, NodeMetricsPath, "", "", -1, nil, nil)
						if err != nil {
							return nil, err
						}
						return readMetricsBody(resp)
					}
				}
			case cluster.KindAGW:
				if len(s.AgwOwnedNodes()) == 0 {
					continue
				}
				read = func(letter string) func(ctx context.Context) ([]byte, error) {
					return func(ctx context.Context) ([]byte, error) {
						resp, err := s.AgwStream(ctx, letter, http.MethodGet, NodeMetricsPath, "", "", nil)
						if err != nil {
							return nil, err
						}
						return readMetricsBody(resp)
					}
				}
			case cluster.KindIMS, cluster.KindDNS:
				// EasyIMS and EasyDNS serve the same relay on the active node and, for the owner token, on the standby
				// (their standby scope lists getNodeMetrics, and standbyScope lists the path here). The core nodes
				// are scraped by the core's own Prometheus and are not fed.
				seg := p.Kind
				read = func(letter string) func(ctx context.Context) ([]byte, error) {
					return func(ctx context.Context) ([]byte, error) {
						resp, _, err := s.ProductStream(ctx, seg+"-"+letter, http.MethodGet, NodeMetricsPath, "", "", -1, nil)
						if err != nil {
							return nil, err
						}
						return readMetricsBody(resp)
					}
				}
			default:
				continue
			}
			for _, n := range p.Nodes {
				if n.ID != "a" && n.ID != "b" {
					continue
				}
				out = append(out, hostFeed{name: p.Kind + "-" + n.ID, product: cluster.Products[p.Kind], pair: p.Kind, node: n.ID, read: read(n.ID)})
			}
		}
	}
	url := s.o.NodeExporter
	if url == "" {
		url = DefaultNodeExporter
	}
	out = append(out, hostFeed{name: "manager", product: "EasyManager", read: func(ctx context.Context) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		return readMetricsBody(resp)
	}})
	return out
}

func readMetricsBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("answered %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxHostMetrics))
}

// pushHost sends one host's metrics to a core node ("core-a", "core-b").
func (s *Service) pushHost(ctx context.Context, seg string, h hostFeed, text []byte) error {
	ctx, cancel := context.WithTimeout(ctx, hostMetricsTimeout)
	defer cancel()
	q := url.Values{"product": {h.product}, "pair": {h.pair}, "node": {h.node}}.Encode()
	resp, _, err := s.ProductStream(ctx, seg, http.MethodPut, HostPushPath+h.name, q, "text/plain", int64(len(text)), bytes.NewReader(text))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s answered %d", seg, resp.StatusCode)
	}
	return nil
}

// deleteHost tells a core node to stop serving a host that left the cluster.
func (s *Service) deleteHost(ctx context.Context, seg, name string) {
	ctx, cancel := context.WithTimeout(ctx, hostMetricsTimeout)
	defer cancel()
	resp, _, err := s.ProductStream(ctx, seg, http.MethodDelete, HostPushPath+name, "", "", -1, nil)
	if err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
	}
}

// pushHostMetrics runs one round: read each host, push it to both core nodes.
// pushed remembers the hosts sent before, so a host that left is deleted.
func (s *Service) pushHostMetrics(ctx context.Context, pushed map[string]bool) {
	hosts := s.feedHosts()
	segs := []string{"core-a", "core-b"}
	now := map[string]bool{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, h := range hosts {
		now[h.name] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			rctx, cancel := context.WithTimeout(ctx, hostMetricsTimeout)
			text, err := h.read(rctx)
			cancel()
			if err != nil {
				// A host that cannot be read is not pushed: the core calls it stale after a minute and Prometheus marks it down.
				s.o.Log.Debug("host metrics: reading a host failed", "host", h.name, "err", scrubErr(err))
				return
			}
			for _, seg := range segs {
				if err := s.pushHost(ctx, seg, h, text); err != nil {
					// An older core without the host feed answers 404; a standby that is not owned refuses: neither is worth a warning.
					s.o.Log.Debug("host metrics: pushing failed", "host", h.name, "to", seg, "err", scrubErr(err))
					continue
				}
				mu.Lock()
				pushed[h.name] = true
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	for name := range pushed {
		if !now[name] {
			for _, seg := range segs {
				s.deleteHost(ctx, seg, name)
			}
			delete(pushed, name)
		}
	}
}

func scrubErr(err error) string {
	return strings.ReplaceAll(err.Error(), "\n", " ")
}

// RunHostMetrics pushes the hosts' metrics until ctx ends.
func (s *Service) RunHostMetrics(ctx context.Context) {
	pushed := map[string]bool{}
	t := time.NewTicker(HostMetricsInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.pushHostMetrics(ctx, pushed)
	}
}
