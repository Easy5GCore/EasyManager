package tlsutil

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := EnsureSelfSigned(cert, key, nil); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Issue([]string{"node.example"}, []net.IP{net.ParseIP("192.0.2.10")}); err != nil {
		t.Fatal(err)
	}
	return s
}

func leafDER(t *testing.T, s *Store) []byte {
	t.Helper()
	c, _ := s.GetCertificate(nil)
	return c.Certificate[0]
}

// A forced renewal changes the leaf but keeps the key: the SPKI pin holds,
// the fingerprint of a legacy pin does not (it is migrated, below).
func TestRenewKeepsKey(t *testing.T) {
	s := newTestStore(t)
	before, _ := s.Info()
	pin := &Pin{Fingerprint: before.Fingerprint, SPKI: before.SPKI}
	if ok, _ := renewedOK(t, s, pin); !ok {
		t.Fatal("the pin on the key broke on a renewal")
	}
	after, _ := s.Info()
	if after.Fingerprint == before.Fingerprint {
		t.Fatal("the renewal did not re-sign")
	}
	if after.SPKI != before.SPKI {
		t.Fatal("the renewal changed the key")
	}
	if after.Source != "internal-ca" || after.DNSNames[0] != "node.example" {
		t.Fatalf("%+v", after)
	}
}

func renewedOK(t *testing.T, s *Store, pin *Pin) (bool, bool) {
	t.Helper()
	if ok, err := s.Renew(); err != nil || !ok {
		t.Fatal(ok, err)
	}
	return pin.Check(leafDER(t, s), time.Now())
}

// A legacy pin (certificate fingerprint only) learns the SPKI on its first
// good connection, and then survives the renewal.
func TestLegacyPinMigrates(t *testing.T) {
	s := newTestStore(t)
	info, _ := s.Info()
	pin := &Pin{Fingerprint: info.Fingerprint}
	ok, changed := pin.Check(leafDER(t, s), time.Now())
	if !ok || !changed || pin.SPKI != info.SPKI {
		t.Fatalf("learning: %v %v %+v", ok, changed, pin)
	}
	if ok, _ := renewedOK(t, s, pin); !ok {
		t.Fatal("migrated pin broke on renewal")
	}
	// A legacy pin that never connected before the renewal is refused: the case the migration exists for.
	legacy := &Pin{Fingerprint: info.Fingerprint}
	if ok, _ := legacy.Check(leafDER(t, s), time.Now()); ok {
		t.Fatal("a legacy pin accepted another certificate")
	}
}

func TestStageActivateAckAndForce(t *testing.T) {
	s := newTestStore(t)
	cur, _ := s.Info()
	if _, _, err := s.Activate("", false, nil); !errors.Is(err, ErrNotStaged) {
		t.Fatal(err)
	}
	st, err := s.StageIssue(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !st.KeyChanged || st.SPKI == cur.SPKI {
		t.Fatalf("%+v", st)
	}
	if now, _ := s.Info(); now.NextSPKI != st.SPKI || now.SPKI != cur.SPKI {
		t.Fatalf("staging changed what is served: %+v", now)
	}
	// Without the ack: refused.
	_, missing, err := s.Activate(st.SPKI, false, []string{"owner"})
	var na *NotAckedError
	if !errors.As(err, &na) || len(missing) != 1 {
		t.Fatal(err)
	}
	if got, _ := s.Info(); got.SPKI != cur.SPKI {
		t.Fatal("served without the ack")
	}
	// A wrong SPKI is refused, and a wrong ack too.
	if _, err := s.Ack(cur.SPKI, "owner"); !errors.Is(err, ErrStageMismatch) {
		t.Fatal(err)
	}
	// With the ack.
	if _, err := s.Ack(st.SPKI, "owner"); err != nil {
		t.Fatal(err)
	}
	ci, missing, err := s.Activate(st.SPKI, false, []string{"owner"})
	if err != nil || len(missing) != 0 || ci.SPKI != st.SPKI || ci.NextSPKI != "" {
		t.Fatal(ci, missing, err)
	}
	if x, _ := s.Staged(); x != nil {
		t.Fatal("still staged")
	}
	// Forced, without an ack: warns with who was left behind.
	st2, err := s.StageIssue(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ci, missing, err = s.Activate(st2.SPKI, true, []string{"owner", "core"})
	if err != nil || len(missing) != 2 || ci.SPKI != st2.SPKI {
		t.Fatal(ci, missing, err)
	}
}

// The pinner accepts the old or the next key while the window is open; once
// the next key is served, the old one is refused.
func TestOldPinRefusedAfterWindow(t *testing.T) {
	s := newTestStore(t)
	cur, _ := s.Info()
	oldDER := leafDER(t, s)
	pin := &Pin{Fingerprint: cur.Fingerprint, SPKI: cur.SPKI}
	st, _ := s.StageIssue(nil, nil)
	now := time.Now()
	pin.SetNext(st.SPKI, st.Fingerprint, now)
	if ok, _ := pin.Check(oldDER, now); !ok {
		t.Fatal("the old key is refused while the window is open")
	}
	if _, _, err := s.Activate(st.SPKI, true, nil); err != nil {
		t.Fatal(err)
	}
	newDER := leafDER(t, s)
	if ok, changed := pin.Check(newDER, now); !ok || !changed || pin.SPKI != st.SPKI || pin.NextSPKI != "" {
		t.Fatalf("the next key was not promoted: %+v", pin)
	}
	if ok, _ := pin.Check(oldDER, now); ok {
		t.Fatal("the old key is still accepted after the switch")
	}
	// A next key never seen within the window is dropped.
	p2 := &Pin{Fingerprint: cur.Fingerprint, SPKI: cur.SPKI}
	p2.SetNext("AA", "BB", now.Add(-NextWindow-time.Hour))
	p2.Check(oldDER, now)
	if p2.NextSPKI != "" {
		t.Fatal("an unseen next key outlived its window")
	}
}

func TestNormPinAndStageUpload(t *testing.T) {
	s := newTestStore(t)
	cur, _ := s.Info()
	if got, err := NormPin("sha256:" + cur.SPKI); err != nil || got != cur.SPKI {
		t.Fatal(got, err)
	}
	if _, err := NormPin("zz"); err == nil {
		t.Fatal("garbage accepted")
	}
	// Staging the very same certificate and key: nothing to re-pin.
	chain, key := readFile(t, s.certPath), readFile(t, s.keyPath)
	st, err := s.StageUpload(chain, key)
	if err != nil || st.KeyChanged {
		t.Fatal(st, err)
	}
	if _, _, err := s.Activate(st.SPKI, false, []string{"owner"}); err != nil {
		t.Fatal("an unchanged key waited for an ack:", err)
	}
}

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
