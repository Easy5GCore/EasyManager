// Package relstoretest builds release tarballs for tests: a release.json over the given files, optionally signed.
package relstoretest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/release"
)

// Spec describes a release to build.
type Spec struct {
	Product, Version string
	Files            map[string]string
	// Key signs release.json into release.sig inside the tarball; nil: unsigned.
	Key ed25519.PrivateKey
	// Tamper changes this file's content after the manifest was made (a tampered tarball).
	Tamper string
	// MinUpgradeFrom and PairOrder go into the manifest.
	MinUpgradeFrom, PairOrder string
}

// Build returns the gzip tarball and its sha256.
func Build(s Spec) ([]byte, string) {
	if s.Files == nil {
		s.Files = map[string]string{"install.sh": "#!/bin/sh\n"}
	}
	m := release.Manifest{Product: s.Product, Version: s.Version, BuiltAt: time.Unix(1700000000, 0).UTC(), Offline: true,
		MinUpgradeFrom: s.MinUpgradeFrom, PairOrder: s.PairOrder}
	names := make([]string, 0, len(s.Files))
	for n := range s.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		sum := sha256.Sum256([]byte(s.Files[n]))
		m.Files = append(m.Files, release.File{Path: n, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(s.Files[n]))})
	}
	mb, _ := json.Marshal(m)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	put := func(n, c string) {
		_ = tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(c)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(c))
	}
	put(release.ManifestName, string(mb))
	if s.Key != nil {
		put(release.SignatureName, string(ed25519.Sign(s.Key, mb)))
	}
	for _, n := range names {
		c := s.Files[n]
		if n == s.Tamper {
			c += "tampered"
		}
		put(n, c)
	}
	_ = tw.Close()
	_ = zw.Close()
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

// WriteKey writes the public key as <dir>/<name>.pub (hex), the form the keyring reads.
func WriteKey(dir, name string, pub ed25519.PublicKey) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name+".pub"), []byte(hex.EncodeToString(pub)+"\n"), 0o644)
}
