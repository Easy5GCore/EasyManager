// Package relstore is EasyManager's release store: the verified release tarballs of every product (the packet core,
// EasyIMS, EasyDNS, the ePDG bundle and EasyManager itself) that the cluster upgrade pushes to the nodes.
//
// An upload is checked with release.Stage against EasyManager's keyring (an ed25519 signature over release.json), or
// against a sha256 the caller pinned (a build EasyManager or the operator made). The tarball is kept as it was
// uploaded (the nodes verify it again themselves) beside a small metadata file; the unpacked tree is kept only for
// EasyManager's own releases, which its own installer runs from.
//
//	<root>/<kind>/<version>.tar.gz   the upload
//	<root>/<kind>/<version>.json     what was verified (id, sha256, signer, manifest)
//	<root>/manager/<version>/        the unpacked tree (EasyManager only)
package relstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/release"
)

// Product kinds of the store (the cluster's own names).
const (
	KindCore    = "core"
	KindIMS     = "ims"
	KindDNS     = "dns"
	KindEPDG    = "epdg"
	KindManager = "manager"
)

// Kinds are the products a release can be for.
var Kinds = []string{KindCore, KindIMS, KindDNS, KindEPDG, KindManager}

// Errors the API maps to its answers.
var (
	ErrNotFound     = errors.New("no such release in the store")
	ErrWrongProduct = errors.New("this release is for another product")
	ErrUnknownProd  = errors.New("the release is for a product EasyManager does not know")
	ErrInUse        = errors.New("this release is being pushed by a running upgrade")
)

// KindOf maps the product name in a release manifest to the cluster's kind.
func KindOf(product string) (string, error) {
	switch strings.ToLower(product) {
	case "core", "easyopen5gs", "easyopen5gs-core":
		return KindCore, nil
	case "ims", "easyims":
		return KindIMS, nil
	case "dns", "easydns":
		return KindDNS, nil
	case "epdg", "easycore-epdg", "easyepdg":
		return KindEPDG, nil
	case "manager", "easymanager":
		return KindManager, nil
	}
	return "", fmt.Errorf("%w: %q", ErrUnknownProd, product)
}

// Release is one stored release.
type Release struct {
	ID         string            `json:"id" example:"core-1.4.0" doc:"The release's id: <product>-<version>"`
	Product    string            `json:"product" enum:"core,ims,dns,epdg,manager" doc:"The product the release is for"`
	Version    string            `json:"version" example:"1.4.0"`
	SHA256     string            `json:"sha256" doc:"The tarball's SHA-256: the nodes check it again"`
	Size       int64             `json:"size" doc:"The tarball's size in bytes"`
	SignedBy   string            `json:"signed_by,omitempty" required:"false" doc:"The name of the trusted key whose signature the release carries"`
	Pinned     bool              `json:"pinned" doc:"Accepted unsigned, on a SHA-256 the uploader pinned"`
	UploadedAt time.Time         `json:"uploaded_at"`
	UploadedBy string            `json:"uploaded_by,omitempty" required:"false"`
	Manifest   *release.Manifest `json:"manifest" doc:"release.json: files, minimum version to upgrade from, pair order, schema range"`
}

