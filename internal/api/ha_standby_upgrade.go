package api

// The standby node's release operations, by API token (the standby has no sessions: its database is a read-only
// replica). The active node of a pair pushes an EasyManager release here and starts the standby's install, the same
// shape the products' standby scope has (GET/POST /system/releases, GET/POST /system/upgrade, POST
// /system/upgrade/rollback). The token is checked against the replica without recording its use and needs system.write.

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Easy5GCore/EasyCore-HA/release"
	"github.com/Easy5GCore/EasyCore-HA/standbyauth"
	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
	"github.com/Easy5GCore/EasyManager/internal/selfupgrade"
)

// standbyWrite verifies the bearer token (system.write) and returns its principal, or answers and returns nil.
func (s *Server) standbyWrite(w http.ResponseWriter, req *http.Request, action string) *auth.Principal {
	return s.standbyToken(w, req, action, auth.PermSystemWrite)
}

// standbyToken verifies the bearer token and, when perm is not empty, that it holds it. The token is checked against
// the replica without recording its use. It returns the principal, or answers and returns nil.
func (s *Server) standbyToken(w http.ResponseWriter, req *http.Request, action string, perm auth.Permission) *auth.Principal {
	ip := standbyauth.RemoteIP(req)
	tok := standbyauth.Bearer(req)
	if tok == "" {
		writeJSON(w, http.StatusUnauthorized, problem(http.StatusUnauthorized, standbyauth.CodeAuthRequired, "this standby node takes an API token as the bearer token"))
		return nil
	}
	if s.d.StandbyAuth == nil {
		writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "upgrade.standby", "this node cannot check a token"))
		return nil
	}
	p, err := s.d.StandbyAuth.VerifyStandbyToken(req.Context(), tok, ip)
	var te *auth.TokenError
	switch {
	case err == nil && (perm == "" || p.Can(perm)):
		return p
	case err == nil:
		s.standbyLeaveAudit(audit.Entry{Actor: audit.Actor{Type: "token", ID: p.UserID, Name: p.Username, IP: ip}, Action: action + ".auth_failed", Result: audit.ResultDenied,
			Error: "missing permission " + string(perm)})
		writeJSON(w, http.StatusForbidden, problem(http.StatusForbidden, "", "missing permission "+string(perm)))
	case errors.As(err, &te):
		writeJSON(w, http.StatusUnauthorized, tokenProblem(te))
	case errors.Is(err, auth.ErrRateLimited):
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, problem(http.StatusTooManyRequests, standbyauth.CodeRateLimited, "too many attempts from this address; wait a minute"))
	default:
		writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "upgrade.standby", "the token could not be checked"))
	}
	return nil
}

