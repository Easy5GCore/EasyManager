package centrallog

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// ErrQueueFull: the writer is behind and the entries were dropped.
var ErrQueueFull = errors.New("the central log is behind: entries dropped")

// ErrDiskFull: the disk is nearly full and the entries were dropped.
var ErrDiskFull = errors.New("the disk holding the central log is nearly full: entries dropped")

// Writer batches inserts: entries from every source are written in one
// transaction every flushEvery (or every flushMax entries), then handed to
// the live feed.
type writer struct {
	store *Store
	in    chan item
	log   *slog.Logger
	// onCommit sees every committed batch (the live feed, the shippers).
	onCommit func([]*Entry)
	// diskLow says the disk is too full to write (checked by the service).
	diskLow atomic.Bool
	// written and dropped count entries.
	written, dropped atomic.Int64
}

type item struct {
	entries []*Entry
	state   map[string]string
	done    chan error
}

const (
	flushEvery = 200 * time.Millisecond
	flushMax   = 5000
	queueItems = 4096
)

func newWriter(st *Store, log *slog.Logger, onCommit func([]*Entry)) *writer {
	return &writer{store: st, in: make(chan item, queueItems), log: log, onCommit: onCommit}
}

// Append queues entries without waiting; false when the queue is full (they
// are dropped and counted).
func (w *writer) Append(entries []*Entry, state map[string]string) bool {
	select {
	case w.in <- item{entries: entries, state: state}:
		return true
	default:
		w.dropped.Add(int64(len(entries)))
		return false
	}
}

// AppendWait queues entries and waits until they (and the state) are
// written.
func (w *writer) AppendWait(ctx context.Context, entries []*Entry, state map[string]string) error {
	done := make(chan error, 1)
	select {
	case w.in <- item{entries: entries, state: state, done: done}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Run writes until ctx ends (what is queued then is written first).
func (w *writer) Run(ctx context.Context) {
	var batch []item
	n := 0
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	flush := func() {
		if len(batch) == 0 {
			return
		}
		var entries []*Entry
		state := map[string]string{}
		for _, it := range batch {
			entries = append(entries, it.entries...)
			for k, v := range it.state {
				state[k] = v
			}
		}
		var err error
		if w.diskLow.Load() && len(entries) > 0 {
			err = ErrDiskFull
			w.dropped.Add(int64(len(entries)))
			entries = nil
			// the positions still move: what was read is dropped, not read again
			err2 := w.store.insert(context.WithoutCancel(ctx), nil, state)
			if err2 != nil {
				err = errors.Join(err, err2)
			}
		} else {
			err = w.store.insert(context.WithoutCancel(ctx), entries, state)
			if err != nil {
				w.dropped.Add(int64(len(entries)))
				w.log.Warn("central log: writing entries failed", "entries", len(entries), "err", err)
			} else {
				w.written.Add(int64(len(entries)))
			}
		}
		for _, it := range batch {
			if it.done != nil {
				it.done <- err
			}
		}
		if err == nil && len(entries) > 0 && w.onCommit != nil {
			w.onCommit(entries)
		}
		batch, n = batch[:0], 0
	}
	for {
		select {
		case <-ctx.Done():
			for {
				select {
				case it := <-w.in:
					batch = append(batch, it)
				default:
					flush()
					return
				}
			}
		case it := <-w.in:
			if len(batch) == 0 {
				timer.Reset(flushEvery)
			}
			batch = append(batch, it)
			n += len(it.entries)
			if n >= flushMax || it.done != nil && len(w.in) == 0 {
				timer.Stop()
				flush()
			}
		case <-timer.C:
			flush()
		}
	}
}

// feed fans committed entries out to the live subscribers. A subscriber
// that is behind loses entries (counted as skipped) instead of holding
// anyone up.
type feed struct {
	mu   sync.Mutex
	subs map[*subscription]struct{}
}

type subscription struct {
	c       chan []*Entry
	skipped atomic.Int64
}

func (f *feed) subscribe(buf int) *subscription {
	s := &subscription{c: make(chan []*Entry, buf)}
	f.mu.Lock()
	if f.subs == nil {
		f.subs = map[*subscription]struct{}{}
	}
	f.subs[s] = struct{}{}
	f.mu.Unlock()
	return s
}

func (f *feed) unsubscribe(s *subscription) {
	f.mu.Lock()
	delete(f.subs, s)
	f.mu.Unlock()
}

func (f *feed) publish(batch []*Entry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for s := range f.subs {
		select {
		case s.c <- batch:
		default:
			s.skipped.Add(int64(len(batch)))
		}
	}
}
