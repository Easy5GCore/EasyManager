package api

// The ePDG pair's history: sessions, calls and bucket moves that EasyManager pulls from both nodes every second and keeps
// (internal/epdghistory). Reads need cluster.read, the retention settings cluster.control. New rows are pushed on the
// websocket topic epdg-history:rows.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/epdghistory"
)

// historyTime reads RFC 3339, or YYYY-MM-DD for midnight UTC; empty is the zero time.
func historyTime(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not a time: use RFC 3339 or YYYY-MM-DD", v)
	}
	return t, nil
}

// EpdgHistoryFilter are the filters every history list shares.
type EpdgHistoryFilter struct {
	IMSI    string `query:"imsi" maxLength:"20" doc:"Part of the IMSI"`
	MSISDN  string `query:"msisdn" maxLength:"20" doc:"Part of the subscriber's number (resolved through the core's subscribers)"`
	Node    string `query:"node" enum:",a,b" doc:"The node that held the tunnel (moves: that reported, lost or took the bucket)"`
	Address string `query:"address" maxLength:"45" doc:"Part of the SWu address"`
	From    string `query:"from" doc:"Overlapping or after this time (RFC 3339, or YYYY-MM-DD for midnight UTC)"`
	To      string `query:"to" doc:"Starting before this time"`
}

func (f EpdgHistoryFilter) filter() (epdghistory.Filter, error) {
	from, err := historyTime(f.From)
	if err != nil {
		return epdghistory.Filter{}, err
	}
	to, err := historyTime(f.To)
	if err != nil {
		return epdghistory.Filter{}, err
	}
	return epdghistory.Filter{IMSI: f.IMSI, Node: f.Node, Address: f.Address, From: from, To: to}, nil
}

func (s *Server) history() (*epdghistory.Service, error) {
	if s.d.EpdgHistory == nil {
		return nil, huma.Error503ServiceUnavailable("the ePDG history is not running")
	}
	return s.d.EpdgHistory, nil
}

