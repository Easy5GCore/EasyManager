package fleet

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

type fakeProduct struct {
	mu     sync.Mutex
	auth   []string
	paths  []string
	bodies []string
	lens   []int64
}

func productServer(t *testing.T, p *fakeProduct) (string, string) {
	t.Helper()
	srv := otherServer(t)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.auth = append(p.auth, r.Header.Get("Authorization"))
		p.paths = append(p.paths, r.Method+" "+r.URL.RequestURI())
		p.bodies = append(p.bodies, string(b))
		p.lens = append(p.lens, r.ContentLength)
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	return srv.URL, Fingerprint(srv.Certificate().Raw)
}

// The forwarder calls the product with EasyManager's owner token over the pinned certificate, with the request body
// streamed with its own length; a product EasyManager does not own is refused; a standby node is a node of its own.
func TestProductStreamUsesTheOwnerTokenAndThePin(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	f := newFakeCore(t)
	adopt(t, s, f)
	pa, pb := &fakeProduct{}, &fakeProduct{}
	ua, fa := productServer(t, pa)
	ub, fb := productServer(t, pb)
	s.mu.Lock()
	s.owners["ims"] = &ownState{product: "ims", token: "eims_tok", nodeURL: ua, nodePin: fa}
	s.learned["ims-a"] = learnedNode{base: ua, pin: fa}
	s.learned["ims-b"] = learnedNode{base: ub, pin: fb}
	s.mu.Unlock()

	body := strings.NewReader(`{"imsi":"1"}`)
	resp, tgt, err := s.ProductStream(ctx, "ims", "POST", "/api/v1/subscribers", "x=1", "application/json", int64(body.Len()), body)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != `{"ok":true}` || tgt.Node != "a" {
		t.Fatalf("answer %d %s %+v", resp.StatusCode, b, tgt)
	}
	if pa.auth[0] != "Bearer eims_tok" || pa.paths[0] != "POST /api/v1/subscribers?x=1" || pa.bodies[0] != `{"imsi":"1"}` || pa.lens[0] != 12 {
		t.Fatalf("the product got %+v %+v %+v %+v", pa.auth, pa.paths, pa.bodies, pa.lens)
	}
	// a named node
	resp, _, err = s.ProductStream(ctx, "ims-b", "GET", "/api/v1/system", "", "", -1, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(pb.paths) != 1 || pb.paths[0] != "GET /api/v1/system" {
		t.Fatalf("node b got %+v", pb.paths)
	}
	// a certificate that is not the pinned one is refused, and the token is not sent
	s.mu.Lock()
	s.learned["ims-b"] = learnedNode{base: ub, pin: fa}
	s.mu.Unlock()
	if _, _, err = s.ProductStream(ctx, "ims-b", "GET", "/api/v1/system", "", "", -1, nil); err == nil {
		t.Fatal("another certificate than the pin was accepted")
	}
	if len(pb.paths) != 1 {
		t.Fatal("a request reached a node with another certificate")
	}
	// not owned, and not a product
	var no *NotOwnedError
	if _, _, err = s.ProductStream(ctx, "dns", "GET", "/api/v1/status", "", "", -1, nil); !errors.As(err, &no) {
		t.Errorf("EasyDNS is not owned directly: %v", err)
	}
	var ie *InputError
	if _, _, err = s.ProductStream(ctx, "epdg", "GET", "/api/v1/status", "", "", -1, nil); !errors.As(err, &ie) {
		t.Errorf("the ePDG has its own forwarder: %v", err)
	}
}

func TestProductAPIPath(t *testing.T) {
	ok := map[string]string{"api/v1/a": "/api/v1/a", "a/b": "/api/v1/a/b", "/a": "/api/v1/a", "api/v1/ha/status": "/api/v1/ha/status"}
	for in, want := range ok {
		if got, o := ProductAPIPath("GET", in); !o || got != want {
			t.Errorf("%q -> %q %v", in, got, o)
		}
	}
	for _, in := range []string{"", "owner", "api/v1/owner", "owner/sso", "api/v1/owner/x", "../x", "a/../b", "a//b", "api/v1//owner", "a?b", "a#b", "a\\b", "a%2eb", "a\nb"} {
		if got, o := ProductAPIPath("GET", in); o {
			t.Errorf("%q was accepted as %q", in, got)
		}
	}
	if _, o := ProductAPIPath("CONNECT", "a"); o {
		t.Error("CONNECT")
	}
	for _, p := range []string{"/api/v1/backups/full", "/api/v1/backup/settings", "/api/v1/secrets", "/api/v1/service-accounts/1", "/api/v1/users"} {
		if !ProductSensitiveRead(p) {
			t.Errorf("%s is a sensitive read", p)
		}
	}
	for _, p := range []string{"/api/v1/status", "/api/v1/backupsx", "/api/v1/subscribers"} {
		if ProductSensitiveRead(p) {
			t.Errorf("%s is not", p)
		}
	}
}
