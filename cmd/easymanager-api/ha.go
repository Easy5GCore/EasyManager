package main

// EasyManager as a pair: the API's two modes (see run), its listeners (the
// management address, and the pair link address of a paired node), the
// standby API, and what the products are told about a pair.

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/Easy5GCore/EasyManager/internal/api"
	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/db"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
	"github.com/Easy5GCore/EasyManager/internal/hapair"
	"github.com/Easy5GCore/EasyManager/internal/oshost"
	"github.com/Easy5GCore/EasyManager/internal/peeraddr"
	"github.com/Easy5GCore/EasyManager/internal/secrets"
	"github.com/Easy5GCore/EasyManager/internal/selfupgrade"
	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
)

// haDeps is the pair as the API sees it (the controller's control socket, the
// helper's exchange, this node's join code).
func haDeps(cfg appconfig.Config, ctl hactl.Control, _ *tlsutil.Store) *api.HA {
	pins := &peerPins{cfg: cfg}
	return &api.HA{Control: ctl, Exchange: hapair.ExchangeFor(cfg), Offer: hapair.OfferFor(cfg), Peer: func() (string, string) {
		n, err := hanode.LoadOrNil(nodeFile)
		if err != nil || n == nil {
			return "", ""
		}
		scheme := "https"
		if cfg.HTTP.Insecure {
			scheme = "http"
		}
		return scheme + "://" + net.JoinHostPort(n.Peer.Management.String(), portOf(cfg.HTTP.Listen)), pins.get(n)
	}}
}

// peerAddressReconciler tells the other node of a pair this node's new management address (see peeraddr).
func peerAddressReconciler(cfg appconfig.Config) *peeraddr.Reconciler {
	return &peeraddr.Reconciler{
		StateDir: cfg.StateDir,
		Node:     func() (*hanode.Node, error) { return hanode.LoadOrNil(nodeFile) },
		Sender:   &peeraddr.Client{Port: portOf(cfg.HTTP.Listen), Insecure: cfg.HTTP.Insecure},
	}
}

// listeners are the API's listeners: http.listen, and on a node of a pair also
// the node's pair link address (ha0) on the same port, where its peer reaches
// it through the authenticated tunnel. The link address may not be up yet (ha0
// comes with the controller), so it is bound with IP_FREEBIND. A listen
// address that is unspecified covers the link already.
func listeners(cfg appconfig.Config, mode hactl.Mode, log *slog.Logger) ([]net.Listener, error) {
	ln, err := net.Listen("tcp", cfg.HTTP.Listen)
	if err != nil {
		return nil, err
	}
	out := []net.Listener{ln}
	// A management change in progress: the old and the new address both answer until the confirm (listen.json).
	if host, port, err := net.SplitHostPort(cfg.HTTP.Listen); err == nil {
		for _, a := range oshost.ListenExtra(cfg.StateDir) {
			if a == host {
				continue
			}
			l, err := freebind(net.JoinHostPort(a, port))
			if err != nil {
				log.Error("management change: listening on an extra address failed", "addr", a, "err", err)
				continue
			}
			log.Info("management change: also listening on", "addr", a)
			out = append(out, l)
		}
	}
	link := mode.Node.Link
	if !mode.Paired || !link.IsValid() {
		return out, nil
	}
	host, port, err := net.SplitHostPort(cfg.HTTP.Listen)
	if err != nil {
		return out, nil
	}
	if a, err := netip.ParseAddr(host); host == "" || (err == nil && (a.IsUnspecified() || a.Unmap() == link)) {
		return out, nil
	}
	addr := net.JoinHostPort(link.String(), port)
	l2, err := freebind(addr)
	if err != nil {
		log.Error("high availability: listening on the pair link address failed", "addr", addr, "err", err)
		return out, nil
	}
	log.Info("high availability: also listening on the pair link", "addr", addr)
	return append(out, l2), nil
}

