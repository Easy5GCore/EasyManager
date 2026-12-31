package api

// The unified cluster backup (docs/guides/backup-restore.md, design section 9): one encrypted file with every product's
// own full backup, the ePDG nodes' and EasyManager's database. Everything needs backup.full and is audited by the
// service (never with a secret).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/clusterbackup"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// maxBackupUpload is the largest backup file the upload accepts (8 GiB).
const maxBackupUpload = 8 << 30

// RestoreConfirm is the word the restore asks to be typed.
const RestoreConfirm = "RESTORE"

type backupIDPath struct {
	ID string `path:"id" maxLength:"200" pattern:"^[A-Za-z0-9][A-Za-z0-9._-]*$" example:"easycore-EASYOPEN5GS-00101-20261226T010000Z" doc:"The backup's id, as listed"`
}

type backupJob struct {
	JobID uint64 `json:"job_id" doc:"The job (kind backup.cluster or backup.restore): follow it on Jobs or the websocket topic job:<id>"`
}

// BackupInspectRequest opens a stored or uploaded backup.
type BackupInspectRequest struct {
	ID         string `json:"id,omitempty" required:"false" maxLength:"200" doc:"A stored backup's id"`
	Upload     string `json:"upload,omitempty" required:"false" maxLength:"64" doc:"Or an uploaded file's id (POST /backups/upload)"`
	Passphrase string `json:"passphrase" minLength:"1" maxLength:"4096" writeOnly:"true" doc:"The backup's passphrase, or the text of the age private key when it was made to an age public key (a scheduled backup)"`
}

func (s *Server) backupsOrErr() (*clusterbackup.Service, error) {
	if s.d.Backups == nil {
		return nil, huma.Error503ServiceUnavailable("the backup service is not running")
	}
	return s.d.Backups, nil
}

func (s *Server) backupErr(err error) error {
	var in *clusterbackup.InputError
	var ne *fleet.NotOwnedError
	switch {
	case errors.Is(err, clusterbackup.ErrNotFound):
		return huma.Error404NotFound("no such backup")
	case errors.Is(err, clusterbackup.ErrBusy):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, clusterbackup.ErrWrongSecret):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, clusterbackup.ErrTooLarge):
		return huma.Error413RequestEntityTooLarge(err.Error())
	case errors.As(err, &in):
		return huma.Error422UnprocessableEntity(in.Msg)
	case errors.Is(err, fleet.ErrNotAdopted):
		return huma.Error409Conflict("no cluster is adopted: adopt one first")
	case errors.As(err, &ne):
		return huma.Error409Conflict(ne.Error())
	}
	var re *clusterbackup.HTTPError
	if errors.As(err, &re) {
		return huma.Error502BadGateway(re.Error())
	}
	return s.internal(err)
}

// BackupAudit adapts the audit logger for the backup service: the service passes the request's context so the actor is the
// signed-in user; a job run by the scheduler has none and is audited as the system.
func (s *Server) BackupAudit() func(ctx context.Context, action, target, result, errText string, details map[string]any) {
	return func(ctx context.Context, action, target, result, errText string, details map[string]any) {
		e := audit.Entry{Action: action, TargetType: "cluster-backup", TargetID: target, Result: result, Error: errText, Details: details}
		if result == "failure" {
			e.Result = audit.ResultFailure
		} else if result == "success" || result == "started" {
			e.Result = audit.ResultSuccess
		}
		if principalFrom(ctx) == nil {
			e.Actor = audit.SystemActor
		}
		s.auditWrite(ctx, e)
	}
}

