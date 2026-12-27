package alerts

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var msg = Message{Title: "S-CSCF is down", Detail: "no answer", Severity: SevCritical, State: StateFiring, Rule: "function_down", Key: "scscf", At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}

func TestWebhookSlackNtfyTelegram(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	hdr := map[string]http.Header{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got[r.URL.Path] = string(b)
		hdr[r.URL.Path] = r.Header.Clone()
		mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/fail") {
			http.Error(w, "nope "+r.URL.Path, http.StatusForbidden)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	o := SendOptions{TelegramAPI: srv.URL + "/tg"}

	if err := Send(ctx, Channel{Type: KindWebhook}, srv.URL+"/hook/TOKEN123", msg, o); err != nil {
		t.Fatal(err)
	}
	var wh map[string]any
	if err := json.Unmarshal([]byte(got["/hook/TOKEN123"]), &wh); err != nil || wh["title"] != "S-CSCF is down" || wh["severity"] != "critical" || wh["state"] != "firing" || wh["rule"] != "function_down" {
		t.Fatalf("webhook body %q (%v)", got["/hook/TOKEN123"], err)
	}

	if err := Send(ctx, Channel{Type: KindSlack}, srv.URL+"/slack", msg, o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got["/slack"], `"text"`) || !strings.Contains(got["/slack"], "S-CSCF is down") {
		t.Fatalf("slack body %q", got["/slack"])
	}

	if err := Send(ctx, Channel{Type: KindNtfy, Server: srv.URL, Topic: "easy-ims"}, "tk_secret", msg, o); err != nil {
		t.Fatal(err)
	}
	if got["/easy-ims"] != "no answer" || hdr["/easy-ims"].Get("Authorization") != "Bearer tk_secret" || hdr["/easy-ims"].Get("Priority") != "5" || !strings.Contains(hdr["/easy-ims"].Get("Title"), "CRITICAL") {
		t.Fatalf("ntfy %q %v", got["/easy-ims"], hdr["/easy-ims"])
	}

	token := "123456:" + strings.Repeat("A", 30)
	if err := Send(ctx, Channel{Type: KindTelegram, ChatID: "-1001"}, token, msg, o); err != nil {
		t.Fatal(err)
	}
	var tg map[string]any
	if err := json.Unmarshal([]byte(got["/tg/bot"+token+"/sendMessage"]), &tg); err != nil || tg["chat_id"] != "-1001" || !strings.Contains(tg["text"].(string), "S-CSCF is down") {
		t.Fatalf("telegram body %v (%v)", got, err)
	}

	// A refusal names the status and never leaks the secret URL.
	err := Send(ctx, Channel{Type: KindWebhook}, srv.URL+"/fail/SECRETTOKEN", msg, o)
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("want a 403 error, got %v", err)
	}
	// A connection error doesn't either.
	dead := httptest.NewServer(nil)
	deadURL := dead.URL + "/SECRETTOKEN"
	dead.Close()
	err = Send(ctx, Channel{Type: KindWebhook}, deadURL, msg, o)
	if err == nil || strings.Contains(err.Error(), "SECRETTOKEN") {
		t.Fatalf("error leaks the secret: %v", err)
	}
	tgErr := Send(ctx, Channel{Type: KindTelegram, ChatID: "1"}, token, msg, SendOptions{TelegramAPI: deadURL})
	if tgErr == nil || strings.Contains(tgErr.Error(), token) {
		t.Fatalf("telegram error leaks the token: %v", tgErr)
	}
}

// fakeSMTP is a small SMTP server for the email tests.
type fakeSMTP struct {
	ln       net.Listener
	tlsCfg   *tls.Config
	implicit bool // TLS from the first byte
	offerTLS bool // advertise STARTTLS
	needAuth bool
	mu       sync.Mutex
	data     string
	from     string
	rcpt     []string
	auth     string
}

