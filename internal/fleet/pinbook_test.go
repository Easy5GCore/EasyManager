package fleet

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
)

func pinNode(t *testing.T) (*tlsutil.Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	if _, err := tlsutil.EnsureSelfSigned(cert, key, nil); err != nil {
		t.Fatal(err)
	}
	st, err := tlsutil.NewStore(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Issue([]string{"node.example"}, []net.IP{net.ParseIP("127.0.0.1")}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	srv.Listener = tls.NewListener(srv.Listener, &tls.Config{GetCertificate: st.GetCertificate, MinVersion: tls.VersionTLS12})
	srv.Start()
	t.Cleanup(srv.Close)
	ci, _ := st.Info()
	return st, "https://" + srv.Listener.Addr().String(), ci.Fingerprint
}

func fetch(url, pin string) error {
	hc, err := PinnedClient(pin, 5*time.Second)
	if err != nil {
		return err
	}
	hc.Transport.(*http.Transport).DisableKeepAlives = true
	resp, err := hc.Get(url)
	if err == nil {
		resp.Body.Close()
	}
	return err
}

func withBook(t *testing.T) (*PinBook, *MemPinStore) {
	t.Helper()
	ms := &MemPinStore{}
	b, err := NewPinBook(context.Background(), ms)
	if err != nil {
		t.Fatal(err)
	}
	b.Sync = true
	SetPinBook(b)
	t.Cleanup(func() { SetPinBook(nil) })
	return b, ms
}

// A pin by certificate fingerprint migrates to the key on the first good
// connection (and is stored), then a forced renewal keeps the connection.
// Without the migration the same renewal breaks the pin.
func TestPinMigratesToKeyAndSurvivesRenewal(t *testing.T) {
	st, url, fp := pinNode(t)
	b, ms := withBook(t)
	if err := fetch(url, fp); err != nil {
		t.Fatal(err)
	}
	p := b.Pin(fp)
	if p.SPKI == "" || ms.M[fp].SPKI != p.SPKI {
		t.Fatalf("not migrated or not stored: %+v / %+v", p, ms.M[fp])
	}
	if ok, err := st.Renew(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := fetch(url, fp); err != nil {
		t.Fatal("the renewal broke the connection:", err)
	}
	// The same renewal, with a pin that never connected: refused, which is the time bomb the migration removes.
	SetPinBook(nil)
	if err := fetch(url, fp); !errors.Is(err, ErrFingerprint) && err == nil {
		t.Fatal("a plain fingerprint pin survived a renewal")
	}
	// A restart reads the book back.
	b2, err := NewPinBook(context.Background(), ms)
	if err != nil {
		t.Fatal(err)
	}
	SetPinBook(b2)
	if err := fetch(url, fp); err != nil {
		t.Fatal("the stored pin was lost:", err)
	}
}

// A deliberate change: the staged key is recorded; the node activates; the
// pin follows and the old key is refused. A pin that did not record the next
// key refuses the new one.
func TestPinFollowsStagedKey(t *testing.T) {
	st, url, fp := pinNode(t)
	b, _ := withBook(t)
	if err := fetch(url, fp); err != nil {
		t.Fatal(err)
	}
	old := b.Pin(fp)
	staged, err := st.StageIssue(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !b.Learn(fp, staged.SPKI, staged.Fingerprint) {
		t.Fatal("the next key was not new")
	}
	if err := fetch(url, fp); err != nil {
		t.Fatal("the old key is refused while the next one is only staged:", err)
	}
	if _, _, err := st.Activate(staged.SPKI, false, []string{"owner"}); err == nil {
		t.Fatal("activated without the acknowledgement")
	}
	if _, err := st.Ack(staged.SPKI, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Activate(staged.SPKI, false, []string{"owner"}); err != nil {
		t.Fatal(err)
	}
	if err := fetch(url, fp); err != nil {
		t.Fatal("the new key is refused after the switch:", err)
	}
	if p := b.Pin(fp); p.SPKI != staged.SPKI || p.NextSPKI != "" || p.SPKI == old.SPKI {
		t.Fatalf("not promoted: %+v", p)
	}
	// The old key is refused from now on: a book that only knows it.
	b2, _ := NewPinBook(context.Background(), &MemPinStore{M: map[string]tlsutil.Pin{fp: old}})
	SetPinBook(b2)
	if err := fetch(url, fp); err == nil {
		t.Fatal("a pin without the next key accepted the new key")
	}
}