func (s *Server) registerBackups() {
	tags := []string{"backups"}
	huma.Register(s.api, huma.Operation{OperationID: "listClusterBackups", Method: http.MethodGet, Path: "/backups", Summary: "Stored cluster backups, newest first", Tags: tags,
		Description: "Each stored backup with its size, SHA-256, status (complete or partial) and its parts (product, node, size, why a part is missing). Needs backup.full."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []clusterbackup.Entry }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			l, err := svc.List()
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []clusterbackup.Entry }{Body: l}, nil
		})

	type createInput struct {
		Body struct {
			Passphrase string `json:"passphrase" minLength:"12" maxLength:"1024" writeOnly:"true" doc:"Encrypts the file (age, scrypt). It is not stored anywhere: without it the backup cannot be opened"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "createClusterBackup", Method: http.MethodPost, Path: "/backups", Summary: "Back up the whole cluster now (a job)", Tags: tags, DefaultStatus: http.StatusAccepted,
		Description: "Starts a job (backup.cluster) with one step per part: EasyDNS, the packet core, EasyIMS, each ePDG node (each product's own encrypted full backup, taken from its active node with EasyManager's owner token under a random one-time passphrase that is kept only inside the file) and EasyManager's own database; then it encrypts everything with the passphrase into one `.easycore-backup` file in /var/lib/easymanager/backups. A product that is not part of the cluster, not owned or not reachable is left out and the backup is marked partial, with the reason per part. One backup or restore runs at a time (409). Needs backup.full."},
		func(ctx context.Context, in *createInput) (*struct{ Body backupJob }, error) {
			p, err := require(ctx, auth.PermBackupFull)
			if err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			id, err := svc.Create(ctx, clusterbackup.Request{Passphrase: in.Body.Passphrase, Trigger: "manual", CreatedBy: p.Username, UserID: p.UserID})
			if err != nil {
				return nil, s.backupErr(err)
			}
			return &struct{ Body backupJob }{Body: backupJob{JobID: id}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "downloadClusterBackup", Method: http.MethodGet, Path: "/backups/{id}/download", Summary: "Download a cluster backup (encrypted, as stored)", Tags: tags,
		Description: "Streams the encrypted file as stored; compare its SHA-256 with the list. Audited (backup.download). Needs backup.full."},
		func(ctx context.Context, in *backupIDPath) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			f, e, err := svc.Open(in.ID)
			if err != nil {
				return nil, s.backupErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.download", TargetType: "cluster-backup", TargetID: e.ID, Details: map[string]any{"size": e.Size}})
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				defer f.Close()
				hc.SetHeader("Content-Type", "application/octet-stream")
				hc.SetHeader("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, e.File))
				hc.SetHeader("Content-Length", strconv.FormatInt(e.Size, 10))
				hc.SetHeader("X-Backup-SHA256", e.SHA256)
				hc.SetHeader("Cache-Control", "no-store")
				_, _ = io.Copy(hc.BodyWriter(), f)
			}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteClusterBackup", Method: http.MethodDelete, Path: "/backups/{id}", Summary: "Delete a stored cluster backup", Tags: tags, DefaultStatus: http.StatusNoContent,
		Description: "Deletes the file and its list entry. Audited (backup.delete). Needs backup.full."},
		func(ctx context.Context, in *backupIDPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			if err := svc.Delete(in.ID); err != nil {
				return nil, s.backupErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.delete", TargetType: "cluster-backup", TargetID: in.ID})
			return nil, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "uploadClusterBackup", Method: http.MethodPost, Path: "/backups/upload", Summary: "Upload a backup file to inspect or import (kept encrypted for an hour)", Tags: tags,
		RequestBody: backupBinaryBody, DefaultStatus: http.StatusCreated,
		Description: "The request body is the file (application/octet-stream), streamed to disk as it arrives and kept encrypted, as uploaded, for an hour. Larger than 8 GiB: 413. Then POST /backups/inspect or /backups/import with the returned id. Needs backup.full."},
		func(ctx context.Context, in *rawBackupUpload) (*struct{ Body backupUploaded }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			id, n, err := svc.Upload(in.body, maxBackupUpload)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "backup.upload", TargetType: "cluster-backup", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.backupErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.upload", TargetType: "cluster-backup", TargetID: id, Details: map[string]any{"size": n}})
			return &struct{ Body backupUploaded }{Body: backupUploaded{Upload: id, Size: n}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "inspectClusterBackup", Method: http.MethodPost, Path: "/backups/inspect", Summary: "Open a backup and check it, without restoring anything", Tags: tags,
		Description: "Decrypts a stored backup (id) or an uploaded one (upload) with its passphrase, checks every part's SHA-256 and size, and returns the manifest (cluster plan, parts with their sizes, checksums and product versions; never the per-part passphrases) and, per part, what a restore would change, whether it can run onto the cluster as it is now (the product version check), and its place in the restore order. A wrong passphrase: 422. Needs backup.full."},
		func(ctx context.Context, in *struct{ Body BackupInspectRequest }) (*struct{ Body *clusterbackup.Inspection }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			if (in.Body.ID == "") == (in.Body.Upload == "") {
				return nil, huma.Error422UnprocessableEntity("give a stored backup's id or an uploaded file's id")
			}
			var res *clusterbackup.Inspection
			if in.Body.ID != "" {
				res, err = svc.InspectStored(ctx, in.Body.ID, in.Body.Passphrase)
			} else {
				res, err = svc.InspectUpload(ctx, in.Body.Upload, in.Body.Passphrase)
			}
			if err != nil {
				return nil, s.backupErr(err)
			}
			return &struct{ Body *clusterbackup.Inspection }{Body: res}, nil
		})

	type importInput struct {
		Body struct {
			Upload     string `json:"upload" minLength:"1" maxLength:"64" doc:"The uploaded file's id"`
			Passphrase string `json:"passphrase" minLength:"1" maxLength:"4096" writeOnly:"true" doc:"The backup's passphrase or age private key text; it is only used to check the file"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "importClusterBackup", Method: http.MethodPost, Path: "/backups/import", Summary: "Add an uploaded backup to the stored ones", Tags: tags, DefaultStatus: http.StatusCreated,
		Description: "Checks the uploaded file (passphrase, every checksum) and stores it as it is, so it can be downloaded, inspected and restored from the list. Needs backup.full."},
		func(ctx context.Context, in *importInput) (*struct{ Body *clusterbackup.Entry }, error) {
			p, err := require(ctx, auth.PermBackupFull)
			if err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			e, err := svc.Import(ctx, in.Body.Upload, in.Body.Passphrase, p.Username)
			if err != nil {
				return nil, s.backupErr(err)
			}
			return &struct{ Body *clusterbackup.Entry }{Body: e}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getClusterBackupSchedule", Method: http.MethodGet, Path: "/backups/schedule", Summary: "The scheduled backup", Tags: tags,
		Description: "Whether it is on, when it runs (UTC), how many scheduled backups are kept, the age public key they are encrypted to, the next run and how the last one ended. Needs backup.full."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body clusterbackup.Schedule }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			sc, err := svc.Schedule()
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body clusterbackup.Schedule }{Body: sc}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "putClusterBackupSchedule", Method: http.MethodPut, Path: "/backups/schedule", Summary: "Set the scheduled backup", Tags: tags,
		Description: "A daily or weekly run (UTC), keeping the newest N scheduled backups (manual and imported ones are never deleted). It is encrypted to an age public key (make a pair with `age-keygen`), so no passphrase is kept on EasyManager; keep the private key safe, it is what opens the scheduled backups. Audited. Needs backup.full."},
		func(ctx context.Context, in *struct{ Body clusterbackup.Schedule }) (*struct{ Body clusterbackup.Schedule }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			sc, err := svc.SetSchedule(in.Body)
			if err != nil {
				return nil, s.backupErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "backup.schedule", TargetType: "cluster-backup", TargetID: "schedule",
				Details: map[string]any{"enabled": sc.Enabled, "frequency": sc.Frequency, "time": sc.Time, "weekday": sc.Weekday, "keep": sc.Keep}})
			return &struct{ Body clusterbackup.Schedule }{Body: sc}, nil
		})

	type restoreInput struct {
		ID   string `path:"id" maxLength:"200" pattern:"^[A-Za-z0-9][A-Za-z0-9._-]*$" doc:"The backup's id, as listed"`
		Body struct {
			Passphrase string   `json:"passphrase" minLength:"1" maxLength:"4096" writeOnly:"true" doc:"The backup's passphrase, or the age private key text"`
			Parts      []string `json:"parts" minItems:"1" enum:"core,ims,dns,epdg-a,epdg-b,agw-a,agw-b" doc:"The parts to restore. They run in a safe order whatever the order given: EasyDNS, the packet core, EasyIMS, the ePDG's standby node and its active node, then the Wi-Fi gateway's standby node and its active node. EasyManager's own database is never restored onto the running EasyManager"`
			Confirm    string   `json:"confirm" doc:"Must be RESTORE"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "restoreClusterBackup", Method: http.MethodPost, Path: "/backups/{id}/restore", Summary: "Restore chosen parts onto the cluster as it is now (a job)", Tags: tags, DefaultStatus: http.StatusAccepted,
		Description: "Replaces what each chosen product holds with its part of the backup, through the product's own restore (each makes a safety copy first): EasyDNS, the packet core, EasyIMS, then the ePDG standby node and its active node. Before a part runs, the running product version must be the backup's or newer (a backup from a newer version is refused: upgrade first). The job stops at the first part that fails, so a later product is never restored on top of a half-restored one. **Restoring the core's subscribers and keys, or EasyIMS, while the cluster is live affects service; do it in a quiet period.** The standby node of a core, IMS or EasyDNS pair follows its active node by the pair's own replication. confirm must be RESTORE; a wrong passphrase is refused at once, before anything changes. Needs backup.full."},
		func(ctx context.Context, in *restoreInput) (*struct{ Body backupJob }, error) {
			p, err := require(ctx, auth.PermBackupFull)
			if err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			if in.Body.Confirm != RestoreConfirm {
				return nil, huma.Error422UnprocessableEntity("type " + RestoreConfirm + " to confirm")
			}
			id, err := svc.Restore(ctx, clusterbackup.RestoreRequest{ID: in.ID, Secret: in.Body.Passphrase, Kinds: in.Body.Parts, CreatedBy: p.Username, UserID: p.UserID})
			if err != nil {
				return nil, s.backupErr(err)
			}
			return &struct{ Body backupJob }{Body: backupJob{JobID: id}}, nil
		})
}

// BackupPreviewRequest starts a mock restore.
type BackupPreviewRequest struct {
	ID         string   `json:"id,omitempty" required:"false" maxLength:"200" doc:"A stored backup's id"`
	Upload     string   `json:"upload,omitempty" required:"false" maxLength:"64" doc:"Or an uploaded file's id (POST /backups/upload)"`
	Passphrase string   `json:"passphrase" minLength:"1" maxLength:"4096" writeOnly:"true" doc:"The backup's passphrase, or the age private key text"`
	Parts      []string `json:"parts,omitempty" required:"false" enum:"core,ims,dns,epdg-a,epdg-b,agw-a,agw-b,easymanager" doc:"The parts to compare; none: every part in the backup"`
}

type previewIDPath struct {
	Preview string `path:"preview" minLength:"8" maxLength:"64" pattern:"^[0-9a-f]+$" doc:"The preview's id, from POST /backups/preview"`
}

func (s *Server) registerBackupPreview() {
	tags := []string{"backups"}
	huma.Register(s.api, huma.Operation{OperationID: "startClusterBackupPreview", Method: http.MethodPost, Path: "/backups/preview", Summary: "Mock restore: compare a backup with the cluster as it is now (a job)", Tags: tags, DefaultStatus: http.StatusAccepted,
		Description: "Restores nothing. Opens a stored (id) or uploaded (upload) backup, sends each product part, with its one-time passphrase, to the owning product's active node (each ePDG node's part to that node) for a staged inspect, and lists the items a restore would change with their status (changed, added, removed, kept, unchanged). EasyManager's own database part is read from its dump as text, with secrets masked. The job (backup.preview) has one step per part; a part that fails records its error and the job goes on. Read the result with GET /backups/preview/{preview} and each diff with .../parts/{part}/items/{id}. Previews are dropped (and every product stage with them) by DELETE or after 30 minutes. A new preview replaces the user's earlier one. 409 while a backup or restore runs. Audited. Needs backup.full."},
		func(ctx context.Context, in *struct{ Body BackupPreviewRequest }) (*struct{ Body clusterbackup.PreviewStarted }, error) {
			p, err := require(ctx, auth.PermBackupFull)
			if err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			st, err := svc.StartPreview(ctx, clusterbackup.PreviewRequest{ID: in.Body.ID, Upload: in.Body.Upload, Secret: in.Body.Passphrase, Parts: in.Body.Parts, CreatedBy: p.Username, UserID: p.UserID})
			if err != nil {
				return nil, s.backupErr(err)
			}
			return &struct{ Body clusterbackup.PreviewStarted }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getClusterBackupPreview", Method: http.MethodGet, Path: "/backups/preview/{preview}", Summary: "A mock restore: its parts with their items and counts", Tags: tags,
		Description: "The parts (status pending, running, ok, error or unsupported), each with its counts per status and its items (sorted: changed, added and removed first, then kept, then unchanged). While the job runs the parts fill in. Needs backup.full."},
		func(ctx context.Context, in *previewIDPath) (*struct{ Body *clusterbackup.PreviewResult }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			res, err := svc.Preview(in.Preview)
			if err != nil {
				return nil, s.previewErr(err)
			}
			return &struct{ Body *clusterbackup.PreviewResult }{Body: res}, nil
		})

	type itemIn struct {
		Preview string `path:"preview" minLength:"8" maxLength:"64" pattern:"^[0-9a-f]+$"`
		Part    string `path:"part" enum:"core,ims,dns,epdg-a,epdg-b,agw-a,agw-b,easymanager" doc:"The part's kind"`
		ID      string `path:"id" maxLength:"2048" doc:"The item's id, URL-escaped (it may hold slashes)"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getClusterBackupPreviewItem", Method: http.MethodGet, Path: "/backups/preview/{preview}/parts/{part}/items/{id}", Summary: "One item of a mock restore: the host's text now beside the backup's", Tags: tags,
		Description: "Fetched from the product through EasyManager's owner client (EasyManager's own database items are rendered here). Secrets are replaced by a keyed fingerprint on both sides (masked); a side over 1 MiB is cut (truncated). Needs backup.full."},
		func(ctx context.Context, in *itemIn) (*struct{ Body *clusterbackup.ItemDiff }, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			d, err := svc.PreviewItem(ctx, in.Preview, in.Part, in.ID)
			if err != nil {
				return nil, s.previewErr(err)
			}
			return &struct{ Body *clusterbackup.ItemDiff }{Body: d}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteClusterBackupPreview", Method: http.MethodDelete, Path: "/backups/preview/{preview}", Summary: "Discard a mock restore and every product stage behind it", Tags: tags, DefaultStatus: http.StatusNoContent,
		Description: "Deletes each product's inspect stage. Audited (backup.preview.delete). Needs backup.full."},
		func(ctx context.Context, in *previewIDPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermBackupFull); err != nil {
				return nil, err
			}
			svc, err := s.backupsOrErr()
			if err != nil {
				return nil, err
			}
			if err := svc.DropPreview(ctx, in.Preview); err != nil {
				return nil, s.previewErr(err)
			}
			return nil, nil
		})
}

func (s *Server) previewErr(err error) error {
	if errors.Is(err, clusterbackup.ErrNotFound) {
		return huma.Error404NotFound("no such preview (it was discarded or expired)")
	}
	return s.backupErr(err)
}

type backupUploaded struct {
	Upload string `json:"upload" doc:"The uploaded file's id, for inspect and import"`
	Size   int64  `json:"size" doc:"Its size in bytes"`
}

// rawBackupUpload is a request whose body is the file, streamed as it arrives.
type rawBackupUpload struct {
	body io.Reader
}

func (u *rawBackupUpload) Resolve(ctx huma.Context) []error {
	u.body = ctx.BodyReader()
	return nil
}

var backupBinaryBody = &huma.RequestBody{Required: true, Description: "The backup file", Content: map[string]*huma.MediaType{
	"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
}}
