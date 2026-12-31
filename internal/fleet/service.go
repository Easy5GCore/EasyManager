package fleet

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/cluster"
	"github.com/Easy5GCore/EasyManager/internal/jobs"
	"github.com/Easy5GCore/EasyManager/internal/secretstore"
	"github.com/Easy5GCore/EasyManager/internal/ws"
)

// Errors the API maps to its answers.
var (
	// ErrAdopted: a cluster is adopted already (one in this version).
	ErrAdopted = errors.New("a cluster is adopted already: EasyManager holds one cluster; forget it first to adopt another")
	// ErrNotAdopted: there is no cluster to act on.
	ErrNotAdopted = errors.New("no cluster is adopted")
	// ErrPinChanged: the core's certificate is not the one the user
	// confirmed (it changed between the two steps, or another host
	// answers).
	ErrPinChanged = errors.New("the core now presents another certificate than the one you confirmed: check the address and confirm the new fingerprint only if you expect the change")
)

// InputError is a request EasyManager refuses as given.
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// ReachError is a core EasyManager could not reach or read.
type ReachError struct{ Err error }

func (e *ReachError) Error() string { return e.Err.Error() }
func (e *ReachError) Unwrap() error { return e.Err }

// Topic is the WebSocket topic each live read is published on.
const Topic = "cluster"

// Options configure the service.
type Options struct {
	DB      *sql.DB
	Secrets *secretstore.Store
	Jobs    *jobs.Runner
	Hub     *ws.Hub // nil: nothing published
	Log     *slog.Logger
	// Manager describes EasyManager's own node.
	Manager func() Manager
	// Identity is what EasyManager tells the products it owns about itself
	// (name, version, web URL, API URL with its certificate pin, the
	// addresses it calls from); nil: the host name and version only.
	Identity func() Identity
	// Interval is how often the core is read (default 3 s); Timeout
	// bounds each call to it (default 8 s).
	Interval time.Duration
	// ServiceInterval is how often the Radio and Voice card reads the products (default 3 s).
	ServiceInterval time.Duration
	Timeout         time.Duration
	// NodeExporter is the URL of EasyManager's own node exporter (default DefaultNodeExporter); tests point it at a stub.
	NodeExporter string
	Now          func() time.Time
}

