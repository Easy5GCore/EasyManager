package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
)

// Service accounts: machine principals for automation (provisioning
// systems, monitoring). They have roles like users, never a password, and
// authenticate only with API tokens, which may be bound to source
// addresses.

var saTags = []string{"service-accounts"}

type serviceAccountInput struct {
	Name        string   `json:"name" minLength:"2" maxLength:"64" pattern:"^[A-Za-z0-9._-]+$" example:"monitoring-bot" doc:"Unique name (letters, digits, '.', '_' or '-')"`
	Description string   `json:"description,omitempty" required:"false" maxLength:"200" example:"Monitoring system"`
	Roles       []string `json:"roles" minItems:"1" example:"[\"automation-readonly\"]" doc:"Role names (GET /roles): automation-readonly (every *.read), operator, or your own roles"`
}

type serviceTokenInput struct {
	Name           string     `json:"name" minLength:"1" maxLength:"64" example:"crm-prod"`
	Permissions    []string   `json:"permissions,omitempty" required:"false" example:"[\"config.read\",\"services.read\"]" doc:"Restrict the token to these permissions (each must be in the account's roles); absent: all of the account's permissions"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty" required:"false" doc:"Absent: never expires"`
	AllowedSources []string   `json:"allowed_sources,omitempty" required:"false" example:"[\"198.51.100.0/24\"]" doc:"The token works only from these addresses or CIDRs (401 auth.source_not_allowed otherwise); absent: anywhere"`
}

func (s *Server) serviceAccount(ctx context.Context, id uint64) (*auth.ServiceAccount, error) {
	a, err := s.d.Auth.ServiceAccount(ctx, id)
	if errors.Is(err, auth.ErrNotFound) {
		return nil, problem(http.StatusNotFound, "service_account.not_found", "no such service account")
	}
	if err != nil {
		return nil, s.internal(err)
	}
	return a, nil
}

