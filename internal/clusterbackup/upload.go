package clusterbackup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// UploadTTL is how long an uploaded file waits to be inspected or imported.
const UploadTTL = time.Hour

// ErrTooLarge: the upload is larger than the limit.
var ErrTooLarge = errors.New("the upload is larger than the limit")

var upRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (s *Service) uploadPath(id string) string { return filepath.Join(s.d.Dir, ".upload-"+id) }

// Upload stores a backup file made elsewhere (still encrypted), to inspect or import. It returns the upload's id.
func (s *Service) Upload(r io.Reader, limit int64) (string, int64, error) {
	s.purgeUploads()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", 0, err
	}
	id := hex.EncodeToString(b)
	f, err := os.OpenFile(s.uploadPath(id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > limit {
		err = ErrTooLarge
	}
	if err == nil && n == 0 {
		err = inputf("the uploaded file is empty")
	}
	if err != nil {
		os.Remove(s.uploadPath(id))
		return "", 0, err
	}
	return id, n, nil
}

func (s *Service) purgeUploads() {
	ents, err := os.ReadDir(s.d.Dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), ".upload-") {
			continue
		}
		if fi, err := e.Info(); err == nil && s.d.Now().Sub(fi.ModTime()) > UploadTTL {
			os.Remove(filepath.Join(s.d.Dir, e.Name()))
		}
	}
}

// DiscardUpload removes an uploaded file.
func (s *Service) DiscardUpload(id string) { _ = s.removeUpload(id) }

func (s *Service) removeUpload(id string) error {
	if !upRe.MatchString(id) {
		return ErrNotFound
	}
	return os.Remove(s.uploadPath(id))
}

// InspectUpload inspects an uploaded file.
func (s *Service) InspectUpload(ctx context.Context, id, secret string) (*Inspection, error) {
	if !upRe.MatchString(id) {
		return nil, ErrNotFound
	}
	f, err := os.Open(s.uploadPath(id))
	if err != nil {
		return nil, ErrNotFound
	}
	defer f.Close()
	in, err := s.Inspect(ctx, f, secret)
	if err != nil {
		s.d.Audit(ctx, "backup.inspect", "upload", "failure", err.Error(), nil)
		return nil, err
	}
	s.d.Audit(ctx, "backup.inspect", "upload", "success", "", map[string]any{"cluster": in.Manifest.Cluster, "partial": in.Manifest.Partial})
	return in, nil
}

// Import verifies an uploaded backup and adds it to the stored backups (so it can be restored or downloaded). The file
// is kept as it is (its encryption is not changed).
func (s *Service) Import(ctx context.Context, upload, secret, by string) (*Entry, error) {
	if !upRe.MatchString(upload) {
		return nil, ErrNotFound
	}
	f, err := os.Open(s.uploadPath(upload))
	if err != nil {
		return nil, ErrNotFound
	}
	m, err := Verify(f, secret)
	f.Close()
	if err != nil {
		s.d.Audit(ctx, "backup.import", "upload", "failure", err.Error(), nil)
		return nil, err
	}
	id := FileID(m.Cluster, m.CreatedAt)
	if _, err := s.Get(id); err == nil {
		return nil, inputf("this backup is already stored (%s)", id)
	}
	if err := os.Rename(s.uploadPath(upload), s.path(id)); err != nil {
		return nil, err
	}
	sum, size, err := hashFile(s.path(id))
	if err != nil {
		return nil, err
	}
	enc := "passphrase"
	if strings.Contains(secret, "AGE-SECRET-KEY-") {
		enc = "age-key"
	}
	e := Entry{ID: id, File: id + Extension, Size: size, SHA256: sum, CreatedAt: m.CreatedAt, Cluster: m.Cluster, Trigger: "imported",
		Status: map[bool]string{true: "partial", false: "complete"}[m.Partial], Encryption: enc, Manager: m.ManagerVersion, CreatedBy: by, Parts: m.Public().Parts}
	if err := s.saveEntry(e); err != nil {
		return nil, err
	}
	s.d.Audit(ctx, "backup.import", id, "success", "", map[string]any{"size": size, "sha256": sum})
	s.notify()
	return &e, nil
}
