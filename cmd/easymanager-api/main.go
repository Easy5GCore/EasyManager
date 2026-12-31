// Command easymanager-api serves the EasyManager web UI and REST API. It
// runs as the unprivileged easymanager user.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/diag"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyManager/internal/agwhistory"
	"github.com/Easy5GCore/EasyManager/internal/api"
	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/centrallog"
	"github.com/Easy5GCore/EasyManager/internal/clusterbackup"
	"github.com/Easy5GCore/EasyManager/internal/clusterdiag"
	"github.com/Easy5GCore/EasyManager/internal/db"
	"github.com/Easy5GCore/EasyManager/internal/diagenv"
	"github.com/Easy5GCore/EasyManager/internal/epdghistory"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
	"github.com/Easy5GCore/EasyManager/internal/jobs"
	"github.com/Easy5GCore/EasyManager/internal/logging"
	"github.com/Easy5GCore/EasyManager/internal/netcfg"
	"github.com/Easy5GCore/EasyManager/internal/oshost"
	"github.com/Easy5GCore/EasyManager/internal/peeraddr"
	"github.com/Easy5GCore/EasyManager/internal/relstore"
	"github.com/Easy5GCore/EasyManager/internal/secrets"
	"github.com/Easy5GCore/EasyManager/internal/secretstore"
	"github.com/Easy5GCore/EasyManager/internal/selfupgrade"
	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
	"github.com/Easy5GCore/EasyManager/internal/version"
	"github.com/Easy5GCore/EasyManager/internal/ws"
)

func main() {
	cfgPath := flag.String("config", "", "configuration file (default /etc/easymanager/easymanager.yaml or $EASYMANAGER_CONFIG)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	dumpSpec := flag.Bool("openapi", false, "print the OpenAPI document and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.Version, version.Commit)
		return
	}
	if *dumpSpec {
		b, err := api.OpenAPISpec()
		if err != nil {
			fmt.Fprintln(os.Stderr, "easymanager-api:", err)
			os.Exit(1)
		}
		os.Stdout.Write(append(b, '\n'))
		return
	}
	if err := run(*cfgPath); err != nil {
		fmt.Fprintln(os.Stderr, "easymanager-api:", err)
		os.Exit(1)
	}
}

// errModeChange: this node's role changed (it became active, or standby, or
// left its pair): the API starts again in the other mode.
var errModeChange = errors.New("high availability: the node's role changed")

func run(cfgPath string) error {
	cfg, err := appconfig.Load(cfgPath)
	if err != nil {
		return err
	}
	log := logging.New(logging.Options{Level: logging.ParseLevel(cfg.Log.Level), JSON: cfg.Log.JSON})
	slog.SetDefault(log)
	log.Info("starting", "version", version.Version, "commit", version.Commit, "listen", cfg.HTTP.Listen)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// A node of a pair serves the whole API only while it is the active one;
	// the standby serves its standby page (no migration, no write to its
	// replica). A single node is always active.
	ctl := hactl.Control{}
	for {
		mode, err := ctl.Mode()
		if err != nil {
			return fmt.Errorf("high availability: %w", err)
		}
		if mode.Standby() {
			err = runStandby(ctx, cfg, log, ctl)
		} else {
			err = runActive(ctx, cfg, log, ctl, mode)
		}
		if errors.Is(err, errModeChange) && ctx.Err() == nil {
			log.Info("high availability: starting again in the other mode")
			continue
		}
		return err
	}
}

