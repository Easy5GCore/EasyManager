package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/diag"
	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
)

// Diagnostics: ping, traceroute, dig, port checks, interface and socket dumps, journal reads, a
// packet capture and the support bundle, from the shared EasyCore-HA diag package. Each run is a
// root job of the hostjob runner (the API's service sandbox has no raw sockets, netlink or
// journal). A quick tool answers with its result; a long one answers 202 and is polled at
// /diag/jobs/{id}. The job files are the state, so a standby serves these too, to the owner token.

// DiagJob is a diagnostics job, as the API shows it.
type DiagJob struct {
	JobID    string         `json:"job_id"`
	Kind     string         `json:"kind" doc:"diag.ping, diag.traceroute, diag.dig, diag.port, diag.dump, diag.sockets, diag.journal, diag.capture, diag.purge or support.bundle."`
	State    string         `json:"state" enum:"queued,running,awaiting_confirm,succeeded,failed,reverted,canceled"`
	Step     string         `json:"step,omitempty"`
	Progress int            `json:"progress" doc:"0 to 100."`
	Result   map[string]any `json:"result,omitempty" doc:"A tool's result: tool, command, exit_code, output, truncated. A capture's: file, bytes, sha256, stopped_by. A bundle's: file, bytes, sha256, complete and the manifest."`
	Error    string         `json:"error,omitempty"`
	Started  *time.Time     `json:"started,omitempty"`
	Finished *time.Time     `json:"finished,omitempty"`
	Created  time.Time      `json:"created"`
	Actor    DiagActor      `json:"actor"`
	Download string         `json:"download,omitempty" doc:"A capture or bundle that is ready: the path to GET it from."`
}

// DiagActor is who queued a diagnostics job.
type DiagActor struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Via  string `json:"via,omitempty"`
}

func diagResult(err error) string {
	if err != nil {
		return audit.ResultFailure
	}
	return audit.ResultSuccess
}

func diagErrText(err error) string {
	if err != nil {
		return err.Error()
	}
	return ""
}

func (s *Server) diagActor(ctx context.Context) hostjob.Actor {
	if p := principalFrom(ctx); p != nil {
		return s.hostjobActor(p, "api")
	}
	return hostjob.Actor{Type: "user", ID: "unknown", Via: "api"}
}

func diagJobOf(j *hostjob.Job) DiagJob {
	o := DiagJob{JobID: j.Request.ID, Kind: j.Request.Kind, State: string(j.State.Status), Step: j.State.Step, Progress: j.State.Progress,
		Error: j.State.Error, Started: j.State.Started, Finished: j.State.Finished, Created: j.Request.Created,
		Actor: DiagActor{Type: j.Request.Actor.Type, ID: j.Request.Actor.ID, Via: j.Request.Actor.Via}}
	if len(j.State.Result) > 0 {
		_ = json.Unmarshal(j.State.Result, &o.Result)
	}
	if j.State.Status == hostjob.Succeeded {
		switch j.Request.Kind {
		case diag.KindCapture:
			o.Download = "/api/v1/diag/captures/" + j.Request.ID
		case diag.KindBundle:
			o.Download = "/api/v1/support/bundle/" + j.Request.ID
		}
	}
	return o
}

func (s *Server) diag() (*diag.Manager, error) {
	if s.d.Diag == nil {
		return nil, problem(http.StatusServiceUnavailable, "diag.unavailable", "the diagnostics are not configured on this node")
	}
	return s.d.Diag, nil
}

func (s *Server) diagErr(err error) error {
	switch {
	case errors.Is(err, hostjob.ErrConflict), errors.Is(err, hostjob.ErrBusy):
		return problem(http.StatusConflict, "diag.busy", "this tool is already running on this node (a capture runs one at a time): wait for it, see GET /diag/jobs")
	case errors.Is(err, hostjob.ErrInvalid), errors.Is(err, hostjob.ErrUnknownKind):
		return problem(http.StatusUnprocessableEntity, "diag.invalid", err.Error())
	case errors.Is(err, hostjob.ErrNotFound):
		return problem(http.StatusNotFound, "diag.no_job", "there is no such diagnostics job")
	case errors.Is(err, diag.ErrNoFile):
		return problem(http.StatusNotFound, "diag.no_file", err.Error())
	case errors.Is(err, hostjob.ErrState), errors.Is(err, hostjob.ErrNotCancelable), errors.Is(err, hostjob.ErrExpired):
		return problem(http.StatusConflict, "diag.job_state", err.Error())
	}
	return s.internal(err)
}

