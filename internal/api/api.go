// Package api exposes the EasyManager REST API (OpenAPI 3.1 via huma), the
// WebSocket endpoint and the static UI.
package api

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
	"github.com/Easy5GCore/EasyManager/internal/selfupgrade"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/Easy5GCore/EasyCore-HA/diag"

	"github.com/Easy5GCore/EasyManager/internal/agwhistory"
	"github.com/Easy5GCore/EasyManager/internal/alerts"
	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/centrallog"
	"github.com/Easy5GCore/EasyManager/internal/clusterbackup"
	"github.com/Easy5GCore/EasyManager/internal/clusterdiag"
	"github.com/Easy5GCore/EasyManager/internal/console"
	"github.com/Easy5GCore/EasyManager/internal/epdghistory"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
	"github.com/Easy5GCore/EasyManager/internal/jobs"
	"github.com/Easy5GCore/EasyManager/internal/netcfg"
	"github.com/Easy5GCore/EasyManager/internal/oshost"
	"github.com/Easy5GCore/EasyManager/internal/secretstore"
	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
	"github.com/Easy5GCore/EasyManager/internal/version"
	"github.com/Easy5GCore/EasyManager/internal/ws"
)

// consoleSession is the browser session a /p/ request belongs to.
func (s *Server) consoleSession(r *http.Request) (*console.Session, bool) {
	p := principalFrom(r.Context())
	if p == nil || p.Via != "session" || p.SessionHash == nil {
		return nil, false
	}
	return &console.Session{Key: hex.EncodeToString(p.SessionHash), CSRF: p.CSRFToken, User: p.Username, DisplayName: p.DisplayName, Roles: p.Roles}, true
}

// NewConsole builds the proxy of the products' UIs for the API's sessions.
func NewConsole(f *fleet.Service, log *slog.Logger) *console.Proxy {
	return console.New(console.Options{Backend: f, Log: log,
		Session: func(r *http.Request) (*console.Session, bool) { return sessionOf(r) },
		CSRFOK: func(s *console.Session, h string) bool {
			return h != "" && subtle.ConstantTimeCompare([]byte(h), []byte(s.CSRF)) == 1
		}})
}

// sessionOf reads the session the authenticate middleware put on the request.
func sessionOf(r *http.Request) (*console.Session, bool) {
	return (&Server{}).consoleSession(r)
}

// SessionCookie is the session cookie name.
const SessionCookie = "easymanager_session"

// Deps are the services the API uses.
type Deps struct {
	Config  appconfig.Config
	DB      *sql.DB
	Auth    *auth.Service
	Audit   *audit.Logger
	Jobs    *jobs.Runner
	Hub     *ws.Hub
	Secrets *secretstore.Store
	TLS     *tlsutil.Store
	// Fleet is the cluster EasyManager holds: adoption, the stored model
	// and the live view (nil: the /cluster operations answer 503).
	Fleet *fleet.Service
	// Products is what the API forwarder (/products/...) sends calls through: the Fleet service when nil (a fake in tests).
	Products ProductForwarder
	// Releases is the verified release store (nil: the /releases operations answer 503).
	Releases *relstore.Store
	// Announcer tells every owned product the caller addresses now (nil: Fleet). A test replaces it.
	Announcer interface {
		AnnounceCallers(ctx context.Context) error
	}
	// OS is this node's OS-settings helper (nil: the /system/host, /time, /firewall ... operations answer 503).
	OS *oshost.Service
	// SelfUpgrade is this node's own release-push upgrade (nil: /system/upgrade answers 503).
	SelfUpgrade *selfupgrade.Service
	// Diag is this node's diagnostics (nil: the /diag and /support operations answer 503).
	Diag *diag.Manager
	// ClusterDiag builds the cluster support bundle (nil: that operation answers 503).
	ClusterDiag *clusterdiag.Service
	// Backups is the unified cluster backup (nil: the /backups operations answer 503).
	Backups *clusterbackup.Service
	// Alerts is the cluster alert engine (nil: the /alerts operations answer 503).
	Alerts *alerts.Service
	// CentralLogs is the central log of every node (nil: the /logs/central and /logs/shipping operations answer 503).
	CentralLogs *centrallog.Service
	// EpdgHistory is the ePDG pair's history (nil: the /epdg/history operations answer 503).
	EpdgHistory *epdghistory.Service
	// AgwHistory is the Wi-Fi gateway's history (nil: the /agw/history operations answer 503).
	AgwHistory *agwhistory.Service
	// Network is the exchange directory with the root network helper (nil: the
	// /system/network operations answer 503); NetExec reads the live state
	// (nil: the real ip and vtysh); Now is the clock (nil: the wall clock).
	Network *netcfg.Store
	NetExec netcfg.Exec
	Now     func() time.Time
	// HA is the pair: its status, the join code and the helper's exchange (nil:
	// the /ha operations answer 503).
	HA *HA
	// StandbyAuth checks an API token on a standby node (Leave the pair; nil:
	// the standby cannot check one).
	StandbyAuth StandbyVerifier
	// Console proxies the products' own web UIs under /p/ (nil: not mounted).
	Console *console.Proxy
	Log     *slog.Logger
	// SetupToken is non-empty while no administrator exists.
	SetupToken func() string
	// SetupDone is called after the first administrator is created.
	SetupDone func()
}

