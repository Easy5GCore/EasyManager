package centrallog

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type memSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *memSecrets) Put(_ context.Context, name, value, _ string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]string{}
	}
	_, had := s.m[name]
	s.m[name] = value
	return !had, nil
}

func (s *memSecrets) GetMany(_ context.Context, names []string) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for _, n := range names {
		if v, ok := s.m[n]; ok {
			out[n] = v
		}
	}
	return out, nil
}

func (s *memSecrets) Delete(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, name)
	return nil
}

func (s *memSecrets) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m)
}

func ptr[T any](v T) *T { return &v }

func TestShipValidate(t *testing.T) {
	self := []string{"192.0.2.5"}
	ok := ShipConfig{Name: "siem", Host: "siem.example.net"}
	if err := ok.validate(self, 5514); err != nil || ok.Port != 514 || ok.Transport != TransportTCP || ok.Format != MsgRFC5424 || ok.MaxBacklog != 200000 {
		t.Fatalf("defaults: %+v %v", ok, err)
	}
	bad := map[string]ShipConfig{
		"self address":  {Name: "x", Host: "192.0.2.5", Port: 5514},
		"loopback":      {Name: "x", Host: "127.0.0.1", Port: 5514},
		"localhost":     {Name: "x", Host: "localhost", Port: 5514},
		"v6 loopback":   {Name: "x", Host: "[::1]", Port: 5514},
		"bad name":      {Name: "-x", Host: "h"},
		"bad host":      {Name: "x", Host: "h h"},
		"bad transport": {Name: "x", Host: "h", Transport: "http"},
		"bad format":    {Name: "x", Host: "h", Format: "cef"},
		"bad product":   {Name: "x", Host: "h", Products: []string{"pbx"}},
		"bad node":      {Name: "x", Host: "h", Nodes: []string{"c"}},
		"facility":      {Name: "x", Host: "h", Facility: 24},
		"backlog":       {Name: "x", Host: "h", MaxBacklog: 10},
	}
	for name, c := range bad {
		var inv *InvalidError
		if err := c.validate(self, 5514); !errors.As(err, &inv) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the receiver's port elsewhere, or another port here, is fine
	for _, c := range []ShipConfig{{Name: "x", Host: "192.0.2.6", Port: 5514}, {Name: "x", Host: "127.0.0.1", Port: 514}} {
		if err := c.validate(self, 5514); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestShipEncode(t *testing.T) {
	e := &Entry{ID: "7", Time: t0, Received: t0.Add(time.Second), Product: ProductIMS, Node: "a", Host: "EASYIMS-00101-A", Unit: "kamailio-pcscf",
		Function: "pcscf", Priority: 3, Message: "line one\nline two", Fields: map[string]string{"ident": "kamailio", "pid": "77", "facility": "local0"}}
	got := string(msgOptions{Format: MsgRFC5424, Facility: -1}.Encode(e))
	want := `<131>1 2026-12-28T10:00:00.000000Z EASYIMS-00101-A kamailio 77 pcscf [easymanager@32473 product="ims" node="a" function="pcscf" unit="kamailio-pcscf"] line one` + "\n" + `line two`
	if got != want {
		t.Fatalf("5424:\n%s\nwant\n%s", got, want)
	}
	got = string(msgOptions{Format: MsgRFC3164, Facility: 1}.Encode(e))
	if got != `<11>Dec 28 10:00:00 EASYIMS-00101-A kamailio[77]: line one\nline two` {
		t.Fatalf("3164: %s", got)
	}
	var rec map[string]any
	if err := json.Unmarshal(msgOptions{Format: MsgJSON, Facility: -1}.Encode(e), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["product"] != "ims" || rec["severity"] != "err" || rec["facility"] != "local0" || rec["message"] != "line one\nline two" || rec["host"] != "EASYIMS-00101-A" {
		t.Fatalf("json: %v", rec)
	}
	// UDP cuts long messages
	e.Message = strings.Repeat("x", 100000)
	if n := len(msgOptions{Format: MsgRFC5424, Facility: -1, MaxMessage: maxMessageFor(TransportUDP)}.Encode(e)); n > 65000 {
		t.Fatalf("udp message %d bytes", n)
	}
}

// syslogServer reads octet-counted frames (tcp/tls) or datagrams (udp).
type syslogServer struct {
	mu   sync.Mutex
	msgs []string
	port int
}

func (s *syslogServer) add(m string) {
	s.mu.Lock()
	s.msgs = append(s.msgs, m)
	s.mu.Unlock()
}

func (s *syslogServer) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.msgs...)
}

func newStreamServer(t *testing.T, cfg *tls.Config) *syslogServer {
	t.Helper()
	var ln net.Listener
	var err error
	if cfg != nil {
		ln, err = tls.Listen("tcp", "127.0.0.1:0", cfg)
	} else {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s := &syslogServer{port: ln.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				for {
					m, _, err := readFrame(br, 1<<20)
					if err != nil {
						return
					}
					s.add(string(m))
				}
			}()
		}
	}()
	return s
}

func newUDPServer(t *testing.T) *syslogServer {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	s := &syslogServer{port: pc.LocalAddr().(*net.UDPAddr).Port}
	go func() {
		buf := make([]byte, 65536)
		for {
			n, _, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			s.add(string(buf[:n]))
		}
	}()
	return s
}

func shipRig(t *testing.T) (*rig, *memSecrets) {
	sec := &memSecrets{}
	r := newRig(t, &fakeFleet{answer: func(string, string, url.Values) (int, any) { return 500, nil }}, func(o *Options) {
		o.Secrets = sec
		o.SelfAddresses = func() []string { return []string{"192.0.2.5"} }
	})
	r.start()
	return r, sec
}

func appendEntries(t *testing.T, r *rig, es ...*Entry) {
	t.Helper()
	if err := r.s.w.AppendWait(context.Background(), es, nil); err != nil {
		t.Fatal(err)
	}
}

func TestShipTCP(t *testing.T) {
	r, _ := shipRig(t)
	ctx := context.Background()
	appendEntries(t, r, ent(1, ProductIMS, "a", "u", "f", 6, "before the destination: not sent"))
	srv := newStreamServer(t, nil)
	d, err := r.s.CreateShipping(ctx, ShipInput{ShipConfig: ShipConfig{Name: "siem", Host: "127.0.0.1", Port: srv.port, Products: []string{"ims"}, Enabled: true}, MaxPriority: ptr(4)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.CreateShipping(ctx, ShipInput{ShipConfig: ShipConfig{Name: "SIEM", Host: "127.0.0.1"}}); !errors.Is(err, ErrDuplicateName) {
		t.Fatalf("duplicate: %v", err)
	}
	// wait for the worker to take its starting position
	waitFor(t, "the worker", func() bool { v, _ := r.s.store.State(ctx, shipKey(d.ID)); return v != "" })
	appendEntries(t, r,
		ent(2, ProductIMS, "a", "kamailio-pcscf", "pcscf", 3, "ims error: sent"),
		ent(3, ProductIMS, "b", "kamailio-scscf", "scscf", 6, "ims info: filtered out by priority"),
		ent(4, ProductCore, "a", "open5gs-amfd", "amf", 3, "core error: filtered out by product"),
	)
	waitFor(t, "the message", func() bool { return len(srv.got()) == 1 })
	if m := srv.got()[0]; !strings.HasPrefix(m, "<27>1 ") || !strings.HasSuffix(m, "ims error: sent") {
		t.Fatalf("message: %s", m)
	}
	waitFor(t, "the status", func() bool {
		v, _ := r.s.GetShipping(ctx, d.ID)
		return v.Status.State == "ok" && v.Status.Sent == 1 && v.Status.Connected
	})
	// a test message goes out at once
	res, err := r.s.TestShipping(ctx, d.ID)
	if err != nil || !res.OK {
		t.Fatalf("test: %+v %v", res, err)
	}
	waitFor(t, "the test message", func() bool { return len(srv.got()) == 2 })
	if !strings.Contains(srv.got()[1], "test message") {
		t.Fatalf("test message: %s", srv.got()[1])
	}
	// disabled: nothing more is sent; enabled again: it continues where it stopped
	in := ShipInput{ShipConfig: d.ShipConfig}
	in.Enabled = false
	if _, err := r.s.UpdateShipping(ctx, d.ID, in); err != nil {
		t.Fatal(err)
	}
	appendEntries(t, r, ent(5, ProductIMS, "a", "u", "f", 1, "while disabled"))
	time.Sleep(300 * time.Millisecond)
	if len(srv.got()) != 2 {
		t.Fatal("sent while disabled")
	}
	in.Enabled = true
	if _, err := r.s.UpdateShipping(ctx, d.ID, in); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the entry written while disabled", func() bool { return len(srv.got()) == 3 })
	if m := srv.got()[2]; !strings.HasSuffix(m, "while disabled") {
		t.Fatalf("after enabling again: %s", m)
	}
	if err := r.s.DeleteShipping(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := r.s.ListShipping(ctx); len(l) != 0 {
		t.Fatalf("after delete: %+v", l)
	}
	if err := r.s.DeleteShipping(ctx, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestShipUDPAndBacklog(t *testing.T) {
	r, _ := shipRig(t)
	ctx := context.Background()
	srv := newUDPServer(t)
	d, err := r.s.CreateShipping(ctx, ShipInput{ShipConfig: ShipConfig{Name: "udp", Host: "127.0.0.1", Port: srv.port, Transport: TransportUDP, Format: MsgRFC3164, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the worker", func() bool { v, _ := r.s.store.State(ctx, shipKey(d.ID)); return v != "" })
	appendEntries(t, r, ent(1, ProductDNS, "a", "easydns", "dns", 6, "one"), ent(2, ProductDNS, "b", "easydns", "dns", 6, "two"))
	waitFor(t, "two datagrams", func() bool { return len(srv.got()) == 2 })
	if g := srv.got(); !strings.HasSuffix(g[0], "easydns[1]: one") || !strings.HasSuffix(g[1], "easydns[2]: two") {
		t.Fatalf("datagrams: %q", g)
	}

	// an unreachable server: the backlog is bounded, the oldest are dropped
	port := freePort(t)
	d2, err := r.s.CreateShipping(ctx, ShipInput{ShipConfig: ShipConfig{Name: "down", Host: "127.0.0.1", Port: port, MaxBacklog: 1000, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the worker", func() bool { v, _ := r.s.store.State(ctx, shipKey(d2.ID)); return v != "" })
	var many []*Entry
	for i := range 1500 {
		many = append(many, ent(i, ProductCore, "a", "u", "f", 6, "x"))
	}
	appendEntries(t, r, many...)
	waitFor(t, "the drop", func() bool {
		v, _ := r.s.GetShipping(ctx, d2.ID)
		return v.Status.State == StateError && v.Status.Dropped == 500 && v.Status.LastError != ""
	})
	res, _ := r.s.TestShipping(ctx, d2.ID)
	if res.OK || res.Error == "" {
		t.Fatalf("test to a closed port: %+v", res)
	}
}

func selfSigned(t *testing.T, cn string) (certPEM, keyPEM string, cert tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{cn}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}))
	cert, err = tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		t.Fatal(err)
	}
	return certPEM, keyPEM, cert
}

func TestShipTLS(t *testing.T) {
	r, sec := shipRig(t)
	ctx := context.Background()
	srvPEM, _, srvCert := selfSigned(t, "siem.example.net")
	cliPEM, cliKey, _ := selfSigned(t, "easymanager")
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(cliPEM))
	srv := newStreamServer(t, &tls.Config{Certificates: []tls.Certificate{srvCert}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS12})

	cfg := ShipConfig{Name: "tls", Host: "127.0.0.1", Port: srv.port, Transport: TransportTLS, TLSServerName: "siem.example.net", TLSVerify: true, Format: MsgJSON, Enabled: true}
	// without the CA the server's certificate is not accepted
	d, err := r.s.CreateShipping(ctx, ShipInput{ShipConfig: cfg})
	if err != nil {
		t.Fatal(err)
	}
	res, _ := r.s.TestShipping(ctx, d.ID)
	if res.OK || !strings.Contains(res.Error, "certificate") {
		t.Fatalf("without the CA: %+v", res)
	}
	// with it and the client certificate (mutual TLS)
	if _, err := r.s.UpdateShipping(ctx, d.ID, ShipInput{ShipConfig: cfg, CAPEM: srvPEM, ClientCertPEM: cliPEM, ClientKeyPEM: cliKey}); err != nil {
		t.Fatal(err)
	}
	v, _ := r.s.GetShipping(ctx, d.ID)
	if !v.HasCA || !v.HasClientCert || sec.len() != 3 {
		t.Fatalf("stored: %+v (%d secrets)", v, sec.len())
	}
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "PRIVATE KEY") || strings.Contains(string(b), "BEGIN CERTIFICATE") {
		t.Fatal("TLS material in the answer")
	}
	res, _ = r.s.TestShipping(ctx, d.ID)
	if !res.OK {
		t.Fatalf("mutual TLS: %+v", res)
	}
	waitFor(t, "the TLS test message", func() bool { return len(srv.got()) == 1 })
	var rec map[string]any
	if err := json.Unmarshal([]byte(srv.got()[0]), &rec); err != nil || rec["product"] != "easymanager" {
		t.Fatalf("json over tls: %s %v", srv.got()[0], err)
	}
	// keeping the stored material: empty PEM fields change nothing
	if _, err := r.s.UpdateShipping(ctx, d.ID, ShipInput{ShipConfig: cfg}); err != nil {
		t.Fatal(err)
	}
	if res, _ := r.s.TestShipping(ctx, d.ID); !res.OK {
		t.Fatalf("after an update without PEM: %+v", res)
	}
	// a key without its certificate, or garbage, is refused
	var inv *InvalidError
	if _, err := r.s.UpdateShipping(ctx, d.ID, ShipInput{ShipConfig: cfg, ClientKeyPEM: cliKey}); !errors.As(err, &inv) {
		t.Fatalf("key alone: %v", err)
	}
	if _, err := r.s.UpdateShipping(ctx, d.ID, ShipInput{ShipConfig: cfg, CAPEM: "nope"}); !errors.As(err, &inv) {
		t.Fatalf("bad CA: %v", err)
	}
	if err := r.s.DeleteShipping(ctx, d.ID); err != nil || sec.len() != 0 {
		t.Fatalf("delete: %v, %d secrets left", err, sec.len())
	}
}

func TestShipSkipsUnknownIDs(t *testing.T) {
	r, _ := shipRig(t)
	if _, err := r.s.TestShipping(context.Background(), "abc"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := r.s.UpdateShipping(context.Background(), "abc", ShipInput{ShipConfig: ShipConfig{Name: "x", Host: "h"}}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestShipNarrowFilterCountsNoDrops(t *testing.T) {
	r, _ := shipRig(t)
	ctx := context.Background()
	srv := newStreamServer(t, nil)
	d, err := r.s.CreateShipping(ctx, ShipInput{ShipConfig: ShipConfig{Name: "epdg only", Host: "127.0.0.1", Port: srv.port, Products: []string{"epdg"}, MaxBacklog: 1000, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the worker", func() bool { v, _ := r.s.store.State(ctx, shipKey(d.ID)); return v != "" })
	for b := range 3 {
		var many []*Entry
		for i := range 1000 {
			many = append(many, ent(b*1000+i, ProductCore, "a", "u", "f", 6, "not for this destination"))
		}
		appendEntries(t, r, many...)
		time.Sleep(50 * time.Millisecond)
	}
	appendEntries(t, r, ent(9999, ProductEPDG, "a", "charon", "charon", 6, "for this destination"))
	waitFor(t, "the ePDG entry", func() bool { return len(srv.got()) == 1 })
	v, _ := r.s.GetShipping(ctx, d.ID)
	if v.Status.Dropped != 0 || v.Status.Backlog != 0 {
		t.Fatalf("entries the filter leaves out counted: %+v", v.Status)
	}
}