// Service holds the adopted cluster.
type Service struct {
	o Options
	// opMu serialises adoption, forgetting and the poller's writes.
	opMu sync.Mutex

	mu      sync.Mutex
	syncMu  sync.Mutex // one owner-record sync at a time (the poll and WatchRecord)
	cur     *adoption
	token   string
	clients map[string]*Core
	// owners are the products EasyManager has claimed (core, ims, epdg-a, epdg-b).
	owners map[string]*ownState
	// beforeRelease run before an owner token is released (OnRelease).
	beforeRelease []func(ctx context.Context, product string)
	// learned are node addresses and pins a product vouched for (console).
	learned map[string]learnedNode
	// peerTry is when each product's claimed node was last asked for its pair (peerRefresh).
	peerTry map[string]time.Time
	// dnsPending is the EasyDNS transfer code the core made, until it is
	// claimed with or expires (memory only).
	dnsPending *pendingTransfer
	// peerNotes are pin mismatches shown on the Cluster page.
	peerNotes map[string]string
	// reading is the URL of the core node reads and switchovers go to
	// first (the active one once known).
	reading string
	// fastUntil: until then the core is read every 2 s (a switchover is
	// being followed).
	fastUntil time.Time
	live      Live
	alerts    Alerts
	firstSeen map[string]time.Time
	kick      chan struct{}
	// netReconcile keeps the owned pool-routing products (EasyDNS, EasyIMS)
	// tracking the core's UE pools. netMu serialises one reconcile pass;
	// netReconcileAt/netPoolHash throttle it; netLast is the per-product
	// result the Cluster page shows (guarded by mu).
	netMu          sync.Mutex
	netReconcileAt time.Time
	netPoolHash    string
	netLast        map[string]*NetReconcileState
	// svc is the Radio and Voice card as last read (svcMu serialises the reads).
	svcMu  sync.Mutex
	svc    *ServiceOverview
	svcFor *adoption
	svcSum [32]byte
	// svcChanged: the last forced read differed from the one before.
	svcChanged bool
	// the ePDG pair upgrade: startMu serialises starts, upgradeJob is the last one started
	startMu    sync.Mutex
	upgradeMu  sync.Mutex
	upgradeJob uint64
	// the ePDG pair bootstrap (guarded by upgradeMu too)
	bootstrapJob uint64
	latest       latestCache
	// the Wi-Fi gateway's jobs (guarded by upgradeMu too): pair bootstrap, upgrade or rollback, Add Product setup
	agwBootJob, agwUpgradeJob, agwSetupJob uint64
	agwLatest                              latestCache
	// the ePDG's bucket state (epdgbuckets.go): its reader, and until when a kit without buckets is not asked again
	epdgRdMu      sync.Mutex
	epdgRd        *EpdgReader
	calls24Mu     sync.Mutex
	calls24Fn     func(ctx context.Context, since time.Time) (map[string]int, map[string]int, error)
	calls24At     time.Time
	calls24Node   map[string]int
	calls24Addr   map[string]int
	epdgNoBuckets time.Time
	// agwLast is the Wi-Fi gateway's entry as the last poll built it (nil: no gateway node is held); agwSites caches
	// the nodes' site values.
	agwLast  *AgwBuilt
	agwSites agwSiteCache
	// agwAuth reads the gateway history's authentications (the alert rule); agwAPs watches the APs' RADIUS counter.
	agwAuth AgwAuthStats
	agwAPs  agwAPWatch
	// the ePDG mode switch job (guarded by upgradeMu too)
	modeJob uint64
	// the IMS MMTel Server component job (guarded by upgradeMu too) and the cached tag list
	mmtelJob  uint64
	mmtelTags mmtelTagCache
	// clusterSum is the hash of what the cluster pages show, as last published.
	clusterSum [32]byte
}

