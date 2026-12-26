package tlsutil

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"time"
)

// Staged is a certificate (and key) made ahead of its use: not served yet.
// Its public key is announced (next_spki) over the old, trusted channel, the
// owner confirms it ("acks"), and only then does Activate serve it.
type Staged struct {
	Source      string               `json:"source" enum:"issue,upload" doc:"How the staged certificate was made"`
	Fingerprint string               `json:"fingerprint" doc:"SHA-256 of the staged leaf certificate"`
	SPKI        string               `json:"spki" doc:"SHA-256 of the staged public key: the pin to accept next"`
	NotAfter    time.Time            `json:"not_after"`
	StagedAt    time.Time            `json:"staged_at"`
	KeyChanged  bool                 `json:"key_changed" doc:"False when the staged certificate has the key already served: nobody has to re-pin"`
	Acks        map[string]time.Time `json:"acks" doc:"Who confirmed that they recorded the staged key (owner: the owner EasyManager or the core that owns the node)"`
}

// ErrNotStaged means there is nothing staged.
var ErrNotStaged = errors.New("no certificate is staged: POST /system/tls/stage first")

// ErrStageMismatch means the spki given is not the staged one.
var ErrStageMismatch = errors.New("that is not the staged key's SPKI (GET /system/tls shows it)")

// NotAckedError says which pinners have not confirmed the staged key.
type NotAckedError struct{ Missing []string }

func (e *NotAckedError) Error() string {
	return "the staged key is not acknowledged by: " + strings.Join(e.Missing, ", ") +
		" (they would stop trusting this node); send force to switch anyway"
}

func (s *Store) stagePaths() (cert, key, meta string) {
	return s.certPath + ".next", s.keyPath + ".next", s.certPath + ".next.json"
}

// Staged returns what is staged, or nil.
func (s *Store) Staged() (*Staged, error) {
	_, _, meta := s.stagePaths()
	b, err := os.ReadFile(meta)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st Staged
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("the staged certificate's record is damaged: %w", err)
	}
	if st.Acks == nil {
		st.Acks = map[string]time.Time{}
	}
	return &st, nil
}

func (s *Store) writeStaged(st *Staged) error {
	_, _, meta := s.stagePaths()
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeAtomic(meta, b, 0o600)
}

// StageIssue stages a certificate from the appliance CA with a NEW key.
// Empty names: the names of the serving certificate.
func (s *Store) StageIssue(dnsNames []string, ips []net.IP) (*Staged, error) {
	if len(dnsNames) == 0 && len(ips) == 0 {
		cur, err := s.Info()
		if err != nil {
			return nil, err
		}
		dnsNames = cur.DNSNames
		for _, x := range cur.IPs {
			ips = append(ips, net.ParseIP(x))
		}
	}
	chain, key, err := s.issueLeaf(dnsNames, ips, nil)
	if err != nil {
		return nil, err
	}
	return s.stage("issue", chain, key)
}

// StageUpload stages an administrator's certificate chain and key, checked
// as Upload checks them.
func (s *Store) StageUpload(certPEM, keyPEM []byte) (*Staged, error) {
	chain, key, err := checkUpload(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return s.stage("upload", chain, key)
}

func (s *Store) stage(source string, chain, key []byte) (*Staged, error) {
	pair, err := tls.X509KeyPair(chain, key)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	cur, err := s.Info()
	if err != nil {
		return nil, err
	}
	cp, kp, _ := s.stagePaths()
	if err := writeAtomic(kp, key, 0o600); err != nil {
		return nil, err
	}
	if err := writeAtomic(cp, chain, 0o644); err != nil {
		return nil, err
	}
	st := &Staged{Source: source, Fingerprint: fingerprint(leaf.Raw), SPKI: SPKI(leaf), NotAfter: leaf.NotAfter, StagedAt: time.Now().UTC(),
		Acks: map[string]time.Time{}}
	st.KeyChanged = st.SPKI != cur.SPKI
	if err := s.writeStaged(st); err != nil {
		return nil, err
	}
	return st, nil
}

// Discard drops what is staged.
func (s *Store) Discard() error {
	cp, kp, meta := s.stagePaths()
	for _, p := range []string{cp, kp, meta} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Ack records that pinner has the staged key (spki) as its next pin.
func (s *Store) Ack(spki, pinner string) (*Staged, error) {
	st, err := s.Staged()
	if err != nil {
		return nil, err
	}
	if st == nil {
		return nil, ErrNotStaged
	}
	want, err := NormPin(spki)
	if err != nil || want != st.SPKI {
		return nil, ErrStageMismatch
	}
	pinner = strings.TrimSpace(pinner)
	if pinner == "" {
		return nil, errors.New("name the pinner")
	}
	st.Acks[pinner] = time.Now().UTC()
	return st, s.writeStaged(st)
}

// Activate serves the staged certificate. When the key changes it waits for
// the acknowledgement of every pinner in required, unless force: the pinners
// that did not confirm then stop trusting this node until they pin it again
// (the returned list names them).
func (s *Store) Activate(spki string, force bool, required []string) (CertInfo, []string, error) {
	st, err := s.Staged()
	if err != nil {
		return CertInfo{}, nil, err
	}
	if st == nil {
		return CertInfo{}, nil, ErrNotStaged
	}
	if want, err := NormPin(spki); err != nil || want != st.SPKI {
		return CertInfo{}, nil, ErrStageMismatch
	}
	var missing []string
	if st.KeyChanged {
		for _, p := range required {
			if _, ok := st.Acks[p]; !ok {
				missing = append(missing, p)
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 && !force {
			return CertInfo{}, missing, &NotAckedError{Missing: missing}
		}
	}
	cp, kp, _ := s.stagePaths()
	chain, err := os.ReadFile(cp)
	if err != nil {
		return CertInfo{}, nil, err
	}
	key, err := os.ReadFile(kp)
	if err != nil {
		return CertInfo{}, nil, err
	}
	if err := s.install(chain, key); err != nil {
		return CertInfo{}, nil, err
	}
	_ = s.Discard()
	ci, err := s.Info()
	return ci, missing, err
}

// currentKey is the private key being served.
func (s *Store) currentKey() (crypto.Signer, error) {
	b, err := os.ReadFile(s.keyPath)
	if err != nil {
		return nil, err
	}
	return parseKey(b)
}

// newKey makes a P-256 key.
func newKey() (crypto.Signer, error) { return ecdsa.GenerateKey(elliptic.P256(), rand.Reader) }

// pemKey is a signer as PKCS#8 PEM.
func pemKey(k crypto.Signer) ([]byte, error) {
	kb, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}), nil
}