// diagWait is how long a quick tool's call waits for the result before it answers 202.
const diagWait = 25 * time.Second

type diagOut struct {
	Status int
	Body   DiagJob
}

type diagIdem struct {
	IdempotencyKey string `header:"Idempotency-Key" required:"false" maxLength:"128" doc:"A retried call with the same key returns the first job."`
}

// submitDiag queues a job, waits up to wait for it and audits the run.
func (s *Server) submitDiag(ctx context.Context, kind string, args any, idem, action, target string, wait time.Duration) (*diagOut, error) {
	m, err := s.diag()
	if err != nil {
		return nil, err
	}
	j, err := m.Submit(ctx, kind, args, s.diagActor(ctx), idem)
	details := map[string]any{"args": args}
	if err == nil {
		details["job_id"] = j.Request.ID
		wctx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		if w, werr := m.Wait(wctx, j.Request.ID, 100*time.Millisecond); w != nil && (werr == nil || errors.Is(werr, context.DeadlineExceeded)) {
			j = w
		}
	}
	s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "diag", TargetID: target, Result: diagResult(err), Error: diagErrText(err), Details: details})
	if err != nil {
		return nil, s.diagErr(err)
	}
	o := diagJobOf(j)
	out := &diagOut{Status: http.StatusOK, Body: o}
	if !j.State.Status.Terminal() {
		out.Status = http.StatusAccepted
	}
	return out, nil
}

// diagFile streams a capture or a bundle to the caller and audits the download.
func (s *Server) diagFile(ctx context.Context, id, want, action string) (*huma.StreamResponse, error) {
	m, err := s.diag()
	if err != nil {
		return nil, err
	}
	f, err := m.Open(id)
	if err == nil && f.Kind != want {
		err = hostjob.ErrNotFound
	}
	s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "diag", TargetID: id, Result: diagResult(err), Error: diagErrText(err)})
	if err != nil {
		return nil, s.diagErr(err)
	}
	fh, err := os.Open(f.Path)
	if err != nil {
		return nil, s.diagErr(fmt.Errorf("%w: %v", diag.ErrNoFile, err))
	}
	return &huma.StreamResponse{Body: func(hc huma.Context) {
		defer fh.Close()
		hc.SetHeader("Content-Type", f.ContentType)
		hc.SetHeader("Content-Disposition", `attachment; filename="`+f.Name+`"`)
		hc.SetHeader("Content-Length", strconv.FormatInt(f.Size, 10))
		hc.SetHeader("Cache-Control", "no-store")
		_, _ = io.Copy(hc.BodyWriter(), fh)
	}}, nil
}

// diagIn is the request of a tool: its arguments as the body.
type diagIn[A any] struct {
	diagIdem
	Body A
}

// diagDesc finishes an operation's description.
func diagDesc(desc, action string) string {
	return desc + " Audited as " + action + ". Needs diag.run; works on a standby with the owner token."
}

var diagAccepted = map[string]*huma.Response{"202": {Description: "The tool is still running: poll GET /diag/jobs/{id}."}}