// freebind listens on an address this host may not hold yet (IP_FREEBIND): the new management address is bound before
// the NIC has it.
func freebind(addr string) (net.Listener, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) {
			serr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_FREEBIND, 1)
		}); err != nil {
			return err
		}
		return serr
	}}
	return lc.Listen(context.Background(), "tcp", addr)
}

// serve serves srv on every listener (TLS unless http.insecure); the first
// error of any is sent on the channel.
func serve(srv *http.Server, lns []net.Listener, cfg appconfig.Config, tlsStore *tlsutil.Store) <-chan error {
	errCh := make(chan error, len(lns))
	if !cfg.HTTP.Insecure {
		if tlsStore == nil {
			errCh <- errors.New("tls: no certificate store")
			return errCh
		}
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: tlsStore.GetCertificate}
	}
	for _, ln := range lns {
		go func(ln net.Listener) {
			if cfg.HTTP.Insecure {
				errCh <- srv.Serve(ln)
				return
			}
			errCh <- srv.ServeTLS(ln, "", "")
		}(ln)
	}
	return errCh
}

// runStandby serves the standby node's API (api.StandbyHandler): no
// migration, no write to its replica, no background loop (but the peer-address announcement). It returns
// errModeChange when this node becomes active (or leaves the pair).
func runStandby(parent context.Context, cfg appconfig.Config, log *slog.Logger, ctl hactl.Control) error {
	log.Info("high availability: this node is the standby; serving the standby API only")
	ctx, stop := context.WithCancel(parent)
	defer stop()
	mode, err := ctl.Mode()
	if err != nil {
		return fmt.Errorf("high availability: %w", err)
	}
	tlsStore, err := setupTLS(ctx, cfg, log)
	if err != nil {
		return err
	}
	osEnv := oshost.ProductionEnv(cfg.StateDir, configFile(""), cfg.HTTP.Listen, nodeFile)
	reg := (&selfupgrade.Env{Extend: func(r *hostjob.Registry) { oshost.Register(r, osEnv) }}).Registry()
	pairDeps := haDeps(cfg, ctl, tlsStore)
	pairDeps.PeerAddressNote = func() string { return peeraddr.Note(cfg.StateDir) }
	apiSrv := api.NewServer(api.Deps{Config: cfg, Log: log, TLS: tlsStore, HA: pairDeps, StandbyAuth: &standbyAuth{cfg: cfg},
		OS: oshost.NewService(osEnv, hostjob.OSFS{}, filepath.Join(cfg.StateDir, "hostjobs"), reg)})
	// A re-addressed standby tells the active node too (no database is involved).
	go peerAddressReconciler(cfg).Run(ctx)
	srv := &http.Server{
		Addr:              cfg.HTTP.Listen,
		Handler:           apiSrv.StandbyHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	lns, err := listeners(cfg, mode, log)
	if err != nil {
		return err
	}
	var changed atomic.Bool
	go func() {
		if ctl.Watch(ctx, false) {
			log.Info("high availability: this node is now active or left its pair: starting in normal mode")
			changed.Store(true)
			stop()
		}
	}()
	errCh := serve(srv, lns, cfg, tlsStore)
	select {
	case <-ctx.Done():
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	if changed.Load() {
		return errModeChange
	}
	return nil
}

// nodeFile is the node identity (tests change it).
var nodeFile = hanode.Path

// pairReader is the HA controller's status (hactl.Control; tests give a fake).
type pairReader interface {
	ReadStatus() (ha.Status, bool, error)
}

// pairNodes are the two nodes of this pair, a then b, as the products'
// diagrams draw them: role, addresses and health from the node identity and
// the controller's live status (what /api/v1/ha/status reports). A node that
// is not heard has role "unknown": this node's own role is the controller's
// when its status is fresh; the peer's is what this node last heard, "unknown"
// when the peer is lost. Health: ok while heard, failing when the peer is lost
// or its heartbeats do not authenticate, unknown when not known. nil: this node
// is not in a pair.
func pairNodes(cfg appconfig.Config, n *hanode.Node, rd pairReader) []fleet.ManagerNode {
	if n == nil {
		return nil
	}
	port := portOf(cfg.HTTP.Listen)
	scheme := "https"
	if cfg.HTTP.Insecure {
		scheme = "http"
	}
	url := func(a netip.Addr) string { return scheme + "://" + net.JoinHostPort(a.String(), port) }
	role := func(r string) string {
		if r == string(ha.RoleActive) || r == string(ha.RoleStandby) {
			return r
		}
		return "unknown"
	}
	self := fleet.ManagerNode{ID: string(n.ID), Name: nonEmpty(n.Hostname, "node-"+string(n.ID)), Role: "unknown", Health: "unknown",
		Management: n.Management.String(), Transit: n.Transit.String(), Loopback: n.Loopback.String(), URL: url(n.Management)}
	peer := fleet.ManagerNode{ID: string(n.Peer.ID), Name: nonEmpty(n.Peer.Hostname, "node-"+string(n.Peer.ID)), Role: "unknown", Health: "unknown",
		Management: n.Peer.Management.String(), Transit: n.Peer.Transit.String(), Loopback: n.Peer.Loopback.String(), URL: url(n.Peer.Management)}
	if rd != nil {
		if st, fresh, err := rd.ReadStatus(); err == nil && fresh {
			self.Role, self.Health = role(string(st.Role)), "ok"
			if !st.Updated.IsZero() {
				t := st.Updated
				self.LastHeard = &t
			}
			switch {
			case st.Peer.Lost:
				peer.Health = "failing"
			case st.Peer.BadMAC:
				peer.Health = "failing"
			case st.Peer.Role != "":
				peer.Role, peer.Health = role(string(st.Peer.Role)), "ok"
			}
			if seen := latestHeard(st.Peer); !seen.IsZero() {
				peer.LastHeard = &seen
			}
		}
	}
	if n.ID == hanode.A {
		return []fleet.ManagerNode{self, peer}
	}
	return []fleet.ManagerNode{peer, self}
}

func latestHeard(p ha.PeerView) time.Time {
	if p.SeenMgmt.After(p.SeenLink) {
		return p.SeenMgmt
	}
	return p.SeenLink
}

// pairView is what GET /cluster shows as manager.nodes: the pair's nodes
// with their live roles, read at every call; none on a single node.
func pairView(cfg appconfig.Config, rd pairReader) func() []fleet.ManagerNode {
	return func() []fleet.ManagerNode {
		n, err := hanode.LoadOrNil(nodeFile)
		if err != nil || n == nil {
			return nil
		}
		return pairNodes(cfg, n, rd)
	}
}

// withPair adds the pair to what EasyManager tells the products. On a paired
// node the owner token must work from both nodes, so the callers are both
// nodes' management and transit addresses, their loopbacks (OSPF-learned
// routes leave from them) and the service /32 (it floats); the record lists
// both API nodes with their pins, roles, addresses and health (the products'
// diagrams draw the pair from it), and its address is the floating /32. The
// identity is built at every call, so after a switchover the new active node
// sends the record, and a role or health change reaches the products within
// seconds (fleet.Service.WatchRecord). A single node's identity is unchanged.
func withPair(base func() fleet.Identity, cfg appconfig.Config, rd pairReader) func() fleet.Identity {
	pins := &peerPins{cfg: cfg}
	return func() fleet.Identity {
		id := base()
		n, err := hanode.LoadOrNil(nodeFile)
		if err != nil || n == nil {
			return id
		}
		for _, a := range []netip.Addr{n.Management, n.Transit, n.Loopback, n.Peer.Management, n.Peer.Transit, n.Peer.Loopback} {
			if s := a.String(); a.IsValid() && !slices.Contains(id.Callers, s) {
				id.Callers = append(id.Callers, s)
			}
		}
		if id.Address != "" && !slices.Contains(id.Callers, id.Address) {
			id.Callers = append(id.Callers, id.Address)
		}
		id.Nodes = nil
		for _, m := range pairNodes(cfg, n, rd) {
			x := fleet.IdentityNode{Name: m.Name, URL: m.URL, Management: m.Management, Transit: m.Transit, Loopback: m.Loopback}
			if m.Role != "unknown" {
				x.Role = m.Role
			}
			if m.Health != "unknown" {
				x.Health = m.Health
			}
			if m.ID == string(n.ID) {
				x.Pin = id.Pin
			} else {
				x.Pin = pins.get(n)
			}
			id.Nodes = append(id.Nodes, x)
		}
		id.Management, id.Transit = n.Management.String(), n.Transit.String()
		for _, x := range id.Nodes {
			if x.Management == n.Management.String() {
				id.WebURL, id.APIURL = x.URL, x.URL
			}
		}
		return id
	}
}

func nonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func portOf(listen string) string {
	if _, p, err := net.SplitHostPort(listen); err == nil && p != "" {
		return p
	}
	return "8443"
}

// peerPins keeps the pin of the other node's certificate: recorded at the
// pairing (proven by the join code), refreshed through the pair link (an
// authenticated tunnel) so a renewed certificate follows.
type peerPins struct {
	cfg appconfig.Config

	mu    sync.Mutex
	pin   string
	asked time.Time
}

func (p *peerPins) file() string { return filepath.Join(p.cfg.StateDir, hapair.PeerPinFile) }

func (p *peerPins) get(n *hanode.Node) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pin == "" {
		if b, err := os.ReadFile(p.file()); err == nil {
			p.pin = strings.TrimSpace(string(b))
		}
	}
	if time.Since(p.asked) > 2*time.Minute && !p.cfg.HTTP.Insecure {
		p.asked = time.Now()
		if fp := fetchPin(n, portOf(p.cfg.HTTP.Listen)); fp != "" && fp != p.pin {
			p.pin = fp
			_ = os.WriteFile(p.file(), []byte(fp+"\n"), 0o644)
		}
	}
	return p.pin
}

// fetchPin asks the peer's API endpoint over the pair link.
func fetchPin(n *hanode.Node, port string) string {
	cl := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		// The pair link is WireGuard: the peer is authenticated by its key.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, //nolint:gosec
		DialContext:     (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
	}}
	defer cl.CloseIdleConnections()
	resp, err := cl.Get("https://" + net.JoinHostPort(n.Peer.Link.String(), port) + "/api/v1/ha/endpoint")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var e struct {
		Fingerprint string `json:"fingerprint"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 4096)).Decode(&e) != nil {
		return ""
	}
	return e.Fingerprint
}

// standbyAuth is the standby's token check (Leave the pair): it opens the
// read-only replica and the key-encryption key on first use (the standby
// API needs neither otherwise) and again after a failure.
type standbyAuth struct {
	cfg  appconfig.Config
	mu   sync.Mutex
	auth *auth.Service
}

func (a *standbyAuth) get(ctx context.Context) (*auth.Service, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.auth != nil {
		return a.auth, nil
	}
	kek, err := secrets.LoadKEK(a.cfg.Secrets.KEKCredential, a.cfg.Secrets.KEKFile)
	if err != nil {
		return nil, fmt.Errorf("load key-encryption key: %w", err)
	}
	box, err := secrets.New(kek)
	clear(kek)
	if err != nil {
		return nil, err
	}
	database, err := db.Open(ctx, a.cfg.Database)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	// No long-lived connection on a standby: each check opens one and
	// closes it when done.
	database.SetMaxIdleConns(0)
	a.auth = auth.NewService(database, box, a.cfg.Auth)
	return a.auth, nil
}

// VerifyStandbyToken checks an API token against the replica, without
// recording its use.
func (a *standbyAuth) VerifyStandbyToken(ctx context.Context, tok, ip string) (*auth.Principal, error) {
	svc, err := a.get(ctx)
	if err != nil {
		return nil, err
	}
	return svc.VerifyStandbyToken(ctx, tok, ip)
}