// runActive is the API of a single node or of the active node of a pair. It
// returns errModeChange when this node stops being the active one.
func runActive(parent context.Context, cfg appconfig.Config, log *slog.Logger, ctl hactl.Control, mode hactl.Mode) error {
	ctx, stop := context.WithCancel(parent)
	defer stop()
	var changed atomic.Bool
	go func() {
		// A single node waits until it is the active node of a pair (the
		// pairing makes it one while it serves), then watches for the role.
		for !(mode.Paired && mode.Active) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			if m, err := ctl.Mode(); err == nil {
				mode = m
			}
		}
		if ctl.Watch(ctx, true) {
			log.Info("high availability: this node is no longer the active one")
			changed.Store(true)
			stop()
		}
	}()

	kek, err := secrets.LoadKEK(cfg.Secrets.KEKCredential, cfg.Secrets.KEKFile)
	if err != nil {
		return fmt.Errorf("load key-encryption key: %w", err)
	}
	box, err := secrets.New(kek)
	if err != nil {
		return err
	}
	clear(kek)

	database, err := db.Open(ctx, cfg.Database)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer database.Close()
	if err := db.Migrate(ctx, database); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	authSvc := auth.NewService(database, box, cfg.Auth)
	if err := authSvc.SeedBuiltinRoles(ctx); err != nil {
		return fmt.Errorf("seed roles: %w", err)
	}
	auditLog := audit.New(database)
	// Entries the root CLI wrote while the audit log was out of its reach:
	// imported now, and every 30 s while the API runs.
	importSpool := func(n int, err error) {
		if err != nil {
			log.Warn("audit spool", "imported", n, "err", err)
		} else {
			log.Info("audit spool imported", "entries", n)
		}
	}
	if n, err := auditLog.ImportSpool(ctx, audit.SpoolPath(cfg.StateDir)); n > 0 || err != nil {
		importSpool(n, err)
	}
	go audit.WatchSpool(ctx, audit.SpoolPath(cfg.StateDir), 30*time.Second, auditLog.Write, importSpool)
	hub := ws.NewHub(log)
	runner := jobs.NewRunner(database, hub, log)
	if err := runner.RecoverInterrupted(ctx); err != nil {
		log.Warn("recover interrupted jobs", "err", err)
	}
	store := secretstore.New(database, box)

	// The cluster EasyManager holds: adopted through its packet core and
	// read every 10 s.
	manager := managerNode(cfg.HTTP.Listen)
	tlsStore, err := setupTLS(ctx, cfg, log)
	if err != nil {
		return err
	}
	netStore := netcfg.NewStore(cfg.StateDir)
	fleetSvc := fleet.New(fleet.Options{DB: database, Secrets: store, Jobs: runner, Hub: hub, Log: log, ServiceInterval: cfg.Fleet.ServiceInterval,
		Manager:  managerView(manager, cfg, netStore, pairView(cfg, ctl)),
		Identity: withCallers(cfg.StateDir, withPair(managerIdentity(cfg, manager, tlsStore, netStore), cfg, ctl))})
	if err := fleetSvc.Load(ctx); err != nil {
		log.Error("cluster: loading the adopted cluster", "err", err)
	}

	consoleProxy := api.NewConsole(fleetSvc, log)
	go consoleProxy.Run(ctx)

	setup, err := newSetupToken(ctx, cfg.StateDir, authSvc, log)
	if err != nil {
		return err
	}

	backupSvc, err := clusterbackup.New(clusterbackup.Deps{
		Dir: filepath.Join(cfg.StateDir, "backups"), Resolver: fleetSvc.BackupResolver(), Plan: fleetSvc.BackupPlan,
		DumpDB: func(ctx context.Context, w io.Writer) error { return clusterbackup.DumpSQL(ctx, database, w) },
		Jobs:   runner, Version: version.Version, Log: log,
		Notify: func() { hub.Publish(ws.Event{Topic: "backups", Type: "changed"}) },
	})
	if err != nil {
		return fmt.Errorf("backups: %w", err)
	}
	// The release store (verified uploads; the trusted keys are /etc/easymanager/release-keys.d) and this node's own
	// release-push upgrade (the root helper runs the install; see easymanager-upgrade.path).
	relStore := &relstore.Store{Root: filepath.Join(cfg.StateDir, "releases"), KeysDir: "/etc/easymanager/release-keys.d"}
	osEnv := oshost.ProductionEnv(cfg.StateDir, configFile(""), cfg.HTTP.Listen, nodeFile)
	selfEnv := &selfupgrade.Env{StateDir: filepath.Join(cfg.StateDir, "upgrade"), Releases: relStore.Root, Extend: func(r *hostjob.Registry) { oshost.Register(r, osEnv) }}
	selfSvc := selfupgrade.NewService(selfEnv, hostjob.OSFS{}, filepath.Join(cfg.StateDir, "hostjobs"), version.Version)
	osSvc := oshost.NewService(osEnv, hostjob.OSFS{}, filepath.Join(cfg.StateDir, "hostjobs"), selfEnv.Registry())
	// Diagnostics: the root helper (easymanager-upgrade.path) runs the tools; the API reads the job files.
	diagMgr := &diag.Manager{Cfg: diagenv.New(cfg.StateDir, -1), Registry: selfEnv.Registry()}
	alertSvc := newAlertService(database, store, fleetSvc, tlsStore, hub, log)
	centralLog, err := newCentralLog(cfg, database, store, fleetSvc, osSvc, managerView(manager, cfg, netStore, pairView(cfg, ctl)),
		withPair(managerIdentity(cfg, manager, tlsStore, netStore), cfg, ctl), log)
	if err != nil {
		// the rest of EasyManager runs without it (the Logs page answers 503)
		log.Error("central log: cannot open its store", "err", err)
	} else {
		defer centralLog.Close()
		centralLog.RegisterTopics(hub)
	}
	epdgHistory, err := epdghistory.New(epdghistory.Options{
		Dir: filepath.Join(cfg.StateDir, "epdg-history"), Caller: fleetSvc, Product: fleetSvc, Settings: centrallog.DBSettings{DB: database}, Log: log,
		Publish: func(topic, typ string, data any) { hub.Publish(ws.Event{Topic: topic, Type: typ, Data: data}) },
	})
	if err != nil {
		// the rest of EasyManager runs without it (the History page answers 503)
		log.Error("epdg history: cannot open its store", "err", err)
		epdgHistory = nil
	} else {
		defer epdgHistory.Close()
		go epdgHistory.Run(ctx)
		fleetSvc.SetCalls24(func(c context.Context, since time.Time) (map[string]int, map[string]int, error) {
			cc, err := epdgHistory.Store().CallsSince(c, since)
			return cc.ByNode, cc.ByAddress, err
		})
	}
	agwHistory, err := agwhistory.New(agwhistory.Options{
		Dir: filepath.Join(cfg.StateDir, "agw-history"), Caller: fleetSvc, Log: log,
		Publish: func(topic, typ string, data any) { hub.Publish(ws.Event{Topic: topic, Type: typ, Data: data}) },
	})
	if err != nil {
		// the rest of EasyManager runs without it (the gateway's History page answers 503)
		log.Error("agw history: cannot open its store", "err", err)
		agwHistory = nil
	} else {
		defer agwHistory.Close()
		go agwHistory.Run(ctx)
		fleetSvc.SetAgwAuthStats(agwHistory.Store().AuthStats)
	}
	deps := api.Deps{
		EpdgHistory: epdgHistory,
		AgwHistory:  agwHistory,
		Alerts:      alertSvc,
		CentralLogs: centralLog,
		Releases:    relStore, SelfUpgrade: selfSvc, OS: osSvc, Diag: diagMgr,
		Config: cfg, DB: database, Auth: authSvc, Audit: auditLog, Jobs: runner, Hub: hub, TLS: tlsStore,
		Secrets: store, Network: netStore, Fleet: fleetSvc, Backups: backupSvc, Console: consoleProxy, Log: log, SetupToken: setup.get, SetupDone: setup.done,
		HA: haDeps(cfg, ctl, tlsStore),
	}
	deps.HA.PeerAddressNote = func() string { return peeraddr.Note(cfg.StateDir) }
	// The cluster bundles are written by this API itself, so they live in a directory it owns:
	// diag/ is root's (the root helper writes the node's own captures and bundles there).
	clusterDiag, err := clusterdiag.New(clusterdiag.Deps{Dir: filepath.Join(cfg.StateDir, "cluster-bundles"), Jobs: runner, Version: version.Version,
		Notify: func() { hub.Publish(ws.Event{Topic: "diag", Type: "changed"}) }})
	if err != nil {
		return fmt.Errorf("cluster support bundles: %w", err)
	}
	deps.ClusterDiag = clusterDiag
	apiSrv := api.NewServer(deps)
	clusterDiag.SetNodes(apiSrv.ClusterDiagNodes)
	backupSvc.SetAudit(apiSrv.BackupAudit())
	handler := apiSrv.Handler()

	_ = auditLog.Write(ctx, audit.Entry{Actor: audit.SystemActor, Action: "system.start", Details: map[string]any{"version": version.Version}})

	var bg sync.WaitGroup
	bg.Add(2)
	go func() { defer bg.Done(); fleetSvc.Run(ctx) }()
	bg.Add(1)
	go func() { defer bg.Done(); fleetSvc.RunService(ctx) }()
	bg.Add(1)
	go func() { defer bg.Done(); fleetSvc.WatchRecord(ctx) }()
	// Claim at birth: nodes prepared with an owner preseed are claimed once they answer.
	bg.Add(1)
	go func() { defer bg.Done(); fleetSvc.WatchPreseeds(ctx) }()
	// A key staged on a node (from its own UI) is recorded and acknowledged, so that its activation does not strand EasyManager.
	bg.Add(1)
	go func() { defer bg.Done(); fleetSvc.RunPinSync(ctx) }()
	bg.Add(1)
	go func() { defer bg.Done(); backupSvc.Run(ctx) }()
	bg.Add(1)
	go func() { defer bg.Done(); alertSvc.Run(ctx) }()
	if centralLog != nil {
		bg.Add(1)
		go func() { defer bg.Done(); centralLog.Run(ctx) }()
	}
	// A re-addressed node tells its peer the new management address over the pair link, until the peer has taken it.
	bg.Add(1)
	go func() { defer bg.Done(); peerAddressReconciler(cfg).Run(ctx) }()
	// The ePDG nodes' and EasyManager's own node-exporter metrics go to the core's Prometheus.
	bg.Add(1)
	go func() { defer bg.Done(); fleetSvc.RunHostMetrics(ctx) }()
	go func() {
		defer bg.Done()
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := authSvc.PurgeExpiredSessions(ctx); err != nil {
					log.Warn("purge sessions", "err", err)
				}
			}
		}
	}()

	srv := &http.Server{
		Addr:              cfg.HTTP.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	lns, err := listeners(cfg, mode, log)
	if err != nil {
		return err
	}
	if cfg.HTTP.Insecure {
		log.Warn("serving plain HTTP (http.insecure is set); use only for development")
	}
	errCh := serve(srv, lns, cfg, tlsStore)

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			stop()
			bg.Wait()
			return err
		}
	}
	log.Info("shutting down")
	shCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	bg.Wait()
	runner.Wait()
	if changed.Load() {
		return errModeChange
	}
	return nil
}

