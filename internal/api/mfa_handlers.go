package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/settingsver"
)

// Two-factor sign-in: passkeys (preferred) and authenticator apps, the
// second sign-in step, passkey-only sign-in, the sign-in policy and the
// administrator reset.

// PasskeyHere says whether passkeys work on the address this request used.
// Passkeys are bound to a host name; EasyManager accepts the DNS names of the
// GUI certificate, so the browser also trusts the name.
type PasskeyHere struct {
	Available bool     `json:"available"`
	RPID      string   `json:"rp_id,omitempty" doc:"The host name passkeys are registered for here"`
	Reason    string   `json:"reason,omitempty" doc:"Why passkeys don't work here"`
	Names     []string `json:"names" doc:"Host names passkeys can be used on: the GUI certificate's DNS names"`
}

type requestInfo struct {
	host string // Host header as sent
	tls  bool
	ua   string
	// local is the address the request arrived on (the server side of the connection)
	local net.Addr
}

func userAgent(ctx context.Context) string {
	ri, _ := ctx.Value(requestInfoKey).(requestInfo)
	return ri.ua
}

// certNameMatches reports whether host is one of names (with one-label
// wildcards).
func certNameMatches(host string, names []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, n := range names {
		n = strings.ToLower(strings.TrimSuffix(n, "."))
		if n == host {
			return true
		}
		if rest, ok := strings.CutPrefix(n, "*."); ok {
			if i := strings.IndexByte(host, '.'); i > 0 && host[i+1:] == rest {
				return true
			}
		}
	}
	return false
}

// rpFor works out the relying party for a Host header.
func rpFor(hostHeader string, isTLS bool, names []string) (auth.RP, PasskeyHere) {
	// Only names that can carry passkeys: localhost or dotted names.
	here := PasskeyHere{Names: []string{}}
	for _, n := range names {
		if auth.ValidRPID(strings.TrimPrefix(n, "*.")) == nil {
			here.Names = append(here.Names, n)
		}
	}
	host := strings.ToLower(hostHeader)
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	name = strings.Trim(name, "[]")
	switch {
	case !isTLS:
		here.Reason = "Passkeys need HTTPS."
	case name == "":
		here.Reason = "The browser didn't send a host name."
	case net.ParseIP(name) != nil:
		here.Reason = fmt.Sprintf("Passkeys don't work on an IP address (%s). Open EasyManager by a name in its certificate.", name)
	case auth.ValidRPID(name) != nil:
		here.Reason = fmt.Sprintf("Passkeys need a full host name with a dot, such as manager.example.net; %s has none. Open EasyManager by such a name in its certificate (System → Certificate).", name)
	case !certNameMatches(name, names):
		here.Reason = fmt.Sprintf("%s isn't one of the GUI certificate's names, so passkeys are off on this address. Add it in System → Certificate, or open EasyManager by one of the names listed.", name)
	default:
		here.Available = true
		here.RPID = name
		return auth.RP{ID: name, Origin: "https://" + host}, here
	}
	return auth.RP{}, here
}

func (s *Server) passkeyHere(ctx context.Context) (auth.RP, PasskeyHere) {
	ri, _ := ctx.Value(requestInfoKey).(requestInfo)
	var names []string
	if s.d.TLS != nil {
		if ci, err := s.d.TLS.Info(); err == nil {
			names = ci.DNSNames
		}
	}
	return rpFor(ri.host, ri.tls, names)
}

// signedIn sets the session cookie and audits a completed sign-in.
func (s *Server) signedIn(ctx context.Context, res *auth.LoginResult, method string) *loginOutput {
	s.auditWrite(ctx, audit.Entry{Actor: audit.Actor{Type: "user", ID: res.Principal.UserID, Name: res.Principal.Username, IP: clientIP(ctx)},
		Action: "auth.login", TargetType: "user", TargetID: res.Principal.Username, Details: map[string]any{"method": method}})
	c := s.sessionCookie(res.SessionToken, res.ExpiresAt)
	me := meOf(res.Principal)
	return &loginOutput{SetCookie: c.String(), Body: LoginBody{Status: "signed_in", Me: &me}}
}

