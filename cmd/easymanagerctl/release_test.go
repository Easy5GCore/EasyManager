package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/relstore"
	"github.com/Easy5GCore/EasyManager/internal/relstore/relstoretest"
)

// make dist writes release.json, a key signs it, and the release store accepts exactly that tarball.
func TestManifestAndSignatureAreWhatTheStoreAccepts(t *testing.T) {
	dir := relTempDir(t)
	tree := filepath.Join(dir, "tree")
	for n, c := range map[string]string{"install.sh": "#!/bin/sh\n", "VERSION": "0.9.0\n", "bin/easymanager-api": "x"} {
		p := filepath.Join(tree, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	keyFile := filepath.Join(dir, "k.hex")
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(priv.Seed())), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := releaseCmd([]string{"manifest", "--dir", tree, "--version", "0.9.0", "--commit", "0123456789abcdef0123456789abcdef01234567"}); err != nil {
		t.Fatal(err)
	}
	if err := releaseCmd([]string{"sign", "--dir", tree, "--key", keyFile}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	_ = filepath.WalkDir(tree, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(tree, p)
		_ = tw.WriteHeader(&tar.Header{Name: rel, Mode: 0o755, Size: int64(len(b))})
		_, _ = tw.Write(b)
		return nil
	})
	tw.Close()
	zw.Close()
	keys := filepath.Join(dir, "keys")
	if err := relstoretest.WriteKey(keys, "rel", pub); err != nil {
		t.Fatal(err)
	}
	st := &relstore.Store{Root: filepath.Join(dir, "store"), KeysDir: keys}
	e, err := st.Add(bytes.NewReader(buf.Bytes()), int64(buf.Len()), "", nil, relstore.KindManager, "t")
	if err != nil {
		t.Fatalf("the store refused a release made by the helper: %v", err)
	}
	if e.Version != "0.9.0" || e.SignedBy == "" {
		t.Fatalf("%+v", e)
	}
	if err := releaseCmd([]string{"sign", "--dir", tree}); err == nil {
		t.Fatal("signing without a key")
	}
	if err := releaseCmd([]string{"nope"}); err == nil {
		t.Fatal("unknown command")
	}
}
