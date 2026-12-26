package selfupgrade

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
)

// Service is the API's side: it queues the install and the rollback and reads the job files back.
type Service struct {
	Env       *Env
	Submitter *hostjob.Submitter
	// Version is the version this process runs.
	Version string
}

// NewService returns the API side over a job store (dir on disk: hostjob.OSFS).
func NewService(env *Env, fs hostjob.FS, dir, version string) *Service {
	return &Service{Env: env, Version: version, Submitter: &hostjob.Submitter{
		Store: &hostjob.Store{FS: fs, Dir: dir}, Registry: env.Registry(), Clock: hostjob.SystemClock{}}}
}

// Upgrade is GET /system/upgrade: the last install or rollback job, from its files (so it reads the same before,
// during and after the API's restart).
type Upgrade struct {
	JobID    string          `json:"job_id"`
	Kind     string          `json:"kind"`
	State    string          `json:"state"`
	Step     string          `json:"step,omitempty"`
	Progress int             `json:"progress"`
	Log      []string        `json:"log_tail,omitempty"`
	Result   *UpgradeResult  `json:"result,omitempty"`
	Error    string          `json:"error,omitempty"`
	Started  *time.Time      `json:"started,omitempty"`
	Finished *time.Time      `json:"finished,omitempty"`
	Args     json.RawMessage `json:"args,omitempty"`
	Actor    hostjob.Actor   `json:"actor"`
}

// Last is the newest install or rollback job (nil: none yet).
func (s *Service) Last() (*Upgrade, error) {
	jobs, err := s.Submitter.List()
	if err != nil {
		return nil, err
	}
	for i := len(jobs) - 1; i >= 0; i-- {
		j := jobs[i]
		if j.Request.Kind != KindInstall && j.Request.Kind != KindRollback {
			continue
		}
		u := &Upgrade{JobID: j.Request.ID, Kind: j.Request.Kind, State: string(j.State.Status), Step: j.State.Step, Progress: j.State.Progress,
			Log: j.State.LogTail, Error: j.State.Error, Started: j.State.Started, Finished: j.State.Finished, Args: j.Request.Args, Actor: j.Request.Actor}
		if u.State == "" {
			u.State = string(hostjob.Queued)
		}
		if len(j.State.Result) > 0 {
			var r UpgradeResult
			if json.Unmarshal(j.State.Result, &r) == nil {
				u.Result = &r
			}
		}
		return u, nil
	}
	return nil, nil
}

// Running reports an install or rollback that has not finished.
func (s *Service) Running() bool {
	u, err := s.Submitter.Store.NonTerminal()
	if err != nil {
		return false
	}
	for _, j := range u {
		if j.Request.Kind == KindInstall || j.Request.Kind == KindRollback {
			return true
		}
	}
	return false
}

// Start queues the install of a version that is unpacked in the release store.
func (s *Service) Start(version string, safety bool, actor hostjob.Actor, idem string) (*hostjob.Job, error) {
	if _, err := os.Stat(filepath.Join(s.Env.StagedDir(version), "install.sh")); err != nil {
		return nil, ErrNoRelease
	}
	if s.Running() {
		return nil, ErrBusy
	}
	j, _, err := s.Submitter.Submit(hostjob.Submission{Kind: KindInstall, Actor: actor, IdempotencyKey: idem,
		Args: InstallArgs{Version: version, Dir: s.Env.StagedDir(version), SafetyBackup: safety, ExpectCurrent: s.Version}})
	return j, mapErr(err)
}

// StartRollback queues the rollback to the previous release.
func (s *Service) StartRollback(restore bool, actor hostjob.Actor, idem string) (*hostjob.Job, error) {
	if s.Env.PreviousVersion() == "" {
		return nil, ErrNoPrevious
	}
	if s.Running() {
		return nil, ErrBusy
	}
	j, _, err := s.Submitter.Submit(hostjob.Submission{Kind: KindRollback, Actor: actor, IdempotencyKey: idem, Args: RollbackArgs{RestoreBackup: restore}})
	return j, mapErr(err)
}

func mapErr(err error) error {
	if errors.Is(err, hostjob.ErrConflict) {
		return ErrBusy
	}
	return err
}

// NewExecutor is the root side (easymanagerctl hostjob).
func NewExecutor(env *Env, fs hostjob.FS, sd hostjob.Systemd, dir, ctl string, uids []int) *hostjob.Executor {
	return &hostjob.Executor{Product: ProductName, Store: &hostjob.Store{FS: fs, Dir: dir}, Registry: env.Registry(), Systemd: sd,
		Clock: hostjob.SystemClock{}, Command: []string{ctl, "hostjob"}, AllowedUIDs: uids, AuditPath: dir + "/hostjobs.jsonl"}
}
