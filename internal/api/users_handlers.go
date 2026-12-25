package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
)

func (s *Server) authErr(err error) error {
	switch {
	case errors.Is(err, auth.ErrNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, auth.ErrConflict):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, auth.ErrBuiltin), errors.Is(err, auth.ErrLastAdmin):
		return huma.Error409Conflict(err.Error())
	}
	return huma.Error422UnprocessableEntity(err.Error())
}

type idPath struct {
	ID uint64 `path:"id"`
}

func (s *Server) registerUsers() {
	tags := []string{"users"}

	huma.Register(s.api, huma.Operation{OperationID: "listUsers", Method: http.MethodGet, Path: "/users", Summary: "List users", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []auth.User }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			us, err := s.d.Auth.ListUsers(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []auth.User }{Body: us}, nil
		})

	type createUserInput struct {
		Body struct {
			Username    string   `json:"username" minLength:"2" maxLength:"64"`
			DisplayName string   `json:"display_name,omitempty" maxLength:"128"`
			Password    string   `json:"password" minLength:"12" maxLength:"1024"`
			Roles       []string `json:"roles"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "createUser", Method: http.MethodPost, Path: "/users", Summary: "Create a user", Tags: tags, DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *createUserInput) (*struct{ Body *auth.User }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			u, err := s.d.Auth.CreateUser(ctx, in.Body.Username, in.Body.DisplayName, in.Body.Password, in.Body.Roles)
			if err != nil {
				return nil, s.authErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "user.create", TargetType: "user", TargetID: u.Username, Details: map[string]any{"roles": u.Roles}})
			return &struct{ Body *auth.User }{Body: u}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getUser", Method: http.MethodGet, Path: "/users/{id}", Summary: "Get a user", Tags: tags},
		func(ctx context.Context, in *idPath) (*struct{ Body *auth.User }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			u, err := s.d.Auth.GetUser(ctx, in.ID)
			if err != nil {
				return nil, s.authErr(err)
			}
			return &struct{ Body *auth.User }{Body: u}, nil
		})

	type updateUserInput struct {
		ID   uint64 `path:"id"`
		Body struct {
			DisplayName *string  `json:"display_name,omitempty" maxLength:"128"`
			Roles       []string `json:"roles,omitempty"`
			Disabled    *bool    `json:"disabled,omitempty"`
			Unlock      bool     `json:"unlock,omitempty"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "updateUser", Method: http.MethodPatch, Path: "/users/{id}", Summary: "Update a user", Tags: tags},
		func(ctx context.Context, in *updateUserInput) (*struct{ Body *auth.User }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			u, err := s.d.Auth.UpdateUser(ctx, in.ID, auth.UserUpdate{DisplayName: in.Body.DisplayName, Roles: in.Body.Roles, Disabled: in.Body.Disabled, Unlock: in.Body.Unlock})
			if err != nil {
				return nil, s.authErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "user.update", TargetType: "user", TargetID: u.Username,
				Details: map[string]any{"roles": in.Body.Roles, "disabled": in.Body.Disabled, "unlock": in.Body.Unlock}})
			return &struct{ Body *auth.User }{Body: u}, nil
		})

	type setPwInput struct {
		ID   uint64 `path:"id"`
		Body struct {
			Password string `json:"password" minLength:"12" maxLength:"1024"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "setUserPassword", Method: http.MethodPost, Path: "/users/{id}/password",
		Summary: "Set a user's password (ends their sessions)", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *setPwInput) (*struct{}, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			if err := s.d.Auth.SetPassword(ctx, in.ID, in.Body.Password, nil); err != nil {
				return nil, s.authErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "user.password_reset", TargetType: "user", TargetID: strconv.FormatUint(in.ID, 10)})
			return nil, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteUser", Method: http.MethodDelete, Path: "/users/{id}", Summary: "Delete a user", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *idPath) (*struct{}, error) {
			p, err := require(ctx, auth.PermUsersManage)
			if err != nil {
				return nil, err
			}
			if p.UserID == in.ID {
				return nil, huma.Error409Conflict("you can't delete your own account")
			}
			u, err := s.d.Auth.GetUser(ctx, in.ID)
			if err != nil {
				return nil, s.authErr(err)
			}
			if err := s.d.Auth.DeleteUser(ctx, in.ID); err != nil {
				return nil, s.authErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "user.delete", TargetType: "user", TargetID: u.Username})
			return nil, nil
		})

	// Roles and permissions.
	huma.Register(s.api, huma.Operation{OperationID: "listRoles", Method: http.MethodGet, Path: "/roles", Summary: "List roles", Tags: []string{"roles"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []auth.Role }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			rs, err := s.d.Auth.ListRoles(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []auth.Role }{Body: rs}, nil
		})

	type permOut struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listPermissions", Method: http.MethodGet, Path: "/permissions", Summary: "List permissions", Tags: []string{"roles"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []permOut }, error) {
			if _, err := require(ctx, ""); err != nil {
				return nil, err
			}
			out := make([]permOut, 0, len(auth.AllPermissions))
			for _, p := range auth.AllPermissions {
				out = append(out, permOut{Name: string(p.Name), Description: p.Description})
			}
			return &struct{ Body []permOut }{Body: out}, nil
		})

	type roleBody struct {
		Name        string   `json:"name" minLength:"2" maxLength:"64"`
		Description string   `json:"description" maxLength:"255"`
		Permissions []string `json:"permissions"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "createRole", Method: http.MethodPost, Path: "/roles", Summary: "Create a custom role", Tags: []string{"roles"}, DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *struct{ Body roleBody }) (*struct{ Body *auth.Role }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			r, err := s.d.Auth.SaveRole(ctx, 0, in.Body.Name, in.Body.Description, in.Body.Permissions)
			if err != nil {
				return nil, s.authErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "role.create", TargetType: "role", TargetID: r.Name, Details: map[string]any{"permissions": r.Permissions}})
			return &struct{ Body *auth.Role }{Body: r}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "updateRole", Method: http.MethodPut, Path: "/roles/{id}", Summary: "Update a custom role", Tags: []string{"roles"}},
		func(ctx context.Context, in *struct {
			ID   uint64 `path:"id"`
			Body roleBody
		}) (*struct{ Body *auth.Role }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			r, err := s.d.Auth.SaveRole(ctx, in.ID, in.Body.Name, in.Body.Description, in.Body.Permissions)
			if err != nil {
				return nil, s.authErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "role.update", TargetType: "role", TargetID: r.Name, Details: map[string]any{"permissions": r.Permissions}})
			return &struct{ Body *auth.Role }{Body: r}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "deleteRole", Method: http.MethodDelete, Path: "/roles/{id}", Summary: "Delete a custom role", Tags: []string{"roles"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *idPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			if err := s.d.Auth.DeleteRole(ctx, in.ID); err != nil {
				return nil, s.authErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "role.delete", TargetType: "role", TargetID: strconv.FormatUint(in.ID, 10)})
			return nil, nil
		})

	// API tokens: users manage their own; users.manage sees all.
	huma.Register(s.api, huma.Operation{OperationID: "listTokens", Method: http.MethodGet, Path: "/tokens", Summary: "List API tokens", Tags: []string{"tokens"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []auth.APIToken }, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			uid := p.UserID
			if p.Can(auth.PermUsersManage) {
				uid = 0
			}
			ts, err := s.d.Auth.ListAPITokens(ctx, uid)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []auth.APIToken }{Body: ts}, nil
		})

	type createTokenInput struct {
		Body struct {
			Name        string     `json:"name" minLength:"1" maxLength:"128"`
			Permissions []string   `json:"permissions,omitempty" doc:"Restrict the token to these permissions; omit for all of yours"`
			ExpiresAt   *time.Time `json:"expires_at,omitempty"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "createToken", Method: http.MethodPost, Path: "/tokens",
		Summary: "Create an API token (the token is shown only once)", Tags: []string{"tokens"}, DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *createTokenInput) (*struct{ Body *auth.CreatedToken }, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			if p.Via != "session" {
				return nil, huma.Error403Forbidden("API tokens can only be created from an interactive session")
			}
			var perms []auth.Permission
			if in.Body.Permissions != nil {
				for _, x := range in.Body.Permissions {
					if !p.Can(auth.Permission(x)) {
						return nil, huma.Error403Forbidden("you can't grant a permission you don't hold: " + x)
					}
					perms = append(perms, auth.Permission(x))
				}
			}
			t, err := s.d.Auth.CreateAPIToken(ctx, p.UserID, in.Body.Name, perms, in.Body.ExpiresAt)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "token.create", TargetType: "token", TargetID: t.Prefix, Details: map[string]any{"name": in.Body.Name, "permissions": in.Body.Permissions}})
			return &struct{ Body *auth.CreatedToken }{Body: t}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "revokeToken", Method: http.MethodDelete, Path: "/tokens/{id}", Summary: "Revoke an API token", Tags: []string{"tokens"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *idPath) (*struct{}, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			uid := p.UserID
			if p.Can(auth.PermUsersManage) {
				uid = 0
			}
			if err := s.d.Auth.RevokeAPIToken(ctx, in.ID, uid); err != nil {
				return nil, s.authErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "token.revoke", TargetType: "token", TargetID: strconv.FormatUint(in.ID, 10)})
			return nil, nil
		})

	// Audit log.
	type auditInput struct {
		Action     string `query:"action"`
		Actor      string `query:"actor"`
		TargetType string `query:"target_type"`
		TargetID   string `query:"target_id"`
		Result     string `query:"result"`
		BeforeID   uint64 `query:"before_id"`
		Limit      int    `query:"limit" default:"100" maximum:"500"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listAudit", Method: http.MethodGet, Path: "/audit", Summary: "Search the audit log (newest first)", Tags: []string{"audit"}},
		func(ctx context.Context, in *auditInput) (*struct{ Body []audit.Record }, error) {
			if _, err := require(ctx, auth.PermAuditRead); err != nil {
				return nil, err
			}
			rs, err := s.d.Audit.List(ctx, audit.Query{Action: in.Action, ActorName: in.Actor, TargetType: in.TargetType, TargetID: in.TargetID,
				Result: in.Result, BeforeID: in.BeforeID, Limit: in.Limit})
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []audit.Record }{Body: rs}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "verifyAudit", Method: http.MethodGet, Path: "/audit/verify", Summary: "Verify the audit log hash chain", Tags: []string{"audit"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body audit.VerifyResult }, error) {
			if _, err := require(ctx, auth.PermAuditRead); err != nil {
				return nil, err
			}
			res, err := s.d.Audit.Verify(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body audit.VerifyResult }{Body: res}, nil
		})
}