// Server holds the router and dependencies.
type Server struct {
	d   Deps
	api huma.API
	// onAudit sees every audit entry before it is written (tests).
	onAudit func(audit.Entry)
	// the ePDG live reader (epdg_handlers.go): one for the REST view and the sockets
	epdgOnce sync.Once
	epdgRd   *fleet.EpdgReader
	agwOnce  sync.Once
	agwRd    *fleet.AgwReader
}

func init() {
	// Responses always use [] rather than null for empty lists.
	huma.DefaultArrayNullable = false
}

type ctxKey int

const (
	principalKey ctxKey = iota
	clientIPKey
	requestInfoKey
)

func principalFrom(ctx context.Context) *auth.Principal {
	p, _ := ctx.Value(principalKey).(*auth.Principal)
	return p
}

func clientIP(ctx context.Context) string {
	s, _ := ctx.Value(clientIPKey).(string)
	return s
}

func actorOf(ctx context.Context) audit.Actor {
	p := principalFrom(ctx)
	a := audit.Actor{Type: "anonymous", IP: clientIP(ctx)}
	if p != nil {
		a.Type = "user"
		if p.Via == "token" {
			a.Type = "token"
		}
		a.ID = p.UserID
		a.Name = p.Username
	}
	return a
}

// require returns the principal if it holds perm, or a 401/403 error.
func require(ctx context.Context, perm auth.Permission) (*auth.Principal, error) {
	p := principalFrom(ctx)
	if p == nil {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if perm != "" && !p.Can(perm) {
		return nil, huma.Error403Forbidden("missing permission " + string(perm))
	}
	return p, nil
}

// opAuth is what an operation's handler checks before it runs.
type opAuth struct {
	Public      bool     // no sign-in needed
	Permissions []string // always checked; empty = any signed-in user
	Conditional []string // checked only for some inputs (e.g. secret fields)
}

// annotateOperation adds the x-permission extension (from
// permissions_gen.go) so the API reference can show what each operation
// needs: space-separated permissions that are all required ("" = any
// signed-in user), x-permission-conditional for those needed only for some
// inputs, and x-public for operations that need no sign-in.
func annotateOperation(_ *huma.OpenAPI, op *huma.Operation) {
	a, ok := operationAuth[op.OperationID]
	if !ok {
		return
	}
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	if a.Public {
		op.Extensions["x-public"] = true
		return
	}
	op.Extensions["x-permission"] = strings.Join(a.Permissions, " ")
	if len(a.Conditional) > 0 {
		op.Extensions["x-permission-conditional"] = strings.Join(a.Conditional, " ")
	}
}

// OpenAPISpec returns the API's OpenAPI 3.1 document (no services needed).
func OpenAPISpec() ([]byte, error) {
	s := &Server{}
	_ = s.handler()
	return json.MarshalIndent(s.api.OpenAPI(), "", "  ")
}

// New builds the HTTP handler.
func New(d Deps) http.Handler { return NewServer(d).Handler() }

// NewServer builds the server; Handler serves it.
func NewServer(d Deps) *Server {
	s := &Server{d: d}
	s.wireHA()
	s.StartEpdgLive()
	s.StartAgwLive()
	return s
}

// Handler builds the HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.handler()
}

