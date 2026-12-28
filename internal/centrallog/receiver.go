package centrallog

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultSyslogPort is the receiver's TCP port (plain syslog, from the ePDG
// nodes' rsyslog).
const DefaultSyslogPort = 5514

// Receiver limits.
const (
	maxConnsTotal   = 64
	maxConnsPerNode = 8
	idleTimeout     = 15 * time.Minute
	recvBatch       = 500
	recvFlush       = 100 * time.Millisecond
)

// receiver is the syslog listener: TCP, LF-framed or octet-counted, RFC
// 3164 or RFC 5424. Only the cluster's syslog nodes may send (lookup); any
// other address is dropped at once and counted.
type receiver struct {
	log *slog.Logger
	// lookup maps a sender's address to its source.
	lookup func(netip.Addr) (Source, bool)
	// out takes the entries of one source.
	out func(src Source, entries []*Entry)
	reg *registry
	now func() time.Time

	conns    atomic.Int64
	refused  atomic.Int64
	mu       sync.Mutex
	perNode  map[string]int
	lastWarn time.Time
}

// Refused counts connections from addresses that are not syslog sources.
func (r *receiver) Refused() int64 { return r.refused.Load() }

func (r *receiver) serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			return err
		}
		ap, _ := netip.ParseAddrPort(c.RemoteAddr().String())
		src, ok := r.lookup(ap.Addr().Unmap())
		if !ok {
			r.refused.Add(1)
			r.warnRefused(ap.Addr().Unmap())
			_ = c.Close()
			continue
		}
		if !r.admit(src.ID) {
			r.reg.rejected(src.ID, 1)
			_ = c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer r.leave(src.ID)
			r.handle(ctx, c, src)
		}()
	}
}

// warnRefused logs a refused sender at most once a minute.
func (r *receiver) warnRefused(a netip.Addr) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := r.now(); now.Sub(r.lastWarn) > time.Minute {
		r.lastWarn = now
		r.log.Warn("central log: syslog connection refused: the address is not an ePDG node of the cluster", "from", a.String(), "refused_total", r.refused.Load())
	}
}

func (r *receiver) admit(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.perNode == nil {
		r.perNode = map[string]int{}
	}
	if r.conns.Load() >= maxConnsTotal || r.perNode[id] >= maxConnsPerNode {
		return false
	}
	r.perNode[id]++
	r.conns.Add(1)
	r.reg.conn(id, 1, r.now())
	return true
}

func (r *receiver) leave(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.perNode[id]--
	r.conns.Add(-1)
	r.reg.conn(id, -1, r.now())
}

func (r *receiver) handle(ctx context.Context, c net.Conn, src Source) {
	defer c.Close()
	var mu, outMu sync.Mutex // outMu keeps the batches in order
	var batch []*Entry
	flush := func() {
		outMu.Lock()
		defer outMu.Unlock()
		mu.Lock()
		b := batch
		batch = nil
		mu.Unlock()
		if len(b) > 0 {
			r.out(src, b)
		}
	}
	done := make(chan struct{})
	defer func() {
		close(done)
		flush()
	}()
	// entries are passed on every recvFlush (or every recvBatch entries) by
	// the reader; this ticker covers a sender that went quiet mid-batch
	go func() {
		t := time.NewTicker(recvFlush)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				_ = c.Close()
				return
			case <-done:
				return
			case <-t.C:
				flush()
			}
		}
	}()
	br := bufio.NewReaderSize(c, 64<<10)
	for {
		_ = c.SetReadDeadline(time.Now().Add(idleTimeout))
		msg, truncated, err := readFrame(br, maxFrame)
		if err != nil {
			if errors.Is(err, errFrame) {
				r.reg.rejected(src.ID, 1)
				r.reg.failed(src.ID, "unreadable syslog framing: the connection was closed", r.now())
			}
			return
		}
		now := r.now()
		m := parseSyslog(msg, now)
		e := m.toEntry(src, now, truncated)
		mu.Lock()
		batch = append(batch, e)
		full := len(batch) >= recvBatch
		mu.Unlock()
		if full {
			flush()
		}
	}
}
