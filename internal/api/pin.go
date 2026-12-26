package api

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"strings"
	"time"
)

// pinCheck accepts the peer's leaf certificate only when its SHA-256 is the pin (colons and case ignored).
func pinCheck(raw [][]byte, pin string) error {
	if len(raw) == 0 {
		return errors.New("the other node presented no certificate")
	}
	sum := sha256.Sum256(raw[0])
	got := strings.ToUpper(strings.ReplaceAll(hexOf(sum[:]), ":", ""))
	want := strings.ToUpper(strings.ReplaceAll(pin, ":", ""))
	if got != want {
		return errors.New("the other node's certificate is not the one pinned for it")
	}
	return nil
}

func hexOf(b []byte) string {
	const d = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, d[c>>4], d[c&15])
	}
	return string(out)
}

func pinnedHTTP(pin string) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, //nolint:gosec // pinned below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error { return pinCheck(raw, pin) }}}}
}
