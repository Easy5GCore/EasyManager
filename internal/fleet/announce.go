package fleet

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// AnnounceCallers sends the owner record to every owned product now and waits for each answer: the record carries
// the addresses EasyManager calls from (Identity.Callers), and a product accepts the owner token only from them. It is
// the first step of re-addressing EasyManager (the new address must be known to every product BEFORE the address
// moves), so it returns an error naming every product that did not accept the record; the caller then refuses the change.
// Nothing owned means nothing to tell.
func (s *Service) AnnounceCallers(ctx context.Context) error {
	s.mu.Lock()
	n := len(s.owners)
	for _, st := range s.owners {
		st.recordHash, st.lastTry = "", time.Time{}
	}
	s.mu.Unlock()
	if n == 0 {
		return nil
	}
	s.syncOwners(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	var bad []string
	for _, st := range s.owners {
		if st.recordErr != "" || st.recordAt == nil {
			e := st.recordErr
			if e == "" {
				e = "no answer"
			}
			bad = append(bad, fmt.Sprintf("%s: %s", st.product, e))
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return fmt.Errorf("these products did not accept EasyManager's new addresses: %s", strings.Join(bad, "; "))
	}
	return nil
}