// loginErr maps a sign-in failure to an HTTP error and audits it.
func (s *Server) loginErr(ctx context.Context, username, method string, err error) error {
	entry := audit.Entry{Actor: audit.Actor{Type: "anonymous", Name: username, IP: clientIP(ctx)},
		Action: "auth.login", TargetType: "user", TargetID: username, Result: audit.ResultFailure, Error: err.Error(),
		Details: map[string]any{"method": method}}
	switch {
	case errors.Is(err, auth.ErrRateLimited):
		s.auditWrite(ctx, entry)
		return huma.Error429TooManyRequests(err.Error())
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrMFAInvalid),
		errors.Is(err, auth.ErrLocked), errors.Is(err, auth.ErrDisabled), errors.Is(err, auth.ErrMFAExpired),
		errors.Is(err, auth.ErrPasskey):
		s.auditWrite(ctx, entry)
		return huma.Error401Unauthorized(err.Error())
	case errors.Is(err, auth.ErrPasskeyHere), errors.Is(err, auth.ErrPasskeySignInOff):
		return huma.Error409Conflict(err.Error())
	}
	return s.internal(err)
}

// webauthnJSON turns library options into a JSON object for the browser.
func webauthnJSON(raw json.RawMessage) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

type passkeyOptionsBody struct {
	Options map[string]any `json:"options" doc:"WebAuthn options: pass publicKey to navigator.credentials (binary fields are base64url)"`
	Flow    string         `json:"flow,omitempty" doc:"Send back with the result"`
}

