package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func followStore(t *testing.T, ips ...string) *Store {
	t.Helper()
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	var nets []net.IP
	for _, i := range ips {
		nets = append(nets, net.ParseIP(i))
	}
	if _, err := EnsureSelfSigned(cert, key, nets); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func addrs(l ...string) (out []netip.Addr) {
	for _, s := range l {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func servedIPs(t *testing.T, s *Store) []string {
	t.Helper()
	i, err := s.Info()
	if err != nil {
		t.Fatal(err)
	}
	return i.IPs
}

// The listen change names the new address and drops the old one unless the host still holds it.
func TestListenChange(t *testing.T) {
	none := func(netip.Addr) bool { return false }
	add, drop := ListenChange("192.0.2.10:8443", "192.0.2.20:8443", none)
	if !slices.Equal(add, addrs("192.0.2.20")) || !slices.Equal(drop, addrs("192.0.2.10")) {
		t.Fatalf("%v %v", add, drop)
	}
	add, drop = ListenChange("192.0.2.10:8443", "192.0.2.20:8443", func(a netip.Addr) bool { return a == netip.MustParseAddr("192.0.2.10") })
	if len(add) != 1 || len(drop) != 0 {
		t.Fatalf("an address the host still holds stays: %v %v", add, drop)
	}
	for _, c := range [][2]string{{"192.0.2.10:8443", "192.0.2.10:9443"}, {"0.0.0.0:8443", "127.0.0.1:8443"}, {"junk", "junk"}} {
		if add, drop = ListenChange(c[0], c[1], none); len(add)+len(drop) != 0 {
			t.Errorf("%v: %v %v", c, add, drop)
		}
	}
}

// A self-signed certificate is signed again with its own key: the SPKI pin holds, the names follow.
func TestFollowAddressSelfSigned(t *testing.T) {
	s := followStore(t, "192.0.2.10")
	before, _ := s.Info()
	notes, err := s.FollowAddress(addrs("192.0.2.20"), addrs("192.0.2.10"))
	if err != nil || len(notes) != 1 {
		t.Fatalf("%v %v", notes, err)
	}
	after, _ := s.Info()
	if after.SPKI != before.SPKI || after.Fingerprint == before.Fingerprint || after.Source != "self-signed" {
		t.Fatalf("before %+v after %+v", before, after)
	}
	if got := servedIPs(t, s); !slices.Contains(got, "192.0.2.20") || slices.Contains(got, "192.0.2.10") || !slices.Contains(got, "127.0.0.1") {
		t.Fatalf("names %v", got)
	}
	// What is on disk is what is served: a restart reads the same certificate.
	s2, err := NewStore(s.certPath, s.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := servedIPs(t, s2); !slices.Contains(got, "192.0.2.20") {
		t.Fatalf("disk %v", got)
	}
	// A later renewal signs the new names, and nothing changes when the set stays the same.
	if n, err := s.FollowAddress(addrs("192.0.2.20"), nil); err != nil || len(n) != 0 {
		t.Fatalf("unchanged: %v %v", n, err)
	}
	if n, err := s.FollowAddress(nil, nil); err != nil || n != nil {
		t.Fatalf("no change asked: %v %v", n, err)
	}
}

// A certificate from the appliance CA is signed again by it, keeping the key; the old address stays when the host holds it.
func TestFollowAddressInternalCA(t *testing.T) {
	s := followStore(t, "192.0.2.10")
	if _, err := s.Issue([]string{"em.example"}, []net.IP{net.ParseIP("192.0.2.10"), net.ParseIP("127.0.0.1")}); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Info()
	if _, err := s.FollowAddress(addrs("192.0.2.20"), nil); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Info()
	if after.SPKI != before.SPKI || after.Source != "internal-ca" || after.DNSNames[0] != "em.example" {
		t.Fatalf("before %+v after %+v", before, after)
	}
	if got := servedIPs(t, s); !slices.Contains(got, "192.0.2.20") || !slices.Contains(got, "192.0.2.10") {
		t.Fatalf("names %v", got)
	}
	caPEM, _, _ := s.CA()
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	c, _ := s.GetCertificate(nil)
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "192.0.2.20"}); err != nil {
		t.Fatal(err)
	}
	// The renewal that follows keeps the new names.
	if _, err := s.Renew(); err != nil || !slices.Contains(servedIPs(t, s), "192.0.2.20") {
		t.Fatalf("renew: %v %v", err, servedIPs(t, s))
	}
}

// An uploaded certificate is the operator's: it is left alone and the notes say so.
func TestFollowAddressLeavesAnUploadedCertificate(t *testing.T) {
	s := followStore(t, "192.0.2.10")
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "ours", Organization: []string{"Someone Else"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("192.0.2.10")}}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	kb, _ := x509.MarshalPKCS8PrivateKey(key)
	if _, err := s.Upload(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Info()
	notes, err := s.FollowAddress(addrs("192.0.2.20"), addrs("192.0.2.10"))
	if err != nil || len(notes) != 1 || !strings.Contains(notes[0], "uploaded") {
		t.Fatalf("%v %v", notes, err)
	}
	if after, _ := s.Info(); after.Fingerprint != before.Fingerprint {
		t.Fatal("an uploaded certificate was signed again")
	}
}

// A staged certificate is signed again with its own key: its SPKI and acknowledgements hold, so activating it still works.
func TestFollowAddressStagedCertificate(t *testing.T) {
	s := followStore(t, "192.0.2.10")
	st, err := s.StageIssue([]string{"em.example"}, []net.IP{net.ParseIP("192.0.2.10")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ack(st.SPKI, "owner"); err != nil {
		t.Fatal(err)
	}
	notes, err := s.FollowAddress(addrs("192.0.2.20"), addrs("192.0.2.10"))
	if err != nil || len(notes) != 2 {
		t.Fatalf("%v %v", notes, err)
	}
	got, _ := s.Staged()
	if got.SPKI != st.SPKI || got.Fingerprint == st.Fingerprint || len(got.Acks) != 1 {
		t.Fatalf("before %+v after %+v", st, got)
	}
	ci, _, err := s.Activate(st.SPKI, false, []string{"owner"})
	if err != nil || !slices.Equal(ci.IPs, []string{"192.0.2.20"}) || ci.SPKI != st.SPKI || ci.Fingerprint != got.Fingerprint {
		t.Fatalf("%+v %v", ci, err)
	}
}
