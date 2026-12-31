// Package clusterbackup makes, stores, inspects and restores the unified
// cluster backup (docs/design/architecture.md section 9): one age-encrypted
// file holding every product's own full backup (taken from its active node
// through its API with EasyManager's owner token), the ePDG nodes' backups
// and EasyManager's own database, with a manifest that carries the cluster
// plan and a SHA-256 of every part.
package clusterbackup

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
)

// FormatVersion is the version of the file format (manifest.json's "format_version"); a reader refuses a newer one.
const FormatVersion = 1

// Format is the manifest's "format" value.
const Format = "easycore-backup"

// Extension is the backup file's extension.
const Extension = ".easycore-backup"

// ManifestName is the first entry of the tar.
const ManifestName = "manifest.json"

// Part kinds (the file names are parts/<kind>.backup, parts/epdg-a.backup).
const (
	KindCore    = "core"
	KindIMS     = "ims"
	KindDNS     = "dns"
	KindEpdgA   = "epdg-a"
	KindEpdgB   = "epdg-b"
	KindAgwA    = "agw-a"
	KindAgwB    = "agw-b"
	KindManager = "easymanager"
)

// IsNodePart reports a part taken from one node of a kit-based pair (the ePDG and the Wi-Fi gateway): its node's
// backup streams in one answer and is restored with the kit's restore call.
func IsNodePart(kind string) bool {
	return kind == KindEpdgA || kind == KindEpdgB || kind == KindAgwA || kind == KindAgwB
}

// IsAgwPart reports a Wi-Fi gateway node's part.
func IsAgwPart(kind string) bool { return kind == KindAgwA || kind == KindAgwB }

// planHas reports a pair of the kind with nodes in the plan.
func planHas(plan Plan, kind string) bool {
	for _, p := range plan.Pairs {
		if p.Kind == kind && len(p.Nodes) > 0 {
			return true
		}
	}
	return false
}

// PartKinds are the parts a backup of the plan takes: every part, the Wi-Fi gateway's only when the cluster has one
// (a cluster without it keeps complete backups).
func PartKinds(plan Plan) []string {
	out := make([]string, 0, len(AllKinds))
	for _, k := range AllKinds {
		if IsAgwPart(k) && !planHas(plan, "agw") {
			continue
		}
		out = append(out, k)
	}
	return out
}

// AllKinds are the parts in the order they are made. The restore order is RestoreOrder.
var AllKinds = []string{KindDNS, KindCore, KindIMS, KindEpdgA, KindEpdgB, KindAgwA, KindAgwB, KindManager}

// PartFile is the tar entry name of a part.
func PartFile(kind string) string {
	if kind == KindManager {
		return "parts/easymanager.sql.gz"
	}
	return "parts/" + kind + ".backup"
}

// Part statuses.
const (
	PartOK      = "ok"
	PartFailed  = "failed"
	PartSkipped = "skipped"
)

// Part is one entry of the manifest.
type Part struct {
	Kind    string `json:"kind" enum:"core,ims,dns,epdg-a,epdg-b,agw-a,agw-b,easymanager" doc:"What the part is: a product's pair (taken from its active node), one ePDG or Wi-Fi gateway node, or EasyManager's own database"`
	Product string `json:"product" example:"EasyOpen5GS" doc:"The product's name"`
	Node    string `json:"node,omitempty" required:"false" enum:",a,b" doc:"The node the part was taken from"`
	// Hostname is the node's host name when the part was taken (a restore onto it types it to confirm).
	Hostname string `json:"hostname,omitempty" required:"false"`
	File     string `json:"file,omitempty" required:"false" example:"parts/core.backup" doc:"The part's entry in the file; empty when the part is not in it"`
	Status   string `json:"status" enum:"ok,failed,skipped" doc:"ok: in the file; failed: the product was owned and reachable but did not make it; skipped: not part of the cluster, not owned, or not reachable"`
	Error    string `json:"error,omitempty" required:"false" doc:"Why the part is not in the file"`
	Size     int64  `json:"size" doc:"The part's size in bytes"`
	SHA256   string `json:"sha256,omitempty" required:"false" doc:"SHA-256 of the part as it is in the file"`
	// ProductVersion is the version of the product that made it; FormatVersion is the product's own backup format version (0: unknown).
	ProductVersion string `json:"product_version,omitempty" required:"false" doc:"The product version that made the part"`
	ProductFormat  int    `json:"product_format_version,omitempty" required:"false" doc:"The product's own backup format version (0: not known)"`
	// Passphrase opens the product's own backup inside the part (random per part). It is in the manifest only inside
	// the age envelope and is dropped from everything the API shows (Public).
	Passphrase string `json:"passphrase,omitempty" required:"false" doc:"Only in the file itself; never served"`
}

