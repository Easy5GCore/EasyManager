package clusterbackup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Client calls one product node with EasyManager's owner token (the fleet package implements it over a pinned TLS client).
type Client interface {
	// JSON sends in (if any) as JSON and decodes a 2xx answer into out (if any). A non-2xx answer is an *HTTPError.
	JSON(ctx context.Context, method, path string, header http.Header, in, out any) error
	// Raw sends a request with any body and returns the response (the caller closes it); the status is the node's.
	Raw(ctx context.Context, method, path, contentType string, body io.Reader) (*http.Response, error)
}

// Resolver finds the node to call for a part kind: the pair's active node (core, ims, dns) or one ePDG node.
type Resolver interface {
	Resolve(ctx context.Context, kind string) (Client, Target, error)
}

// Target is the node a part is taken from or restored onto.
type Target struct {
	Product  string
	Node     string // a or b
	Hostname string
	Version  string
}

// SkipError: a part cannot be made, because the product is not part of the cluster, EasyManager does not own it, or it
// cannot be reached. The backup goes on without it and says so.
type SkipError struct{ Reason string }

func (e *SkipError) Error() string { return e.Reason }

// Skip returns a SkipError.
func Skip(format string, a ...any) error { return &SkipError{fmt.Sprintf(format, a...)} }

// HTTPError is a product's error answer.
type HTTPError struct {
	Status int
	Detail string
}

func (e *HTTPError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("the product answered %d", e.Status)
	}
	return fmt.Sprintf("the product answered %d: %s", e.Status, e.Detail)
}

