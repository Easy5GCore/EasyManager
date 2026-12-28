package centrallog

// Syslog sending for the shipping destinations, from EasyIMS's
// internal/logs (syslog.go, syslog_send.go): the same transports, framing
// and message styles, with the entry's own host, unit and function kept, so
// the receiver sees the real node of every line.

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Syslog message styles a destination can receive.
const (
	MsgRFC5424 = "rfc5424"
	MsgRFC3164 = "rfc3164"
	MsgJSON    = "json"
)

// Transports of a syslog destination.
const (
	TransportUDP = "udp"
	TransportTCP = "tcp"
	TransportTLS = "tls"
)

// SDID is the structured-data ID of the RFC 5424 element EasyManager adds
// (product, node, function). 32473 is the enterprise number RFC 5612
// reserves for documentation; receivers that don't know it ignore it.
const SDID = "easymanager@32473"

// Message size limits: a UDP datagram should fit one Ethernet frame without
// fragmentation; stream transports take more.
const (
	maxMessageUDP    = 1200
	maxMessageStream = 8192
)

// msgOptions says how one destination's messages are written.
type msgOptions struct {
	Format string
	// Facility is 0-23, or -1 to keep each entry's own.
	Facility int
	// MaxMessage is the most bytes of message text (0: stream size).
	MaxMessage int
}

func maxMessageFor(transport string) int {
	if transport == TransportUDP {
		return maxMessageUDP
	}
	return maxMessageStream
}

func facilityNumber(name string) int {
	if i := slices.Index(facilityNames[:], name); i >= 0 {
		return i
	}
	return -1
}

func (o msgOptions) facility(e *Entry) int {
	if o.Facility >= 0 && o.Facility <= 23 {
		return o.Facility
	}
	if f := facilityNumber(e.Fields["facility"]); f >= 0 {
		return f
	}
	return 3 // daemon
}

func app(e *Entry) string {
	switch {
	case e.Fields["ident"] != "":
		return e.Fields["ident"]
	case e.Unit != "":
		return e.Unit
	}
	return e.Product
}

// sanitizeToken makes s a printable-ASCII token without spaces, or "-".
func sanitizeToken(s string, max int) string {
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < max; i++ {
		c := s[i]
		if c > 32 && c < 127 {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "-"
	}
	return b.String()
}

func sdEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, `]`, `\]`, "\n", " ", "\r", " ").Replace(s)
}