// PlanNode is one node of the plan.
type PlanNode struct {
	Letter     string `json:"letter" enum:"a,b"`
	Hostname   string `json:"hostname"`
	Management string `json:"management,omitempty" required:"false"`
	Transit    string `json:"transit,omitempty" required:"false"`
	Loopback   string `json:"loopback,omitempty" required:"false" doc:"The node's own loopback /32 (service address)"`
	Version    string `json:"version,omitempty" required:"false" doc:"The product version the node ran"`
}

// PlanPair is one pair of the plan.
type PlanPair struct {
	Kind    string     `json:"kind" enum:"core,ims,epdg,dns,agw"`
	Product string     `json:"product"`
	Name    string     `json:"name,omitempty" required:"false"`
	Paired  bool       `json:"paired"`
	Active  string     `json:"active,omitempty" required:"false" enum:",a,b"`
	Owned   bool       `json:"owned" doc:"EasyManager held the product's owner token (the ePDG: of both nodes)"`
	Nodes   []PlanNode `json:"nodes"`
}

// Plan is the cluster as the backup saw it, in a shape the Deploy phase (P4) consumes: the pairs and nodes with names,
// letters and management, transit and service addresses and the product versions. Each product's own part holds its
// full configuration (PLMNs, IMS domains, subscribers); EasyManager does not copy that into the plan.
type Plan struct {
	Name    string     `json:"name" example:"EASYOPEN5GS-00101" doc:"The cluster's name"`
	Mode    string     `json:"mode" enum:"l3,l2,"`
	Pairs   []PlanPair `json:"pairs"`
	Manager PlanNode   `json:"manager" doc:"EasyManager's own node"`
}

// Manifest is manifest.json.
type Manifest struct {
	Format         string    `json:"format" example:"easycore-backup"`
	FormatVersion  int       `json:"format_version" example:"1"`
	Cluster        string    `json:"cluster" doc:"The cluster's name"`
	CreatedAt      time.Time `json:"created_at"`
	ManagerVersion string    `json:"easymanager_version"`
	Trigger        string    `json:"trigger" enum:"manual,scheduled"`
	Plan           Plan      `json:"plan"`
	Parts          []Part    `json:"parts"`
	Partial        bool      `json:"partial" doc:"At least one part is not in the file: the backup is partial and says which and why"`
}

// Public is a copy without the per-part passphrases (what the API and the stored index show).
func (m Manifest) Public() Manifest {
	out := m
	out.Parts = make([]Part, len(m.Parts))
	copy(out.Parts, m.Parts)
	for i := range out.Parts {
		out.Parts[i].Passphrase = ""
	}
	return out
}

// Part returns the part of a kind.
func (m *Manifest) Part(kind string) *Part {
	for i := range m.Parts {
		if m.Parts[i].Kind == kind {
			return &m.Parts[i]
		}
	}
	return nil
}

// WorkFactor is the scrypt work factor of a passphrase-encrypted file (0: age's default). Tests lower it.
var WorkFactor = 0

// ParseRecipient reads an age public key: a hybrid post-quantum key (age1pq1..., from `age-keygen -pq`) or, still, a
// classic X25519 key (age1..., from older age-keygen).
func ParseRecipient(s string) (age.Recipient, error) {
	s = strings.TrimSpace(s)
	if r, err := age.ParseHybridRecipient(s); err == nil {
		return r, nil
	}
	//lint:ignore SA1019 keys made by older age-keygen are still accepted
	r, err := age.ParseX25519Recipient(s)
	if err != nil {
		return nil, errors.New("not an age public key (age1...)")
	}
	return r, nil
}