func (s *Server) registerDiag() {
	tags := []string{"diagnostics"}
	huma.Register(s.api, huma.Operation{OperationID: "getDiag", Method: http.MethodGet, Path: "/diag", Tags: tags,
		Summary:     "The diagnostic tools of this node, their limits and the units whose journal can be read",
		Description: "Needs diag.run; works on a standby with the owner token."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body diag.Catalog }, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			m, err := s.diag()
			if err != nil {
				return nil, err
			}
			return &struct{ Body diag.Catalog }{Body: m.Catalog()}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "runDiagPing", Method: http.MethodPost, Path: "/diag/ping", Tags: tags, Responses: diagAccepted,
		Summary:     "Ping a host from this node",
		Description: diagDesc("Runs ping (count 1 to 20, no flood, at most 1472 payload bytes) as a root job and answers with its output.", "diag.ping")},
		func(ctx context.Context, in *diagIn[diag.PingArgs]) (*diagOut, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			a := in.Body
			return s.submitDiag(ctx, diag.KindPing, a, in.IdempotencyKey, "diag.ping", a.Host, diagWait)
		})
	huma.Register(s.api, huma.Operation{OperationID: "runDiagTraceroute", Method: http.MethodPost, Path: "/diag/traceroute", Tags: tags, Responses: diagAccepted,
		Summary:     "Trace the route to a host (traceroute or mtr)",
		Description: diagDesc("Runs traceroute (udp, icmp or tcp probes) or mtr in report mode, at most 30 hops.", "diag.traceroute")},
		func(ctx context.Context, in *diagIn[diag.TracerouteArgs]) (*diagOut, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			a := in.Body
			return s.submitDiag(ctx, diag.KindTraceroute, a, in.IdempotencyKey, "diag.traceroute", a.Host, diagWait)
		})
	huma.Register(s.api, huma.Operation{OperationID: "runDiagDig", Method: http.MethodPost, Path: "/diag/dig", Tags: tags, Responses: diagAccepted,
		Summary:     "Look a name up with dig",
		Description: diagDesc("Runs dig with one query, against the node's resolvers or against a server you give (an IP address, optional port, optionally over TCP).", "diag.dig")},
		func(ctx context.Context, in *diagIn[diag.DigArgs]) (*diagOut, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			a := in.Body
			return s.submitDiag(ctx, diag.KindDig, a, in.IdempotencyKey, "diag.dig", a.Name, diagWait)
		})
	huma.Register(s.api, huma.Operation{OperationID: "runDiagPort", Method: http.MethodPost, Path: "/diag/port", Tags: tags, Responses: diagAccepted,
		Summary:     "Check that a TCP or UDP port answers",
		Description: diagDesc("A TCP connect, or a UDP datagram (a zero byte or a payload you give). A UDP port that stays silent is open|filtered.", "diag.port")},
		func(ctx context.Context, in *diagIn[diag.PortArgs]) (*diagOut, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			a := in.Body
			return s.submitDiag(ctx, diag.KindPort, a, in.IdempotencyKey, "diag.port", a.Host, diagWait)
		})
	huma.Register(s.api, huma.Operation{OperationID: "runDiagDump", Method: http.MethodPost, Path: "/diag/dump", Tags: tags, Responses: diagAccepted,
		Summary:     "Dump the node's addresses, links, routes, rules, neighbours or socket summary",
		Description: diagDesc("One of addr, link, route, route6, rule, neigh or sockets-summary, optionally for one interface.", "diag.dump")},
		func(ctx context.Context, in *diagIn[diag.DumpArgs]) (*diagOut, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			a := in.Body
			return s.submitDiag(ctx, diag.KindDump, a, in.IdempotencyKey, "diag.dump", a.What, diagWait)
		})
	huma.Register(s.api, huma.Operation{OperationID: "runDiagSockets", Method: http.MethodPost, Path: "/diag/sockets", Tags: tags, Responses: diagAccepted,
		Summary:     "List the node's sockets (ss)",
		Description: diagDesc("Listening or all sockets of one protocol, with the owning process and an optional port filter.", "diag.sockets")},
		func(ctx context.Context, in *diagIn[diag.SocketsArgs]) (*diagOut, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			a := in.Body
			return s.submitDiag(ctx, diag.KindSockets, a, in.IdempotencyKey, "diag.sockets", a.Proto, diagWait)
		})
	huma.Register(s.api, huma.Operation{OperationID: "runDiagJournal", Method: http.MethodPost, Path: "/diag/journal", Tags: tags, Responses: diagAccepted,
		Summary:     "Read the journal of one of the node's units",
		Description: diagDesc("The last lines (at most 2000) of one unit of this node's allow-list, or the kernel, optionally since N minutes, from a priority, matching a pattern. Secret-looking values are masked.", "diag.journal")},
		func(ctx context.Context, in *diagIn[diag.JournalArgs]) (*diagOut, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			a := in.Body
			return s.submitDiag(ctx, diag.KindJournal, a, in.IdempotencyKey, "diag.journal", a.Unit, diagWait)
		})
	huma.Register(s.api, huma.Operation{OperationID: "startDiagCapture", Method: http.MethodPost, Path: "/diag/capture", Tags: tags, Responses: diagAccepted,
		Summary:     "Capture packets on an interface (tcpdump), as a job",
		Description: diagDesc("Runs tcpdump into a file on the node. It stops at the first of the packet limit (200 000), the byte limit (64 MiB) and the duration (120 s); filter characters are checked and the filter is one argument, never a shell string. One capture runs at a time on a node; the newest five (256 MiB) are kept. Download the pcap from GET /diag/captures/{id} when the job succeeded. A capture holds subscriber traffic: every start and download is audited.", "diag.capture")},
		func(ctx context.Context, in *diagIn[diag.CaptureArgs]) (*diagOut, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			a := in.Body
			return s.submitDiag(ctx, diag.KindCapture, a, in.IdempotencyKey, "diag.capture", a.Iface, 2*time.Second)
		})
	huma.Register(s.api, huma.Operation{OperationID: "startSupportBundle", Method: http.MethodPost, Path: "/support/bundle", Tags: tags, Responses: diagAccepted,
		Summary:     "Build the support bundle (a job)",
		Description: diagDesc("A tar.gz with a manifest (its last member): versions, unit status, recent journals, configuration files with secrets masked, the HA state, network state and disk use, under a size cap (4 to 256 MiB, default 32). The newest three are kept on the node. Download it from GET /support/bundle/{id} when the job succeeded.", "support.bundle")},
		func(ctx context.Context, in *diagIn[diag.BundleArgs]) (*diagOut, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			a := in.Body
			return s.submitDiag(ctx, diag.KindBundle, a, in.IdempotencyKey, "support.bundle", a.Note, 2*time.Second)
		})

	huma.Register(s.api, huma.Operation{OperationID: "listDiagJobs", Method: http.MethodGet, Path: "/diag/jobs", Tags: tags,
		Summary:     "Recent diagnostics jobs, newest first",
		Description: "Tool runs, captures, bundles and deletions of this node, from the job files (so it works on a standby and across a restart). Needs diag.run."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []DiagJob }, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			m, err := s.diag()
			if err != nil {
				return nil, err
			}
			js, err := m.Recent(30)
			if err != nil {
				return nil, s.internal(err)
			}
			out := make([]DiagJob, 0, len(js))
			for i := range js {
				out = append(out, diagJobOf(&js[i]))
			}
			return &struct{ Body []DiagJob }{Body: out}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "getDiagJob", Method: http.MethodGet, Path: "/diag/jobs/{id}", Tags: tags,
		Summary:     "One diagnostics job: state, result",
		Description: "Needs diag.run."},
		func(ctx context.Context, in *hostJobID) (*struct{ Body DiagJob }, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			m, err := s.diag()
			if err != nil {
				return nil, err
			}
			if !hostjob.ValidID(in.ID) {
				return nil, s.diagErr(hostjob.ErrNotFound)
			}
			j, err := m.Job(in.ID)
			if err != nil {
				return nil, s.diagErr(err)
			}
			return &struct{ Body DiagJob }{Body: diagJobOf(j)}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "cancelDiagJob", Method: http.MethodPost, Path: "/diag/jobs/{id}/cancel", Tags: tags,
		Summary:     "Cancel a diagnostics job that has not started",
		Description: "A job that already runs is bounded by its own limits and ends by itself. Audited as diag.cancel. Needs diag.run."},
		func(ctx context.Context, in *hostJobID) (*struct{ Body DiagJob }, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			m, err := s.diag()
			if err != nil {
				return nil, err
			}
			var j *hostjob.Job
			if hostjob.ValidID(in.ID) {
				j, err = m.Job(in.ID)
			} else {
				err = hostjob.ErrNotFound
			}
			if err == nil && j.State.Status != hostjob.Queued {
				err = fmt.Errorf("%w: the job is %s; only a queued job is canceled", hostjob.ErrState, j.State.Status)
			}
			if err == nil {
				err = m.Act(in.ID, hostjob.ActCancel, s.diagActor(ctx))
			}
			if err == nil {
				wctx, cancel := context.WithTimeout(ctx, 6*time.Second)
				defer cancel()
				if w, _ := m.Wait(wctx, in.ID, 100*time.Millisecond); w != nil {
					j = w
				}
			}
			s.auditWrite(ctx, audit.Entry{Action: "diag.cancel", TargetType: "diag", TargetID: in.ID, Result: diagResult(err), Error: diagErrText(err)})
			if err != nil {
				return nil, s.diagErr(err)
			}
			return &struct{ Body DiagJob }{Body: diagJobOf(j)}, nil
		})

	// The two kinds of file, each with a download and a delete.
	huma.Register(s.api, huma.Operation{OperationID: "downloadDiagCapture", Method: http.MethodGet, Path: "/diag/captures/{id}", Tags: tags,
		Summary:     "Download a packet capture (pcap)",
		Description: "The file of a succeeded job. Audited as diag.capture.download. Needs diag.run; works on a standby with the owner token.",
		Responses:   diagFileResponse},
		func(ctx context.Context, in *hostJobID) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			return s.diagFile(ctx, in.ID, "capture", "diag.capture.download")
		})
	huma.Register(s.api, huma.Operation{OperationID: "deleteDiagCapture", Method: http.MethodDelete, Path: "/diag/captures/{id}", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary:     "Delete a packet capture (pcap) from the node",
		Description: "Queues the root job diag.purge, which removes the file. Audited as diag.capture.delete. Needs diag.run; works on a standby with the owner token."},
		func(ctx context.Context, in *hostJobID) (*struct{ Body DiagJob }, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			return s.diagPurge(ctx, in.ID, "capture", "diag.capture.delete")
		})
	huma.Register(s.api, huma.Operation{OperationID: "downloadSupportBundle", Method: http.MethodGet, Path: "/support/bundle/{id}", Tags: tags,
		Summary:     "Download a support bundle (tar.gz)",
		Description: "The file of a succeeded job. Audited as support.bundle.download. Needs diag.run; works on a standby with the owner token.",
		Responses:   diagFileResponse},
		func(ctx context.Context, in *hostJobID) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			return s.diagFile(ctx, in.ID, "bundle", "support.bundle.download")
		})
	huma.Register(s.api, huma.Operation{OperationID: "deleteSupportBundle", Method: http.MethodDelete, Path: "/support/bundle/{id}", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary:     "Delete a support bundle (tar.gz) from the node",
		Description: "Queues the root job diag.purge, which removes the file. Audited as support.bundle.delete. Needs diag.run; works on a standby with the owner token."},
		func(ctx context.Context, in *hostJobID) (*struct{ Body DiagJob }, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			return s.diagPurge(ctx, in.ID, "bundle", "support.bundle.delete")
		})
}

var diagFileResponse = map[string]*huma.Response{"200": {Description: "The file",
	Content: map[string]*huma.MediaType{"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}}}}}

// diagPurge queues the removal of a capture or a bundle.
func (s *Server) diagPurge(ctx context.Context, id, kind, action string) (*struct{ Body DiagJob }, error) {
	if !hostjob.ValidID(id) {
		return nil, s.diagErr(hostjob.ErrNotFound)
	}
	o, err := s.submitDiag(ctx, diag.KindPurge, diag.PurgeArgs{Kind: kind, ID: id}, "", action, id, 8*time.Second)
	if err != nil {
		return nil, err
	}
	return &struct{ Body DiagJob }{Body: o.Body}, nil
}
