package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/centrallog"
)

// The central log (Logs page): every node of the cluster EasyManager owns,
// and EasyManager itself, in one store.
//
//	GET           /logs/central                  query (newest page; before/after cursors)
//	GET           /logs/central/export           JSON lines or RFC 5424 text
//	GET           /logs/central/facets           products, nodes, hosts, units, functions seen in 24 h
//	GET           /logs/central/sources          every node's feed; POST /logs/central/sources/{id}/repair
//	GET, PUT      /logs/central/settings         retention by size and age
//	GET, POST     /logs/shipping                 the operator's syslog servers the merged log is shipped to
//	GET, PUT, DEL /logs/shipping/{id};  POST /logs/shipping/{id}/test
//
// WebSocket topics: logs.central:?<filter> (the entries as they arrive),
// logs.sources and logs.shipping (status every 2 s). Reading needs
// system.read (as EasyManager's own journal, GET /logs); changing needs
// system.write. The shipping destinations' TLS material is write-only.

// CentralLogFilterParams are the filter query parameters shared by the
// query, the export and (as the topic's query string) the live stream.
type CentralLogFilterParams struct {
	Product string `query:"product" maxLength:"256" doc:"Comma-separated products: core, ims, dns, epdg, easymanager; empty means all"`
	Node    string `query:"node" maxLength:"16" doc:"Comma-separated nodes: a, b; empty means both"`
	Host    string `query:"host" maxLength:"2048" doc:"Comma-separated host names"`
	Unit    string `query:"unit" maxLength:"4096" doc:"Comma-separated units (as the entries show them, without .service)"`
	Fn      string `query:"fn" maxLength:"2048" doc:"Comma-separated functions (pcscf, amf, routing, system...)"`
	Prio    int    `query:"prio" minimum:"0" maximum:"7" default:"7" doc:"Highest priority to include (0 emerg ... 7 debug): 3 shows errors and worse"`
	Since   string `query:"since" maxLength:"64" doc:"Start: RFC 3339, or a time back from now (15m, 1h, 7d)"`
	Until   string `query:"until" maxLength:"64" doc:"End (exclusive): RFC 3339, or a time back from now"`
	Q       string `query:"q" maxLength:"512" doc:"Text to find (case-insensitive), or an RE2 expression with re=1"`
	Re      bool   `query:"re" doc:"Treat q as a regular expression"`
	CallID  string `query:"callid" maxLength:"512" doc:"Quick filter: SIP Call-ID"`
	Sub     string `query:"sub" maxLength:"512" doc:"Quick filter: IMSI, MSISDN or IMPU"`
	IP      string `query:"ip" maxLength:"64" doc:"Quick filter: IP address"`
}

func (p CentralLogFilterParams) filter() (centrallog.Filter, error) {
	v := url.Values{}
	for k, s := range map[string]string{"product": p.Product, "node": p.Node, "host": p.Host, "unit": p.Unit, "fn": p.Fn,
		"since": p.Since, "until": p.Until, "q": p.Q, "callid": p.CallID, "sub": p.Sub, "ip": p.IP} {
		if s != "" {
			v.Set(k, s)
		}
	}
	v.Set("prio", strconv.Itoa(p.Prio))
	if p.Re {
		v.Set("re", "1")
	}
	f, err := centrallog.ParseFilter(v, time.Now())
	if err != nil {
		return f, huma.Error422UnprocessableEntity(err.Error())
	}
	return f, nil
}

func (s *Server) centralLogs() (*centrallog.Service, error) {
	if s.d.CentralLogs == nil {
		return nil, huma.Error503ServiceUnavailable("the central log is not running on this node")
	}
	return s.d.CentralLogs, nil
}

// centralErr maps the central log's errors to HTTP errors.
func (s *Server) centralErr(err error) error {
	var inv *centrallog.InvalidError
	var se huma.StatusError
	switch {
	case errors.As(err, &inv):
		return problem(http.StatusUnprocessableEntity, "logs.invalid", inv.Error())
	case errors.Is(err, centrallog.ErrNotFound):
		return huma.Error404NotFound("no such source or destination")
	case errors.Is(err, centrallog.ErrDuplicateName):
		return problem(http.StatusConflict, "logs.duplicate_name", err.Error())
	case errors.As(err, &se):
		return err
	}
	return s.internal(err)
}

type shippingIDPath struct {
	ID string `path:"id" maxLength:"32" pattern:"^[0-9a-f]{1,32}$"`
}

