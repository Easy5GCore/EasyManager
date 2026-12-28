package centrallog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Secrets is the part of EasyManager's secret store the shipping uses (the
// TLS material of the destinations; never returned, never logged).
type Secrets interface {
	Put(ctx context.Context, name, value, description string) (bool, error)
	GetMany(ctx context.Context, names []string) (map[string]string, error)
	Delete(ctx context.Context, name string) error
}

// ErrNotFound: no such destination or source.
var ErrNotFound = errors.New("not found")

// ErrDuplicateName: another destination has that name.
var ErrDuplicateName = errors.New("another destination has that name")

// ShipConfig is a shipping destination's settings.
type ShipConfig struct {
	Name      string `json:"name" minLength:"1" maxLength:"64"`
	Host      string `json:"host" minLength:"1" maxLength:"253" doc:"The syslog server: a host name or IP address"`
	Port      int    `json:"port" required:"false" minimum:"1" maximum:"65535" default:"514"`
	Transport string `json:"transport" required:"false" enum:"udp,tcp,tls" default:"tcp" doc:"udp: one datagram per message (RFC 5426); tcp: octet-counted stream (RFC 6587); tls: octet-counted stream inside TLS (RFC 5425)"`
	Format    string `json:"format" required:"false" enum:"rfc5424,rfc3164,json" default:"rfc5424" doc:"rfc5424: syslog with each entry's own host name and program, and its product, node and function as structured data; rfc3164: BSD syslog; json: one JSON object per message"`
	Facility  int    `json:"facility" minimum:"-1" maximum:"23" doc:"Syslog facility number written into every message (16 is local0); -1 keeps each entry's own"`
	// Filters: empty sends everything.
	Products    []string `json:"products" required:"false" maxItems:"5" doc:"Products to send (core, ims, dns, epdg, easymanager); empty sends every product"`
	Nodes       []string `json:"nodes" required:"false" maxItems:"2" doc:"Nodes to send (a, b); empty sends both"`
	MaxPriority int      `json:"max_priority" minimum:"0" maximum:"7" doc:"Send entries with priority <= this (0 emerg ... 7 debug); 7 sends everything"`

	TLSServerName string `json:"tls_server_name" required:"false" maxLength:"253" doc:"Name the server's certificate must carry; empty uses the host"`
	TLSVerify     bool   `json:"tls_verify" doc:"Verify the server's certificate and name (turn off only for testing)"`

	MaxBacklog int  `json:"max_backlog" required:"false" minimum:"1000" maximum:"5000000" default:"200000" doc:"Entries kept waiting while the server is unreachable; when more are waiting the oldest are skipped (and counted as dropped)"`
	Enabled    bool `json:"enabled" required:"false"`
}

// ShipInput is a destination as submitted. The PEM fields are write-only:
// they go into the secret store and are never returned.
type ShipInput struct {
	ShipConfig
	// These three may be 0 or false on purpose, so an omitted one is told
	// apart (nil) and gets its default; they override ShipConfig's.
	Facility      *int   `json:"facility,omitempty" required:"false" minimum:"-1" maximum:"23" default:"-1" doc:"Syslog facility number written into every message (16 is local0); -1 (the default) keeps each entry's own"`
	MaxPriority   *int   `json:"max_priority,omitempty" required:"false" minimum:"0" maximum:"7" default:"7" doc:"Send entries with priority <= this (0 emerg ... 7 debug); 7 (the default) sends everything"`
	TLSVerify     *bool  `json:"tls_verify,omitempty" required:"false" default:"true" doc:"Verify the server's certificate and name (default true; turn off only for testing)"`
	CAPEM         string `json:"ca_pem" required:"false" maxLength:"65536" writeOnly:"true" doc:"CA bundle (PEM) the server's certificate must chain to; write-only. Empty keeps the stored one"`
	ClientCertPEM string `json:"client_cert_pem" required:"false" maxLength:"65536" writeOnly:"true" doc:"Client certificate (PEM) for mutual TLS; write-only, give it with client_key_pem"`
	ClientKeyPEM  string `json:"client_key_pem" required:"false" maxLength:"65536" writeOnly:"true" doc:"Client private key (PEM); write-only, never shown again"`
	ClearCA       bool   `json:"clear_ca" required:"false" doc:"Remove the stored CA bundle (the system roots are used)"`
	ClearClient   bool   `json:"clear_client_cert" required:"false" doc:"Remove the stored client certificate and key"`
}

