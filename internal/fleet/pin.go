package fleet

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrFingerprint means the core presented another certificate than the
// pinned one.
var ErrFingerprint = errors.New("the core presented another TLS certificate than the one pinned at adoption")

// Fingerprint is the SHA-256 fingerprint of a DER certificate, as the Easy
// apps show it: upper-case hex pairs joined by colons.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return formatFingerprint(sum[:])
}

func formatFingerprint(b []byte) string {
	h := strings.ToUpper(hex.EncodeToString(b))
	var sb strings.Builder
	for i := 0; i < len(h); i += 2 {
		if i > 0 {
			sb.WriteByte(':')
		}
		sb.WriteString(h[i : i+2])
	}
	return sb.String()
}

// NormFingerprint accepts a fingerprint with or without colons, spaces or a
// "sha256:" prefix, in any case, and returns it in Fingerprint's form.
func NormFingerprint(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) >= 7 && strings.EqualFold(s[:7], "sha256:") {
		s = s[7:]
	}
	h := strings.NewReplacer(":", "", " ", "", "-", "").Replace(s)
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != sha256.Size {
		return "", errors.New("a SHA-256 fingerprint has 64 hex digits")
	}
	return formatFingerprint(b), nil
}

// NormCoreURL checks the core's API URL and returns it as
// https://host[:port] (no path, query or user).
func NormCoreURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("the core URL: %w", err)
	}
	switch {
	case u.Scheme != "https":
		return "", errors.New("the core URL must start with https:// (the core's API is served over TLS)")
	case u.Hostname() == "":
		return "", errors.New("the core URL needs a host: https://ADDRESS:8443")
	case u.User != nil:
		return "", errors.New("the core URL must not carry a user or password (give the API token instead)")
	case u.RawQuery != "" || u.Fragment != "":
		return "", errors.New("the core URL must not have a query or fragment")
	case u.Path != "" && u.Path != "/" && strings.TrimSuffix(u.Path, "/") != "/api/v1":
		return "", errors.New("the core URL is the web UI's address (https://ADDRESS:8443), without a path")
	}
	if p := u.Port(); p != "" {
		if _, err := net.LookupPort("tcp", p); err != nil {
			return "", fmt.Errorf("the core URL's port %q is not a port", p)
		}
	}
	return "https://" + u.Host, nil
}

// dialAddr is host:port of an https URL (port 443 when none is given).
func dialAddr(coreURL string) (host, addr string, err error) {
	u, err := url.Parse(coreURL)
	if err != nil {
		return "", "", err
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return u.Hostname(), net.JoinHostPort(u.Hostname(), port), nil
}

// Probe makes a TLS handshake with the core and returns its leaf
// certificate. No HTTP request is sent: nothing (the token least of all)
// leaves EasyManager before the user has confirmed the certificate.
func Probe(ctx context.Context, coreURL string, timeout time.Duration) (*Certificate, error) {
	host, addr, err := dialAddr(coreURL)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true} //nolint:gosec // the user confirms the fingerprint (trust on first use)
	if net.ParseIP(host) == nil {
		cfg.ServerName = host
	}
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: timeout}, Config: cfg}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", addr, err)
	}
	defer conn.Close()
	st := conn.(*tls.Conn).ConnectionState()
	if len(st.PeerCertificates) == 0 {
		return nil, fmt.Errorf("%s presented no certificate", addr)
	}
	return certificateOf(st.PeerCertificates[0]), nil
}

func certificateOf(c *x509.Certificate) *Certificate {
	out := &Certificate{Fingerprint: Fingerprint(c.Raw), Subject: c.Subject.String(), Issuer: c.Issuer.String(),
		NotBefore: c.NotBefore, NotAfter: c.NotAfter, DNSNames: append([]string{}, c.DNSNames...), IPs: []string{},
		SelfSigned: c.Subject.String() == c.Issuer.String()}
	for _, ip := range c.IPAddresses {
		out.IPs = append(out.IPs, ip.String())
	}
	return out
}

// PinnedClient is an HTTPS client that accepts exactly one node: the one
// whose key (SPKI) the pin book learned for the fingerprint given, and, until
// it has learned it, the leaf with that fingerprint (any CA, any name: the pin
// is the trust). A staged next key is accepted too.
func PinnedClient(fingerprint string, timeout time.Duration) (*http.Client, error) {
	fp, err := NormFingerprint(fingerprint)
	if err != nil {
		return nil, err
	}
	verify := func(raw [][]byte, _ [][]*x509.Certificate) error {
		if len(raw) == 0 || Fingerprint(raw[0]) != fp {
			return ErrFingerprint
		}
		return nil
	}
	if b := pinBook.Load(); b != nil {
		// The key (SPKI) is what is pinned, and a staged next key is accepted too: see pinbook.go.
		verify = b.For(fp).Verify
	}
	cfg := &tls.Config{
		MinVersion:            tls.VersionTLS12,
		InsecureSkipVerify:    true, //nolint:gosec // replaced by the pin below
		VerifyPeerCertificate: verify,
	}
	return &http.Client{Timeout: timeout, Transport: &http.Transport{TLSClientConfig: cfg, Proxy: nil, MaxIdleConnsPerHost: 2, IdleConnTimeout: 60 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}