// Sealer says how a file is encrypted: a passphrase (scrypt), or an age public key (X25519, for scheduled runs).
type Sealer struct {
	Passphrase string
	Recipient  string
}

func (s Sealer) recipient() (age.Recipient, error) {
	switch {
	case s.Recipient != "":
		return ParseRecipient(s.Recipient)
	case s.Passphrase != "":
		r, err := age.NewScryptRecipient(s.Passphrase)
		if err != nil {
			return nil, err
		}
		if WorkFactor > 0 {
			r.SetWorkFactor(WorkFactor)
		}
		return r, nil
	}
	return nil, errors.New("give a passphrase or an age public key")
}

// StagedPart is a part's bytes on disk, to be written into the file.
type StagedPart struct {
	Part Part
	Path string
}

// Write writes the encrypted file: the manifest first (with the sizes and SHA-256 of the staged parts filled in), then
// the parts that are in it.
func Write(w io.Writer, seal Sealer, m Manifest, staged []StagedPart) (*Manifest, error) {
	rcpt, err := seal.recipient()
	if err != nil {
		return nil, err
	}
	m.Format, m.FormatVersion = Format, FormatVersion
	byKind := map[string]string{}
	for _, sp := range staged {
		byKind[sp.Part.Kind] = sp.Path
	}
	for i := range m.Parts {
		p := &m.Parts[i]
		path, ok := byKind[p.Kind]
		if !ok || p.Status != PartOK {
			p.File, p.Size, p.SHA256 = "", 0, ""
			if p.Status == PartOK {
				p.Status, p.Error = PartFailed, "the part's data is missing"
			}
			continue
		}
		sum, n, err := hashFile(path)
		if err != nil {
			return nil, err
		}
		p.File, p.Size, p.SHA256 = PartFile(p.Kind), n, sum
	}
	m.Partial = false
	for _, p := range m.Parts {
		if p.Status != PartOK {
			m.Partial = true
		}
	}
	mj, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	aw, err := age.Encrypt(w, rcpt)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(aw)
	if err := tw.WriteHeader(&tar.Header{Name: ManifestName, Mode: 0o600, Size: int64(len(mj)), ModTime: m.CreatedAt}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(mj); err != nil {
		return nil, err
	}
	for _, p := range m.Parts {
		if p.File == "" {
			continue
		}
		f, err := os.Open(byKind[p.Kind])
		if err != nil {
			return nil, err
		}
		err = tw.WriteHeader(&tar.Header{Name: p.File, Mode: 0o600, Size: p.Size, ModTime: m.CreatedAt})
		if err == nil {
			_, err = io.Copy(tw, f)
		}
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := aw.Close(); err != nil {
		return nil, err
	}
	return &m, nil
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// ErrWrongSecret: the passphrase or key does not open the file.
var ErrWrongSecret = errors.New("the passphrase or private key does not open this backup")

// identities builds the age identities for a secret: an age secret key (or an identity file's text), else a passphrase.
func identities(secret string) ([]age.Identity, error) {
	t := strings.TrimSpace(secret)
	if t == "" {
		return nil, ErrWrongSecret
	}
	if strings.Contains(t, "AGE-SECRET-KEY-") {
		ids, err := age.ParseIdentities(strings.NewReader(t))
		if err != nil {
			return nil, fmt.Errorf("the age private key is not valid: %w", err)
		}
		return ids, nil
	}
	id, err := age.NewScryptIdentity(secret)
	if err != nil {
		return nil, err
	}
	id.SetMaxWorkFactor(22)
	return []age.Identity{id}, nil
}

// Reader reads an opened backup file in order.
type Reader struct {
	tr       *tar.Reader
	manifest Manifest
}

// Open decrypts r and reads the manifest. A wrong secret is ErrWrongSecret.
func Open(r io.Reader, secret string) (*Reader, error) {
	ids, err := identities(secret)
	if err != nil {
		return nil, err
	}
	dr, err := age.Decrypt(r, ids...)
	if err != nil {
		var nm *age.NoIdentityMatchError
		if errors.As(err, &nm) || strings.Contains(err.Error(), "incorrect passphrase") || strings.Contains(err.Error(), "no identity matched") {
			return nil, ErrWrongSecret
		}
		return nil, fmt.Errorf("this is not an EasyCore backup file: %w", err)
	}
	tr := tar.NewReader(dr)
	h, err := tr.Next()
	if err != nil || h.Name != ManifestName {
		return nil, errors.New("this is not an EasyCore backup file (no manifest)")
	}
	raw, err := io.ReadAll(io.LimitReader(tr, 8<<20))
	if err != nil {
		return nil, err
	}
	rd := &Reader{tr: tr}
	if err := json.Unmarshal(raw, &rd.manifest); err != nil {
		return nil, fmt.Errorf("the manifest is not valid: %w", err)
	}
	if rd.manifest.Format != Format {
		return nil, errors.New("this is not an EasyCore backup file")
	}
	if rd.manifest.FormatVersion > FormatVersion {
		return nil, fmt.Errorf("this backup uses file format %d; this EasyManager reads up to %d: upgrade EasyManager", rd.manifest.FormatVersion, FormatVersion)
	}
	return rd, nil
}

// Manifest is the manifest (with the per-part passphrases: do not serve it, use Public).
func (r *Reader) Manifest() Manifest { return r.manifest }

// Next returns the next part entry; io.EOF at the end.
func (r *Reader) Next() (string, io.Reader, error) {
	h, err := r.tr.Next()
	if err != nil {
		return "", nil, err
	}
	return h.Name, r.tr, nil
}

// Verify decrypts the whole file and checks every part's size and SHA-256 against the manifest. It returns the manifest.
func Verify(r io.Reader, secret string) (*Manifest, error) {
	rd, err := Open(r, secret)
	if err != nil {
		return nil, err
	}
	if _, err := rd.drain(nil, ""); err != nil {
		return nil, err
	}
	m := rd.manifest
	return &m, nil
}

// Extract decrypts the file, verifies every part and writes the wanted parts (kinds; none: all) into dir (0600). It
// returns the manifest and each written part's path by kind.
func Extract(r io.Reader, secret string, kinds []string, dir string) (*Manifest, map[string]string, error) {
	rd, err := Open(r, secret)
	if err != nil {
		return nil, nil, err
	}
	paths, err := rd.drain(kinds, dir)
	if err != nil {
		return nil, nil, err
	}
	m := rd.manifest
	return &m, paths, nil
}

func (r *Reader) drain(kinds []string, dir string) (map[string]string, error) {
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	byFile := map[string]*Part{}
	for i := range r.manifest.Parts {
		if p := &r.manifest.Parts[i]; p.File != "" {
			byFile[p.File] = p
		}
	}
	seen := map[string]bool{}
	out := map[string]string{}
	for {
		name, body, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading the backup: %w", err)
		}
		p := byFile[name]
		if p == nil {
			return nil, fmt.Errorf("the backup holds %q, which its manifest does not list", name)
		}
		h := sha256.New()
		var dst io.Writer = h
		var f *os.File
		if dir != "" && (len(want) == 0 || want[p.Kind]) {
			path := filepath.Join(dir, filepath.Base(name))
			if f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err != nil {
				return nil, err
			}
			dst = io.MultiWriter(h, f)
			out[p.Kind] = path
		}
		n, err := io.Copy(dst, body)
		if f != nil {
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", name, err)
		}
		if n != p.Size || hex.EncodeToString(h.Sum(nil)) != p.SHA256 {
			return nil, fmt.Errorf("the part %s does not match its checksum in the manifest: the file is damaged or was changed", name)
		}
		seen[name] = true
	}
	for f := range byFile {
		if !seen[f] {
			return nil, fmt.Errorf("the part %s is listed in the manifest but missing from the file", f)
		}
	}
	return out, nil
}