// New returns the service; Load reads the adopted cluster, Run keeps its
// live view.
func New(o Options) *Service {
	if o.Interval <= 0 {
		o.Interval = 3 * time.Second
	}
	if o.ServiceInterval <= 0 {
		o.ServiceInterval = 3 * time.Second
	}
	if o.Timeout <= 0 {
		o.Timeout = 8 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Manager == nil {
		o.Manager = func() Manager { return Manager{} }
	}
	return &Service{o: o, kick: make(chan struct{}, 1), clients: map[string]*Core{}, owners: map[string]*ownState{}, learned: map[string]learnedNode{}, peerTry: map[string]time.Time{}, peerNotes: map[string]string{}, firstSeen: map[string]time.Time{},
		live: Live{IntervalSeconds: int(o.Interval / time.Second)}}
}

// Load reads the adopted cluster and its token (at start).
func (s *Service) Load(ctx context.Context) error {
	if s.o.DB != nil {
		if b, err := NewPinBook(ctx, SQLPinStore{DB: s.o.DB}); err != nil {
			s.o.Log.Warn("pins: the pin book could not be read; pins hold the certificate fingerprint only", "err", err)
		} else {
			SetPinBook(b)
		}
	}
	if err := s.loadOwnersAndTokens(ctx); err != nil {
		return err
	}
	s.loadLearned(ctx)
	a, err := loadAdoption(ctx, s.o.DB)
	if err != nil || a == nil {
		return err
	}
	tok, err := s.o.Secrets.Get(ctx, a.tokenRef)
	if err != nil {
		return fmt.Errorf("the core's API token (secret %s): %w", a.tokenRef, err)
	}
	if _, err := PinnedClient(a.pin, time.Second); err != nil {
		return err
	}
	s.mu.Lock()
	s.cur, s.token, s.reading = a, tok, a.coreURL
	s.mu.Unlock()
	return nil
}

// View is the cluster EasyManager holds and its live view.
func (s *Service) View(ctx context.Context) (*View, error) {
	c, pairs, err := loadModel(ctx, s.o.DB)
	if err != nil {
		return nil, err
	}
	v := &View{Adopted: c != nil, Cluster: c, Pairs: pairs, Manager: s.o.Manager(), Core: CoreAccess{Nodes: []CoreEndpoint{}}}
	s.mu.Lock()
	v.Ownership = s.ownershipsLocked(pairs)
	v.Live = s.live
	if c != nil && s.cur != nil {
		v.Core = s.coreAccessLocked(pairs)
	}
	s.mu.Unlock()
	if c == nil {
		v.Live = Live{IntervalSeconds: v.Live.IntervalSeconds}
	}
	v.Manager = s.managerHealth(ctx, v.Manager, v.Live)
	return v, nil
}

// Probe makes a TLS handshake with the core at rawURL and returns its
// certificate (nothing else is sent).
func (s *Service) Probe(ctx context.Context, rawURL string) (string, *Certificate, error) {
	u, err := NormCoreURL(rawURL)
	if err != nil {
		return "", nil, &InputError{err.Error()}
	}
	c, err := Probe(ctx, u, s.o.Timeout)
	if err != nil {
		return u, nil, &ReachError{err}
	}
	return u, c, nil
}

// AdoptRequest adopts the cluster of the core at CoreURL.
type AdoptRequest struct {
	CoreURL     string
	Token       string
	Fingerprint string // confirmed by the user
	Name        string // optional
	CreatedBy   uint64
}

// AdoptResult is an adoption that ran.
type AdoptResult struct {
	JobID   uint64
	CoreURL string
	Pairs   int
	Nodes   int
}

// Adopt reads the core's cluster view through a client pinned to the
// confirmed fingerprint and stores the cluster, its pairs, nodes and the
// token, as a job (cluster.adopt). Only GET calls reach the core.
func (s *Service) Adopt(ctx context.Context, in AdoptRequest) (*AdoptResult, error) {
	res, err := s.adopt(ctx, in)
	if err == nil {
		// The first poll: the alerts and the core nodes' statuses, now.
		s.Poll(ctx)
	}
	return res, err
}

func (s *Service) adopt(ctx context.Context, in AdoptRequest) (*AdoptResult, error) {
	coreURL, err := NormCoreURL(in.CoreURL)
	if err != nil {
		return nil, &InputError{err.Error()}
	}
	pin, err := NormFingerprint(in.Fingerprint)
	if err != nil {
		return nil, &InputError{"the confirmed fingerprint: " + err.Error()}
	}
	token := strings.TrimSpace(in.Token)
	if token == "" {
		return nil, &InputError{"the core's API token is required"}
	}
	name := strings.TrimSpace(in.Name)
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if a, err := loadAdoption(ctx, s.o.DB); err != nil {
		return nil, err
	} else if a != nil {
		return nil, ErrAdopted
	}
	core, err := NewCore(coreURL, pin, token, s.o.Timeout)
	if err != nil {
		return nil, &InputError{err.Error()}
	}
	res := &AdoptResult{CoreURL: coreURL}
	var model *cluster.Model
	var clusterID uint64
	var altURL string
	spec := jobs.Spec{
		Kind: "cluster.adopt", Title: "Adopt the cluster of " + coreURL, CreatedBy: in.CreatedBy, Trigger: "Adopt page",
		Input: map[string]any{"core_url": coreURL, "fingerprint": pin, "name": name},
		Steps: []jobs.Step{
			{Name: "Read the cluster view from the core", Do: func(sc *jobs.StepContext) error {
				sc.Log.Secret("the core's API token", token)
				sc.Log.Infof("GET %s%s, pinned to %s", coreURL, PathCluster, pin)
				m, err := core.Cluster(sc)
				if err != nil {
					if errors.Is(err, ErrFingerprint) {
						return ErrPinChanged
					}
					return &ReachError{err}
				}
				cleanModel(m)
				model = m
				altURL = altFromModel(coreURL, m)
				res.Pairs, res.Nodes = countNodes(m)
				sc.Detail(fmt.Sprintf("Pairs: %d, Nodes: %d, Reporter: Core Node %s", res.Pairs, res.Nodes, strings.ToUpper(orDash(m.Reporter))))
				if altURL != "" {
					sc.Detail("The other core node's API: " + altURL + " (its certificate is confirmed on the Cluster page)")
				}
				return nil
			}},
			{Name: "Store the cluster, its pairs and nodes", Do: func(sc *jobs.StepContext) error {
				if name == "" {
					name = defaultName(model)
				}
				now := s.o.Now().UTC()
				if _, err := s.o.Secrets.Put(sc, TokenSecret, token, "The packet core's API token EasyManager reads the cluster with"); err != nil {
					return err
				}
				id, err := s.insertAdopted(sc, Cluster{Name: name, Mode: modeOf(model), CreatedAt: now, AdoptedAt: &now,
					AdoptedFrom: coreURL, OwnerState: OwnerAdopted}, model, coreURL, pin, altURL, now)
				if err != nil {
					// The step failed: nothing of it stays (a failed step is not compensated).
					_ = s.o.Secrets.Delete(context.WithoutCancel(sc), TokenSecret)
					return err
				}
				clusterID = id
				sc.Detail(fmt.Sprintf("Cluster: %s, Mode: %s, Token: Stored Encrypted (%s)", name, strings.ToUpper(modeOf(model)), TokenSecret))
				return nil
			}, Undo: func(sc *jobs.StepContext) error {
				if clusterID != 0 {
					if _, err := s.o.DB.ExecContext(sc, `DELETE FROM clusters WHERE id = ?`, clusterID); err != nil {
						return err
					}
				}
				return s.o.Secrets.Delete(sc, TokenSecret)
			}},
			{Name: "Start the live view", Do: func(sc *jobs.StepContext) error {
				now := s.o.Now().UTC()
				s.mu.Lock()
				s.cur = &adoption{clusterID: clusterID, coreURL: coreURL, pin: pin, tokenRef: TokenSecret, altURL: altURL}
				s.token, s.reading, s.clients = token, coreURL, map[string]*Core{}
				s.live = Live{Model: model, PolledAt: &now, OK: true, IntervalSeconds: int(s.o.Interval / time.Second)}
				s.mu.Unlock()
				sc.Detail(fmt.Sprintf("The core is read every %d s", int(s.o.Interval/time.Second)))
				return nil
			}},
		},
		Result: func(*jobs.StepContext) any {
			return map[string]any{"cluster_id": clusterID, "pairs": res.Pairs, "nodes": res.Nodes}
		},
	}
	j, err := s.o.Jobs.Run(ctx, spec)
	if j != nil {
		res.JobID = j.ID
	}
	if err != nil {
		return res, err
	}
	s.publish()
	return res, nil
}

// insertAdopted stores the cluster with its pairs and nodes in one
// transaction.
func (s *Service) insertAdopted(ctx context.Context, c Cluster, m *cluster.Model, coreURL, pin, altURL string, now time.Time) (uint64, error) {
	tx, err := s.o.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // after Commit: no-op
	id, err := insertCluster(ctx, tx, c, coreURL, pin, altURL, TokenSecret)
	if err != nil {
		return 0, err
	}
	if err := syncModel(ctx, tx, id, m, (&adoption{coreURL: coreURL, pin: pin, altURL: altURL}).endpoints(), now); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// defaultName is the core pair's name, or Easy5GCore.
func defaultName(m *cluster.Model) string {
	for _, p := range m.Pairs {
		if p.Kind == cluster.KindCore && p.Name != "" {
			return p.Name
		}
	}
	return "Easy5GCore"
}

// Forget drops the adopted cluster and the core's token. Nothing changes
// on the cluster.
func (s *Service) Forget(ctx context.Context) (*Cluster, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	c, _, err := loadModel(ctx, s.o.DB)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, ErrNotAdopted
	}
	if _, err := s.o.DB.ExecContext(ctx, `DELETE FROM clusters WHERE id = ?`, c.ID); err != nil {
		return nil, err
	}
	if err := s.o.Secrets.Delete(ctx, TokenSecret); err != nil {
		return nil, err
	}
	// The owner tokens go too: the products stay owned on their side until
	// Release is pressed there (the user is told on the Adopt page).
	if _, err := s.o.DB.ExecContext(ctx, `DELETE FROM ownerships WHERE product IN ('core', 'ims')`); err != nil {
		return nil, err
	}
	for _, ref := range []string{OwnerCoreSecret, OwnerIMSSecret} {
		if err := s.o.Secrets.Delete(ctx, ref); err != nil {
			return nil, err
		}
	}
	s.unlearn(ctx, "", "")
	s.mu.Lock()
	s.owners = ownersOnly(s.owners, isNodeKey)
	s.learned, s.peerNotes, s.peerTry = map[string]learnedNode{}, map[string]string{}, map[string]time.Time{}
	s.cur, s.token, s.reading, s.clients = nil, "", "", map[string]*Core{}
	s.live = Live{IntervalSeconds: int(s.o.Interval / time.Second)}
	s.alerts, s.firstSeen = Alerts{}, map[string]time.Time{}
	s.mu.Unlock()
	s.publish()
	return c, nil
}

// Run reads the core every Interval (every 2 s while a switchover is being
// followed) until ctx ends.
func (s *Service) Run(ctx context.Context) {
	for {
		s.Poll(ctx)
		t := time.NewTimer(s.nextInterval())
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-s.kick:
			t.Stop()
		}
	}
}