func (s *Server) registerServiceAccounts() {
	huma.Register(s.api, huma.Operation{OperationID: "listServiceAccounts", Method: http.MethodGet, Path: "/service-accounts", Tags: saTags,
		Summary:     "Service accounts with their tokens",
		Description: "Machine principals (no password; API tokens only)."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []auth.ServiceAccount }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			list, err := s.d.Auth.ServiceAccounts(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []auth.ServiceAccount }{Body: list}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "createServiceAccount", Method: http.MethodPost, Path: "/service-accounts", Tags: saTags,
		Summary:       "Create a service account",
		Description:   "201 with the account. Then POST /service-accounts/{id}/tokens for its token. 409 service_account.exists for a taken name; 422 for an unknown role.",
		DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *struct{ Body serviceAccountInput }) (*struct{ Body *auth.ServiceAccount }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			id, err := s.d.Auth.CreateServiceAccount(ctx, in.Body.Name, in.Body.Description, in.Body.Roles)
			if errors.Is(err, auth.ErrConflict) {
				return nil, problem(http.StatusConflict, "service_account.exists", "a user or service account has that name")
			}
			if err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "invalid", err.Error())
			}
			a, err := s.serviceAccount(ctx, id)
			if err != nil {
				return nil, err
			}
			s.auditWrite(ctx, audit.Entry{Action: "service_account.create", TargetType: "user", TargetID: in.Body.Name, Details: map[string]any{"roles": in.Body.Roles}})
			return &struct{ Body *auth.ServiceAccount }{Body: a}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteServiceAccount", Method: http.MethodDelete, Path: "/service-accounts/{id}", Tags: saTags,
		Summary:     "Delete a service account and its tokens",
		Description: "204.", DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *idPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			a, err := s.serviceAccount(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if err := s.d.Auth.DeleteServiceAccount(ctx, in.ID); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "service_account.delete", TargetType: "user", TargetID: a.Name})
			return &struct{}{}, nil
		})

	type patchIn struct {
		ID   uint64 `path:"id"`
		Body serviceAccountPatch
	}
	huma.Register(s.api, huma.Operation{OperationID: "updateServiceAccount", Method: http.MethodPatch, Path: "/service-accounts/{id}", Tags: saTags,
		Summary: "Change a service account's description, roles or state",
		Description: "200 with the account. Absent fields are unchanged. disabled=true stops every token of the account at once (401 " +
			"auth.token_revoked) without revoking them: disabled=false makes them work again. 422 for an unknown role; 404 for an unknown account."},
		func(ctx context.Context, in *patchIn) (*struct{ Body *auth.ServiceAccount }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			a, err := s.serviceAccount(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if in.Body.Roles != nil && len(in.Body.Roles) == 0 {
				return nil, problem(http.StatusUnprocessableEntity, "invalid", "give the account at least one role",
					&huma.ErrorDetail{Location: "body.roles", Message: "at least one role"})
			}
			if in.Body.Description != nil {
				if err := s.d.Auth.SetServiceAccountDescription(ctx, in.ID, *in.Body.Description); err != nil {
					return nil, s.authErr(err)
				}
			}
			if in.Body.Roles != nil || in.Body.Disabled != nil {
				if _, err := s.d.Auth.UpdateUser(ctx, in.ID, auth.UserUpdate{Roles: in.Body.Roles, Disabled: in.Body.Disabled}); err != nil {
					return nil, s.authErr(err)
				}
			}
			out, err := s.serviceAccount(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			s.auditWrite(ctx, audit.Entry{Action: "service_account.update", TargetType: "user", TargetID: a.Name,
				Details: map[string]any{"description": in.Body.Description, "roles": in.Body.Roles, "disabled": in.Body.Disabled}})
			return &struct{ Body *auth.ServiceAccount }{Body: out}, nil
		})

	type tokenIn struct {
		ID   uint64 `path:"id"`
		Body serviceTokenInput
	}
	huma.Register(s.api, huma.Operation{OperationID: "createServiceAccountToken", Method: http.MethodPost, Path: "/service-accounts/{id}/tokens", Tags: saTags,
		Summary:       "Issue a token for a service account (shown once)",
		Description:   "201 with the token (emgr_…). Send it as Authorization: Bearer. Bind it to source addresses with allowed_sources.",
		DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *tokenIn) (*struct{ Body *auth.CreatedToken }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			a, err := s.serviceAccount(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			var perms []auth.Permission
			for _, p := range in.Body.Permissions {
				perms = append(perms, auth.Permission(p))
			}
			t, err := s.d.Auth.CreateToken(ctx, in.ID, in.Body.Name, auth.TokenOptions{Perms: perms, Expires: in.Body.ExpiresAt, AllowedSources: in.Body.AllowedSources})
			if err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "invalid", err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "service_account.token_create", TargetType: "token", TargetID: t.Prefix,
				Details: map[string]any{"account": a.Name, "permissions": in.Body.Permissions, "allowed_sources": in.Body.AllowedSources}})
			return &struct{ Body *auth.CreatedToken }{Body: t}, nil
		})

	type tokenPath struct {
		ID      uint64 `path:"id"`
		TokenID uint64 `path:"token_id"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "revokeServiceAccountToken", Method: http.MethodDelete, Path: "/service-accounts/{id}/tokens/{token_id}", Tags: saTags,
		Summary: "Revoke a service account's token", Description: "204: the token stops working at once (its next call gets 401 auth.token_revoked). 404 for an unknown account or token.", DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *tokenPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			if _, err := s.serviceAccount(ctx, in.ID); err != nil {
				return nil, err
			}
			if err := s.d.Auth.RevokeAPIToken(ctx, in.TokenID, in.ID); err != nil {
				if errors.Is(err, auth.ErrNotFound) {
					return nil, problem(http.StatusNotFound, "not_found", "no such token")
				}
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "service_account.token_revoke", TargetType: "token", TargetID: "", Details: map[string]any{"account_id": in.ID, "token_id": in.TokenID}})
			return &struct{}{}, nil
		})

	type rotateIn struct {
		ID      uint64 `path:"id"`
		TokenID uint64 `path:"token_id"`
		Body    *struct {
			GraceMinutes int `json:"grace_minutes,omitempty" required:"false" minimum:"0" maximum:"60" example:"10" doc:"How long the old token keeps working (0-60 minutes; 0 or absent: it stops at once)"`
		}
	}
	type rotateOut struct {
		Body *rotatedToken
	}
	huma.Register(s.api, huma.Operation{OperationID: "rotateServiceAccountToken", Method: http.MethodPost, Path: "/service-accounts/{id}/tokens/{token_id}/rotate", Tags: saTags,
		Summary: "Rotate a service account's token (the new one is shown once)",
		Description: "201 with a new token that has the old one's name, permissions, allowed sources and expiry. The old token is revoked at " +
			"once, or keeps working for grace_minutes (1-60) so the client can switch. 404 for an unknown account or token; 409 " +
			"service_account.token_inactive for " +
			"a revoked or expired token (issue a new one instead).",
		DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *rotateIn) (*rotateOut, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			a, err := s.serviceAccount(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			var old *auth.APIToken
			for i := range a.Tokens {
				if a.Tokens[i].ID == in.TokenID {
					old = &a.Tokens[i]
				}
			}
			if old == nil {
				return nil, problem(http.StatusNotFound, "not_found", "no such token")
			}
			grace := 0
			if in.Body != nil {
				grace = in.Body.GraceMinutes
			}
			now := time.Now().UTC()
			opts, oldUntil, perr := rotation(*old, now, grace)
			if perr != nil {
				return nil, perr
			}
			t, err := s.d.Auth.CreateToken(ctx, in.ID, old.Name, opts)
			if err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "invalid", err.Error())
			}
			if oldUntil == nil {
				err = s.d.Auth.RevokeAPIToken(ctx, old.ID, in.ID)
			} else {
				err = s.d.Auth.SetTokenExpiry(ctx, old.ID, *oldUntil)
			}
			if err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "service_account.token_rotate", TargetType: "token", TargetID: t.Prefix,
				Details: map[string]any{"account": a.Name, "old_prefix": old.Prefix, "grace_minutes": grace}})
			return &rotateOut{Body: &rotatedToken{CreatedToken: *t, OldPrefix: old.Prefix, OldValidUntil: oldUntil}}, nil
		})
}

type serviceAccountPatch struct {
	Description *string  `json:"description,omitempty" required:"false" maxLength:"200" example:"Monitoring system"`
	Roles       []string `json:"roles,omitempty" required:"false" example:"[\"automation-readonly\"]" doc:"Replaces the account's roles (at least one)"`
	Disabled    *bool    `json:"disabled,omitempty" required:"false" doc:"true: every token of the account stops working until it is enabled again"`
}

// rotatedToken is a rotation's answer: the new token (shown once) and
// what happens to the old one.
type rotatedToken struct {
	auth.CreatedToken
	OldPrefix     string     `json:"old_prefix" example:"1a2b3c4d" doc:"The rotated token's prefix"`
	OldValidUntil *time.Time `json:"old_valid_until" nullable:"true" doc:"When the old token stops working (null: it was revoked at once)"`
}

// rotation is the options of old's replacement and when old stops (nil:
// revoke it now). A revoked or expired token is not rotated.
func rotation(old auth.APIToken, now time.Time, graceMinutes int) (auth.TokenOptions, *time.Time, error) {
	if old.Revoked || (old.ExpiresAt != nil && !old.ExpiresAt.After(now)) {
		return auth.TokenOptions{}, nil, problem(http.StatusConflict, "service_account.token_inactive",
			"the token is revoked or expired: issue a new token instead")
	}
	if graceMinutes < 0 || graceMinutes > 60 {
		return auth.TokenOptions{}, nil, problem(http.StatusUnprocessableEntity, "invalid", "grace_minutes is 0-60",
			&huma.ErrorDetail{Location: "body.grace_minutes", Message: "0-60", Value: graceMinutes})
	}
	var o auth.TokenOptions
	if old.Permissions != nil {
		for _, p := range old.Permissions {
			o.Perms = append(o.Perms, auth.Permission(p))
		}
		if o.Perms == nil {
			o.Perms = []auth.Permission{}
		}
	}
	if old.ExpiresAt != nil {
		e := *old.ExpiresAt
		o.Expires = &e
	}
	// An empty list means "anywhere" when listed; nil keeps it so (an empty
	// non-nil list would bind the token to nowhere).
	if len(old.AllowedSources) > 0 {
		o.AllowedSources = slices.Clone(old.AllowedSources)
	}
	if graceMinutes == 0 {
		return o, nil, nil
	}
	until := now.Add(time.Duration(graceMinutes) * time.Minute)
	if old.ExpiresAt != nil && old.ExpiresAt.Before(until) {
		until = *old.ExpiresAt
	}
	return o, &until, nil
}