func (s *Server) standbyUpgrade(r chi.Router) {
	r.Get("/api/v1/system/releases", func(w http.ResponseWriter, req *http.Request) {
		if s.standbyWrite(w, req, "release.list") == nil {
			return
		}
		st, err := s.releasesOrErr()
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "release.unavailable", err.Error()))
			return
		}
		l, err := st.List(relstore.KindManager)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, problem(http.StatusInternalServerError, "", err.Error()))
			return
		}
		v := ""
		if s.d.SelfUpgrade != nil {
			v = s.d.SelfUpgrade.Version
		}
		writeJSON(w, http.StatusOK, StandbyReleaseList{Releases: l, Running: v})
	})
	r.Post("/api/v1/system/releases", func(w http.ResponseWriter, req *http.Request) {
		p := s.standbyWrite(w, req, "release.upload")
		if p == nil {
			return
		}
		st, err := s.releasesOrErr()
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "release.unavailable", err.Error()))
			return
		}
		var sig []byte
		if h := req.Header.Get("X-Release-Signature"); h != "" {
			if sig, err = release.ParseSignature([]byte(h)); err != nil {
				writeJSON(w, http.StatusUnprocessableEntity, problem(http.StatusUnprocessableEntity, "release.refused", err.Error()))
				return
			}
		}
		e, err := st.Add(req.Body, req.ContentLength, req.Header.Get("X-Release-SHA256"), sig, relstore.KindManager, p.Username)
		ip := standbyauth.RemoteIP(req)
		ent := audit.Entry{Actor: audit.Actor{Type: "token", ID: p.UserID, Name: p.Username, IP: ip}, Action: "release.upload", TargetType: "release", Result: audit.ResultSuccess, Details: map[string]any{"via": "standby token"}}
		if err != nil {
			ent.Result, ent.Error = audit.ResultFailure, err.Error()
			s.standbyLeaveAudit(ent)
			var pd *ProblemDetails
			if errors.As(s.releaseErr(err), &pd) {
				writeJSON(w, pd.Status, pd)
				return
			}
			writeJSON(w, http.StatusInternalServerError, problem(http.StatusInternalServerError, "", err.Error()))
			return
		}
		ent.TargetID = e.ID
		s.standbyLeaveAudit(ent)
		writeJSON(w, http.StatusCreated, e)
	})
	r.Get("/api/v1/system/upgrade", func(w http.ResponseWriter, req *http.Request) {
		if s.standbyWrite(w, req, "system.upgrade.read") == nil {
			return
		}
		svc, err := s.selfOrErr()
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "upgrade.unavailable", err.Error()))
			return
		}
		u, err := svc.Last()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, problem(http.StatusInternalServerError, "", err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, SystemUpgradeStatus{Running: svc.Version, Last: u})
	})
	r.Post("/api/v1/system/upgrade", func(w http.ResponseWriter, req *http.Request) {
		p := s.standbyWrite(w, req, "system.upgrade")
		if p == nil {
			return
		}
		var in struct {
			Version      string `json:"version"`
			SafetyBackup bool   `json:"safety_backup"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4<<10)).Decode(&in); err != nil || in.Version == "" {
			writeJSON(w, http.StatusBadRequest, problem(http.StatusBadRequest, "upgrade.invalid", `{"version":"<a staged release's version>","safety_backup":true} is required`))
			return
		}
		s.standbyStart(w, req, p, selfupgrade.KindInstall, func(svc *selfupgrade.Service) (string, error) {
			j, err := svc.Start(in.Version, in.SafetyBackup, hostActor(p, "standby token"), "")
			if err != nil {
				return "", err
			}
			return j.Request.ID, nil
		}, "system.upgrade", map[string]any{"version": in.Version})
	})
	r.Post("/api/v1/system/upgrade/rollback", func(w http.ResponseWriter, req *http.Request) {
		p := s.standbyWrite(w, req, "system.upgrade.rollback")
		if p == nil {
			return
		}
		var in struct {
			Confirm       bool   `json:"confirm"`
			RestoreBackup bool   `json:"restore_backup"`
			ToVersion     string `json:"to_version"`
			Force         bool   `json:"force"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4<<10)).Decode(&in); err != nil || !in.Confirm {
			writeJSON(w, http.StatusUnprocessableEntity, problem(http.StatusUnprocessableEntity, "upgrade.confirm", `{"confirm":true} is required`))
			return
		}
		s.standbyStart(w, req, p, selfupgrade.KindRollback, func(svc *selfupgrade.Service) (string, error) {
			j, err := svc.StartRollback(in.RestoreBackup, hostActor(p, "standby token"), "")
			if err != nil {
				return "", err
			}
			return j.Request.ID, nil
		}, "system.upgrade.rollback", map[string]any{"restore_backup": strconv.FormatBool(in.RestoreBackup)})
	})
}

func (s *Server) standbyStart(w http.ResponseWriter, req *http.Request, p *auth.Principal, kind string, f func(*selfupgrade.Service) (string, error), action string, details map[string]any) {
	svc, err := s.selfOrErr()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "upgrade.unavailable", err.Error()))
		return
	}
	id, err := f(svc)
	e := audit.Entry{Actor: audit.Actor{Type: "token", ID: p.UserID, Name: p.Username, IP: standbyauth.RemoteIP(req)}, Action: action, TargetType: "system", TargetID: id,
		Result: audit.ResultSuccess, Details: details}
	if err != nil {
		e.Result, e.Error = audit.ResultFailure, err.Error()
		s.standbyLeaveAudit(e)
		var pd *ProblemDetails
		if errors.As(s.selfErr(err), &pd) {
			writeJSON(w, pd.Status, pd)
			return
		}
		writeJSON(w, http.StatusInternalServerError, problem(http.StatusInternalServerError, "", err.Error()))
		return
	}
	s.standbyLeaveAudit(e)
	writeJSON(w, http.StatusAccepted, SystemJob{JobID: id, Kind: kind, Status: "queued"})
}

// writeJSON answers a standby route (the standby handler has its own copy of this inside its constructor).
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