func (s *Server) registerCentralLogs() {
	tags := []string{"logs"}

	type queryIn struct {
		CentralLogFilterParams
		Before string `query:"before" maxLength:"24" doc:"Return entries older than this cursor (scroll back)"`
		After  string `query:"after" maxLength:"24" doc:"Return entries newer than this cursor (catch up)"`
		Limit  int    `query:"limit" minimum:"1" maximum:"5000" default:"500"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "queryCentralLogs", Method: http.MethodGet, Path: "/logs/central",
		Summary: "The central log: entries of every node, filtered, newest page by default",
		Description: "Entries of the core, EasyIMS, EasyDNS and ePDG nodes and of EasyManager, oldest first in the page. " +
			"Follow them live over the WebSocket topic logs.central:?<the same query string> (no before, after, limit, since or until): " +
			"each event has type \"entries\" and data {entries: [CentralLogEntry...], skipped: N}; skipped counts entries that matched but were left out to keep up (read them here).",
		Tags: tags},
		func(ctx context.Context, in *queryIn) (*struct{ Body *centrallog.Page }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, err
			}
			page, err := svc.Query(ctx, f, in.Before, in.After, in.Limit)
			if err != nil {
				return nil, s.centralErr(err)
			}
			return &struct{ Body *centrallog.Page }{Body: page}, nil
		})

	type exportIn struct {
		CentralLogFilterParams
		Format string `query:"format" enum:"jsonl,syslog" default:"jsonl" doc:"jsonl: one JSON object per line; syslog: RFC 5424 lines with each entry's own host"`
		Limit  int    `query:"limit" minimum:"1" maximum:"1000000" default:"100000" doc:"Most entries; without since, the newest ones"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "exportCentralLogs", Method: http.MethodGet, Path: "/logs/central/export",
		Summary: "Download the central log's entries matching a filter as JSON lines or syslog text", Tags: tags},
		func(ctx context.Context, in *exportIn) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, err
			}
			name := fmt.Sprintf("easymanager-central-log-%s.%s", time.Now().UTC().Format("20060102T150405Z"), centrallog.ExportExt(in.Format))
			actor := actorOf(ctx)
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				ct := "text/plain; charset=utf-8"
				if in.Format == centrallog.FormatJSONL {
					ct = "application/x-ndjson"
				}
				hc.SetHeader("Content-Type", ct)
				hc.SetHeader("Content-Disposition", `attachment; filename="`+name+`"`)
				hc.SetHeader("Cache-Control", "no-store")
				w := hc.BodyWriter()
				n, err := svc.Export(hc.Context(), f, in.Format, in.Limit, w)
				if err != nil {
					// the headers are sent: the problem goes at the end of the file
					_, _ = fmt.Fprintf(w, "# export incomplete: %s\n", err)
				}
				e := audit.Entry{Actor: actor, Action: "logs.central.export", TargetType: "logs",
					Details: map[string]any{"filter": f.Values().Encode(), "format": in.Format, "lines": n}}
				if err != nil {
					e.Result, e.Error = audit.ResultFailure, err.Error()
				}
				s.auditWrite(context.WithoutCancel(hc.Context()), e)
			}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getCentralLogFacets", Method: http.MethodGet, Path: "/logs/central/facets",
		Summary: "The products, nodes, hosts, units and functions the central log saw in the last 24 hours (filter suggestions)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body centrallog.Facets }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			return &struct{ Body centrallog.Facets }{Body: svc.Facets()}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listCentralLogSources", Method: http.MethodGet, Path: "/logs/central/sources",
		Summary:     "Every node's log feed: receiving or silent, rate, drops, the last error",
		Description: "Live over the WebSocket topic logs.sources (type \"sources\", data [CentralLogSource...], every 2 s).",
		Tags:        tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []centrallog.Source }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			return &struct{ Body []centrallog.Source }{Body: svc.Sources()}, nil
		})

	type sourceIDPath struct {
		ID string `path:"id" maxLength:"32" pattern:"^[a-z]+(-[ab])?$" doc:"core-a, ims-b, epdg-a, easymanager..."`
	}
	huma.Register(s.api, huma.Operation{OperationID: "repairCentralLogSource", Method: http.MethodPost, Path: "/logs/central/sources/{id}/repair",
		Summary:     "Apply EasyManager's side of a node's feed again now",
		Description: "ePDG node: EasyManager's destination in the node's log shipping is checked and set again (address, TCP 5514; the node's other destinations are kept). Core, EasyIMS, EasyDNS node: the node's log is read again at once.",
		Tags:        tags},
		func(ctx context.Context, in *sourceIDPath) (*struct{ Body centrallog.Source }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			src, err := svc.Repair(ctx, in.ID)
			e := audit.Entry{Action: "logs.central.repair", TargetType: "log_source", TargetID: in.ID, Result: audit.ResultSuccess}
			if err != nil {
				e.Result, e.Error = audit.ResultFailure, err.Error()
			}
			s.auditWrite(ctx, e)
			if err != nil {
				return nil, s.centralErr(err)
			}
			return &struct{ Body centrallog.Source }{Body: src}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getCentralLogSettings", Method: http.MethodGet, Path: "/logs/central/settings",
		Summary: "The central log's retention, its size now and the disk's free space", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body centrallog.SettingsView }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			v, err := svc.Settings(ctx)
			if err != nil {
				return nil, s.centralErr(err)
			}
			return &struct{ Body centrallog.SettingsView }{Body: v}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putCentralLogSettings", Method: http.MethodPut, Path: "/logs/central/settings",
		Summary:     "Set the central log's retention",
		Description: "A size that would leave less than the reserve (10% of the disk, at least 1 GiB) free is refused (422). The oldest entries go first.",
		Tags:        tags},
		func(ctx context.Context, in *struct{ Body centrallog.Settings }) (*struct{ Body centrallog.SettingsView }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			v, err := svc.PutSettings(ctx, in.Body)
			e := audit.Entry{Action: "logs.central.settings", TargetType: "logs", Result: audit.ResultSuccess,
				Details: map[string]any{"max_size_mb": in.Body.MaxSizeMB, "max_age_days": in.Body.MaxAgeDays}}
			if err != nil {
				e.Result, e.Error = audit.ResultFailure, err.Error()
			}
			s.auditWrite(ctx, e)
			if err != nil {
				return nil, s.centralErr(err)
			}
			return &struct{ Body centrallog.SettingsView }{Body: v}, nil
		})

	// ---- shipping

	huma.Register(s.api, huma.Operation{OperationID: "listLogShipping", Method: http.MethodGet, Path: "/logs/shipping",
		Summary:     "The syslog servers the merged central log is shipped to, with their status",
		Description: "Live over the WebSocket topic logs.shipping (type \"shipping\", data [LogShippingDestination...], every 2 s). This ships every node's entries; /logs/destinations ships only EasyManager's own host (rsyslog).",
		Tags:        tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []centrallog.ShipDestination }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			l, err := svc.ListShipping(ctx)
			if err != nil {
				return nil, s.centralErr(err)
			}
			return &struct{ Body []centrallog.ShipDestination }{Body: l}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getLogShipping", Method: http.MethodGet, Path: "/logs/shipping/{id}",
		Summary: "One shipping destination", Tags: tags},
		func(ctx context.Context, in *shippingIDPath) (*struct{ Body *centrallog.ShipDestination }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			d, err := svc.GetShipping(ctx, in.ID)
			if err != nil {
				return nil, s.centralErr(err)
			}
			return &struct{ Body *centrallog.ShipDestination }{Body: d}, nil
		})

	auditShip := func(ctx context.Context, action, id string, in *centrallog.ShipInput, err error) {
		e := audit.Entry{Action: action, TargetType: "log_shipping", TargetID: id, Result: audit.ResultSuccess}
		if in != nil {
			// never the PEM material
			e.Details = map[string]any{"name": in.Name, "host": in.Host, "port": in.Port, "transport": in.Transport, "format": in.Format, "enabled": in.Enabled}
		}
		if err != nil {
			e.Result, e.Error = audit.ResultFailure, err.Error()
		}
		s.auditWrite(ctx, e)
	}

	huma.Register(s.api, huma.Operation{OperationID: "createLogShipping", Method: http.MethodPost, Path: "/logs/shipping",
		Summary: "Add a syslog server to ship the merged central log to", Tags: tags, DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *struct{ Body centrallog.ShipInput }) (*struct{ Body *centrallog.ShipDestination }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			d, err := svc.CreateShipping(ctx, in.Body)
			id := ""
			if d != nil {
				id = d.ID
			}
			auditShip(ctx, "logs.shipping.create", id, &in.Body, err)
			if err != nil {
				return nil, s.centralErr(err)
			}
			return &struct{ Body *centrallog.ShipDestination }{Body: d}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "updateLogShipping", Method: http.MethodPut, Path: "/logs/shipping/{id}",
		Summary: "Change a shipping destination (empty PEM fields keep what is stored)", Tags: tags},
		func(ctx context.Context, in *struct {
			ID   string `path:"id" maxLength:"32" pattern:"^[0-9a-f]{1,32}$"`
			Body centrallog.ShipInput
		}) (*struct{ Body *centrallog.ShipDestination }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			d, err := svc.UpdateShipping(ctx, in.ID, in.Body)
			auditShip(ctx, "logs.shipping.update", in.ID, &in.Body, err)
			if err != nil {
				return nil, s.centralErr(err)
			}
			return &struct{ Body *centrallog.ShipDestination }{Body: d}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteLogShipping", Method: http.MethodDelete, Path: "/logs/shipping/{id}",
		Summary: "Remove a shipping destination", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *shippingIDPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			err = svc.DeleteShipping(ctx, in.ID)
			auditShip(ctx, "logs.shipping.delete", in.ID, nil, err)
			if err != nil {
				return nil, s.centralErr(err)
			}
			return &struct{}{}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "testLogShipping", Method: http.MethodPost, Path: "/logs/shipping/{id}/test",
		Summary: "Send one test message to a shipping destination now", Tags: tags},
		func(ctx context.Context, in *shippingIDPath) (*struct{ Body *centrallog.ShipTestResult }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			svc, err := s.centralLogs()
			if err != nil {
				return nil, err
			}
			r, err := svc.TestShipping(ctx, in.ID)
			var terr error
			if err == nil && !r.OK {
				terr = errors.New(r.Error)
			}
			auditShip(ctx, "logs.shipping.test", in.ID, nil, errors.Join(err, terr))
			if err != nil {
				return nil, s.centralErr(err)
			}
			return &struct{ Body *centrallog.ShipTestResult }{Body: r}, nil
		})
}