func newFakeSMTP(t *testing.T, cert tls.Certificate, implicit, offerTLS, needAuth bool) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, tlsCfg: &tls.Config{Certificates: []tls.Certificate{cert}}, implicit: implicit, offerTLS: offerTLS, needAuth: needAuth}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if f.implicit {
		c = tls.Server(c, f.tlsCfg)
	}
	r := bufio.NewReader(c)
	w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
	w("220 fake ESMTP")
	secure := f.implicit
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		up := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(up, "EHLO"):
			ext := []string{"250-fake"}
			if f.offerTLS && !secure {
				ext = append(ext, "250-STARTTLS")
			}
			if f.needAuth {
				ext = append(ext, "250-AUTH PLAIN")
			}
			ext = append(ext, "250 8BITMIME")
			w(strings.Join(ext, "\r\n"))
		case up == "STARTTLS":
			w("220 go ahead")
			c = tls.Server(c, f.tlsCfg)
			r = bufio.NewReader(c)
			w = func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
			secure = true
		case strings.HasPrefix(up, "AUTH PLAIN "):
			b, _ := base64.StdEncoding.DecodeString(line[len("AUTH PLAIN "):])
			f.mu.Lock()
			f.auth = strings.ReplaceAll(string(b), "\x00", "|")
			f.mu.Unlock()
			if f.auth != "|user|pw" {
				w("535 bad credentials")
			} else {
				w("235 ok")
			}
		case strings.HasPrefix(up, "MAIL FROM:"):
			f.mu.Lock()
			f.from = line[len("MAIL FROM:"):]
			f.mu.Unlock()
			w("250 ok")
		case strings.HasPrefix(up, "RCPT TO:"):
			f.mu.Lock()
			f.rcpt = append(f.rcpt, line[len("RCPT TO:"):])
			f.mu.Unlock()
			w("250 ok")
		case up == "DATA":
			w("354 go")
			var sb strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil || l == ".\r\n" {
					break
				}
				sb.WriteString(l)
			}
			f.mu.Lock()
			f.data = sb.String()
			f.mu.Unlock()
			w("250 queued")
		case up == "QUIT":
			w("221 bye")
			return
		default:
			w("250 ok")
		}
	}
}

func (f *fakeSMTP) port() int {
	_, p, _ := net.SplitHostPort(f.ln.Addr().String())
	n, _ := strconv.Atoi(p)
	return n
}

func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	ts := httptest.NewTLSServer(nil)
	defer ts.Close()
	cert := ts.TLS.Certificates[0]
	pool := x509.NewCertPool()
	pool.AddCert(ts.Certificate())
	return cert, pool
}

func TestEmail(t *testing.T) {
	cert, pool := testCert(t)
	for _, tc := range []struct {
		name               string
		implicit, offerTLS bool
		security           string
		auth               bool
	}{
		{"starttls with sign-in", false, true, SecSTARTTLS, true},
		{"implicit tls with sign-in", true, false, SecTLS, true},
		{"plain, no sign-in", false, false, SecNone, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSMTP(t, cert, tc.implicit, tc.offerTLS, tc.auth)
			c := Channel{ID: "c1", Type: KindEmail, Host: "127.0.0.1", Port: f.port(), Security: tc.security, From: "EasyManager <alerts@example.test>", To: []string{"ops@example.test", "oncall@example.test"}}
			if tc.auth {
				c.Username = "user"
			}
			// The test server's certificate is for example.com, 127.0.0.1.
			o := SendOptions{TLS: &tls.Config{RootCAs: pool}}
			if err := Send(context.Background(), c, "pw", msg, o); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if !strings.Contains(f.from, "alerts@example.test") || len(f.rcpt) != 2 {
				t.Fatalf("envelope %q %v", f.from, f.rcpt)
			}
			for _, want := range []string{"Subject: [EasyManager] [CRITICAL] S-CSCF is down", "To: ops@example.test, oncall@example.test", "no answer"} {
				if !strings.Contains(f.data, want) {
					t.Fatalf("message lacks %q:\n%s", want, f.data)
				}
			}
			if tc.auth && f.auth != "|user|pw" {
				t.Fatalf("auth %q", f.auth)
			}
		})
	}
}

func TestEmailFailures(t *testing.T) {
	cert, pool := testCert(t)
	o := SendOptions{TLS: &tls.Config{RootCAs: pool}}
	base := Channel{Type: KindEmail, Host: "127.0.0.1", From: "a@example.test", To: []string{"b@example.test"}, Username: "user"}

	// STARTTLS wanted, not offered: refused rather than sending in clear.
	f := newFakeSMTP(t, cert, false, false, false)
	c := base
	c.Port, c.Security, c.Username = f.port(), SecSTARTTLS, ""
	if err := Send(context.Background(), c, "", msg, o); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("want a STARTTLS error, got %v", err)
	}
	// A wrong password.
	f = newFakeSMTP(t, cert, false, true, true)
	c = base
	c.Port, c.Security = f.port(), SecSTARTTLS
	err := Send(context.Background(), c, "wrong", msg, o)
	if err == nil || !strings.Contains(err.Error(), "sign-in failed") || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("got %v", err)
	}
	// An untrusted certificate is refused unless skipping is chosen.
	f = newFakeSMTP(t, cert, true, false, false)
	c = base
	c.Port, c.Security, c.Username = f.port(), SecTLS, ""
	if err := Send(context.Background(), c, "", msg, SendOptions{}); err == nil {
		t.Fatal("an untrusted certificate was accepted")
	}
	c.SkipVerify = true
	if err := Send(context.Background(), c, "", msg, SendOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestMessageHeadings(t *testing.T) {
	m := msg
	m.State = StateResolved
	if m.Heading() != "[RESOLVED] S-CSCF is down" {
		t.Fatal(m.Heading())
	}
	m.State = StateReminder
	if !strings.Contains(m.Heading(), "still active") {
		t.Fatal(m.Heading())
	}
}
