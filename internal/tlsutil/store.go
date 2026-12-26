package tlsutil

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Store serves the UI certificate and lets administrators replace it
// without a restart: from EasyManager's own CA, or uploaded.
type Store struct {
	certPath, keyPath string
	caCert, caKey     string

	mu   sync.RWMutex
	cert *tls.Certificate
}

// CertInfo describes a certificate. It never includes a private key.
type CertInfo struct {
	Subject     string    `json:"subject"`
	Issuer      string    `json:"issuer"`
	DNSNames    []string  `json:"dns_names"`
	IPs         []string  `json:"ips"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	Fingerprint string    `json:"fingerprint" doc:"SHA-256 of the DER certificate"`
	SPKI        string    `json:"spki" doc:"SHA-256 of the certificate's public key (SubjectPublicKeyInfo): the pin that survives renewals, which keep the key"`
	// NextSPKI and NextFingerprint are set while a certificate is staged and not yet served (POST /system/tls/stage).
	NextSPKI        string `json:"next_spki,omitempty" required:"false" doc:"SHA-256 of the staged public key: pin it before activating"`
	NextFingerprint string `json:"next_fingerprint,omitempty" required:"false" doc:"SHA-256 of the staged leaf certificate"`
	Source          string `json:"source" enum:"internal-ca,self-signed,uploaded"`
	ChainLength     int    `json:"chain_length"`
}

// NewStore loads the certificate at certPath/keyPath; the EasyManager CA lives
// next to them.
func NewStore(certPath, keyPath string) (*Store, error) {
	dir := filepath.Dir(certPath)
	s := &Store{certPath: certPath, keyPath: keyPath, caCert: filepath.Join(dir, "ca.pem"), caKey: filepath.Join(dir, "ca-key.pem")}
	return s, s.reload()
}

func (s *Store) reload() error {
	c, err := tls.LoadX509KeyPair(s.certPath, s.keyPath)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cert = &c
	s.mu.Unlock()
	return nil
}

// GetCertificate is for tls.Config.
func (s *Store) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cert, nil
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

func describe(c *x509.Certificate, chain int, source string) CertInfo {
	ci := CertInfo{Subject: c.Subject.CommonName, Issuer: c.Issuer.CommonName, DNSNames: append([]string{}, c.DNSNames...), IPs: []string{},
		NotBefore: c.NotBefore, NotAfter: c.NotAfter, Fingerprint: fingerprint(c.Raw), SPKI: SPKI(c), Source: source, ChainLength: chain}
	for _, ip := range c.IPAddresses {
		ci.IPs = append(ci.IPs, ip.String())
	}
	return ci
}

// Info describes the certificate being served.
func (s *Store) Info() (CertInfo, error) {
	s.mu.RLock()
	c := s.cert
	s.mu.RUnlock()
	if c == nil || len(c.Certificate) == 0 {
		return CertInfo{}, errors.New("no certificate loaded")
	}
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		return CertInfo{}, err
	}
	source := "uploaded"
	if ca, _, err := s.loadCA(); err == nil && bytes.Equal(leaf.RawIssuer, ca.RawSubject) && leaf.CheckSignatureFrom(ca) == nil {
		source = "internal-ca"
	} else if bytes.Equal(leaf.RawIssuer, leaf.RawSubject) && leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) == nil {
		source = "self-signed"
	}
	ci := describe(leaf, len(c.Certificate), source)
	if st, err := s.Staged(); err == nil && st != nil {
		ci.NextSPKI, ci.NextFingerprint = st.SPKI, st.Fingerprint
	}
	return ci, nil
}

// CA returns the EasyManager CA certificate (PEM) and its description,
// creating the CA on first use.
func (s *Store) CA() ([]byte, CertInfo, error) {
	ca, _, err := s.ensureCA()
	if err != nil {
		return nil, CertInfo{}, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), describe(ca, 1, "internal-ca"), nil
}

func (s *Store) loadCA() (*x509.Certificate, crypto.Signer, error) {
	cb, err := os.ReadFile(s.caCert)
	if err != nil {
		return nil, nil, err
	}
	kb, err := os.ReadFile(s.caKey)
	if err != nil {
		return nil, nil, err
	}
	p, _ := pem.Decode(cb)
	if p == nil {
		return nil, nil, errors.New("CA certificate is not PEM")
	}
	ca, err := x509.ParseCertificate(p.Bytes)
	if err != nil {
		return nil, nil, err
	}
	key, err := parseKey(kb)
	if err != nil {
		return nil, nil, err
	}
	return ca, key, nil
}

func (s *Store) ensureCA() (*x509.Certificate, crypto.Signer, error) {
	if ca, key, err := s.loadCA(); err == nil {
		return ca, key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	host, _ := os.Hostname()
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "EasyManager CA " + host, Organization: []string{"EasyManager"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	if err := writeAtomic(s.caKey, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return nil, nil, err
	}
	if err := writeAtomic(s.caCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return nil, nil, err
	}
	ca, err := x509.ParseCertificate(der)
	return ca, key, err
}

// LeafValidity is how long CA-issued certificates last: under 398 days, so
// browsers that cap certificate lifetimes accept them.
const LeafValidity = 397 * 24 * time.Hour

// Issue replaces the served certificate with one from the appliance CA for
// the given names and addresses. It keeps the private key, so that nobody's
// pin on it breaks; a new key is made by POST /system/tls/stage and
// /system/tls/activate.
func (s *Store) Issue(dnsNames []string, ips []net.IP) (CertInfo, error) {
	key, _ := s.currentKey()
	chain, keyPEM, err := s.issueLeaf(dnsNames, ips, key)
	if err != nil {
		return CertInfo{}, err
	}
	if err := s.install(chain, keyPEM); err != nil {
		return CertInfo{}, err
	}
	return s.Info()
}

// issueLeaf signs a server certificate for key (nil: a new P-256 key) with
// the appliance CA: the chain (leaf, then the CA) and the PKCS#8 key, PEM.
func (s *Store) issueLeaf(dnsNames []string, ips []net.IP, key crypto.Signer) (chain, keyPEM []byte, err error) {
	if len(dnsNames) == 0 && len(ips) == 0 {
		return nil, nil, errors.New("name at least one hostname or IP address")
	}
	ca, caKey, err := s.ensureCA()
	if err != nil {
		return nil, nil, err
	}
	if key == nil {
		if key, err = newKey(); err != nil {
			return nil, nil, err
		}
	}
	cn := ""
	if len(dnsNames) > 0 {
		cn = dnsNames[0]
	} else {
		cn = ips[0].String()
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: cn, Organization: []string{"EasyManager"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(LeafValidity),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, DNSNames: dnsNames, IPAddresses: ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, key.Public(), caKey)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err = pemKey(key)
	if err != nil {
		return nil, nil, err
	}
	chain = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw})...)
	return chain, keyPEM, nil
}

// checkUpload validates an administrator's certificate chain and key: the
// chain as given, the key re-encoded as PKCS#8.
func checkUpload(certPEM, keyPEM []byte) (chain, key []byte, err error) {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("the certificate and key don't form a pair: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	if now.After(leaf.NotAfter) {
		return nil, nil, fmt.Errorf("the certificate expired on %s", leaf.NotAfter.Format(time.DateOnly))
	}
	if now.Before(leaf.NotBefore) {
		return nil, nil, fmt.Errorf("the certificate is valid only from %s", leaf.NotBefore.Format(time.DateOnly))
	}
	if len(leaf.ExtKeyUsage) > 0 {
		ok := false
		for _, u := range leaf.ExtKeyUsage {
			if u == x509.ExtKeyUsageServerAuth || u == x509.ExtKeyUsageAny {
				ok = true
			}
		}
		if !ok {
			return nil, nil, errors.New("the certificate isn't for TLS servers (no serverAuth extended key usage)")
		}
	}
	// Normalise: chain as given, key re-encoded as PKCS#8.
	for _, der := range pair.Certificate {
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	kb, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		return nil, nil, err
	}
	return chain, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}), nil
}

// Upload validates and installs an administrator's certificate chain and key.
// A different key changes everybody's pin: POST /system/tls/stage and
// /system/tls/activate do that in two steps.
func (s *Store) Upload(certPEM, keyPEM []byte) (CertInfo, error) {
	chain, key, err := checkUpload(certPEM, keyPEM)
	if err != nil {
		return CertInfo{}, err
	}
	if err := s.install(chain, key); err != nil {
		return CertInfo{}, err
	}
	return s.Info()
}

// install writes the pair (keeping the previous one as .prev) and serves it.
func (s *Store) install(chain, key []byte) error {
	if _, err := tls.X509KeyPair(chain, key); err != nil {
		return err
	}
	for _, p := range []string{s.certPath, s.keyPath} {
		if b, err := os.ReadFile(p); err == nil {
			_ = writeAtomic(p+".prev", b, 0o600)
		}
	}
	if err := writeAtomic(s.keyPath, key, 0o600); err != nil {
		return err
	}
	if err := writeAtomic(s.certPath, chain, 0o644); err != nil {
		return err
	}
	return s.reload()
}

// RenewIfDue re-signs a CA-issued certificate that expires within 30 days,
// for the same names and with the SAME key: the SPKI pin of every client stays
// valid (the leaf fingerprint changes).
func (s *Store) RenewIfDue() (bool, error) {
	info, err := s.Info()
	if err != nil || info.Source != "internal-ca" || time.Until(info.NotAfter) > 30*24*time.Hour {
		return false, err
	}
	return s.Renew()
}

// Renew re-signs the served certificate now, keeping the key (see RenewIfDue).
func (s *Store) Renew() (bool, error) {
	info, err := s.Info()
	if err != nil {
		return false, err
	}
	var ips []net.IP
	for _, x := range info.IPs {
		ips = append(ips, net.ParseIP(x))
	}
	_, err = s.Issue(info.DNSNames, ips)
	return err == nil, err
}

func parseKey(b []byte) (crypto.Signer, error) {
	p, _ := pem.Decode(b)
	if p == nil {
		return nil, errors.New("key is not PEM")
	}
	if k, err := x509.ParsePKCS8PrivateKey(p.Bytes); err == nil {
		if s, ok := k.(crypto.Signer); ok {
			return s, nil
		}
	}
	if k, err := x509.ParseECPrivateKey(p.Bytes); err == nil {
		return k, nil
	}
	if k, err := x509.ParsePKCS1PrivateKey(p.Bytes); err == nil {
		return k, nil
	}
	return nil, errors.New("unsupported private key")
}

func writeAtomic(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