// StatusOf answers a Response as an error when it is not 2xx.
func StatusOf(resp *http.Response) error {
	if resp.StatusCode/100 == 2 {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var p struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(b, &p)
	if p.Detail == "" {
		p.Detail = strings.TrimSpace(string(b))
	}
	if len(p.Detail) > 300 {
		p.Detail = p.Detail[:300]
	}
	return &HTTPError{Status: resp.StatusCode, Detail: p.Detail}
}

// Names of the products by part kind.
func productOf(kind string) string {
	switch kind {
	case KindCore:
		return "EasyOpen5GS"
	case KindIMS:
		return "EasyIMS"
	case KindDNS:
		return "EasyDNS"
	case KindEpdgA, KindEpdgB:
		return "EasyCore-ePDG"
	case KindAgwA, KindAgwB:
		return "EasyAGW"
	}
	return "EasyManager"
}

// jobState is the part of a product job the waiters read (EasyOpen5GS, EasyIMS and EasyDNS answer status; the ePDG state).
type jobState struct {
	Status     string          `json:"status"`
	State      string          `json:"state"`
	FinishedAt *time.Time      `json:"finished_at"`
	Error      string          `json:"error"`
	Result     json.RawMessage `json:"result"`
	Steps      []struct {
		Error string `json:"error"`
	} `json:"steps"`
}

func (j jobState) done() (bool, error) {
	switch j.Status + j.State {
	case "succeeded", "done":
		return true, nil
	case "failed", "rolled_back", "partial":
		return true, j.err("the product's job " + j.Status)
	}
	return false, nil
}

func (j jobState) err(def string) error {
	msg := j.Error
	for _, s := range j.Steps {
		if msg == "" {
			msg = s.Error
		}
	}
	if msg == "" {
		msg = def
	}
	return errors.New(msg)
}

// Poller sets how the waiters poll (tests make it fast).
type Poller struct {
	Every   time.Duration
	Timeout time.Duration
	// Tolerate is how long a node may be unreachable in a row (it restarts its services during a restore).
	Tolerate time.Duration
}

func (p Poller) every() time.Duration {
	if p.Every <= 0 {
		return 2 * time.Second
	}
	return p.Every
}

func (p Poller) timeout() time.Duration {
	if p.Timeout <= 0 {
		return 30 * time.Minute
	}
	return p.Timeout
}

func (p Poller) tolerate() time.Duration {
	if p.Tolerate <= 0 {
		return 5 * time.Minute
	}
	return p.Tolerate
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// waitJob polls a product job (path is /jobs/<id>) until it ends. It returns the final state.
func waitJob(ctx context.Context, c Client, path string, p Poller) (*jobState, error) {
	ctx, cancel := context.WithTimeout(ctx, p.timeout())
	defer cancel()
	var downSince time.Time
	for {
		var j jobState
		err := c.JSON(ctx, http.MethodGet, path, nil, nil, &j)
		var he *HTTPError
		switch {
		case err == nil:
			downSince = time.Time{}
			if ok, jerr := j.done(); ok {
				return &j, jerr
			}
		case errors.As(err, &he) && he.Status/100 == 4:
			return nil, err
		default:
			if ctx.Err() != nil {
				return nil, fmt.Errorf("waiting for the product's job: %w", ctx.Err())
			}
			if downSince.IsZero() {
				downSince = time.Now()
			} else if time.Since(downSince) > p.tolerate() {
				return nil, err
			}
		}
		if err := sleep(ctx, p.every()); err != nil {
			return nil, fmt.Errorf("waiting for the product's job: %w", err)
		}
	}
}

// ProductBackup is what taking one product part yields.
type ProductBackup struct {
	Path          string
	ProductFormat int
	Version       string
}

// takeFull makes a full backup of a core, IMS or DNS node with passphrase, downloads it to path, checks its SHA-256 and
// removes the product's own stored copy (its passphrase is not kept anywhere else).
func takeFull(ctx context.Context, c Client, pass, path string, p Poller) (*ProductBackup, error) {
	var started struct {
		JobID uint64 `json:"job_id"`
	}
	if err := c.JSON(ctx, http.MethodPost, "/api/v1/backups/full", nil, map[string]any{"passphrase": pass, "include_history": false}, &started); err != nil {
		return nil, fmt.Errorf("starting the backup: %w", err)
	}
	j, err := waitJob(ctx, c, fmt.Sprintf("/api/v1/jobs/%d", started.JobID), p)
	if err != nil {
		return nil, fmt.Errorf("the product's backup job: %w", err)
	}
	var info struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	}
	if err := json.Unmarshal(j.Result, &info); err != nil || info.Name == "" {
		return nil, errors.New("the product's backup job did not name the file it made")
	}
	if strings.ContainsAny(info.Name, "/\\") || strings.Contains(info.Name, "..") {
		return nil, errors.New("the product named an unusable backup file")
	}
	defer func() {
		// Its stored copy is opened only with this one-time passphrase: remove it (best effort).
		_ = c.JSON(context.WithoutCancel(ctx), http.MethodDelete, "/api/v1/backups/full/"+url.PathEscape(info.Name), nil, nil, nil)
	}()
	resp, err := c.Raw(ctx, http.MethodGet, "/api/v1/backups/full/"+url.PathEscape(info.Name)+"/download", "", nil)
	if err != nil {
		return nil, fmt.Errorf("downloading the backup: %w", err)
	}
	defer resp.Body.Close()
	if err := StatusOf(resp); err != nil {
		return nil, fmt.Errorf("downloading the backup: %w", err)
	}
	sum, n, err := saveHashed(path, resp.Body)
	if err != nil {
		return nil, fmt.Errorf("saving the backup: %w", err)
	}
	if info.SHA256 != "" && !strings.EqualFold(info.SHA256, sum) {
		return nil, errors.New("the downloaded backup does not match the checksum the product gave: not used")
	}
	if n == 0 {
		return nil, errors.New("the product's backup is empty")
	}
	pb := &ProductBackup{Path: path}
	pb.ProductFormat, pb.Version = inspectStored(ctx, c, info.Name, pass)
	return pb, nil
}

// inspectStored asks the product to open its stored backup, for the backup's own format version and the product version
// (best effort: 0 and "" when it cannot).
func inspectStored(ctx context.Context, c Client, name, pass string) (format int, version string) {
	var in struct {
		Stage    string `json:"stage"`
		Version  string `json:"version"`
		Manifest struct {
			FormatVersion int `json:"format_version"`
			Versions      map[string]any
		} `json:"manifest"`
	}
	var raw map[string]json.RawMessage
	if err := c.JSON(ctx, http.MethodPost, "/api/v1/backups/full/inspect", nil, map[string]any{"name": name, "passphrase": pass}, &raw); err != nil {
		return 0, ""
	}
	b, _ := json.Marshal(raw)
	_ = json.Unmarshal(b, &in)
	if in.Stage != "" {
		_ = c.JSON(context.WithoutCancel(ctx), http.MethodDelete, "/api/v1/backups/full/inspect/"+url.PathEscape(in.Stage), nil, nil, nil)
	}
	var man map[string]any
	_ = json.Unmarshal(raw["manifest"], &man)
	for k, v := range man {
		if s, ok := v.(string); ok && strings.HasSuffix(k, "_version") && k != "format_version" {
			version = s
		}
	}
	return in.Manifest.FormatVersion, version
}

// takeEpdg makes one ePDG node's backup (it streams, with the SHA-256 in a header).
func takeEpdg(ctx context.Context, c Client, pass, path string) (*ProductBackup, error) {
	body, _ := json.Marshal(map[string]any{"passphrase": pass})
	resp, err := c.Raw(ctx, http.MethodPost, "/api/v1/backups/full", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("asking the ePDG node for its backup: %w", err)
	}
	defer resp.Body.Close()
	if err := StatusOf(resp); err != nil {
		return nil, err
	}
	sum, n, err := saveHashed(path, resp.Body)
	if err != nil {
		return nil, fmt.Errorf("saving the backup: %w", err)
	}
	if want := resp.Header.Get("X-Backup-SHA256"); want != "" && !strings.EqualFold(want, sum) {
		return nil, errors.New("the downloaded ePDG backup does not match the checksum the node gave: not used")
	}
	if n == 0 {
		return nil, errors.New("the ePDG node's backup is empty")
	}
	return &ProductBackup{Path: path}, nil
}

func saveHashed(path string, r io.Reader) (string, int64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// RestoreReport is what restoring a product part tells.
type RestoreReport struct {
	Warnings []string
	Detail   string
}

// restoreFull restores a core, IMS or DNS part onto the node c: upload, inspect (every checksum), restore, follow it.
func restoreFull(ctx context.Context, c Client, tgt Target, path, pass string, p Poller, detail func(string)) (*RestoreReport, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	resp, err := c.Raw(ctx, http.MethodPost, "/api/v1/backups/full/upload", "application/octet-stream", f)
	if err != nil {
		return nil, fmt.Errorf("uploading the backup: %w", err)
	}
	var up struct {
		ID string `json:"id"`
	}
	err = decode(resp, &up)
	if err != nil || up.ID == "" {
		return nil, fmt.Errorf("uploading the backup: %w", orErr(err, "the product gave no upload id"))
	}
	detail("Uploaded; the product is checking every checksum")
	var insp struct {
		Stage    string   `json:"stage"`
		Version  string   `json:"version"`
		Warnings []string `json:"warnings"`
	}
	if err := c.JSON(ctx, http.MethodPost, "/api/v1/backups/full/inspect", nil, map[string]any{"upload": up.ID, "passphrase": pass}, &insp); err != nil {
		return nil, fmt.Errorf("the product could not open the backup: %w", err)
	}
	var started struct {
		Token string `json:"token"`
	}
	err = c.JSON(ctx, http.MethodPost, "/api/v1/backups/full/restore", nil,
		map[string]any{"stage": insp.Stage, "passphrase": pass, "confirm_hostname": tgt.Hostname}, &started)
	if err != nil {
		_ = c.JSON(context.WithoutCancel(ctx), http.MethodDelete, "/api/v1/backups/full/inspect/"+url.PathEscape(insp.Stage), nil, nil, nil)
		return nil, fmt.Errorf("starting the restore: %w", err)
	}
	detail("Restoring on " + tgt.Hostname)
	rep := &RestoreReport{Warnings: insp.Warnings}
	err = followRestore(ctx, c, started.Token, p, rep)
	return rep, err
}

func orErr(err error, msg string) error {
	if err != nil {
		return err
	}
	return errors.New(msg)
}

// followRestore polls GET /backups/restore/status (no sign-in; the token is the key) until the restore ends.
func followRestore(ctx context.Context, c Client, token string, p Poller, rep *RestoreReport) error {
	ctx, cancel := context.WithTimeout(ctx, p.timeout())
	defer cancel()
	var downSince time.Time
	for {
		var st struct {
			State    string   `json:"state"`
			Error    string   `json:"error"`
			Warnings []string `json:"warnings"`
		}
		err := c.JSON(ctx, http.MethodGet, "/api/v1/backups/restore/status", http.Header{"X-Restore-Token": {token}}, nil, &st)
		if err == nil {
			downSince = time.Time{}
			rep.Warnings = appendUnique(rep.Warnings, st.Warnings...)
			switch st.State {
			case "done":
				return nil
			case "failed", "deploy_failed":
				return errors.New("the restore failed: " + orStr(st.Error, st.State))
			}
		} else {
			var he *HTTPError
			if errors.As(err, &he) && he.Status/100 == 4 && he.Status != http.StatusUnauthorized {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if downSince.IsZero() {
				downSince = time.Now()
			} else if time.Since(downSince) > p.tolerate() {
				return err
			}
		}
		if err := sleep(ctx, p.every()); err != nil {
			return fmt.Errorf("following the restore: %w", err)
		}
	}
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func appendUnique(dst []string, add ...string) []string {
outer:
	for _, a := range add {
		for _, d := range dst {
			if d == a {
				continue outer
			}
		}
		dst = append(dst, a)
	}
	return dst
}

func decode(resp *http.Response, out any) error {
	defer resp.Body.Close()
	if err := StatusOf(resp); err != nil {
		return err
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

// restoreEpdg restores one ePDG node's backup (multipart upload, then the node's job).
func restoreEpdg(ctx context.Context, c Client, tgt Target, path, pass string, p Poller, detail func(string)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := mw.WriteField("passphrase", pass)
		if err == nil {
			err = mw.WriteField("node", tgt.Node)
		}
		if err == nil {
			var fw io.Writer
			if fw, err = mw.CreateFormFile("file", "epdg-"+tgt.Node+".age"); err == nil {
				_, err = io.Copy(fw, f)
			}
		}
		if err == nil {
			err = mw.Close()
		}
		_ = pw.CloseWithError(err)
	}()
	resp, err := c.Raw(ctx, http.MethodPost, "/api/v1/restore", mw.FormDataContentType(), pr)
	_ = pr.Close()
	if err != nil {
		return fmt.Errorf("uploading the backup to the ePDG node: %w", err)
	}
	var job struct {
		JobID string `json:"job_id"`
	}
	if err := decode(resp, &job); err != nil || job.JobID == "" {
		return fmt.Errorf("starting the ePDG restore: %w", orErr(err, "the node gave no job id"))
	}
	detail("The ePDG node is restoring (job " + job.JobID + ")")
	_, err = waitJob(ctx, c, "/api/v1/jobs/"+url.PathEscape(job.JobID), p)
	return err
}

// HTTPClient is the Client over an HTTP client (the fleet package gives it one pinned to the node's certificate).
type HTTPClient struct {
	Base  string
	Token string
	HTTP  *http.Client
}

// JSON implements Client.
func (c *HTTPClient) JSON(ctx context.Context, method, path string, header http.Header, in, out any) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Minute)
		defer cancel()
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := StatusOf(resp); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Raw implements Client.
func (c *HTTPClient) Raw(ctx context.Context, method, path, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return c.HTTP.Do(req)
}