// managerNode is EasyManager's own node as the cluster view shows it.
func managerNode(listen string) fleet.Manager {
	m := fleet.Manager{Version: version.Version, StartedAt: time.Now()}
	m.Hostname, _ = os.Hostname()
	if host, _, err := net.SplitHostPort(listen); err == nil {
		if ip := net.ParseIP(host); ip == nil || !ip.IsUnspecified() {
			m.Management = host
		}
	}
	return m
}

// managerView is EasyManager's own node as GET /cluster shows it: the fixed
// part, plus the transit address and service /32 it tells the products
// (ownerAddresses), read at every call so a saved network change follows.
func managerView(m fleet.Manager, cfg appconfig.Config, netStore *netcfg.Store, pair func() []fleet.ManagerNode) func() fleet.Manager {
	return func() fleet.Manager {
		out := m
		out.Transit, out.Address = ownerAddresses(cfg, netStore)
		if pair != nil {
			out.Nodes = pair()
		}
		return out
	}
}

// managerIdentity is what EasyManager tells the products it owns: its name
// and version, the web UI's address, its API with its certificate's pin
// (read at every call: a renewed certificate follows), and the addresses
// it calls from.
func managerIdentity(cfg appconfig.Config, m fleet.Manager, tlsStore *tlsutil.Store, netStore *netcfg.Store) func() fleet.Identity {
	web := strings.TrimRight(cfg.Owner.WebURL, "/")
	if web == "" {
		scheme := "https"
		if cfg.HTTP.Insecure {
			scheme = "http"
		}
		if host, port, err := net.SplitHostPort(cfg.HTTP.Listen); err == nil && m.Management != "" {
			web = scheme + "://" + net.JoinHostPort(host, port)
		}
	}
	callers := append([]string(nil), cfg.Owner.CallerAddresses...)
	if len(callers) == 0 && m.Management != "" {
		callers = []string{m.Management}
	}
	return func() fleet.Identity {
		id := fleet.Identity{Name: m.Hostname, Version: m.Version, WebURL: web, APIURL: web, Callers: callers,
			Management: m.Management}
		id.Transit, id.Address = ownerAddresses(cfg, netStore)
		if tlsStore != nil {
			if ci, err := tlsStore.Info(); err == nil {
				id.Pin = ci.Fingerprint
			}
		}
		return id
	}
}

