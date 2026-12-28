package centrallog

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Facets are the products, nodes, hosts, units and functions the central
// log saw recently (the Logs page's filter suggestions).
type Facets struct {
	Products  []string `json:"products"`
	Nodes     []string `json:"nodes"`
	Hosts     []string `json:"hosts"`
	Units     []string `json:"units"`
	Functions []string `json:"functions"`
	// Since is how far back they go.
	Since time.Time `json:"since"`
}

// facetWindow is how long a value stays listed after it was last seen;
// facetMax bounds the values of one kind.
const (
	facetWindow = 24 * time.Hour
	facetMax    = 2000
)

// facets keeps the values seen, with when, in memory: updated with every
// written batch, seeded from the newest bucket at start.
type facets struct {
	mu   sync.Mutex
	seen [5]map[string]time.Time
}

func (f *facets) add(kind int, v string, t time.Time) {
	if v == "" {
		return
	}
	m := f.seen[kind]
	if m == nil {
		m = map[string]time.Time{}
		f.seen[kind] = m
	}
	if _, ok := m[v]; !ok && len(m) >= facetMax {
		// full: forget the value seen longest ago
		var oldK string
		var oldT time.Time
		for k, at := range m {
			if oldK == "" || at.Before(oldT) {
				oldK, oldT = k, at
			}
		}
		delete(m, oldK)
	}
	if t.After(m[v]) {
		m[v] = t
	}
}

func (f *facets) observe(batch []*Entry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range batch {
		t := e.Received
		f.add(0, e.Product, t)
		f.add(1, e.Node, t)
		f.add(2, e.Host, t)
		f.add(3, e.Unit, t)
		f.add(4, e.Function, t)
	}
}

func (f *facets) list(now time.Time) Facets {
	since := now.Add(-facetWindow)
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [5][]string
	for i, m := range f.seen {
		out[i] = []string{}
		for k, at := range m {
			if at.Before(since) {
				delete(m, k)
				continue
			}
			out[i] = append(out[i], k)
		}
		slices.Sort(out[i])
	}
	return Facets{Products: out[0], Nodes: out[1], Hosts: out[2], Units: out[3], Functions: out[4], Since: since}
}

// seedFacets reads the values of the newest bucket's last day.
func (s *Store) seedFacets(ctx context.Context, f *facets, since time.Time) error {
	bs := s.snapshot()
	if len(bs) == 0 {
		return nil
	}
	b := bs[len(bs)-1]
	rows, err := s.db.QueryContext(ctx, `SELECT product, node, host, unit, function, MAX(received) FROM `+entriesTable(b.Seq)+
		` WHERE received >= ? GROUP BY product, node, host, unit, function LIMIT 20000`, micros(since))
	if noTable(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer rows.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	for rows.Next() {
		var p, n, h, u, fn string
		var at int64
		if err := rows.Scan(&p, &n, &h, &u, &fn, &at); err != nil {
			return err
		}
		t := time.UnixMicro(at).UTC()
		f.add(0, p, t)
		f.add(1, n, t)
		f.add(2, h, t)
		f.add(3, u, t)
		f.add(4, fn, t)
	}
	return rows.Err()
}
