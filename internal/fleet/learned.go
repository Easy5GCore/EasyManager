package fleet

import (
	"context"
	"strings"
	"time"
)

// peerRefreshEvery is the least time between two asks of one product's
// claimed node for its pair's nodes after a miss, so a node that is down does
// not slow every call.
const peerRefreshEvery = 30 * time.Second

// learn remembers the address and pin a product vouched for, in memory and
// in the learned_nodes table (so a restart keeps it).
func (s *Service) learn(ctx context.Context, product, letter, base, pin string) {
	s.mu.Lock()
	s.learned[product+"-"+letter] = learnedNode{base, pin}
	s.mu.Unlock()
	if s.o.DB == nil {
		return
	}
	if _, err := s.o.DB.ExecContext(ctx, `REPLACE INTO learned_nodes (product, letter, base, pin, updated_at) VALUES (?,?,?,?,?)`,
		product, letter, base, pin, s.o.Now().UTC()); err != nil {
		s.o.Log.Warn("cluster: a learned node could not be stored", "product", product, "node", letter, "err", err)
	}
}

// unlearn drops what was learned about one node (letter) or, with letter
// "", about a whole product ("" product: everything).
func (s *Service) unlearn(ctx context.Context, product, letter string) {
	s.mu.Lock()
	for k := range s.learned {
		switch {
		case product == "", letter == "" && strings.HasPrefix(k, product+"-"), k == product+"-"+letter:
			delete(s.learned, k)
		}
	}
	s.mu.Unlock()
	if s.o.DB == nil {
		return
	}
	var err error
	switch {
	case product == "":
		_, err = s.o.DB.ExecContext(ctx, `DELETE FROM learned_nodes`)
	case letter == "":
		_, err = s.o.DB.ExecContext(ctx, `DELETE FROM learned_nodes WHERE product = ?`, product)
	default:
		_, err = s.o.DB.ExecContext(ctx, `DELETE FROM learned_nodes WHERE product = ? AND letter = ?`, product, letter)
	}
	if err != nil {
		s.o.Log.Warn("cluster: learned nodes could not be dropped", "product", product, "node", letter, "err", err)
	}
}

// loadLearned reads the stored nodes (at start).
func (s *Service) loadLearned(ctx context.Context) {
	if s.o.DB == nil {
		return
	}
	rows, err := s.o.DB.QueryContext(ctx, `SELECT product, letter, base, pin FROM learned_nodes`)
	if err != nil {
		s.o.Log.Warn("cluster: learned nodes could not be read", "err", err)
		return
	}
	defer rows.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for rows.Next() {
		var p, l, base, pin string
		if err := rows.Scan(&p, &l, &base, &pin); err == nil {
			s.learned[p+"-"+l] = learnedNode{base, pin}
		}
	}
}

// peerRefresh asks the claimed node of a product, directly (it may be the
// standby, which still answers GET /owner/nodes to the owner token), for the
// pair's nodes. It runs at most once per peerRefreshEvery per product.
func (s *Service) peerRefresh(ctx context.Context, st *ownState) {
	now := s.o.Now()
	s.mu.Lock()
	if last, ok := s.peerTry[st.product]; ok && now.Sub(last) < peerRefreshEvery {
		s.mu.Unlock()
		return
	}
	s.peerTry[st.product] = now
	s.mu.Unlock()
	s.mu.Lock()
	cl, err := st.client(s.o.Timeout)
	s.mu.Unlock()
	if err != nil {
		return
	}
	if err := s.refreshPeersWith(ctx, st, cl); err != nil {
		s.o.Log.Debug("cluster: the claimed node did not list its pair", "product", st.product, "err", err)
	}
}
