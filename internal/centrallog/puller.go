package centrallog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Node is one node of the cluster as the central log sees it.
type Node struct {
	Product  string // core, ims, dns or epdg
	Letter   string // a or b
	Hostname string
	Role     string
	// Management is the node's management address; Addresses are every
	// address it may send from (management, transit, loopback).
	Management string
	Addresses  []string
	// Owned: EasyManager holds the node's owner token (the API can be used).
	Owned bool
	// NotOwnedNote says why a node is not owned (shown on its source).
	NotOwnedNote string
}

// Pull settings: every product node is read every pullEvery; a read that
// returns a full page is followed at once by the next one (catching up),
// up to pullPagesMax pages per round.
const (
	pullEvery    = time.Second
	pullLimit    = 2000
	pullFirst    = 500
	pullPagesMax = 25
	// SystemFunction is the products' catch-all function: the node's whole
	// journal (every unit, the kernel, everything no other function names).
	SystemFunction = "system"
)

// productEntry is one entry of a product's GET /api/v1/logs page.
type productEntry struct {
	TS       time.Time `json:"ts"`
	Cursor   string    `json:"cursor"`
	Unit     string    `json:"unit"`
	Kernel   bool      `json:"kernel"`
	Priority int       `json:"priority"`
	Facility int       `json:"facility"`
	Ident    string    `json:"ident"`
	PID      string    `json:"pid"`
	Message  string    `json:"message"`
	Function string    `json:"function"`
}

type productPage struct {
	Entries     []productEntry `json:"entries"`
	NewerCursor string         `json:"newer_cursor"`
	More        bool           `json:"more"`
}

// problemDetail reads the detail of a problem answer.
func problemDetail(status int, body []byte) string {
	var p struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(body, &p)
	d := p.Detail
	if d == "" {
		d = p.Title
	}
	if d == "" {
		d = http.StatusText(status)
	}
	return fmt.Sprintf("the node answered %d: %s", status, trunc(d, 300))
}

func (pe *productEntry) entry(n Node, received time.Time) *Entry {
	e := &Entry{Time: pe.TS.UTC(), Received: received, Product: n.Product, Node: n.Letter, Host: n.Hostname,
		Priority: pe.Priority, Message: pe.Message, Function: pe.Function, Fields: map[string]string{}}
	if e.Priority < 0 || e.Priority > 7 {
		e.Priority = 6
	}
	e.Unit = strings.TrimSuffix(pe.Unit, ".service")
	switch {
	case e.Unit != "":
	case pe.Kernel || pe.Ident == "kernel":
		e.Unit = "kernel"
	default:
		e.Unit = pe.Ident
	}
	if e.Function == "" {
		e.Function = SystemFunction
	}
	if pe.Ident != "" {
		e.Fields["ident"] = pe.Ident
	}
	if pe.PID != "" {
		e.Fields["pid"] = pe.PID
	}
	if pe.Facility >= 0 && pe.Facility <= 23 {
		e.Fields["facility"] = FacilityName(pe.Facility)
	}
	if pe.Kernel {
		e.Fields["kernel"] = "1"
	}
	return e
}

// puller reads one product node's central log.
type puller struct {
	s    *Service
	id   string
	kick chan struct{}
	stop context.CancelFunc
	// node is the node as last listed (set by the service's reconcile).
	node func() Node
}

func cursorKey(id string) string { return "cursor:" + id }

func (p *puller) run(ctx context.Context) {
	s := p.s
	cursor, _ := s.store.State(ctx, cursorKey(p.id))
	fn := SystemFunction
	t := time.NewTicker(pullEvery)
	defer t.Stop()
	for ctx.Err() == nil {
		n := p.node()
		for pages := 0; pages < pullPagesMax && ctx.Err() == nil; pages++ {
			more, next, nextFn, err := p.round(ctx, n, cursor, fn)
			fn = nextFn
			if err != nil {
				s.reg.failed(p.id, err.Error(), s.now())
				break
			}
			cursor = next
			if !more {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-p.kick:
		}
	}
}

// round reads one page after cursor and stores it with the new cursor.
func (p *puller) round(ctx context.Context, n Node, cursor, fn string) (more bool, next, nextFn string, err error) {
	s := p.s
	q := url.Values{}
	if fn != "" {
		q.Set("fn", fn)
	}
	if cursor != "" {
		q.Set("after", cursor)
		q.Set("limit", strconv.Itoa(pullLimit))
	} else {
		q.Set("limit", strconv.Itoa(pullFirst))
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	status, body, err := s.o.Fleet.ProductLogs(cctx, n.Product, n.Letter, q.Encode())
	cancel()
	if err != nil {
		return false, cursor, fn, err
	}
	lower := strings.ToLower(string(body))
	switch {
	case status == http.StatusOK:
	case status == http.StatusUnprocessableEntity && fn == SystemFunction && strings.Contains(lower, "function"):
		// a node of an earlier version has no catch-all function: read what it has (its own services)
		s.reg.note(p.id, "This node's version reads only its own services into the central log; update it to send its whole journal.")
		return true, cursor, "", nil
	case cursor != "" && (status == http.StatusUnprocessableEntity || status == http.StatusBadRequest || status == http.StatusBadGateway) && strings.Contains(lower, "cursor"):
		// the saved position is gone (the node's journal was vacuumed, or the node was rebuilt): start again at its newest entries
		s.reg.note(p.id, "The node no longer had EasyManager's last position in its journal; reading resumed at its newest entries (entries in between may be missing).")
		_ = s.store.DeleteState(ctx, cursorKey(p.id))
		return true, "", fn, nil
	case status == http.StatusServiceUnavailable && strings.Contains(lower, "standby"):
		return false, cursor, fn, fmt.Errorf("the node is the standby and its version does not serve its log to EasyManager yet: update it")
	default:
		return false, cursor, fn, fmt.Errorf("%s", problemDetail(status, body))
	}
	var page productPage
	if err := json.Unmarshal(body, &page); err != nil {
		return false, cursor, fn, fmt.Errorf("reading the node's log page: %w", err)
	}
	now := s.now()
	entries := make([]*Entry, 0, len(page.Entries))
	for i := range page.Entries {
		entries = append(entries, page.Entries[i].entry(n, now))
	}
	next = page.NewerCursor
	if next == "" && len(page.Entries) > 0 {
		next = page.Entries[len(page.Entries)-1].Cursor
	}
	if next == "" {
		next = cursor
	}
	state := map[string]string{}
	if next != "" {
		state[cursorKey(p.id)] = next
	}
	if err := s.w.AppendWait(ctx, entries, state); err != nil {
		s.reg.dropped(p.id, len(entries))
		if errors.Is(err, ErrDiskFull) {
			// the position moved on (the entries are dropped, not read again)
			s.reg.failed(p.id, err.Error(), now)
			return false, next, fn, nil
		}
		return false, cursor, fn, fmt.Errorf("storing the node's entries: %w", err)
	}
	s.reg.contact(p.id, now)
	if len(entries) > 0 {
		s.reg.received(p.id, len(entries), now)
	}
	// a first read (no cursor) takes the newest page only; later reads follow "more"
	return cursor != "" && page.More, next, fn, nil
}
