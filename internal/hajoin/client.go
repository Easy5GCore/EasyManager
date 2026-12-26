package hajoin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Endpoint paths on the joining node (public: the proofs authenticate).
const (
	PathHello    = "/api/v1/ha/join/hello"
	PathAccept   = "/api/v1/ha/join/accept"
	PathProgress = "/api/v1/ha/join/progress"
)

// Client is node a's side: it talks to the joining node over HTTPS, checks the
// code's proof and binds it to the certificate it actually saw.
type Client struct {
	// Base is https://host:port of the joining node.
	Base string
	Code string
	// HTTP is the client (nil: one with a 30 s timeout that accepts any
	// certificate: the proof, not the certificate chain, authenticates the node).
	HTTP *http.Client

	fp, salt string
}

func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	var b strings.Builder
	for i := 0; i < len(h); i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(h[i : i+2])
	}
	return b.String()
}

// seen records the leaf certificate's fingerprint of the last connection.
type seen struct{ fp string }

func (c *Client) client() (*http.Client, *seen) {
	s := &seen{}
	if c.HTTP != nil {
		return c.HTTP, s
	}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, //nolint:gosec // replaced by the join code's proof, which binds the code to this certificate
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return errors.New("the node presented no certificate")
				}
				s.fp = fingerprint(cs.PeerCertificates[0].Raw)
				return nil
			},
		},
		DialContext:       (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		DisableKeepAlives: true,
	}
	return &http.Client{Transport: tr, Timeout: 30 * time.Second}, s
}

func (c *Client) post(ctx context.Context, path string, in, out any) (*seen, error) {
	hc, s := c.client()
	b, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.Base, "/")+path, bytes.NewReader(b))
	if err != nil {
		return s, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return s, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var p struct {
			Detail string `json:"detail"`
			Title  string `json:"title"`
		}
		_ = json.Unmarshal(body, &p)
		msg := p.Detail
		if msg == "" {
			msg = p.Title
		}
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		return s, fmt.Errorf("%s answered %d: %s", c.Base, resp.StatusCode, msg)
	}
	if out == nil {
		return s, nil
	}
	return s, json.Unmarshal(body, out)
}

// Hello proves the node knows the code and returns what it vouches for: its
// certificate fingerprint, pair-link public key, host name and version. The
// code is never sent.
func (c *Client) Hello(ctx context.Context) (HelloResponse, error) {
	nonce := NewNonce()
	var resp HelloResponse
	s, err := c.post(ctx, PathHello, HelloRequest{Nonce: nonce}, &resp)
	if err != nil {
		return resp, err
	}
	if err := VerifyHello(c.Code, nonce, s.fp, resp); err != nil {
		return resp, err
	}
	c.fp, c.salt = resp.Fingerprint, resp.Salt
	return resp, nil
}

// Accept sends the sealed bundle. Hello must have succeeded just before: its
// answer's nonce seals the message.
func (c *Client) Accept(ctx context.Context, hello HelloResponse, nonceA string, b Bundle) error {
	seal, err := SealJSON(c.Code, hello.Salt, "accept", nonceA, hello.Nonce, b)
	if err != nil {
		return err
	}
	_, err = c.post(ctx, PathAccept, seal, nil)
	return err
}

// HelloAccept is Hello followed by Accept, with the nonce Hello made.
func (c *Client) HelloAccept(ctx context.Context, b Bundle) (HelloResponse, error) {
	nonce := NewNonce()
	var resp HelloResponse
	s, err := c.post(ctx, PathHello, HelloRequest{Nonce: nonce}, &resp)
	if err != nil {
		return resp, err
	}
	if err := VerifyHello(c.Code, nonce, s.fp, resp); err != nil {
		return resp, err
	}
	c.fp, c.salt = resp.Fingerprint, resp.Salt
	return resp, c.Accept(ctx, resp, nonce, b)
}

// Progress asks how the pairing goes on the joining node; the answer is
// checked against the code.
func (c *Client) Progress(ctx context.Context, out any) error {
	if c.salt == "" {
		if _, err := c.Hello(ctx); err != nil {
			// A used code no longer says hello: the salt is needed.
			return err
		}
	}
	nonce := NewNonce()
	var sp SignedProgress
	if _, err := c.post(ctx, PathProgress, ProgressRequest{Nonce: nonce}, &sp); err != nil {
		return err
	}
	if err := VerifyProgress(c.Code, c.salt, nonce, sp); err != nil {
		return err
	}
	return json.Unmarshal(sp.Progress, out)
}
