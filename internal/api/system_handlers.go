package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/hostinfo"
	"github.com/Easy5GCore/EasyManager/internal/jobs"
	"github.com/Easy5GCore/EasyManager/internal/version"
)

func versionString() string {
	if version.Commit != "" && version.Commit != "unknown" {
		return version.Version + " (" + version.Commit + ")"
	}
	return version.Version
}

// SystemInfo is the dashboard's system summary.
type SystemInfo struct {
	Version string         `json:"version"`
	Host    *hostinfo.Info `json:"host,omitempty" required:"false"`
	DBOK    bool           `json:"db_ok"`
}

// readHost reads the host's summary (a test replaces it).
var readHost = hostinfo.Read

func (s *Server) registerSystem() {
	s.registerSystemVersions()
	huma.Register(s.api, huma.Operation{OperationID: "getSystem", Method: http.MethodGet, Path: "/system", Summary: "Version, host and health summary", Tags: []string{"system"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body SystemInfo }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			h := readHost()
			out := SystemInfo{Version: versionString(), DBOK: s.d.DB != nil && s.d.DB.PingContext(ctx) == nil, Host: &h}
			return &struct{ Body SystemInfo }{Body: out}, nil
		})
}

func (s *Server) registerJobs() {
	tags := []string{"jobs"}
	type listInput struct {
		Kind  string `query:"kind"`
		Limit int    `query:"limit" default:"50" maximum:"200"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listJobs", Method: http.MethodGet, Path: "/jobs", Summary: "Recent jobs", Tags: tags},
		func(ctx context.Context, in *listInput) (*struct{ Body []jobs.Job }, error) {
			if _, err := require(ctx, auth.PermJobsRead); err != nil {
				return nil, err
			}
			js, err := s.d.Jobs.List(ctx, in.Kind, in.Limit)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []jobs.Job }{Body: js}, nil
		})
	type getJobInput struct {
		ID   uint64 `path:"id"`
		Wait int    `query:"wait" minimum:"0" maximum:"60" example:"30" doc:"Long-poll: wait up to this many seconds for the job to finish (0: answer at once)"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getJob", Method: http.MethodGet, Path: "/jobs/{id}", Summary: "A job with its steps", Tags: tags,
		Description: "status is pending, running, succeeded, failed or partial; finished_at is set once it ends. With wait=N the answer " +
			"comes when the job finishes or after N seconds, whichever is first (poll again while it runs)."},
		func(ctx context.Context, in *getJobInput) (*struct{ Body *jobs.Job }, error) {
			if _, err := require(ctx, auth.PermJobsRead); err != nil {
				return nil, err
			}
			j, err := s.d.Jobs.Get(ctx, in.ID)
			for deadline := time.Now().Add(time.Duration(in.Wait) * time.Second); err == nil && j.FinishedAt == nil && time.Now().Before(deadline); {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(500 * time.Millisecond):
				}
				j, err = s.d.Jobs.Get(ctx, in.ID)
			}
			if errors.Is(err, jobs.ErrNotFound) {
				return nil, huma.Error404NotFound("job not found")
			}
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body *jobs.Job }{Body: j}, nil
		})

	type eventsInput struct {
		ID    uint64 `path:"id"`
		After uint64 `query:"after" doc:"Return events with IDs above this one"`
		Limit int    `query:"limit" default:"1000" minimum:"1" maximum:"5000"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getJobEvents", Method: http.MethodGet, Path: "/jobs/{id}/events",
		Summary: "A job's detailed event log (oldest first; page with after)", Tags: tags},
		func(ctx context.Context, in *eventsInput) (*struct{ Body *jobs.EventPage }, error) {
			if _, err := require(ctx, auth.PermJobsRead); err != nil {
				return nil, err
			}
			page, err := s.d.Jobs.Events(ctx, in.ID, in.After, in.Limit)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body *jobs.EventPage }{Body: page}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "downloadJobLog", Method: http.MethodGet, Path: "/jobs/{id}/log",
		Summary: "Download a job's full log as text", Tags: tags},
		func(ctx context.Context, in *idPath) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermJobsRead); err != nil {
				return nil, err
			}
			if _, err := s.d.Jobs.Get(ctx, in.ID); errors.Is(err, jobs.ErrNotFound) {
				return nil, huma.Error404NotFound("job not found")
			} else if err != nil {
				return nil, s.internal(err)
			}
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				hc.SetHeader("Content-Type", "text/plain; charset=utf-8")
				hc.SetHeader("Content-Disposition", fmt.Sprintf(`attachment; filename="easymanager-job-%d.log"`, in.ID))
				hc.SetHeader("Cache-Control", "no-store")
				w := hc.BodyWriter()
				if err := s.d.Jobs.WriteText(hc.Context(), w, in.ID, false); err != nil {
					_, _ = fmt.Fprintf(w, "\n# log incomplete: %s\n", err)
				}
			}}, nil
		})
}

// topicAllowed maps WebSocket topics to permissions.
func topicAllowed(p *auth.Principal, topic string) bool {
	if p == nil {
		return false
	}
	head, _, _ := strings.Cut(topic, ":")
	switch head {
	case "jobs", "job":
		return p.Can(auth.PermJobsRead)
	case "cluster", "status", "epdg-history":
		return p.Can(auth.PermClusterRead)
	case "backups":
		return p.Can(auth.PermBackupFull)
	case "logs.central", "logs.sources", "logs.shipping":
		return p.Can(auth.PermSystemRead)
	}
	return false
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p == nil {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	s.d.Hub.Serve(w, r, func(topic string) bool { return topicAllowed(p, topic) })
}