// Encode renders one entry as one syslog message (without framing).
func (o msgOptions) Encode(e *Entry) []byte {
	prio := e.Priority
	if prio < 0 || prio > 7 {
		prio = 6
	}
	pri := o.facility(e)*8 + prio
	max := o.MaxMessage
	if max <= 0 {
		max = maxMessageStream
	}
	text := strings.ToValidUTF8(e.Message, "\uFFFD")
	cut := len(text) > max
	text = trunc(text, max)
	host := e.Host
	if host == "" {
		host = e.Product
	}
	a := app(e)
	pid := e.Fields["pid"]
	switch o.Format {
	case MsgRFC3164:
		text = strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(text)
		tag := sanitizeToken(strings.NewReplacer(":", "_", "[", "_", "]", "_").Replace(a), 32)
		if pid != "" {
			tag += "[" + sanitizeToken(pid, 10) + "]"
		}
		// RFC 3164 has no zone: the time is UTC.
		return []byte(fmt.Sprintf("<%d>%s %s %s: %s", pri, e.Time.UTC().Format(time.Stamp), sanitizeToken(host, 255), tag, text))
	case MsgJSON:
		fields := map[string]string{}
		for k, v := range e.Fields {
			fields[k] = v
		}
		if cut {
			fields["truncated"] = "1"
		}
		rec := map[string]any{
			"timestamp":     e.Time.UTC().Format(time.RFC3339Nano),
			"received":      e.Received.UTC().Format(time.RFC3339Nano),
			"host":          host,
			"product":       e.Product,
			"node":          e.Node,
			"app":           a,
			"function":      e.Function,
			"unit":          e.Unit,
			"severity":      SeverityName(prio),
			"severity_code": prio,
			"facility":      FacilityName(o.facility(e)),
			"message":       text,
			"fields":        fields,
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(rec)
		return bytes.TrimRight(buf.Bytes(), "\n")
	}
	// RFC 5424: <PRI>1 TIMESTAMP HOST APP PROCID MSGID SD MSG
	var sd strings.Builder
	sd.WriteString("[" + SDID + ` product="` + sdEscape(e.Product) + `"`)
	if e.Node != "" {
		sd.WriteString(` node="` + sdEscape(e.Node) + `"`)
	}
	if e.Function != "" {
		sd.WriteString(` function="` + sdEscape(e.Function) + `"`)
	}
	if e.Unit != "" {
		sd.WriteString(` unit="` + sdEscape(e.Unit) + `"`)
	}
	sd.WriteString("]")
	return []byte(fmt.Sprintf("<%d>1 %s %s %s %s %s %s %s", pri,
		e.Time.UTC().Format("2006-01-02T15:04:05.000000Z"), sanitizeToken(host, 255), sanitizeToken(a, 48),
		sanitizeToken(pid, 128), sanitizeToken(e.Function, 32), sd.String(), text))
}

// frame appends a message to buf for a stream transport with octet
// counting (RFC 6587 section 3.4.1, RFC 5425): "LEN SP MSG".
func frame(buf *bytes.Buffer, msg []byte) {
	fmt.Fprintf(buf, "%d ", len(msg))
	buf.Write(msg)
}

// Timeouts: nothing waits on a destination for long, and each destination
// is served by its own goroutine, so a dead one holds nothing else up.
const (
	dialTimeout  = 10 * time.Second
	writeTimeout = 20 * time.Second
	streamChunk  = 256 << 10
)

// senderConfig is what a sender needs to reach a destination.
type senderConfig struct {
	Transport string
	Host      string
	Port      int
	TLS       *tls.Config
}

func hostAddr(host string, port int) string {
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
}

// sender delivers syslog messages to one destination, reconnecting as
// needed. It is used by one goroutine at a time.
type sender struct {
	cfg  senderConfig
	conn net.Conn
}

func (s *sender) Close() {
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

func (s *sender) Connected() bool { return s.conn != nil }

func (s *sender) dial(ctx context.Context) (net.Conn, error) {
	addr := hostAddr(s.cfg.Host, s.cfg.Port)
	d := net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	switch s.cfg.Transport {
	case TransportUDP:
		return d.DialContext(ctx, "udp", addr)
	case TransportTCP:
		return d.DialContext(ctx, "tcp", addr)
	case TransportTLS:
		td := tls.Dialer{NetDialer: &d, Config: s.cfg.TLS}
		return td.DialContext(ctx, "tcp", addr)
	}
	return nil, fmt.Errorf("unknown transport %q", s.cfg.Transport)
}

// stale reports whether a stream connection was closed by the peer since
// the last write. A server never sends on a syslog stream, so any read
// result other than a timeout means the connection is no good.
func stale(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(time.Millisecond))
	var one [1]byte
	_, err := c.Read(one[:])
	_ = c.SetReadDeadline(time.Time{})
	var ne net.Error
	return !(errors.As(err, &ne) && ne.Timeout())
}

// Send writes the messages: one datagram each over UDP, octet-counted frames
// on a stream. On an error the connection is dropped and the next call
// starts a new one.
func (s *sender) Send(ctx context.Context, msgs [][]byte) error {
	if len(msgs) == 0 {
		return nil
	}
	if s.conn != nil && s.cfg.Transport != TransportUDP && stale(s.conn) {
		s.Close()
	}
	if s.conn == nil {
		c, err := s.dial(ctx)
		if err != nil {
			return explainNet(err)
		}
		s.conn = c
	}
	deadline := time.Now().Add(writeTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = s.conn.SetWriteDeadline(deadline)
	if err := s.write(msgs); err != nil {
		s.Close()
		return explainNet(err)
	}
	return nil
}

func (s *sender) write(msgs [][]byte) error {
	if s.cfg.Transport == TransportUDP {
		for _, m := range msgs {
			if _, err := s.conn.Write(m); err != nil {
				return err
			}
		}
		return nil
	}
	var buf bytes.Buffer
	flush := func() error {
		if buf.Len() == 0 {
			return nil
		}
		_, err := s.conn.Write(buf.Bytes())
		buf.Reset()
		return err
	}
	for _, m := range msgs {
		frame(&buf, m)
		if buf.Len() >= streamChunk {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// tlsMaterial is a destination's TLS settings with the PEM data loaded from
// the secret store.
type tlsMaterial struct {
	ServerName string
	Verify     bool
	CAPEM      string
	CertPEM    string
	KeyPEM     string
}

// tlsConfig builds the client configuration: TLS 1.2 or newer, the server's
// certificate verified against the CA bundle (or the system roots) and the
// server name, and an optional client certificate.
func tlsConfig(m tlsMaterial, host string) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: m.ServerName}
	if cfg.ServerName == "" {
		cfg.ServerName = strings.Trim(host, "[]")
	}
	if !m.Verify {
		cfg.InsecureSkipVerify = true //nolint:gosec // the administrator turned verification off; the UI warns
	}
	if m.CAPEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(m.CAPEM)) {
			return nil, errors.New("the CA bundle holds no certificate")
		}
		cfg.RootCAs = pool
	}
	if m.CertPEM != "" || m.KeyPEM != "" {
		pair, err := tls.X509KeyPair([]byte(m.CertPEM), []byte(m.KeyPEM))
		if err != nil {
			return nil, fmt.Errorf("client certificate and key: %w", err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return cfg, nil
}

// explainNet turns a delivery error into a sentence an administrator can act on.
func explainNet(err error) error {
	if err == nil {
		return nil
	}
	var cv *tls.CertificateVerificationError
	switch {
	case errors.As(err, &cv):
		return fmt.Errorf("the server's certificate was not accepted (check the CA bundle and the server name): %w", err)
	case errors.Is(err, os.ErrDeadlineExceeded):
		return fmt.Errorf("timed out: %w", err)
	}
	return err
}
