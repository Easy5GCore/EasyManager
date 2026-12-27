package alerts

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// SendOptions are the knobs tests turn; the zero value is production.
type SendOptions struct {
	// HTTP is the client for webhook, Slack, ntfy and Telegram.
	HTTP *http.Client
	// TelegramAPI is the Bot API base URL.
	TelegramAPI string
	// TLS is merged into the SMTP TLS settings (tests trust their own CA).
	TLS *tls.Config
}

const (
	sendTimeout     = 20 * time.Second
	defaultTelegram = "https://api.telegram.org"
	defaultNtfy     = "https://ntfy.sh"
)

func (o SendOptions) client() *http.Client {
	if o.HTTP != nil {
		return o.HTTP
	}
	return &http.Client{Timeout: sendTimeout}
}

// Send delivers a message through a channel. secret is the channel's
// secret. Errors never contain the secret.
func Send(ctx context.Context, c Channel, secret string, m Message, o SendOptions) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var err error
	switch c.Type {
	case KindEmail:
		err = sendEmail(ctx, c, secret, m, o)
	case KindWebhook:
		err = postJSON(ctx, o, secret, map[string]any{
			"source": "easymanager", "title": m.Title, "message": m.Detail, "severity": m.Severity,
			"state": m.State, "rule": m.Rule, "key": m.Key, "time": m.At.UTC().Format(time.RFC3339),
		}, nil)
	case KindSlack:
		err = postJSON(ctx, o, secret, map[string]any{"text": "*" + m.Heading() + "*" + slackDetail(m)}, nil)
	case KindNtfy:
		err = sendNtfy(ctx, c, secret, m, o)
	case KindTelegram:
		base := strings.TrimRight(o.TelegramAPI, "/")
		if base == "" {
			base = defaultTelegram
		}
		err = postJSON(ctx, o, base+"/bot"+secret+"/sendMessage", map[string]any{
			"chat_id": c.ChatID, "text": m.Text(), "disable_web_page_preview": true}, nil)
	default:
		err = fmt.Errorf("unknown channel type %q", c.Type)
	}
	return scrub(err, secret)
}

func slackDetail(m Message) string {
	if m.Detail == "" {
		return ""
	}
	return "\n" + m.Detail
}

// scrub removes the secret (and its URL-escaped form) from an error.
func scrub(err error, secret string) error {
	if err == nil || secret == "" {
		return err
	}
	s := err.Error()
	for _, v := range []string{secret, url.PathEscape(secret), url.QueryEscape(secret)} {
		if v != "" {
			s = strings.ReplaceAll(s, v, "[secret]")
		}
	}
	return errors.New(s)
}

func postJSON(ctx context.Context, o SendOptions, target string, body any, headers map[string]string) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return post(ctx, o, target, "application/json", b, headers)
}

func post(ctx context.Context, o SendOptions, target, contentType string, body []byte, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return errors.New("the URL is not valid")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "EasyManager-alerts")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := o.client().Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			// url.Error repeats the URL, which holds the token.
			err = ue.Err
		}
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	if resp.StatusCode/100 != 2 {
		s := strings.TrimSpace(string(snippet))
		if s != "" {
			return fmt.Errorf("the server answered %s: %s", resp.Status, s)
		}
		return fmt.Errorf("the server answered %s", resp.Status)
	}
	return nil
}