// ownerAddresses are EasyManager's transit address and service /32 as the
// products' diagrams show them: owner.transit and owner.address when set, else
// the network section's, when EasyManager is on the L3 network (the settings
// saved in the GUI, else the configuration file's). Read at every call, so a
// saved change follows.
func ownerAddresses(cfg appconfig.Config, netStore *netcfg.Store) (transit, address string) {
	transit, address = cfg.Owner.Transit, cfg.Owner.Address
	n := cfg.Network
	if netStore != nil {
		if eff, err := netStore.Effective(cfg); err == nil {
			n = eff
		}
	}
	if n.Normalized().Mode != appconfig.NetworkL3 {
		return transit, address
	}
	if transit == "" {
		transit = n.TransitIP()
	}
	if address == "" {
		address = n.ServiceIP()
	}
	return transit, address
}

// setupToken guards first-run administrator creation: while no user exists
// a random token is written to <state>/setup-token (mode 0600, readable by
// whoever installed EasyManager) and must be presented to the setup
// wizard. It's removed once the first administrator exists.
type setupToken struct {
	mu    sync.Mutex
	token string
	path  string
	log   *slog.Logger
}

func newSetupToken(ctx context.Context, stateDir string, a *auth.Service, log *slog.Logger) (*setupToken, error) {
	st := &setupToken{path: filepath.Join(stateDir, "setup-token"), log: log}
	n, err := a.UserCount(ctx)
	if err != nil {
		return nil, err
	}
	if n > 0 {
		_ = os.Remove(st.path)
		_ = os.Remove(st.hashPath())
		return st, nil
	}
	// A preseeded token (the installer's answers file, setup_token_sha256):
	// only its hash is on the node, and the clear token is the skill's or
	// EasyManager's own.
	if h, ok := api.ReadSetupTokenHash(st.hashPath()); ok {
		st.token = h
		log.Warn("no administrator exists yet: create one with the preseeded setup token", "hash_file", st.hashPath())
		return st, nil
	}
	if b, err := os.ReadFile(st.path); err == nil && len(b) >= 32 {
		st.token = string(trimNL(b))
	} else {
		raw := make([]byte, 24)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		st.token = hex.EncodeToString(raw)
		if err := os.MkdirAll(stateDir, 0o750); err != nil {
			return nil, err
		}
		if err := os.WriteFile(st.path, []byte(st.token+"\n"), 0o600); err != nil {
			return nil, fmt.Errorf("write setup token: %w", err)
		}
	}
	log.Warn("no administrator exists yet: open the web UI and enter the setup token", "token_file", st.path)
	return st, nil
}

