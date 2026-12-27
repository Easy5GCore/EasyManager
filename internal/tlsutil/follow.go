package tlsutil

// The UI certificate follows a management re-address.
//
// The certificate names the address the UI listens on (its subjectAltName). When a confirmed management change
// moves that address, the certificate would keep listing the old one, a client that checks names would refuse the new
// address, and every renewal would sign the old names again. FollowAddress therefore signs the certificate again with
// the SAME key (so the SPKI pin an owner holds stays valid; only the leaf fingerprint changes): the new address joins
// the names, the old one leaves unless the host still holds it. Only a certificate this product made is touched
// (self-signed, or from the appliance CA); an uploaded one is the operator's and is left alone, and the caller logs
// that. A certificate staged for a later key change is signed again with ITS key, so its acknowledged SPKI stays valid.
// The served certificate is replaced in the Store (GetCertificate), so no restart is needed for it.

import (
	"crypto"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"sort"
	"strings"
	"time"
)

// SelfSignedValidity is how long a self-signed certificate made here lasts (EnsureSelfSigned's).
const SelfSignedValidity = 5 * 365 * 24 * time.Hour

// ListenChange are the addresses the certificate gains and loses when the UI's listen address moves from one
// host:port to another: the new address joins; the old one leaves unless held says the host still has it. An
// unspecified or loopback address is never named.
func ListenChange(from, to string, held func(netip.Addr) bool) (add, drop []netip.Addr) {
	f, t := listenHost(from), listenHost(to)
	if t.IsValid() && t != f {
		add = append(add, t)
	}
	if f.IsValid() && f != t && (held == nil || !held(f)) {
		drop = append(drop, f)
	}
	return add, drop
}

func listenHost(hostport string) netip.Addr {
	ap, err := netip.ParseAddrPort(hostport)
	if err != nil {
		return netip.Addr{}
	}
	a := ap.Addr().Unmap()
	if a.IsUnspecified() || a.IsLoopback() {
		return netip.Addr{}
	}
	return a
}

// HostHolds reports whether one of this host's interfaces has the address.
func HostHolds(a netip.Addr) bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return true // unknown: keep the name, a stale one does less harm than a missing one
	}
	for _, x := range addrs {
		if p, err := netip.ParsePrefix(x.String()); err == nil && p.Addr().Unmap() == a.Unmap() {
			return true
		}
	}
	return false
}

// followIPs applies the change to the addresses a certificate names; changed is false when the set stays the same.
func followIPs(cur []net.IP, add, drop []netip.Addr) (out []net.IP, changed bool) {
	have := map[netip.Addr]bool{}
	for _, ip := range cur {
		if a, ok := netip.AddrFromSlice(ip); ok {
			have[a.Unmap()] = true
		}
	}
	want := map[netip.Addr]bool{}
	for a := range have {
		want[a] = true
	}
	for _, a := range drop {
		delete(want, a.Unmap())
	}
	for _, a := range add {
		want[a.Unmap()] = true
	}
	for a := range want {
		changed = changed || !have[a]
	}
	for a := range have {
		changed = changed || !want[a]
	}
	for a := range want {
		out = append(out, net.IP(a.AsSlice()))
	}
	sort.Slice(out, func(i, j int) bool { return string(out[i]) < string(out[j]) })
	return out, changed
}

// ownSelfSigned: a leaf this product made for itself (EnsureSelfSigned marks the organisation "(self-signed)"), not
// an administrator's own self-signed upload.
func ownSelfSigned(leaf *x509.Certificate) bool {
	if leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) != nil {
		return false
	}
	for _, o := range leaf.Subject.Organization {
		if strings.HasSuffix(o, "(self-signed)") {
			return true
		}
	}
	return false
}

// selfSign signs leaf's names again with its own key: ips replace the addresses; the rest is kept.
func selfSign(leaf *x509.Certificate, key crypto.Signer, ips []net.IP) ([]byte, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: leaf.Subject.CommonName, Organization: leaf.Subject.Organization},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(SelfSignedValidity), KeyUsage: leaf.KeyUsage, ExtKeyUsage: leaf.ExtKeyUsage,
		BasicConstraintsValid: true, DNSNames: leaf.DNSNames, IPAddresses: ips}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