// ShipDestination is a syslog server the merged central log is shipped to.
type ShipDestination struct {
	ID string `json:"id"`
	ShipConfig
	HasCA         bool       `json:"has_ca" doc:"A CA bundle is stored"`
	HasClientCert bool       `json:"has_client_cert" doc:"A client certificate and key are stored"`
	Status        ShipStatus `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// ShipStatus is a destination's delivery state (live over the logs.shipping topic).
type ShipStatus struct {
	State         string     `json:"state" enum:"disabled,pending,ok,error" doc:"disabled; pending: nothing sent yet; ok: the last delivery succeeded; error: the last one failed (see last_error)"`
	Connected     bool       `json:"connected" doc:"A connection to the server is open (tcp, tls) or the last datagram went out (udp)"`
	Sent          int64      `json:"sent" doc:"Messages delivered since EasyManager started"`
	Dropped       int64      `json:"dropped" doc:"Entries skipped because more than max_backlog were waiting"`
	Backlog       int64      `json:"backlog" doc:"Entries waiting to be sent (an upper bound: the destination's filters may skip some)"`
	LastError     string     `json:"last_error,omitempty" required:"false"`
	LastErrorAt   *time.Time `json:"last_error_at,omitempty" required:"false"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty" required:"false"`
	SentThrough   *time.Time `json:"sent_through,omitempty" required:"false" doc:"The time of the newest entry delivered"`
}

// ShipTestResult is the answer to a test send.
type ShipTestResult struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty" required:"false"`
	LatencyMS int64  `json:"latency_ms"`
	Message   string `json:"message" doc:"The test message that was sent"`
}

type storedDest struct {
	ID string `json:"id"`
	ShipConfig
	HasCA         bool      `json:"has_ca"`
	HasClientCert bool      `json:"has_client_cert"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

var (
	shipNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.\-]{0,63}$`)
	shipHostRe = regexp.MustCompile(`^(\[?[0-9A-Fa-f:.]+\]?|[A-Za-z0-9]([A-Za-z0-9\-]{0,62})(\.[A-Za-z0-9]([A-Za-z0-9\-]{0,62}))*\.?)$`)
)

// resolve copies the optional fields into the settings, with their
// defaults when omitted.
func (in *ShipInput) resolve() {
	in.ShipConfig.Facility, in.ShipConfig.MaxPriority, in.ShipConfig.TLSVerify = -1, 7, true
	if in.Facility != nil {
		in.ShipConfig.Facility = *in.Facility
	}
	if in.MaxPriority != nil {
		in.ShipConfig.MaxPriority = *in.MaxPriority
	}
	if in.TLSVerify != nil {
		in.ShipConfig.TLSVerify = *in.TLSVerify
	}
}

// normalize applies the defaults of omitted fields.
func (c *ShipConfig) normalize() {
	if c.Port == 0 {
		c.Port = 514
	}
	if c.Transport == "" {
		c.Transport = TransportTCP
	}
	if c.Format == "" {
		c.Format = MsgRFC5424
	}
	if c.MaxBacklog == 0 {
		c.MaxBacklog = 200000
	}
	if c.Products == nil {
		c.Products = []string{}
	}
	if c.Nodes == nil {
		c.Nodes = []string{}
	}
}

