package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/standbyauth"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/hapair"
)

// Leave the pair on the standby node, by API token. The standby has no
// sessions (its database is a read-only replica), so the leave takes an API
// token as the bearer token: no credentials, no CSRF token (a token is not an
// ambient credential). The token is checked against the replica without
// recording its use; its account needs system.write, as the active node's
// POST /ha/leave does. The leave itself is the root helper's (the request goes
// into the exchange directory, like on the active node). The attempt is
// audited to the journal and to the audit spool, which the API imports when
// it can write its database again (after the leave, as a single node).

// StandbyVerifier checks an API token against a standby's read-only replica
// (auth.Service.VerifyStandbyToken).
type StandbyVerifier interface {
	VerifyStandbyToken(ctx context.Context, token, ip string) (*auth.Principal, error)
}

// PathStandbyLeave is the standby's Leave the pair.
const PathStandbyLeave = "/api/v1/ha/leave"

func (s *Server) standbyLeave(r interface {
	Post(string, http.HandlerFunc)
}, writeJSON func(http.ResponseWriter, int, any)) {
	r.Post(PathStandbyLeave, func(w http.ResponseWriter, req *http.Request) {
		ip := standbyauth.RemoteIP(req)
		tok := standbyauth.Bearer(req)
		if tok == "" {
			writeJSON(w, http.StatusUnauthorized, problem(http.StatusUnauthorized, standbyauth.CodeAuthRequired,
				"this standby node takes an API token as the bearer token to leave the pair (sign in to the active node to use a session)"))
			return
		}
		if s.d.HA == nil || s.d.StandbyAuth == nil {
			writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "ha.leave", "this node cannot check a token: run easymanagerctl ha leave as root"))
			return
		}
		p, err := s.d.StandbyAuth.VerifyStandbyToken(req.Context(), tok, ip)
		var te *auth.TokenError
		switch {
		case err == nil && !p.Can(auth.PermSystemWrite):
			s.standbyLeaveAudit(audit.Entry{Actor: audit.Actor{Type: "token", ID: p.UserID, Name: p.Username, IP: ip}, Action: "ha.leave.auth_failed",
				TargetType: "ha", Result: audit.ResultDenied, Error: "missing permission " + string(auth.PermSystemWrite)})
			writeJSON(w, http.StatusForbidden, problem(http.StatusForbidden, "", "missing permission "+string(auth.PermSystemWrite)))
			return
		case err == nil:
		case errors.As(err, &te):
			s.standbyLeaveAudit(audit.Entry{Actor: audit.Actor{Type: "token", Name: te.Username, IP: ip}, Action: "ha.leave.auth_failed",
				TargetType: "ha", Result: audit.ResultDenied, Error: err.Error()})
			writeJSON(w, http.StatusUnauthorized, tokenProblem(te))
			return
		case errors.Is(err, auth.ErrRateLimited):
			w.Header().Set("Retry-After", "60")
			writeJSON(w, http.StatusTooManyRequests, problem(http.StatusTooManyRequests, standbyauth.CodeRateLimited, "too many attempts from this address; wait a minute"))
			return
		default:
			s.d.Log.Warn("standby token check", "err", err)
			writeJSON(w, http.StatusServiceUnavailable, problem(http.StatusServiceUnavailable, "ha.leave",
				"the token could not be checked (this node's database did not answer): run easymanagerctl ha leave as root"))
			return
		}
		var in HALeaveRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, problem(http.StatusBadRequest, "ha.invalid", `a leave request is required: {"confirm":"LEAVE"}`))
			return
		}
		if in.Confirm != "LEAVE" {
			writeJSON(w, http.StatusUnprocessableEntity, problem(http.StatusUnprocessableEntity, "ha.confirm", "type LEAVE to confirm"))
			return
		}
		n, _ := s.d.HA.node()
		if n == nil {
			writeJSON(w, http.StatusConflict, problem(http.StatusConflict, "ha.single", "this node is not part of a pair"))
			return
		}
		if rl := s.d.HA.role().Role; rl == "active" || rl == "promoting" {
			writeJSON(w, http.StatusConflict, problem(http.StatusConflict, "ha.leave", "this node is "+rl+": it holds the active role; switch over first"))
			return
		}
		rq := hapair.Request{Action: hapair.ActionLeave, Force: in.Force, By: p.Username}
		out, err := s.d.HA.Exchange.Submit(rq, s.netNow())
		e := audit.Entry{Actor: audit.Actor{Type: "token", ID: p.UserID, Name: p.Username, IP: ip}, Action: "ha.leave", TargetType: "ha",
			Result: audit.ResultSuccess, Details: map[string]any{"force": in.Force, "via": "standby token"}}
		if err != nil {
			e.Result, e.Error = audit.ResultFailure, err.Error()
			s.standbyLeaveAudit(e)
			code, status := "ha.busy", http.StatusConflict
			if !errors.Is(err, hapair.ErrBusy) {
				code, status = "ha.request_failed", http.StatusInternalServerError
			}
			writeJSON(w, status, problem(status, code, err.Error()))
			return
		}
		e.TargetID = out.ID
		s.standbyLeaveAudit(e)
		writeJSON(w, http.StatusAccepted, HAPairResult{ID: out.ID})
	})
}

// standbyLeaveAudit writes e to the journal and to the audit spool.
func (s *Server) standbyLeaveAudit(e audit.Entry) {
	if s.onAudit != nil {
		s.onAudit(e)
	}
	s.d.Log.Info("audit", "action", e.Action, "result", e.Result, "actor", e.Actor.Name, "ip", e.Actor.IP, "error", e.Error, "standby", true)
	if dir := s.d.Config.StateDir; dir != "" {
		if err := audit.AppendSpool(audit.SpoolPath(dir), time.Now(), e); err != nil {
			s.d.Log.Warn("audit spool", "action", e.Action, "err", err)
		}
	}
}