// FollowAddress signs the served certificate (and a staged one) again for a management re-address, keeping each key.
// The returned lines say what was done or left alone, for the log; err joins the failures (the caller logs it and
// carries on: the old names still work for a client that does not check them, and POST /system/tls/issue does the
// same by hand).
func (s *Store) FollowAddress(add, drop []netip.Addr) (notes []string, err error) {
	if len(add) == 0 && len(drop) == 0 {
		return nil, nil
	}
	var errs []string
	n, e := s.followServed(add, drop)
	notes = append(notes, n...)
	if e != nil {
		errs = append(errs, e.Error())
	}
	n, e = s.followStaged(add, drop)
	notes = append(notes, n...)
	if e != nil {
		errs = append(errs, e.Error())
	}
	if len(errs) > 0 {
		return notes, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return notes, nil
}

func (s *Store) followServed(add, drop []netip.Addr) ([]string, error) {
	info, err := s.Info()
	if err != nil {
		return nil, fmt.Errorf("the UI certificate: %w", err)
	}
	s.mu.RLock()
	c := s.cert
	s.mu.RUnlock()
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("the UI certificate: %w", err)
	}
	ips, changed := followIPs(leaf.IPAddresses, add, drop)
	switch {
	case info.Source == "uploaded" || info.Source == "self-signed" && !ownSelfSigned(leaf):
		return []string{"the UI certificate was uploaded: its names are left as they are"}, nil
	case !changed:
		return nil, nil
	case len(ips) == 0 && len(leaf.DNSNames) == 0:
		return nil, fmt.Errorf("the UI certificate would name nothing")
	case info.Source == "internal-ca":
		if _, err := s.Issue(leaf.DNSNames, ips); err != nil {
			return nil, fmt.Errorf("the UI certificate was not renewed: %w", err)
		}
	default:
		key, err := s.currentKey()
		if err != nil {
			return nil, fmt.Errorf("the UI certificate was not renewed: %w", err)
		}
		crt, err := selfSign(leaf, key, ips)
		if err != nil {
			return nil, fmt.Errorf("the UI certificate was not renewed: %w", err)
		}
		kb, err := pemKey(key)
		if err != nil {
			return nil, err
		}
		if err := s.install(crt, kb); err != nil {
			return nil, fmt.Errorf("the UI certificate was not renewed: %w", err)
		}
	}
	return []string{"the UI certificate now names " + ipList(ips) + "; its key is unchanged, so the SPKI pin holds"}, nil
}

func (s *Store) followStaged(add, drop []netip.Addr) ([]string, error) {
	st, err := s.Staged()
	if err != nil {
		return nil, fmt.Errorf("the staged certificate: %w", err)
	}
	if st == nil {
		return nil, nil
	}
	if st.Source == "upload" {
		return []string{"the staged certificate was uploaded: its names are left as they are"}, nil
	}
	cp, kp, _ := s.stagePaths()
	chain, err := os.ReadFile(cp)
	if err != nil {
		return nil, fmt.Errorf("the staged certificate: %w", err)
	}
	kb, err := os.ReadFile(kp)
	if err != nil {
		return nil, fmt.Errorf("the staged certificate: %w", err)
	}
	blk, _ := pem.Decode(chain)
	if blk == nil {
		return nil, fmt.Errorf("the staged certificate is not PEM")
	}
	leaf, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("the staged certificate: %w", err)
	}
	key, err := parseKey(kb)
	if err != nil {
		return nil, fmt.Errorf("the staged certificate: %w", err)
	}
	ips, changed := followIPs(leaf.IPAddresses, add, drop)
	if !changed {
		return nil, nil
	}
	if len(ips) == 0 && len(leaf.DNSNames) == 0 {
		return nil, fmt.Errorf("the staged certificate would name nothing")
	}
	var out []byte
	if ca, _, err := s.loadCA(); err == nil && leaf.CheckSignatureFrom(ca) == nil {
		if out, _, err = s.issueLeaf(leaf.DNSNames, ips, key); err != nil {
			return nil, fmt.Errorf("the staged certificate was not renewed: %w", err)
		}
	} else if ownSelfSigned(leaf) {
		if out, err = selfSign(leaf, key, ips); err != nil {
			return nil, fmt.Errorf("the staged certificate was not renewed: %w", err)
		}
	} else {
		return []string{"the staged certificate is not one this product made: its names are left as they are"}, nil
	}
	if err := writeAtomic(cp, out, 0o644); err != nil {
		return nil, fmt.Errorf("the staged certificate was not renewed: %w", err)
	}
	// The stage record gets the new leaf's fingerprint; the SPKI, and with it every acknowledgement, stays.
	nb, _ := pem.Decode(out)
	if nl, err := x509.ParseCertificate(nb.Bytes); err == nil {
		st.Fingerprint, st.NotAfter = fingerprint(nl.Raw), nl.NotAfter
		if err := s.writeStaged(st); err != nil {
			return nil, err
		}
	}
	return []string{"the staged certificate now names " + ipList(ips) + "; its key is unchanged, so the acknowledged SPKI holds"}, nil
}

func ipList(ips []net.IP) string {
	var l []string
	for _, ip := range ips {
		l = append(l, ip.String())
	}
	return strings.Join(l, ", ")
}
