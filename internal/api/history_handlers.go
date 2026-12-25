package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/settingsver"
	"github.com/danielgtaylor/huma/v2"
)

type historyKindPath struct {
	Kind string `path:"kind" enum:"auth"`
}

type historyVersionPath struct {
	Kind string `path:"kind" enum:"auth"`
	ID   uint64 `path:"id"`
}

func (s *Server) historyErr(err error) error {
	var se huma.StatusError
	switch {
	case errors.As(err, &se):
		return err
	case errors.Is(err, settingsver.ErrNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, errHistoryStale):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, auth.ErrNoFactor):
		return huma.Error409Conflict(err.Error())
	}
	return err
}

func (s *Server) registerHistory() {
	tags := []string{"history"}

	huma.Register(s.api, huma.Operation{OperationID: "listHistory", Method: http.MethodGet, Path: "/history/{kind}",
		Summary:     "Version history of a group of settings, newest first",
		Description: "auth: each saved sign-in policy. Reading needs the permission of the page showing the settings.",
		Tags:        tags},
		func(ctx context.Context, in *historyKindPath) (*struct{ Body HistoryList }, error) {
			p, err := historyRead(ctx, in.Kind)
			if err != nil {
				return nil, err
			}
			vs, err := s.historyList(ctx, in.Kind)
			if err != nil {
				return nil, s.historyErr(err)
			}
			return &struct{ Body HistoryList }{Body: HistoryList{Kind: in.Kind, Title: historyTitles[in.Kind], Versions: vs,
				CanRollback: historyCan(p, in.Kind)}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getHistoryVersion", Method: http.MethodGet, Path: "/history/{kind}/versions/{id}",
		Summary: "A version's settings (secrets redacted), the version before it and the settings in force", Tags: tags},
		func(ctx context.Context, in *historyVersionPath) (*struct{ Body HistoryDetail }, error) {
			if _, err := historyRead(ctx, in.Kind); err != nil {
				return nil, err
			}
			d, err := s.historyDetail(ctx, in.Kind, in.ID)
			if err != nil {
				return nil, s.historyErr(err)
			}
			return &struct{ Body HistoryDetail }{Body: *d}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "previewHistoryRollback", Method: http.MethodPost, Path: "/history/{kind}/versions/{id}/preview",
		Summary: "What rolling back to a version would do, checked as saving it would be; nothing is changed", Tags: tags},
		func(ctx context.Context, in *historyVersionPath) (*struct{ Body HistoryPreview }, error) {
			if _, err := historyWrite(ctx, in.Kind); err != nil {
				return nil, err
			}
			pv, err := s.historyPreview(ctx, in.Kind, in.ID)
			if err != nil {
				return nil, s.historyErr(err)
			}
			return &struct{ Body HistoryPreview }{Body: *pv}, nil
		})

	type rollbackIn struct {
		Kind string `path:"kind" enum:"auth"`
		ID   uint64 `path:"id"`
		Body HistoryRollbackRequest
	}
	huma.Register(s.api, huma.Operation{OperationID: "rollbackHistory", Method: http.MethodPost, Path: "/history/{kind}/versions/{id}/rollback",
		Summary:     "Roll back to a version",
		Description: "Checked again exactly as previewed (pass the preview's expect). The settings are saved at once and recorded as a new version.",
		Tags:        tags},
		func(ctx context.Context, in *rollbackIn) (*struct{ Body HistoryRollbackResult }, error) {
			p, err := historyWrite(ctx, in.Kind)
			if err != nil {
				return nil, err
			}
			res, err := s.historyRollback(ctx, in.Kind, in.ID, in.Body, p)
			if err != nil {
				return nil, s.historyErr(err)
			}
			return &struct{ Body HistoryRollbackResult }{Body: *res}, nil
		})
}
