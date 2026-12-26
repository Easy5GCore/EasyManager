package api

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
)

// MeBody describes the current user.
type MeBody struct {
	ID          uint64   `json:"id"`
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name"`
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
	Via         string   `json:"via"`
	CSRFToken   string   `json:"csrf_token,omitempty"`
	// MFASetupRequired: the sign-in policy requires two-factor sign-in and
	// this session has none yet; only enrolment and sign-out work.
	MFASetupRequired bool `json:"mfa_setup_required"`
}

func meOf(p *auth.Principal) MeBody {
	return MeBody{ID: p.UserID, Username: p.Username, DisplayName: p.DisplayName, Roles: p.Roles,
		Permissions: p.PermissionList(), Via: p.Via, CSRFToken: p.CSRFToken, MFASetupRequired: p.MFASetupRequired}
}

type meOutput struct {
	Body MeBody
}

type loginInput struct {
	Body struct {
		Username string `json:"username" minLength:"1" maxLength:"64"`
		Password string `json:"password" minLength:"1" maxLength:"1024"`
		Code     string `json:"code,omitempty" maxLength:"10" doc:"Authenticator-app code, for scripts: checked at once instead of returning an MFA challenge"`
	}
}

// LoginBody is the result of a sign-in step: signed in, or a second step
// is needed.
type LoginBody struct {
	Status string             `json:"status" enum:"signed_in,mfa_required"`
	Me     *MeBody            `json:"me,omitempty"`
	MFA    *auth.MFAChallenge `json:"mfa,omitempty"`
}

type loginOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      LoginBody
}

type setupStatusOutput struct {
	Body struct {
		NeedsSetup bool   `json:"needs_setup"`
		Version    string `json:"version"`
	}
}

type setupAdminInput struct {
	Body struct {
		SetupToken  string `json:"setup_token" minLength:"1" doc:"The one-time token written to /var/lib/easymanager/setup-token at install time, or the one whose SHA-256 the installer's answer file preseeded (setup_token_sha256)"`
		Username    string `json:"username" minLength:"2" maxLength:"64"`
		DisplayName string `json:"display_name,omitempty" maxLength:"128"`
		Password    string `json:"password" minLength:"12" maxLength:"1024"`
	}
}