func (s *Server) registerMFA() {
	tags := []string{"auth"}
	public := []map[string][]string{}

	type ticketInput struct {
		Body struct {
			Ticket string `json:"ticket" minLength:"1" maxLength:"128"`
		}
	}
	type totpStepInput struct {
		Body struct {
			Ticket string `json:"ticket" minLength:"1" maxLength:"128"`
			Code   string `json:"code" minLength:"6" maxLength:"8"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "loginTOTP", Method: http.MethodPost, Path: "/auth/login/totp",
		Summary: "Finish signing in with an authenticator-app code", Tags: tags, Security: public},
		func(ctx context.Context, in *totpStepInput) (*loginOutput, error) {
			user := s.d.Auth.MFAUser(ctx, in.Body.Ticket)
			res, err := s.d.Auth.FinishTOTPMFA(ctx, in.Body.Ticket, in.Body.Code, clientIP(ctx), userAgent(ctx))
			if err != nil {
				return nil, s.loginErr(ctx, user, "totp", err)
			}
			return s.signedIn(ctx, res, "password+totp"), nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "loginPasskeyOptions", Method: http.MethodPost, Path: "/auth/login/passkey/options",
		Summary: "Passkey options for the second sign-in step", Tags: tags, Security: public},
		func(ctx context.Context, in *ticketInput) (*struct{ Body passkeyOptionsBody }, error) {
			rp, _ := s.passkeyHere(ctx)
			raw, err := s.d.Auth.PasskeyMFAOptions(ctx, in.Body.Ticket, rp)
			if err != nil {
				return nil, s.loginErr(ctx, s.d.Auth.MFAUser(ctx, in.Body.Ticket), "passkey", err)
			}
			m, err := webauthnJSON(raw)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body passkeyOptionsBody }{Body: passkeyOptionsBody{Options: m}}, nil
		})

	type passkeyStepInput struct {
		Body struct {
			Ticket     string         `json:"ticket" minLength:"1" maxLength:"128"`
			Credential map[string]any `json:"credential" doc:"The PublicKeyCredential as JSON (binary fields base64url), as from toJSON()"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "loginPasskey", Method: http.MethodPost, Path: "/auth/login/passkey",
		Summary: "Finish signing in with a passkey", Tags: tags, Security: public},
		func(ctx context.Context, in *passkeyStepInput) (*loginOutput, error) {
			rp, _ := s.passkeyHere(ctx)
			user := s.d.Auth.MFAUser(ctx, in.Body.Ticket)
			b, err := json.Marshal(in.Body.Credential)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity("bad credential")
			}
			res, err := s.d.Auth.FinishPasskeyMFA(ctx, in.Body.Ticket, rp, b, clientIP(ctx), userAgent(ctx))
			if err != nil {
				return nil, s.loginErr(ctx, user, "passkey", err)
			}
			return s.signedIn(ctx, res, "password+passkey"), nil
		})

	type signInOptionsBody struct {
		PasskeySignIn bool        `json:"passkey_signin" doc:"A passkey alone can be used to sign in here"`
		Passkeys      PasskeyHere `json:"passkeys"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getSignInOptions", Method: http.MethodGet, Path: "/auth/sign-in-options",
		Summary: "How users can sign in on this address", Tags: tags, Security: public},
		func(ctx context.Context, _ *struct{}) (*struct{ Body signInOptionsBody }, error) {
			_, here := s.passkeyHere(ctx)
			here.Names = []string{} // don't list host names before sign-in
			return &struct{ Body signInOptionsBody }{Body: signInOptionsBody{
				PasskeySignIn: here.Available && s.d.Auth.Policy(ctx).PasskeySignIn, Passkeys: here}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "passkeySignInOptions", Method: http.MethodPost, Path: "/auth/passkey-signin/options",
		Summary: "Start signing in with a passkey alone", Tags: tags, Security: public},
		func(ctx context.Context, _ *struct{}) (*struct{ Body passkeyOptionsBody }, error) {
			rp, _ := s.passkeyHere(ctx)
			raw, flow, err := s.d.Auth.PasskeySignInOptions(ctx, rp, clientIP(ctx))
			if err != nil {
				return nil, s.loginErr(ctx, "", "passkey-only", err)
			}
			m, err := webauthnJSON(raw)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body passkeyOptionsBody }{Body: passkeyOptionsBody{Options: m, Flow: flow}}, nil
		})

	type passkeySignInInput struct {
		Body struct {
			Flow       string         `json:"flow" minLength:"1" maxLength:"128"`
			Credential map[string]any `json:"credential" doc:"The PublicKeyCredential as JSON (binary fields base64url), as from toJSON()"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "passkeySignIn", Method: http.MethodPost, Path: "/auth/passkey-signin",
		Summary: "Sign in with a passkey alone (it must verify the user)", Tags: tags, Security: public},
		func(ctx context.Context, in *passkeySignInInput) (*loginOutput, error) {
			rp, _ := s.passkeyHere(ctx)
			b, err := json.Marshal(in.Body.Credential)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity("bad credential")
			}
			res, err := s.d.Auth.FinishPasskeySignIn(ctx, in.Body.Flow, rp, b, clientIP(ctx), userAgent(ctx))
			if err != nil {
				return nil, s.loginErr(ctx, "", "passkey-only", err)
			}
			return s.signedIn(ctx, res, "passkey"), nil
		})

	// --- your own methods ---

	type securityBody struct {
		auth.Security
		Here          PasskeyHere `json:"here" doc:"Whether passkeys work on the address in use"`
		SetupRequired bool        `json:"setup_required" doc:"The policy requires two-factor sign-in and this session has none yet"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getSecurity", Method: http.MethodGet, Path: "/auth/security",
		Summary: "Your sign-in methods: passkeys and authenticator app", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body securityBody }, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			sec, err := s.d.Auth.Security(ctx, p.UserID)
			if err != nil {
				return nil, s.internal(err)
			}
			_, here := s.passkeyHere(ctx)
			return &struct{ Body securityBody }{Body: securityBody{Security: *sec, Here: here, SetupRequired: p.MFASetupRequired}}, nil
		})

	interactive := func(ctx context.Context) (*auth.Principal, error) {
		p, err := require(ctx, "")
		if err != nil {
			return nil, err
		}
		if p.Via != "session" {
			return nil, huma.Error403Forbidden("passkeys are managed from an interactive session")
		}
		return p, nil
	}

	type beginPasskeyInput struct {
		Body struct {
			Password string `json:"password" minLength:"1" maxLength:"1024" doc:"Your password, to confirm it's you"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "beginPasskeyRegistration", Method: http.MethodPost, Path: "/auth/passkeys/options",
		Summary: "Start adding a passkey (re-enter your password)", Tags: tags},
		func(ctx context.Context, in *beginPasskeyInput) (*struct{ Body passkeyOptionsBody }, error) {
			p, err := interactive(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.recheckPassword(ctx, p, in.Body.Password, "auth.passkey_add"); err != nil {
				return nil, err
			}
			rp, here := s.passkeyHere(ctx)
			if !here.Available {
				return nil, huma.Error409Conflict(here.Reason)
			}
			raw, flow, err := s.d.Auth.BeginPasskeyRegistration(ctx, p.UserID, rp)
			if err != nil {
				return nil, s.passkeyErr(err)
			}
			m, err := webauthnJSON(raw)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body passkeyOptionsBody }{Body: passkeyOptionsBody{Options: m, Flow: flow}}, nil
		})

	type addPasskeyInput struct {
		Body struct {
			Flow       string         `json:"flow" minLength:"1" maxLength:"128"`
			Name       string         `json:"name,omitempty" maxLength:"64" doc:"A name to tell your passkeys apart, e.g. the device"`
			Credential map[string]any `json:"credential" doc:"The PublicKeyCredential as JSON (binary fields base64url), as from toJSON()"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "addPasskey", Method: http.MethodPost, Path: "/auth/passkeys",
		Summary: "Finish adding a passkey", Tags: tags, DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *addPasskeyInput) (*struct{ Body *auth.Passkey }, error) {
			p, err := interactive(ctx)
			if err != nil {
				return nil, err
			}
			rp, here := s.passkeyHere(ctx)
			if !here.Available {
				return nil, huma.Error409Conflict(here.Reason)
			}
			b, err := json.Marshal(in.Body.Credential)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity("bad credential")
			}
			pk, err := s.d.Auth.FinishPasskeyRegistration(ctx, p.UserID, in.Body.Flow, rp, in.Body.Name, b)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "auth.passkey_add", TargetType: "user", TargetID: p.Username, Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.passkeyErr(err)
			}
			if err := s.d.Auth.MarkSessionMFA(ctx, p.SessionHash); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "auth.passkey_add", TargetType: "user", TargetID: p.Username,
				Details: map[string]any{"passkey": pk.Name, "host": pk.RPID}})
			return &struct{ Body *auth.Passkey }{Body: pk}, nil
		})

	type renamePasskeyInput struct {
		ID   uint64 `path:"id"`
		Body struct {
			Name string `json:"name" minLength:"1" maxLength:"64"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "renamePasskey", Method: http.MethodPatch, Path: "/auth/passkeys/{id}",
		Summary: "Rename one of your passkeys", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *renamePasskeyInput) (*struct{}, error) {
			p, err := interactive(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.d.Auth.RenamePasskey(ctx, p.UserID, in.ID, in.Body.Name); err != nil {
				return nil, s.passkeyErr(err)
			}
			return nil, nil
		})

	type deletePasskeyInput struct {
		ID   uint64 `path:"id"`
		Body struct {
			Password string `json:"password" minLength:"1" maxLength:"1024"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "deletePasskey", Method: http.MethodPost, Path: "/auth/passkeys/{id}/delete",
		Summary: "Remove one of your passkeys (re-enter your password)", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *deletePasskeyInput) (*struct{}, error) {
			p, err := interactive(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.recheckPassword(ctx, p, in.Body.Password, "auth.passkey_remove"); err != nil {
				return nil, err
			}
			if err := s.d.Auth.DeletePasskey(ctx, p.UserID, in.ID); err != nil {
				return nil, s.passkeyErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "auth.passkey_remove", TargetType: "user", TargetID: p.Username,
				Details: map[string]any{"passkey_id": in.ID}})
			return nil, nil
		})

	// --- policy and administrator reset ---

	huma.Register(s.api, huma.Operation{OperationID: "getSignInPolicy", Method: http.MethodGet, Path: "/auth/policy",
		Summary: "The sign-in policy", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body auth.Policy }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			return &struct{ Body auth.Policy }{Body: s.d.Auth.Policy(ctx)}, nil
		})

	type policyInput struct {
		Body auth.Policy
	}
	huma.Register(s.api, huma.Operation{OperationID: "setSignInPolicy", Method: http.MethodPut, Path: "/auth/policy",
		Summary: "Change the sign-in policy", Tags: tags},
		func(ctx context.Context, in *policyInput) (*struct{ Body auth.Policy }, error) {
			p, err := require(ctx, auth.PermUsersManage)
			if err != nil {
				return nil, err
			}
			before := s.d.Auth.Policy(ctx)
			if err := s.d.Auth.SetPolicy(ctx, p.UserID, in.Body); err != nil {
				if errors.Is(err, auth.ErrNoFactor) {
					return nil, huma.Error409Conflict(err.Error())
				}
				return nil, s.internal(err)
			}
			s.recordSetting(ctx, histAuth, before, in.Body, settingsver.SourceSave, actorOf(ctx), "")
			s.auditWrite(ctx, audit.Entry{Action: "auth.policy_set", TargetType: "settings", TargetID: "sign-in",
				Details: map[string]any{"require_2fa": in.Body.Require2FA, "passkey_signin": in.Body.PasskeySignIn}})
			return &struct{ Body auth.Policy }{Body: s.d.Auth.Policy(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "resetUserMFA", Method: http.MethodPost, Path: "/users/{id}/mfa/reset",
		Summary: "Remove a user's passkeys and authenticator app (lost device)", Description: "Also ends the user's sessions. With two-factor sign-in required, they set up a new method at their next sign-in.",
		Tags: []string{"users"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *idPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			u, err := s.d.Auth.GetUser(ctx, in.ID)
			if err != nil {
				return nil, s.authErr(err)
			}
			if err := s.d.Auth.ResetMFA(ctx, in.ID); err != nil {
				return nil, s.authErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "auth.mfa_reset", TargetType: "user", TargetID: u.Username})
			return nil, nil
		})
}

// recheckPassword confirms the signed-in user's password before a
// sensitive change; a wrong one is audited under action.
func (s *Server) recheckPassword(ctx context.Context, p *auth.Principal, password, action string) error {
	ok, err := s.d.Auth.VerifyUserPassword(ctx, p.UserID, password)
	switch {
	case errors.Is(err, auth.ErrRateLimited):
		return huma.Error429TooManyRequests(err.Error())
	case err != nil:
		return s.internal(err)
	case !ok:
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "user", TargetID: p.Username, Result: audit.ResultFailure, Error: "wrong password"})
		return huma.Error403Forbidden("password is incorrect")
	}
	return nil
}

func (s *Server) passkeyErr(err error) error {
	switch {
	case errors.Is(err, auth.ErrMFAExpired):
		return huma.Error409Conflict("the passkey request expired; try again")
	case errors.Is(err, auth.ErrPasskeyHere), errors.Is(err, auth.ErrLastFactor), errors.Is(err, auth.ErrConflict):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, auth.ErrNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, auth.ErrPasskey), errors.Is(err, auth.ErrTooManyPasskeys):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	if strings.HasPrefix(err.Error(), "the name must") {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return s.internal(err)
}