// validate checks and normalizes the settings. self lists EasyManager's own
// addresses: a destination there on the receiver's port would ship the log
// into itself.
func (c *ShipConfig) validate(self []string, receiverPort int) error {
	c.normalize()
	c.Name = strings.TrimSpace(c.Name)
	c.Host = strings.TrimSpace(c.Host)
	c.TLSServerName = strings.TrimSpace(c.TLSServerName)
	switch {
	case !shipNameRe.MatchString(c.Name):
		return invalid("name: letters, digits, spaces, '.', '_' and '-' (up to 64)")
	case !shipHostRe.MatchString(c.Host):
		return invalid("host: a host name or IP address")
	case c.Port < 1 || c.Port > 65535:
		return invalid("port: 1-65535")
	case c.Transport != TransportUDP && c.Transport != TransportTCP && c.Transport != TransportTLS:
		return invalid("transport: udp, tcp or tls")
	case c.Format != MsgRFC5424 && c.Format != MsgRFC3164 && c.Format != MsgJSON:
		return invalid("format: rfc5424, rfc3164 or json")
	case c.Facility < -1 || c.Facility > 23:
		return invalid("facility: 0-23, or -1 to keep each entry's own")
	case c.MaxPriority < 0 || c.MaxPriority > 7:
		return invalid("max_priority: 0-7")
	case c.MaxBacklog < 1000 || c.MaxBacklog > 5_000_000:
		return invalid("max_backlog: 1,000 to 5,000,000 entries")
	case c.TLSServerName != "" && !shipHostRe.MatchString(c.TLSServerName):
		return invalid("tls_server_name: a host name or IP address")
	}
	for _, p := range c.Products {
		if !slices.Contains(Products, p) {
			return invalid("products: %q is not core, ims, dns, epdg or easymanager", p)
		}
	}
	for _, n := range c.Nodes {
		if n != "a" && n != "b" {
			return invalid("nodes: %q is not a or b", n)
		}
	}
	slices.Sort(c.Products)
	c.Products = slices.Compact(c.Products)
	slices.Sort(c.Nodes)
	c.Nodes = slices.Compact(c.Nodes)
	if c.Port == receiverPort {
		h := strings.Trim(c.Host, "[]")
		if a, err := netip.ParseAddr(h); err == nil && (a.IsLoopback() || slices.Contains(self, a.Unmap().String())) || strings.EqualFold(h, "localhost") {
			return invalid("host: that is EasyManager's own syslog receiver; shipping there would send the log into itself")
		}
	}
	return nil
}

func (c ShipConfig) filter() Filter {
	return Filter{Products: c.Products, Nodes: c.Nodes, MaxPriority: c.MaxPriority}
}

func secretName(id, part string) string { return "logs.shipping." + id + "." + part }

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// shipWorker delivers the merged log to one destination.
type shipWorker struct {
	s    *Service
	id   string
	wake chan struct{}
	stop context.CancelFunc
	done chan struct{}

	mu     sync.Mutex
	status ShipStatus
}

func shipKey(id string) string { return "ship:" + id }

func (w *shipWorker) snapshot() ShipStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

func (w *shipWorker) update(f func(*ShipStatus)) {
	w.mu.Lock()
	f(&w.status)
	w.mu.Unlock()
}

// Shipping batches.
const (
	shipBatch   = 500
	shipScan    = 50_000
	shipIdle    = 2 * time.Second
	shipBackMin = 3 * time.Second
	shipBackMax = time.Minute
)

