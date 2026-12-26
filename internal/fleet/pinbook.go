package fleet

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
)

// The pin book: EasyManager pins every node it talks to. The pin it is given
// is a certificate fingerprint, which changes with every renewal. The first
// good connection therefore teaches the node's KEY (SPKI), which the nodes'
// renewals keep; from then on the key is what counts. A deliberate key
// change is staged on the node first: EasyManager records the next key
// (NextSPKI), accepts it next to the current one, and the node's
// activation then promotes it, after which the old key is refused.

// PinStore keeps the book.
type PinStore interface {
	Load(ctx context.Context) (map[string]tlsutil.Pin, error)
	Save(ctx context.Context, key string, p tlsutil.Pin) error
}

// PinBook is the in-memory book over a PinStore.
type PinBook struct {
	store PinStore
	mu    sync.Mutex
	m     map[string]*tlsutil.Pinned
	// Sync makes the saves synchronous (tests).
	Sync bool
}

var pinBook atomic.Pointer[PinBook]

// SetPinBook makes b the book every PinnedClient consults (nil: none).
func SetPinBook(b *PinBook) { pinBook.Store(b) }

// NewPinBook loads the book.
func NewPinBook(ctx context.Context, st PinStore) (*PinBook, error) {
	b := &PinBook{store: st, m: map[string]*tlsutil.Pinned{}}
	rows, err := st.Load(ctx)
	if err != nil {
		return nil, err
	}
	for k, p := range rows {
		b.m[k] = b.wrap(k, p)
	}
	return b, nil
}

func (b *PinBook) wrap(key string, p tlsutil.Pin) *tlsutil.Pinned {
	pn := tlsutil.NewPinned(p, func(np tlsutil.Pin) { b.save(key, np) })
	pn.Err = ErrFingerprint
	return pn
}

func (b *PinBook) save(key string, p tlsutil.Pin) {
	if b.store == nil {
		return
	}
	f := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = b.store.Save(ctx, key, p)
	}
	if b.Sync {
		f()
		return
	}
	go f()
}

// For is the shared pin for the stored fingerprint key (made when new).
func (b *PinBook) For(key string) *tlsutil.Pinned {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p, ok := b.m[key]; ok {
		return p
	}
	p := b.wrap(key, tlsutil.Pin{Fingerprint: key})
	b.m[key] = p
	return p
}

// Pin is what the book knows of a node (the stored fingerprint when it knows nothing more).
func (b *PinBook) Pin(key string) tlsutil.Pin { return b.For(key).Pin() }

// Learn records the key the node announced as staged, and says whether it was new.
func (b *PinBook) Learn(key, nextSPKI, nextFingerprint string) bool {
	p := b.For(key)
	if cur := p.Pin(); cur.NextSPKI == nextSPKI {
		return false
	}
	p.SetNext(nextSPKI, nextFingerprint)
	return true
}

// Forget drops what the book knows of key (the node is gone).
func (b *PinBook) Forget(key string) {
	b.mu.Lock()
	delete(b.m, key)
	b.mu.Unlock()
}

// SQLPinStore keeps the book in the pin_book table.
type SQLPinStore struct{ DB *sql.DB }

// Load reads the table.
func (s SQLPinStore) Load(ctx context.Context) (map[string]tlsutil.Pin, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT pin, fingerprint, spki, next_spki, next_fingerprint, next_since FROM pin_book`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]tlsutil.Pin{}
	for rows.Next() {
		var k string
		var p tlsutil.Pin
		var since sql.NullTime
		if err := rows.Scan(&k, &p.Fingerprint, &p.SPKI, &p.NextSPKI, &p.NextFingerprint, &since); err != nil {
			return nil, err
		}
		p.NextSince = since.Time
		out[k] = p
	}
	return out, rows.Err()
}

// Save writes one row.
func (s SQLPinStore) Save(ctx context.Context, key string, p tlsutil.Pin) error {
	var since any
	if !p.NextSince.IsZero() {
		since = p.NextSince.UTC()
	}
	_, err := s.DB.ExecContext(ctx, `REPLACE INTO pin_book (pin, fingerprint, spki, next_spki, next_fingerprint, next_since, updated_at) VALUES (?,?,?,?,?,?,?)`,
		key, p.Fingerprint, p.SPKI, p.NextSPKI, p.NextFingerprint, since, time.Now().UTC())
	return err
}

// MemPinStore is a PinStore in memory (tests).
type MemPinStore struct {
	mu sync.Mutex
	M  map[string]tlsutil.Pin
}

// Load returns a copy.
func (s *MemPinStore) Load(context.Context) (map[string]tlsutil.Pin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]tlsutil.Pin{}
	for k, v := range s.M {
		out[k] = v
	}
	return out, nil
}

// Save stores one row.
func (s *MemPinStore) Save(_ context.Context, k string, p tlsutil.Pin) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.M == nil {
		s.M = map[string]tlsutil.Pin{}
	}
	s.M[k] = p
	return nil
}