func (s *Server) registerSetup() {
	huma.Register(s.api, huma.Operation{OperationID: "getSetupStatus", Method: http.MethodGet, Path: "/setup/status",
		Summary: "Whether first-run setup is required", Tags: []string{"setup"}, Security: []map[string][]string{}},
		func(ctx context.Context, _ *struct{}) (*setupStatusOutput, error) {
			n, err := s.d.Auth.UserCount(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			out := &setupStatusOutput{}
			out.Body.NeedsSetup = n == 0
			out.Body.Version = versionString()
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "createFirstAdmin", Method: http.MethodPost, Path: "/setup/admin",
		Summary: "Create the first administrator using the install-time setup token", Tags: []string{"setup"}, Security: []map[string][]string{}},
		func(ctx context.Context, in *setupAdminInput) (*loginOutput, error) {
			n, err := s.d.Auth.UserCount(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			tok := ""
			if s.d.SetupToken != nil {
				tok = s.d.SetupToken()
			}
			if n > 0 || tok == "" {
				return nil, huma.Error409Conflict("setup has already been completed")
			}
			if !SetupTokenMatches(tok, in.Body.SetupToken) {
				s.auditWrite(ctx, audit.Entry{Action: "setup.admin", Result: audit.ResultDenied, Error: "invalid setup token"})
				return nil, huma.Error403Forbidden("invalid setup token")
			}
			u, err := s.d.Auth.CreateUser(ctx, in.Body.Username, in.Body.DisplayName, in.Body.Password, []string{"admin"})
			if err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			if s.d.SetupDone != nil {
				s.d.SetupDone()
			}
			s.auditWrite(ctx, audit.Entry{Actor: audit.Actor{Type: "user", ID: u.ID, Name: u.Username, IP: clientIP(ctx)},
				Action: "setup.admin", TargetType: "user", TargetID: u.Username})
			res, err := s.d.Auth.Login(ctx, in.Body.Username, in.Body.Password, "", auth.RP{}, clientIP(ctx), "setup")
			if err != nil || res.Principal == nil {
				return nil, s.internal(fmt.Errorf("sign in the new administrator: %w", err))
			}
			c := s.sessionCookie(res.SessionToken, res.ExpiresAt)
			me := meOf(res.Principal)
			return &loginOutput{SetCookie: c.String(), Body: LoginBody{Status: "signed_in", Me: &me}}, nil
		})
}

func (s *Server) registerAuth() {
	huma.Register(s.api, huma.Operation{OperationID: "login", Method: http.MethodPost, Path: "/auth/login",
		Summary: "Sign in with username and password", Description: "Signs in, or returns an MFA challenge when the account has a passkey or an authenticator app: finish with /auth/login/passkey or /auth/login/totp.", Tags: []string{"auth"}, Security: []map[string][]string{}},
		func(ctx context.Context, in *loginInput) (*loginOutput, error) {
			rp, _ := s.passkeyHere(ctx)
			res, err := s.d.Auth.Login(ctx, in.Body.Username, in.Body.Password, in.Body.Code, rp, clientIP(ctx), userAgent(ctx))
			if err != nil {
				return nil, s.loginErr(ctx, in.Body.Username, "password", err)
			}
			if res.MFA != nil {
				return &loginOutput{Body: LoginBody{Status: "mfa_required", MFA: res.MFA}}, nil
			}
			method := "password"
			if in.Body.Code != "" {
				method = "password+totp"
			}
			return s.signedIn(ctx, res, method), nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "logout", Method: http.MethodPost, Path: "/auth/logout",
		Summary: "End the current session", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, _ *struct{}) (*struct {
			SetCookie http.Cookie `header:"Set-Cookie"`
		}, error) {
			p := principalFrom(ctx)
			if p != nil {
				_ = s.d.Auth.Logout(ctx, p)
				if s.d.Console != nil && p.SessionHash != nil {
					s.d.Console.DropSession(hex.EncodeToString(p.SessionHash))
				}
				s.auditWrite(ctx, audit.Entry{Action: "auth.logout", TargetType: "user", TargetID: p.Username})
			}
			c := s.sessionCookie("", time.Unix(0, 0))
			c.MaxAge = -1
			return &struct {
				SetCookie http.Cookie `header:"Set-Cookie"`
			}{SetCookie: c}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getMe", Method: http.MethodGet, Path: "/auth/me",
		Summary: "The current user, permissions and CSRF token", Tags: []string{"auth"}},
		func(ctx context.Context, _ *struct{}) (*meOutput, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			return &meOutput{Body: meOf(p)}, nil
		})

	type pwInput struct {
		Body struct {
			Current string `json:"current_password" minLength:"1"`
			New     string `json:"new_password" minLength:"12" maxLength:"1024"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "changeOwnPassword", Method: http.MethodPost, Path: "/auth/password",
		Summary: "Change your own password (ends your other sessions)", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *pwInput) (*struct{}, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			if err := s.recheckPassword(ctx, p, in.Body.Current, "auth.password_change"); err != nil {
				return nil, err
			}
			if err := s.d.Auth.SetPassword(ctx, p.UserID, in.Body.New, p.SessionHash); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "auth.password_change", TargetType: "user", TargetID: p.Username})
			return nil, nil
		})

	type totpBeginOutput struct {
		Body *auth.TOTPEnrollment
	}
	huma.Register(s.api, huma.Operation{OperationID: "beginTOTP", Method: http.MethodPost, Path: "/auth/totp/begin",
		Summary: "Start two-factor enrolment (returns a secret and otpauth URL)", Tags: []string{"auth"}},
		func(ctx context.Context, _ *struct{}) (*totpBeginOutput, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			if p.Via != "session" {
				return nil, huma.Error403Forbidden("two-factor enrolment needs an interactive session")
			}
			en, err := s.d.Auth.BeginTOTP(p.Username)
			if err != nil {
				return nil, s.internal(err)
			}
			return &totpBeginOutput{Body: en}, nil
		})

	type totpConfirmInput struct {
		Body struct {
			Secret   string `json:"secret" minLength:"16"`
			Code     string `json:"code" minLength:"6" maxLength:"8"`
			Password string `json:"password" minLength:"1" maxLength:"1024" doc:"Your password, to confirm it's you"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "confirmTOTP", Method: http.MethodPost, Path: "/auth/totp/confirm",
		Summary: "Turn on the authenticator app with a code (re-enter your password)", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *totpConfirmInput) (*struct{}, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			if p.Via != "session" {
				return nil, huma.Error403Forbidden("two-factor enrolment needs an interactive session")
			}
			if err := s.recheckPassword(ctx, p, in.Body.Password, "auth.totp_enable"); err != nil {
				return nil, err
			}
			if err := s.d.Auth.ConfirmTOTP(ctx, p.UserID, in.Body.Secret, in.Body.Code); err != nil {
				switch {
				case errors.Is(err, auth.ErrMFAInvalid):
					return nil, huma.Error422UnprocessableEntity(err.Error())
				case errors.Is(err, auth.ErrTOTPOn):
					return nil, huma.Error409Conflict(err.Error())
				}
				return nil, s.internal(err)
			}
			if err := s.d.Auth.MarkSessionMFA(ctx, p.SessionHash); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "auth.totp_enable", TargetType: "user", TargetID: p.Username})
			return nil, nil
		})

	type totpDisableInput struct {
		Body struct {
			Password string `json:"password" minLength:"1"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "disableTOTP", Method: http.MethodPost, Path: "/auth/totp/disable",
		Summary: "Turn off two-factor authentication (re-enter your password)", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *totpDisableInput) (*struct{}, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			if err := s.recheckPassword(ctx, p, in.Body.Password, "auth.totp_disable"); err != nil {
				return nil, err
			}
			if err := s.d.Auth.DisableTOTP(ctx, p.UserID); err != nil {
				if errors.Is(err, auth.ErrLastFactor) {
					return nil, huma.Error409Conflict(err.Error())
				}
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "auth.totp_disable", TargetType: "user", TargetID: p.Username})
			return nil, nil
		})
}
