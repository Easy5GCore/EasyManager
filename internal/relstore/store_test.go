package relstore

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/release"

	"github.com/Easy5GCore/EasyManager/internal/relstore/relstoretest"
)

func newStore(t *testing.T) (*Store, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	dir := relTempDir(t)
	keys := filepath.Join(dir, "keys")
	if err := relstoretest.WriteKey(keys, "org", pub); err != nil {
		t.Fatal(err)
	}
	return &Store{Root: filepath.Join(dir, "releases"), KeysDir: keys}, priv
}

func TestSignedUploadListGetDelete(t *testing.T) {
	s, priv := newStore(t)
	tgz, sum := relstoretest.Build(relstoretest.Spec{Product: "easyims", Version: "1.2.0", Key: priv})
	e, err := s.Add(bytes.NewReader(tgz), int64(len(tgz)), "", nil, "", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != "ims-1.2.0" || e.Product != KindIMS || e.SignedBy != "org" || e.Pinned || e.SHA256 != sum {
		t.Fatalf("entry %+v", e)
	}
	l, _ := s.List("")
	if len(l) != 1 || l[0].ID != "ims-1.2.0" {
		t.Fatalf("list %+v", l)
	}
	f, _, err := s.Open("ims-1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := s.Add(bytes.NewReader(tgz), int64(len(tgz)), "", nil, "", ""); !errors.Is(err, release.ErrExists) {
		t.Fatalf("second upload: %v", err)
	}
	if err := s.Delete("ims-1.2.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("ims-1.2.0"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestRefusals(t *testing.T) {
	s, priv := newStore(t)
	unsigned, sum := relstoretest.Build(relstoretest.Spec{Product: "easydns", Version: "2.0.0"})
	if _, err := s.Add(bytes.NewReader(unsigned), 0, "", nil, "", ""); !errors.Is(err, release.ErrUnsigned) {
		t.Fatalf("unsigned without a pin: %v", err)
	}
	if _, err := s.Add(bytes.NewReader(unsigned), 0, strings.Repeat("0", 64), nil, "", ""); !errors.Is(err, release.ErrSHAMismatch) {
		t.Fatalf("wrong pin: %v", err)
	}
	e, err := s.Add(bytes.NewReader(unsigned), 0, strings.ToUpper(sum), nil, "dns", "")
	if err != nil || !e.Pinned || e.SignedBy != "" {
		t.Fatalf("pinned: %+v %v", e, err)
	}
	// signed by a key that is not trusted
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	bad, _ := relstoretest.Build(relstoretest.Spec{Product: "easydns", Version: "2.1.0", Key: other})
	if _, err := s.Add(bytes.NewReader(bad), 0, "", nil, "", ""); !errors.Is(err, release.ErrBadSignature) {
		t.Fatalf("untrusted key: %v", err)
	}
	// tampered file inside the tarball
	tam, _ := relstoretest.Build(relstoretest.Spec{Product: "easydns", Version: "2.2.0", Key: priv, Tamper: "install.sh"})
	if _, err := s.Add(bytes.NewReader(tam), 0, "", nil, "", ""); !errors.Is(err, release.ErrBadArchive) {
		t.Fatalf("tampered: %v", err)
	}
	// wrong product for the slot
	ok, _ := relstoretest.Build(relstoretest.Spec{Product: "easyims", Version: "3.0.0", Key: priv})
	if _, err := s.Add(bytes.NewReader(ok), 0, "", nil, "core", ""); err == nil {
		t.Fatal("a release for another product was accepted")
	}
	// unknown product
	unk, _ := relstoretest.Build(relstoretest.Spec{Product: "mystery", Version: "1.0.0", Key: priv})
	if _, err := s.Add(bytes.NewReader(unk), 0, "", nil, "", ""); !errors.Is(err, ErrUnknownProd) {
		t.Fatalf("unknown product: %v", err)
	}
	// too large
	s.MaxUpload = 10
	if _, err := s.Add(bytes.NewReader(ok), 0, "", nil, "", ""); !errors.Is(err, release.ErrTooLarge) {
		t.Fatalf("too large: %v", err)
	}
	// nothing half-stored
	l, _ := s.List("")
	if len(l) != 1 {
		t.Fatalf("store has %d releases after the refusals, want the one pinned", len(l))
	}
	if ents, _ := os.ReadDir(s.Root); len(ents) > 0 {
		for _, d := range ents {
			if strings.HasPrefix(d.Name(), ".stage-") {
				t.Fatalf("stage dir left behind: %s", d.Name())
			}
		}
	}
}

func TestManagerKeepsTree(t *testing.T) {
	s, priv := newStore(t)
	tgz, _ := relstoretest.Build(relstoretest.Spec{Product: "easymanager", Version: "0.9.0", Key: priv,
		Files: map[string]string{"install.sh": "#!/bin/sh\n", "VERSION": "0.9.0\n"}})
	if _, err := s.Add(bytes.NewReader(tgz), 0, "", nil, "manager", ""); err != nil {
		t.Fatal(err)
	}
	tree, err := s.Tree("manager-0.9.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(tree, "install.sh")); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("manager-0.9.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tree); !os.IsNotExist(err) {
		t.Fatal("tree not removed")
	}
}
