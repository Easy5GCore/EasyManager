package main

// easymanagerctl release: builds the manifest of a release tree and signs it. "make dist" runs "release manifest"
// over the tree it is about to tar, so every EasyManager release carries a release.json (EasyCore-HA's release
// format); "release sign" adds the detached ed25519 signature for a release that is published.

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/release"
)

const releaseUsage = `usage: easymanagerctl release <command>

  manifest --dir DIR --version V [--product easymanager] [--commit C] [--min-upgrade-from V] [--pair-order standby-first|active-first]
                     write DIR/release.json: every file under DIR with its sha256 and size
  sign --key FILE [--dir DIR]
                     write DIR/release.sig: the ed25519 signature of DIR/release.json (the key is a PEM PKCS#8 key,
                     or 32 or 64 bytes as hex or base64)`

func releaseCmd(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, releaseUsage)
		return errors.New("missing release command")
	}
	fl := flag.NewFlagSet("release "+args[0], flag.ContinueOnError)
	dir := fl.String("dir", ".", "the release tree")
	switch args[0] {
	case "manifest":
		ver := fl.String("version", "", "the version")
		prod := fl.String("product", "easymanager", "the product")
		commit := fl.String("commit", "", "the full commit")
		minFrom := fl.String("min-upgrade-from", "", "the oldest version that can upgrade to this one")
		order := fl.String("pair-order", "", "standby-first (default) or active-first")
		if err := fl.Parse(args[1:]); err != nil {
			return err
		}
		return writeManifest(*dir, *prod, *ver, *commit, *minFrom, *order)
	case "sign":
		key := fl.String("key", "", "the private key file")
		if err := fl.Parse(args[1:]); err != nil {
			return err
		}
		return signManifest(*dir, *key)
	}
	fmt.Fprintln(os.Stderr, releaseUsage)
	return fmt.Errorf("unknown release command %q", args[0])
}

func writeManifest(dir, product, version, commit, minFrom, order string) error {
	m := release.Manifest{Product: product, Version: version, Commit: commit, BuiltAt: time.Now().UTC().Truncate(time.Second),
		MinUpgradeFrom: minFrom, PairOrder: order, Offline: true}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == release.ManifestName || rel == release.SignatureName {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file: a release holds no links", rel)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		m.Files = append(m.Files, release.File{Path: rel, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))})
		return nil
	})
	if err != nil {
		return err
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	if err := m.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, release.ManifestName), append(b, '\n'), 0o644)
}

func signManifest(dir, keyFile string) error {
	if keyFile == "" {
		return errors.New("--key is required")
	}
	kb, err := os.ReadFile(keyFile)
	if err != nil {
		return err
	}
	priv, err := parsePrivateKey(kb)
	if err != nil {
		return err
	}
	mb, err := os.ReadFile(filepath.Join(dir, release.ManifestName))
	if err != nil {
		return err
	}
	if _, err := release.ParseManifest(mb); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, release.SignatureName), []byte(hex.EncodeToString(ed25519.Sign(priv, mb))+"\n"), 0o644)
}

func parsePrivateKey(b []byte) (ed25519.PrivateKey, error) {
	if blk, _ := pem.Decode(b); blk != nil {
		k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
		if err != nil {
			return nil, err
		}
		pk, ok := k.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("not an ed25519 key")
		}
		return pk, nil
	}
	s := strings.TrimSpace(string(b))
	for _, dec := range []func(string) ([]byte, error){hex.DecodeString, base64.StdEncoding.DecodeString} {
		if raw, err := dec(s); err == nil {
			switch len(raw) {
			case ed25519.SeedSize:
				return ed25519.NewKeyFromSeed(raw), nil
			case ed25519.PrivateKeySize:
				return ed25519.PrivateKey(raw), nil
			}
		}
	}
	return nil, errors.New("the key is not PEM, nor 32 or 64 bytes as hex or base64")
}