func oneLine(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

func sendNtfy(ctx context.Context, c Channel, token string, m Message, o SendOptions) error {
	base := strings.TrimRight(c.Server, "/")
	if base == "" {
		base = defaultNtfy
	}
	prio := "3"
	tag := "warning"
	switch {
	case m.State == StateResolved:
		prio, tag = "3", "white_check_mark"
	case m.Severity == SevCritical:
		prio, tag = "5", "rotating_light"
	case m.Severity == SevInfo:
		prio, tag = "2", "information_source"
	}
	h := map[string]string{"Title": oneLine(m.Heading()), "Priority": prio, "Tags": tag}
	if token != "" {
		h["Authorization"] = "Bearer " + token
	}
	body := m.Detail
	if body == "" {
		body = m.Title
	}
	return post(ctx, o, base+"/"+url.PathEscape(c.Topic), "text/plain; charset=utf-8", []byte(body), h)
}

// --- email ---

func sendEmail(ctx context.Context, c Channel, password string, m Message, o SendOptions) error {
	port := c.Port
	if port == 0 {
		switch c.Security {
		case SecTLS:
			port = 465
		case SecNone:
			port = 25
		default:
			port = 587
		}
	}
	addr := net.JoinHostPort(c.Host, strconv.Itoa(port))
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if o.TLS != nil {
		tlsCfg = o.TLS.Clone()
	}
	tlsCfg.ServerName = c.Host
	tlsCfg.InsecureSkipVerify = tlsCfg.InsecureSkipVerify || c.SkipVerify //nolint:gosec // an operator's explicit choice, for self-signed servers

	d := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if c.Security == SecTLS {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsCfg}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("can't connect to %s: %w", addr, err)
	}
	// The deadline and a cancelled context both end the conversation.
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	cl, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("the server did not greet: %w", err)
	}
	defer cl.Close()
	if err := cl.Hello("easymanager"); err != nil {
		return err
	}
	if c.Security == SecSTARTTLS {
		if ok, _ := cl.Extension("STARTTLS"); !ok {
			return errors.New("the server does not offer STARTTLS")
		}
		if err := cl.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("STARTTLS failed: %w", err)
		}
	}
	if c.Username != "" {
		ok, mechs := cl.Extension("AUTH")
		if !ok {
			return errors.New("the server does not offer sign-in")
		}
		var a smtp.Auth = smtp.PlainAuth("", c.Username, password, c.Host)
		if !strings.Contains(strings.ToUpper(mechs), "PLAIN") && strings.Contains(strings.ToUpper(mechs), "LOGIN") {
			a = loginAuth{c.Username, password, c.Host}
		}
		if err := cl.Auth(a); err != nil {
			return fmt.Errorf("sign-in failed: %w", err)
		}
	}
	from, err := mail.ParseAddress(c.From)
	if err != nil {
		return errors.New("the sender address is not valid")
	}
	if err := cl.Mail(from.Address); err != nil {
		return err
	}
	for _, t := range c.To {
		a, err := mail.ParseAddress(t)
		if err != nil {
			return fmt.Errorf("recipient %q is not valid", t)
		}
		if err := cl.Rcpt(a.Address); err != nil {
			return fmt.Errorf("recipient %s refused: %w", a.Address, err)
		}
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(buildMail(c, m)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("the server did not accept the message: %w", err)
	}
	return cl.Quit()
}

func buildMail(c Channel, m Message) []byte {
	var b bytes.Buffer
	h := func(k, v string) { b.WriteString(k + ": " + oneLine(v) + "\r\n") }
	h("From", c.From)
	h("To", strings.Join(c.To, ", "))
	h("Subject", mimeWord("[EasyManager] "+m.Heading()))
	h("Date", m.At.UTC().Format(time.RFC1123Z))
	h("Message-ID", fmt.Sprintf("<%d.%s@easymanager>", m.At.UnixNano(), strings.ReplaceAll(c.ID, " ", "")))
	h("MIME-Version", "1.0")
	h("Content-Type", "text/plain; charset=UTF-8")
	h("Content-Transfer-Encoding", "8bit")
	h("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(m.Text(), "\r\n", "\n"), "\n", "\r\n"))
	b.WriteString("\r\n")
	return b.Bytes()
}

func mimeWord(s string) string {
	for _, r := range s {
		if r > 126 {
			return mime.QEncoding.Encode("utf-8", s)
		}
	}
	return s
}

type loginAuth struct{ user, pass, host string }

func (a loginAuth) Start(si *smtp.ServerInfo) (string, []byte, error) {
	if !si.TLS && si.Name != "localhost" && si.Name != "127.0.0.1" && si.Name != "::1" {
		return "", nil, errors.New("sign-in over an unencrypted connection refused")
	}
	return "LOGIN", nil, nil
}

func (a loginAuth) Next(from []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSuffix(string(from), ":")) {
	case "username":
		return []byte(a.user), nil
	case "password":
		return []byte(a.pass), nil
	}
	return nil, errors.New("unexpected sign-in prompt")
}
