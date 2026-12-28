package epdghistory

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// statusError is what fleet.EpdgError and fleet.NodeError offer.
type statusError interface {
	error
	HTTPStatus() int
	ProblemCode() string
}

func errStatus(err error) (int, string) {
	for e := err; e != nil; {
		if se, ok := e.(statusError); ok {
			return se.HTTPStatus(), se.ProblemCode()
		}
		u, ok := e.(interface{ Unwrap() error })
		if !ok {
			break
		}
		e = u.Unwrap()
	}
	return 0, ""
}

// imsRecord is the part of an EasyIMS call record the history shows.
type imsRecord struct {
	CallID     string     `json:"call_id"`
	StartedAt  time.Time  `json:"started_at"`
	AnsweredAt *time.Time `json:"answered_at"`
	EndedAt    *time.Time `json:"ended_at"`
	From       string     `json:"from"`
	To         string     `json:"to"`
	Result     string     `json:"result"`
	State      string     `json:"state"`
}

// correlate matches the ended calls that are still pending with EasyIMS's call records: the subscriber's number and an
// overlap in time (the bearer is set up during the INVITE and ends with the BYE).
func (s *Service) correlate(ctx context.Context) {
	if s.o.Product == nil {
		return
	}
	calls, err := s.store.pending(ctx, 20)
	if err != nil || len(calls) == 0 {
		return
	}
	s.loadSubscribers(ctx, false)
	now := s.o.Now()
	var touched Touched
	for _, c := range calls {
		if ctx.Err() != nil {
			return
		}
		age := now.Sub(*c.EndAt)
		if age < 5*time.Second {
			continue
		}
		msisdn := s.MSISDN(c.IMSI)
		if msisdn == "" {
			s.loadSubscribers(ctx, true)
			if msisdn = s.MSISDN(c.IMSI); msisdn == "" {
				if age > MatchWithin {
					_ = s.store.setMatch(ctx, c.ID, 2, "", "", "", "")
					touched.Calls = append(touched.Calls, c.ID)
				}
				continue
			}
		}
		q := url.Values{"number": {msisdn}, "limit": {"50"},
			"from": {c.StartAt.Add(-90 * time.Second).UTC().Format(time.RFC3339)}, "to": {c.EndAt.Add(30 * time.Second).UTC().Format(time.RFC3339)}}
		var page struct {
			Records []imsRecord `json:"records"`
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := s.o.Product.ImsCall(cctx, http.MethodGet, "/api/v1/call-records?"+q.Encode(), nil, &page)
		cancel()
		if err != nil {
			return // IMS not reachable now: try again next round
		}
		if r := bestRecord(c, page.Records); r != nil {
			_ = s.store.setMatch(ctx, c.ID, 1, strings.TrimPrefix(r.From, "+"), strings.TrimPrefix(r.To, "+"), r.Result, r.CallID)
			touched.Calls = append(touched.Calls, c.ID)
		} else if age > MatchWithin {
			_ = s.store.setMatch(ctx, c.ID, 2, "", "", "", "")
			touched.Calls = append(touched.Calls, c.ID)
		}
	}
	s.publish(ctx, touched, nil)
}

// bestRecord picks the record that overlaps the call (with a margin) and started closest to the bearer.
func bestRecord(c HistoryCall, recs []imsRecord) *imsRecord {
	const margin = 60 * time.Second
	start, end := c.StartAt, *c.EndAt
	var best *imsRecord
	var bestGap time.Duration
	for i := range recs {
		r := &recs[i]
		rend := r.StartedAt.Add(2 * time.Minute) // a record without an end (setup that never finished)
		if r.EndedAt != nil {
			rend = *r.EndedAt
		}
		if r.StartedAt.After(end.Add(margin/2)) || rend.Before(start.Add(-margin)) {
			continue
		}
		gap := r.StartedAt.Sub(start)
		if gap < 0 {
			gap = -gap
		}
		if best == nil || gap < bestGap {
			best, bestGap = r, gap
		}
	}
	return best
}