func (s *Service) nextInterval() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.o.Now().Before(s.fastUntil) && s.o.Interval > fastInterval {
		return fastInterval
	}
	return s.o.Interval
}

// fastInterval is how often the core is read while a switchover is
// followed, for followWindow after it was accepted.
const (
	fastInterval = 2 * time.Second
	followWindow = 100 * time.Second
)

// Poll reads the core once (nothing when no cluster is adopted) and
// updates the live view, the alerts and the stored model.
func (s *Service) Poll(ctx context.Context) {
	s.mu.Lock()
	a := s.cur
	s.mu.Unlock()
	if a == nil {
		// No cluster: a Wi-Fi gateway EasyManager owns is still read (it is owned without one).
		if len(s.AgwOwnedNodes()) > 0 {
			s.pollAgw(ctx)
		} else {
			s.mu.Lock()
			s.agwLast = nil
			s.mu.Unlock()
		}
		return
	}
	var m *cluster.Model
	var err error
	for i := 0; i < 2; i++ {
		m = nil
		cctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
		_, err = s.try(cctx, failsOver, func(c *Core) error {
			var e error
			m, e = c.Cluster(cctx)
			return e
		})
		cancel()
		if err != nil || ctx.Err() != nil {
			break
		}
		// Read from the node that serves: when another pinned node is the
		// core pair's active one, read again from it (the standby's view
		// cannot switch anything).
		if !s.preferActive(m) {
			break
		}
	}
	if ctx.Err() != nil {
		return
	}
	now := s.o.Now().UTC()
	statuses := s.readStatuses(ctx, a)
	epdgState := s.readEpdgState(ctx)
	agwBuilt := s.pollAgw(ctx)
	s.mu.Lock()
	if s.cur != a {
		// Forgotten (or adopted again) meanwhile.
		s.mu.Unlock()
		return
	}
	s.live.PolledAt = &now
	s.live.IntervalSeconds = int(s.o.Interval / time.Second)
	recovered := false
	if err != nil {
		s.live.OK, s.live.Error = false, err.Error()
		s.live.Failures++
	} else {
		cleanModel(m)
		attachEpdg(m, epdgState)
		attachAgw(m, agwBuilt)
		recovered = s.live.Failures > 0
		s.live.Model, s.live.OK, s.live.Error, s.live.Failures = m, true, "", 0
	}
	failures := s.live.Failures
	s.alerts = s.buildAlertsLocked(a, now, statuses)
	s.mu.Unlock()
	switch {
	case err != nil && (failures == 1 || failures%30 == 0):
		s.o.Log.Warn("cluster: reading the core failed", "core", a.coreURL, "failures", failures, "err", err)
	case recovered:
		s.o.Log.Info("cluster: reading the core works again", "core", a.coreURL)
	}
	if err == nil {
		if err := s.store(ctx, a, m, now); err != nil {
			s.o.Log.Error("cluster: storing the live view", "err", err)
		}
	}
	s.syncOwners(ctx)
	s.reconcileNetwork(ctx)
	s.publish()
}