// hashPath is where a preseeded token's SHA-256 is kept.
func (s *setupToken) hashPath() string { return s.path + ".sha256" }

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}

func (s *setupToken) get() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

func (s *setupToken) done() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = ""
	for _, p := range []string{s.path, s.hashPath()} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("remove setup token", "err", err)
		}
	}
}

// setupTLS creates (first start), renews and serves the UI certificate: it
// is created self-signed on first start, then replaced from the GUI
// (EasyManager CA or upload) without a restart. nil when the API serves plain
// HTTP (development).
func setupTLS(ctx context.Context, cfg appconfig.Config, log *slog.Logger) (*tlsutil.Store, error) {
	if cfg.HTTP.Insecure {
		return nil, nil
	}
	host, _, _ := net.SplitHostPort(cfg.HTTP.Listen)
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil && !ip.IsLoopback() && !ip.IsUnspecified() {
		ips = append(ips, ip)
	}
	created, err := tlsutil.EnsureSelfSigned(cfg.HTTP.TLSCert, cfg.HTTP.TLSKey, ips)
	if err != nil {
		return nil, fmt.Errorf("tls: %w", err)
	}
	tlsStore, err := tlsutil.NewStore(cfg.HTTP.TLSCert, cfg.HTTP.TLSKey)
	if err != nil {
		return nil, fmt.Errorf("tls: %w", err)
	}
	if created {
		// A fresh install: serve a certificate from the EasyManager CA right
		// away, so trusting the downloadable CA once is enough.
		if _, err := tlsStore.Issue(tlsutil.HostNames(), append(ips, net.IPv4(127, 0, 0, 1))); err != nil {
			log.Warn("issuing the first UI certificate from the EasyManager CA failed; serving a self-signed one", "err", err)
		} else {
			log.Info("issued the UI certificate from the EasyManager CA", "cert", cfg.HTTP.TLSCert)
		}
	}
	if renewed, err := tlsStore.RenewIfDue(); err != nil {
		log.Warn("renewing the UI certificate failed", "err", err)
	} else if renewed {
		log.Info("renewed the UI certificate from the EasyManager CA")
	}
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if renewed, err := tlsStore.RenewIfDue(); err != nil {
					log.Warn("renewing the UI certificate failed", "err", err)
				} else if renewed {
					log.Info("renewed the UI certificate from the EasyManager CA")
				}
			}
		}
	}()
	return tlsStore, nil
}

// configFile is the configuration file in use (the flag, $EASYMANAGER_CONFIG or the default).
func configFile(flagPath string) string {
	switch {
	case flagPath != "":
		return flagPath
	case os.Getenv("EASYMANAGER_CONFIG") != "":
		return os.Getenv("EASYMANAGER_CONFIG")
	}
	return appconfig.DefaultPath
}

// withCallers adds and removes the caller addresses of a management change in progress or done (callers.json): the
// new address is told to the products before it exists, the old one is dropped after the confirm.
func withCallers(stateDir string, base func() fleet.Identity) func() fleet.Identity {
	return func() fleet.Identity {
		id := base()
		id.Callers = oshost.LoadCallers(stateDir).Apply(id.Callers)
		return id
	}
}