func (w *shipWorker) run(ctx context.Context, d storedDest) {
	defer close(w.done)
	s := w.s
	m, err := d.filter().Compile()
	if err != nil {
		w.update(func(st *ShipStatus) { st.State, st.LastError = StateError, err.Error() })
		return
	}
	cfg, err := s.senderConfig(ctx, d)
	if err != nil {
		now := s.now()
		w.update(func(st *ShipStatus) { st.State, st.LastError, st.LastErrorAt = "error", err.Error(), &now })
		return
	}
	snd := &sender{cfg: cfg}
	defer snd.Close()
	opts := msgOptions{Format: d.Format, Facility: d.Facility, MaxMessage: maxMessageFor(d.Transport)}
	// a new destination starts with what arrives from now on (the log's history is not replayed)
	var cursor int64
	if v, _ := s.store.State(ctx, shipKey(d.ID)); v != "" {
		cursor, _ = strconv.ParseInt(v, 10, 64)
	} else {
		cursor, _ = s.store.MaxID(ctx)
		_ = s.store.SetState(ctx, shipKey(d.ID), strconv.FormatInt(cursor, 10))
	}
	backoff := shipBackMin
	idle := time.NewTimer(0)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		case <-idle.C:
		}
		wait := shipIdle
		failed := false
		for ctx.Err() == nil {
			top, _ := s.store.MaxID(ctx)
			if backlog := top - cursor; backlog > int64(d.MaxBacklog) {
				skip := backlog - int64(d.MaxBacklog)
				cursor = top - int64(d.MaxBacklog)
				w.update(func(st *ShipStatus) { st.Dropped += skip })
				_ = s.store.SetState(ctx, shipKey(d.ID), strconv.FormatInt(cursor, 10))
			}
			var batch []*Entry
			last, err := s.store.Scan(ctx, m, cursor, shipBatch, shipScan, func(e *Entry) error {
				batch = append(batch, e)
				return nil
			})
			if err != nil {
				break
			}
			w.update(func(st *ShipStatus) { st.Backlog = max(top-last, 0) })
			if len(batch) == 0 {
				if last != cursor {
					cursor = last
					_ = s.store.SetState(ctx, shipKey(d.ID), strconv.FormatInt(cursor, 10))
				}
				break
			}
			msgs := make([][]byte, len(batch))
			for i, e := range batch {
				msgs[i] = opts.Encode(e)
			}
			sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err = snd.Send(sctx, msgs)
			cancel()
			now := s.now()
			if err != nil {
				msg := err.Error()
				w.update(func(st *ShipStatus) {
					if st.LastError != msg {
						st.LastErrorAt = &now
					}
					st.State, st.LastError, st.Connected = StateError, msg, false
				})
				wait, failed = backoff, true
				backoff = min(backoff*2, shipBackMax)
				break
			}
			backoff = shipBackMin
			cursor = last
			_ = s.store.SetState(ctx, shipKey(d.ID), strconv.FormatInt(cursor, 10))
			through := batch[len(batch)-1].Time
			w.update(func(st *ShipStatus) {
				st.State, st.LastError, st.LastErrorAt, st.Connected = "ok", "", nil, snd.Connected() || d.Transport == TransportUDP
				st.Sent += int64(len(batch))
				st.LastSuccessAt, st.SentThrough = &now, &through
				st.Backlog = max(top-cursor, 0)
			})
			if len(batch) < shipBatch {
				break
			}
		}
		if failed {
			// the destination failed: new entries do not hurry the retry
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			select {
			case <-w.wake:
			default:
			}
			wait = 0
		}
		idle.Reset(wait)
	}
}

// senderConfig reads a destination's TLS material and builds its sender.
func (s *Service) senderConfig(ctx context.Context, d storedDest) (senderConfig, error) {
	cfg := senderConfig{Transport: d.Transport, Host: d.Host, Port: d.Port}
	if d.Transport != TransportTLS {
		return cfg, nil
	}
	m := tlsMaterial{ServerName: d.TLSServerName, Verify: d.TLSVerify}
	if d.HasCA || d.HasClientCert {
		if s.o.Secrets == nil {
			return cfg, errors.New("the secret store is not available")
		}
		got, err := s.o.Secrets.GetMany(ctx, []string{secretName(d.ID, "ca"), secretName(d.ID, "cert"), secretName(d.ID, "key")})
		if err != nil {
			return cfg, fmt.Errorf("reading the TLS material: %w", err)
		}
		m.CAPEM, m.CertPEM, m.KeyPEM = got[secretName(d.ID, "ca")], got[secretName(d.ID, "cert")], got[secretName(d.ID, "key")]
	}
	t, err := tlsConfig(m, d.Host)
	if err != nil {
		return cfg, err
	}
	cfg.TLS = t
	return cfg, nil
}