// PollSoon asks the poller for a read now.
func (s *Service) PollSoon() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *Service) store(ctx context.Context, a *adoption, m *cluster.Model, now time.Time) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	tx, err := s.o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // after Commit: no-op
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM clusters WHERE id = ?`, a.clusterID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return nil
	}
	// The other core node's address follows the cluster view; a new
	// address needs its certificate confirmed again.
	s.mu.Lock()
	alt := altFromModel(a.coreURL, m)
	if alt == "" {
		alt = a.altURL // a view that does not name it keeps what is known
	}
	changed := alt != a.altURL
	s.mu.Unlock()
	if changed {
		if _, err := tx.ExecContext(ctx, `UPDATE clusters SET core_alt_url = ?, core_alt_pin = '' WHERE id = ?`, alt, a.clusterID); err != nil {
			return err
		}
	}
	s.mu.Lock()
	if changed {
		a.altURL, a.altPin = alt, ""
	}
	eps := a.endpoints()
	s.mu.Unlock()
	if err := syncModel(ctx, tx, a.clusterID, m, eps, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) publish() {
	if s.o.Hub == nil {
		return
	}
	s.mu.Lock()
	ev := map[string]any{"ok": s.live.OK, "polled_at": s.live.PolledAt, "failures": s.live.Failures}
	s.mu.Unlock()
	s.o.Hub.Publish(ws.Event{Topic: Topic, Type: "cluster.live", TS: s.o.Now().UTC(), Data: ev})
	s.publishClusterChanged()
}

// TopicStatusCluster carries a "changed" event whenever what the cluster
// pages show changes (a pair, a node, a role, an alert); an unchanged poll
// publishes nothing. The pages then read the cluster once, instead of on a timer.
const TopicStatusCluster = "status:cluster"

func (s *Service) publishClusterChanged() {
	s.mu.Lock()
	snap := struct {
		Model  *cluster.Model
		OK     bool
		Err    string
		Alerts []Alert
	}{nil, s.live.OK, s.live.Error, s.alerts.Items}
	if s.live.Model != nil {
		m := *s.live.Model
		m.At = time.Time{}
		m.Pairs = hashablePairs(m.Pairs)
		snap.Model = &m
	}
	b, _ := json.Marshal(snap)
	sum := sha256.Sum256(b)
	changed := sum != s.clusterSum
	s.clusterSum = sum
	s.mu.Unlock()
	if changed {
		s.o.Hub.Publish(ws.Event{Topic: TopicStatusCluster, Type: "changed", TS: s.o.Now().UTC()})
	}
}

// hashablePairs is the pairs without the ePDG's counters (sessions, calls, last moves): they change every few seconds
// and have their own live topic (status:epdg-buckets), so they must not wake every cluster page.
func hashablePairs(in []cluster.Pair) []cluster.Pair {
	out := make([]cluster.Pair, len(in))
	copy(out, in)
	for i := range out {
		e := out[i].Epdg
		if e == nil {
			continue
		}
		r := &cluster.EpdgState{Mode: e.Mode, ControlActive: e.ControlActive}
		if len(e.Serving) > 0 {
			r.Serving = map[string]cluster.EpdgServing{}
			for n, sv := range e.Serving {
				r.Serving[n] = cluster.EpdgServing{Ready: sv.Ready, Held: sv.Held, Draining: sv.Draining}
			}
		}
		for _, b := range e.Buckets {
			r.Buckets = append(r.Buckets, cluster.EpdgBucket{Index: b.Index, Address: b.Address, Preferred: b.Preferred, Holder: b.Holder, State: b.State})
		}
		out[i].Epdg = r
	}
	return out
}