func (s *Server) registerEpdgHistory() {
	tags := []string{"cluster"}
	type page struct {
		Offset int `query:"offset" minimum:"0" maximum:"10000000" default:"0"`
		Limit  int `query:"limit" minimum:"1" maximum:"500" default:"50"`
	}
	bad := func(err error) error { return problem(http.StatusUnprocessableEntity, "cluster.invalid", err.Error()) }

	type sessIn struct {
		EpdgHistoryFilter
		page
		Open bool `query:"open" doc:"Only tunnels that are up now"`
	}
	type sessOut struct {
		Body struct {
			Items []epdghistory.HistorySession `json:"items"`
			Total int64                        `json:"total"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "listEpdgHistorySessions", Method: http.MethodGet, Path: "/epdg/history/sessions",
		Summary: "Which node and SWu address held each phone's tunnel, newest first",
		Description: "One row per tunnel, built from the daemon's tunnel_up and tunnel_down events of both nodes. A tunnel whose end was not seen " +
			"(a node that failed or restarted) is closed by EasyManager and marked inferred.", Tags: tags},
		func(ctx context.Context, in *sessIn) (*sessOut, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			svc, err := s.history()
			if err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, bad(err)
			}
			f.Open, f.Offset, f.Limit = in.Open, in.Offset, in.Limit
			rows, n, err := svc.Sessions(ctx, f, in.MSISDN)
			if err != nil {
				return nil, s.internal(err)
			}
			out := &sessOut{}
			out.Body.Items, out.Body.Total = rows, n
			return out, nil
		})

	type callIn struct {
		EpdgHistoryFilter
		page
		Open   bool   `query:"open" doc:"Only calls in progress"`
		Result string `query:"result" maxLength:"20" doc:"The IMS call record's result (answered, busy, no_answer, cancelled, declined, unreachable, failed)"`
	}
	type callOut struct {
		Body struct {
			Items []epdghistory.HistoryCall `json:"items"`
			Total int64                     `json:"total"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "listEpdgHistoryCalls", Method: http.MethodGet, Path: "/epdg/history/calls",
		Summary: "Which node served each call, with who called whom and how it ended, newest first",
		Description: "One row per voice or video bearer (QCI 1 or 2), from the daemon's call_start and call_end events. Each call is matched with EasyIMS's call " +
			"records by the subscriber's number and the overlap in time; From, To and Result come from that record (correlated says whether one fits).", Tags: tags},
		func(ctx context.Context, in *callIn) (*callOut, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			svc, err := s.history()
			if err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, bad(err)
			}
			f.Open, f.Result, f.Offset, f.Limit = in.Open, in.Result, in.Offset, in.Limit
			rows, n, err := svc.Calls(ctx, f, in.MSISDN)
			if err != nil {
				return nil, s.internal(err)
			}
			out := &callOut{}
			out.Body.Items, out.Body.Total = rows, n
			return out, nil
		})

	type moveIn struct {
		Node    string `query:"node" enum:",a,b"`
		Address string `query:"address" maxLength:"45"`
		From    string `query:"from"`
		To      string `query:"to"`
		Type    string `query:"type" maxLength:"30" doc:"bucket_adopt, bucket_release, bucket_move, conflict, pinned, weight_change or gap"`
		Reason  string `query:"reason" maxLength:"30" doc:"handback, operator, drain, failover, restart or rebalance"`
		page
	}
	type moveOut struct {
		Body struct {
			Items []epdghistory.HistoryMove `json:"items"`
			Total int64                     `json:"total"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "listEpdgHistoryMoves", Method: http.MethodGet, Path: "/epdg/history/moves",
		Summary:     "Bucket events (adopt, release, move, conflict, pinned, weight change) and gaps, newest first",
		Description: "From the controllers' bucket events of both nodes. A gap row says a node's ring overwrote events before EasyManager read them.", Tags: tags},
		func(ctx context.Context, in *moveIn) (*moveOut, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			svc, err := s.history()
			if err != nil {
				return nil, err
			}
			from, err := historyTime(in.From)
			if err != nil {
				return nil, bad(err)
			}
			to, err := historyTime(in.To)
			if err != nil {
				return nil, bad(err)
			}
			rows, n, err := svc.Moves(ctx, epdghistory.Filter{Node: in.Node, Address: in.Address, From: from, To: to, Type: in.Type, Reason: in.Reason, Offset: in.Offset, Limit: in.Limit})
			if err != nil {
				return nil, s.internal(err)
			}
			out := &moveOut{}
			out.Body.Items, out.Body.Total = rows, n
			return out, nil
		})

	type tlIn struct {
		IMSI   string `query:"imsi" maxLength:"20"`
		MSISDN string `query:"msisdn" maxLength:"20" doc:"An MSISDN that names one subscriber (use the IMSI when it names more)"`
		From   string `query:"from" doc:"Default: 24 hours ago"`
		To     string `query:"to" doc:"Default: now"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getEpdgHistoryTimeline", Method: http.MethodGet, Path: "/epdg/history/timeline",
		Summary: "One subscriber's timeline: which node and address served the phone when, and its calls",
		Tags:    tags},
		func(ctx context.Context, in *tlIn) (*struct {
			Body epdghistory.SubscriberTimeline
		}, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			svc, err := s.history()
			if err != nil {
				return nil, err
			}
			from, err := historyTime(in.From)
			if err != nil {
				return nil, bad(err)
			}
			to, err := historyTime(in.To)
			if err != nil {
				return nil, bad(err)
			}
			if to.IsZero() {
				to = time.Now().UTC().Add(time.Minute)
			}
			if from.IsZero() {
				from = to.Add(-24 * time.Hour)
			}
			tl, err := svc.Timeline(ctx, in.IMSI, in.MSISDN, from, to)
			if err != nil {
				return nil, bad(err)
			}
			return &struct {
				Body epdghistory.SubscriberTimeline
			}{Body: *tl}, nil
		})

	type exIn struct {
		Kind string `path:"kind" enum:"sessions,calls,moves"`
		EpdgHistoryFilter
		Open   bool   `query:"open"`
		Result string `query:"result" maxLength:"20"`
		Type   string `query:"type" maxLength:"30"`
		Reason string `query:"reason" maxLength:"30"`
		Limit  int    `query:"limit" minimum:"1" maximum:"1000000" default:"100000"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "exportEpdgHistory", Method: http.MethodGet, Path: "/epdg/history/{kind}/export",
		Summary: "Download the sessions, calls or moves matching a filter as CSV", Tags: tags},
		func(ctx context.Context, in *exIn) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			svc, err := s.history()
			if err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, bad(err)
			}
			f.Open, f.Result, f.Type, f.Reason = in.Open, in.Result, in.Type, in.Reason
			name := fmt.Sprintf("epdg-%s-%s.csv", in.Kind, time.Now().UTC().Format("20060102T150405Z"))
			actor := actorOf(ctx)
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				hc.SetHeader("Content-Type", "text/csv; charset=utf-8")
				hc.SetHeader("Content-Disposition", `attachment; filename="`+name+`"`)
				hc.SetHeader("Cache-Control", "no-store")
				w := hc.BodyWriter()
				n, err := svc.Export(hc.Context(), in.Kind, f, in.MSISDN, in.Limit, w)
				if err != nil {
					_, _ = fmt.Fprintf(w, "# export incomplete: %s\n", err)
				}
				e := audit.Entry{Actor: actor, Action: "epdg.history.export", TargetType: "epdg-pair", TargetID: "epdg", Details: map[string]any{"kind": in.Kind, "rows": n}}
				if err != nil {
					e.Result, e.Error = audit.ResultFailure, err.Error()
				}
				s.auditWrite(context.WithoutCancel(hc.Context()), e)
			}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getEpdgHistoryStatus", Method: http.MethodGet, Path: "/epdg/history/status",
		Summary:     "The history's retention, size, row counts and the state of each node's feeds",
		Description: "A feed in the state standby is normal: a control standby in active-standby mode runs no daemon.", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body epdghistory.HistoryStatus }, error) {
			if _, err := require(ctx, auth.PermClusterRead); err != nil {
				return nil, err
			}
			svc, err := s.history()
			if err != nil {
				return nil, err
			}
			st, err := svc.Status(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body epdghistory.HistoryStatus }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putEpdgHistorySettings", Method: http.MethodPut, Path: "/epdg/history/settings",
		Summary:     "Set how long and how much of the history is kept",
		Description: "Rows older than days go, and the oldest rows go while the history file is larger than max_mb. Applied at once. Audited as epdg.history.settings.", Tags: tags},
		func(ctx context.Context, in *struct{ Body epdghistory.HistoryRetention }) (*struct{ Body epdghistory.HistoryStatus }, error) {
			p, err := require(ctx, auth.PermClusterControl)
			if err != nil {
				return nil, err
			}
			svc, err := s.history()
			if err != nil {
				return nil, err
			}
			d := map[string]any{"max_mb": in.Body.MaxMB, "days": in.Body.Days, "by": p.UserID}
			if err := svc.SetRetention(ctx, in.Body); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "epdg.history.settings", TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultFailure, Error: err.Error(), Details: d})
				return nil, bad(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "epdg.history.settings", TargetType: "epdg-pair", TargetID: "epdg", Result: audit.ResultSuccess, Details: d})
			st, err := svc.Status(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body epdghistory.HistoryStatus }{Body: *st}, nil
		})
}