func (s *Server) handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.securityHeaders)
	r.Use(s.withClientIP)
	r.Use(s.requestLog)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok\n"))
	})

	// A phone fetches its Passpoint profile here without a session (a 15-minute random link, agw_handlers.go).
	r.Get("/passpoint/{token}", s.passpointShared)

	if s.d.Console != nil {
		// The products' own pages (design section 10): a browser session is
		// required, and the proxy applies its own CSRF rules to writes.
		r.With(s.authenticate).Handle("/p/*", s.d.Console)
	}

	r.Route("/api/v1", func(ar chi.Router) {
		ar.Use(s.authenticate)
		ar.Use(s.csrf)
		ar.Get("/ws", s.serveWS)
		// The ePDG nodes' management APIs (internal/fleet/epdg.go), forwarded with the node's owner token.
		ar.HandleFunc("/epdg/{node}/*", s.epdgProxy)
		// The API forwarder for automation: the core, EasyIMS and EasyDNS APIs with EasyManager's owner tokens (product_handlers.go).
		ar.HandleFunc("/products/{product}/*", s.productProxy)
		// A standby node's own scope (fleet.StandbyPathAllowed), forwarded with the product's owner token.
		ar.HandleFunc("/standby/{product}/{node}/*", s.standbyProxy)
		ar.Get("/epdg-live/{what}", s.epdgLive)
		// The Wi-Fi gateway nodes' management APIs (internal/fleet/agw.go), forwarded with the node's owner token.
		ar.HandleFunc("/agw/{node}/*", s.agwProxy)
		ar.Get("/agw-live/{what}", s.agwLive)
		// huma's own docs page loads its renderer from a CDN, which an
		// offline EasyManager can't reach; the web UI has the API reference.
		ar.Get("/docs", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/docs/api", http.StatusFound)
		})

		cfg := huma.DefaultConfig("EasyManager API", version.Version)
		cfg.Info.Description = "Management API for EasyManager, the single place to see, configure and control an Easy5GCore cluster " +
			"(the packet core, IMS, ePDG and EasyDNS pairs). The web UI uses only this API."
		cfg.Servers = []*huma.Server{{URL: "/api/v1"}}
		cfg.OpenAPIPath = "/openapi"
		cfg.DocsPath = "" // see the /docs redirect above
		cfg.SchemasPath = "/schemas"
		cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
			"session": {Type: "apiKey", In: "cookie", Name: SessionCookie},
			"bearer":  {Type: "http", Scheme: "bearer", Description: "API token (emgr_...)"},
		}
		cfg.Security = []map[string][]string{{"session": {}}, {"bearer": {}}}
		// The EasyCore cluster model the packet core serves (internal/cluster):
		// ClusterModel, ClusterPair, ClusterNode, ClusterHealth...; the
		// cluster EasyManager stores (internal/fleet): FleetCluster,
		// FleetPair, FleetNode...
		cfg.Components.Schemas = huma.NewMapRegistry("#/components/schemas/", func(t reflect.Type, hint string) string {
			name := huma.DefaultSchemaNamer(t, hint)
			for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
				t = t.Elem()
			}
			if strings.HasSuffix(t.PkgPath(), "/internal/cluster") && !strings.HasPrefix(name, "Cluster") {
				return "Cluster" + name
			}
			if strings.HasSuffix(t.PkgPath(), "/internal/fleet") && !strings.HasPrefix(name, "Fleet") {
				return "Fleet" + name
			}
			// The unified cluster backup: ClusterBackupEntry, ClusterBackupManifest, ClusterBackupPart...
			if strings.HasSuffix(t.PkgPath(), "/internal/clusterbackup") && !strings.HasPrefix(name, "ClusterBackup") {
				return "ClusterBackup" + name
			}
			// The host summary: HostInfo, HostInterface, HostDisk.
			if strings.HasSuffix(t.PkgPath(), "/internal/hostinfo") && !strings.HasPrefix(name, "Host") {
				return "Host" + name
			}
			// The central log: CentralLogEntry, CentralLogPage, CentralLogSource...; its shipping: LogShippingDestination, LogShippingInput...
			if strings.HasSuffix(t.PkgPath(), "/internal/centrallog") {
				if rest, ok := strings.CutPrefix(name, "Ship"); ok {
					return "LogShipping" + rest
				}
				if !strings.HasPrefix(name, "CentralLog") {
					return "CentralLog" + name
				}
			}
			// The OS settings: Os... (User, Host, Time, Rule... would collide with other types).
			if strings.HasSuffix(t.PkgPath(), "/EasyCore-HA/oscfg") && !strings.HasPrefix(name, "Os") {
				return "Os" + name
			}
			return name
		})
		s.api = humachi.New(ar, cfg)
		s.api.OpenAPI().OnAddOperation = append(s.api.OpenAPI().OnAddOperation, annotateOperation)

		s.registerSetup()
		s.registerAuth()
		s.registerMFA()
		s.registerUsers()
		s.registerSystem()
		s.registerTLS()
		s.registerNetwork()
		s.registerOS()
		s.registerDiag()
		s.registerClusterDiag()
		s.registerHA()
		s.registerJobs()
		s.registerHistory()
		s.registerServiceAccounts()
		s.registerCluster()
		s.registerClusterOwn()
		s.registerBackups()
		s.registerBackupPreview()
		s.registerAlerts()
		s.registerCentralLogs()
		s.registerReleases()
		s.registerSystemUpgrade()
		s.registerEpdgUpgrade()
		s.registerMMTel()
		s.registerEpdgBootstrap()
		s.registerEpdgBuckets()
		s.registerEpdgBalance()
		s.registerEpdgHistory()
		s.registerAgw()
	})

	r.NotFound(s.staticHandler().ServeHTTP)
	return r
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(r.URL.Path, "/p/") {
			// A product's page: its own policy passes through (the proxy makes
			// it frameable by EasyManager only).
			h.Set("Referrer-Policy", "no-referrer")
			if r.TLS != nil {
				h.Set("Strict-Transport-Security", "max-age=31536000")
			}
			next.ServeHTTP(w, r)
			return
		}
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		// Inline styles: the UI's components and the cluster diagram set
		// them; nothing is framed.
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; worker-src 'self' blob:; frame-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withClientIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		ctx := context.WithValue(r.Context(), clientIPKey, host)
		local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		ctx = context.WithValue(ctx, requestInfoKey, requestInfo{host: r.Host, tls: r.TLS != nil, ua: r.UserAgent(), local: local})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		if r.URL.Path == "/healthz" || !strings.HasPrefix(r.URL.Path, "/api/") {
			return
		}
		s.d.Log.Info("http", "method", r.Method, "path", r.URL.Path, "status", ww.Status(),
			"duration_ms", time.Since(start).Milliseconds(), "ip", clientIP(r.Context()))
	})
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var p *auth.Principal
		if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			if pp, err := s.d.Auth.AuthenticateAPITokenFrom(ctx, strings.TrimPrefix(h, "Bearer "), clientIP(ctx)); err == nil {
				p = pp
			} else if te := (*auth.TokenError)(nil); errors.As(err, &te) {
				// A bearer token that doesn't work is a 401 with a code.
				writeProblem(w, tokenProblem(te))
				return
			} else if !errors.Is(err, auth.ErrUnauthenticated) {
				s.d.Log.Error("token auth failed", "err", err)
			}
		} else if c, err := r.Cookie(SessionCookie); err == nil {
			if pp, err := s.d.Auth.Authenticate(ctx, c.Value); err == nil {
				p = pp
			} else if !errors.Is(err, auth.ErrUnauthenticated) {
				s.d.Log.Error("session auth failed", "err", err)
			}
		}
		if p != nil && p.MFASetupRequired && !enrolAllowed(r) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"title":"Forbidden","status":403,"detail":"` + auth.ErrSetupNeeded.Error() + `"}`))
			return
		}
		if p != nil {
			ctx = context.WithValue(ctx, principalKey, p)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// enrolAllowed lists what a session may do while the sign-in policy
// requires it to set up two-factor sign-in first.
func enrolAllowed(r *http.Request) bool {
	p := strings.TrimPrefix(r.URL.Path, "/api/v1")
	if strings.HasPrefix(p, "/auth/login") || strings.HasPrefix(p, "/auth/passkey-signin") {
		return true
	}
	switch r.Method + " " + p {
	case "GET /auth/me", "POST /auth/logout", "GET /auth/security", "GET /auth/sign-in-options", "GET /setup/status",
		"POST /auth/totp/begin", "POST /auth/totp/confirm", "POST /auth/passkeys/options", "POST /auth/passkeys":
		return true
	}
	return false
}

// csrfExempt endpoints are reachable without a session.
var csrfExempt = map[string]bool{
	"/api/v1/auth/login":                  true,
	"/api/v1/auth/login/totp":             true,
	"/api/v1/auth/login/passkey/options":  true,
	"/api/v1/auth/login/passkey":          true,
	"/api/v1/auth/passkey-signin/options": true,
	"/api/v1/auth/passkey-signin":         true,
	"/api/v1/setup/admin":                 true,
}

func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !csrfExempt[r.URL.Path] {
				if p := principalFrom(r.Context()); p != nil && !auth.CheckCSRF(p, r.Header.Get("X-CSRF-Token")) {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"title":"Forbidden","status":403,"detail":"missing or invalid CSRF token"}`))
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) sessionCookie(token string, expires time.Time) http.Cookie {
	return http.Cookie{
		Name: SessionCookie, Value: token, Path: "/", Expires: expires,
		HttpOnly: true, Secure: s.d.Config.Auth.CookieSecure, SameSite: http.SameSiteStrictMode,
	}
}

func (s *Server) auditWrite(ctx context.Context, e audit.Entry) {
	if s.onAudit != nil {
		s.onAudit(e)
	}
	if s.d.Audit == nil {
		return
	}
	if e.Actor.Type == "" {
		e.Actor = actorOf(ctx)
	}
	if err := s.d.Audit.Write(context.WithoutCancel(ctx), e); err != nil {
		s.d.Log.Error("audit write failed", "action", e.Action, "err", err)
	}
}

// tokenProblem is the 401 for a bearer token that doesn't work.
func tokenProblem(te *auth.TokenError) *ProblemDetails {
	switch te.Reason {
	case "expired":
		return problem(http.StatusUnauthorized, "auth.token_expired", te.Error())
	case "revoked":
		return problem(http.StatusUnauthorized, "auth.token_revoked", te.Error())
	case "source_not_allowed":
		return problem(http.StatusUnauthorized, "auth.source_not_allowed", te.Error())
	}
	return problem(http.StatusUnauthorized, "auth.token_invalid", te.Error())
}

// internal maps unexpected errors to a 500 without leaking details.
func (s *Server) internal(err error) error {
	s.d.Log.Error("internal error", "err", err)
	return huma.Error500InternalServerError("internal error; see the easymanager-api log")
}