// Store is the release store.
type Store struct {
	Root string
	// KeysDir holds the trusted ed25519 public keys (*.pub), read at every upload.
	KeysDir string
	// MaxUpload caps an upload (default release.DefaultMaxUpload).
	MaxUpload int64
	Limits    release.Limits
	Now       func() time.Time
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// ID is the id of a version of a kind.
func ID(kind, version string) string { return kind + "-" + version }

// Keys is the keyring the store checks signatures against.
func (s *Store) Keys() (*release.Keyring, error) { return release.LoadDir(s.KeysDir) }

// Add receives a release from r, verifies it and stores it. pinnedSHA is the sha256 the caller vouches for (an
// unsigned release is refused without it); sig is a detached signature when the tarball carries none. want, when not
// empty, is the kind the release must be for (a mismatch is refused).
func (s *Store) Add(r io.Reader, contentLength int64, pinnedSHA string, sig []byte, want, by string) (*Release, error) {
	keys, err := s.Keys()
	if err != nil {
		return nil, err
	}
	incoming := filepath.Join(s.Root, ".incoming")
	rcv, err := release.Receive(r, incoming, s.MaxUpload, contentLength)
	if err != nil {
		return nil, err
	}
	defer os.Remove(rcv.Path)
	tmp, err := os.MkdirTemp(s.Root, ".stage-")
	if err != nil {
		return nil, err
	}
	defer removeAll(tmp)
	st, err := release.Stage(rcv, tmp, release.Policy{Keys: keys, PinnedSHA256: strings.ToLower(pinnedSHA), Signature: sig}, s.Limits)
	if err != nil {
		return nil, err
	}
	kind, err := KindOf(st.Manifest.Product)
	if err != nil {
		return nil, err
	}
	if want != "" && want != kind {
		return nil, fmt.Errorf("this release is for %s, not %s: %w", kind, want, ErrWrongProduct)
	}
	dir := filepath.Join(s.Root, kind)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	base := filepath.Join(dir, st.Manifest.Version)
	if _, err := os.Lstat(base + ".json"); err == nil {
		return nil, release.ErrExists
	}
	e := &Release{ID: ID(kind, st.Manifest.Version), Product: kind, Version: st.Manifest.Version, SHA256: st.SHA256, Size: rcv.Size,
		SignedBy: st.SignedBy, Pinned: st.Pinned, UploadedAt: s.now(), UploadedBy: by, Manifest: st.Manifest}
	if err := os.Rename(rcv.Path, base+".tar.gz"); err != nil {
		return nil, err
	}
	if kind == KindManager {
		if err := moveTree(st.Dir, base); err != nil {
			os.Remove(base + ".tar.gz")
			return nil, err
		}
	}
	b, _ := json.MarshalIndent(e, "", "  ")
	if err := writeAtomic(base+".json", append(b, '\n')); err != nil {
		os.Remove(base + ".tar.gz")
		return nil, err
	}
	return e, nil
}

// List is every stored release of kind (all when empty), newest version first.
func (s *Store) List(kind string) ([]Release, error) {
	kinds := Kinds
	if kind != "" {
		kinds = []string{kind}
	}
	out := []Release{}
	for _, k := range kinds {
		ents, err := os.ReadDir(filepath.Join(s.Root, k))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, d := range ents {
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
				continue
			}
			e, err := readEntry(filepath.Join(s.Root, k, d.Name()))
			if err != nil {
				continue
			}
			out = append(out, *e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Product != out[j].Product {
			return out[i].Product < out[j].Product
		}
		return release.Compare(out[i].Version, out[j].Version) > 0
	})
	return out, nil
}

func readEntry(p string) (*Release, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var e Release
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, err
	}
	return &e, nil
}

// split turns an id into its kind and version.
func split(id string) (kind, version string, err error) {
	for _, k := range Kinds {
		if strings.HasPrefix(id, k+"-") {
			v := strings.TrimPrefix(id, k+"-")
			if release.ValidVersion(v) == nil {
				return k, v, nil
			}
		}
	}
	return "", "", ErrNotFound
}

// Get is a stored release by id.
func (s *Store) Get(id string) (*Release, error) {
	k, v, err := split(id)
	if err != nil {
		return nil, err
	}
	e, err := readEntry(filepath.Join(s.Root, k, v+".json"))
	if err != nil {
		return nil, ErrNotFound
	}
	return e, nil
}

// Find is the stored release of kind at version.
func (s *Store) Find(kind, version string) (*Release, error) { return s.Get(ID(kind, version)) }

// Open opens the stored tarball of id.
func (s *Store) Open(id string) (*os.File, *Release, error) {
	e, err := s.Get(id)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(filepath.Join(s.Root, e.Product, e.Version+".tar.gz"))
	if err != nil {
		return nil, nil, ErrNotFound
	}
	return f, e, nil
}

// Tree is the unpacked tree of an EasyManager release (the installer's directory).
func (s *Store) Tree(id string) (string, error) {
	e, err := s.Get(id)
	if err != nil {
		return "", err
	}
	if e.Product != KindManager {
		return "", errors.New("only EasyManager releases are kept unpacked")
	}
	return filepath.Join(s.Root, e.Product, e.Version), nil
}

// Delete removes a stored release.
func (s *Store) Delete(id string) error {
	e, err := s.Get(id)
	if err != nil {
		return err
	}
	base := filepath.Join(s.Root, e.Product, e.Version)
	if e.Product == KindManager {
		removeAll(base)
	}
	if err := os.Remove(base + ".tar.gz"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Remove(base + ".json")
}

func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// removeAll deletes a tree whose directories release.Stage made read-only.
func removeAll(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o755)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}

// moveTree moves a staged, read-only tree into another directory. Moving a directory to a new parent
// rewrites its "..", which needs write permission on the directory itself unless the caller is root, and
// the EasyManager API runs as its own user: open the top directory for the move, then close it again.
func moveTree(from, to string) error {
	if err := os.Chmod(from, 0o755); err != nil {
		return err
	}
	if err := os.Rename(from, to); err != nil {
		_ = os.Chmod(from, 0o555)
		return err
	}
	return os.Chmod(to, 0o555)
}
