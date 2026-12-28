package centrallog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"
)

// SettingsStore keeps named JSON settings (EasyManager's app_settings).
type SettingsStore interface {
	Get(ctx context.Context, name string, v any) (bool, error)
	Put(ctx context.Context, name string, v any) error
}

// DBSettings is the SettingsStore over EasyManager's database (app_settings):
// the settings and the shipping destinations are configuration, so they are
// in the cluster backup with the rest; the entries are not.
type DBSettings struct{ DB *sql.DB }

// Get reads a setting; false when it is not set.
func (d DBSettings) Get(ctx context.Context, name string, v any) (bool, error) {
	var raw string
	err := d.DB.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), v)
}

// Put saves a setting.
func (d DBSettings) Put(ctx context.Context, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = d.DB.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, name, string(b))
	return err
}

// MemSettings is a SettingsStore in memory (tests).
type MemSettings struct {
	mu sync.Mutex
	m  map[string][]byte
}

// Get reads a setting.
func (m *MemSettings) Get(_ context.Context, name string, v any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.m[name]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(b, v)
}

// Put saves a setting.
func (m *MemSettings) Put(_ context.Context, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string][]byte{}
	}
	m.m[name] = b
	return nil
}

// Setting names.
const (
	settingsName = "logs.central.settings"
	shippingName = "logs.shipping"
)

// Retention defaults and bounds.
const (
	DefaultMaxSizeMB  = 2048
	DefaultMaxAgeDays = 30
	MinSizeMB         = 64
	MaxAgeDaysLimit   = 3650
	mib               = 1 << 20
)

// Settings is the central log's retention.
type Settings struct {
	MaxSizeMB  int `json:"max_size_mb" minimum:"64" doc:"The most disk space the central log takes, in MiB (default 2048, less on a small disk); the oldest entries go first"`
	MaxAgeDays int `json:"max_age_days" minimum:"1" maximum:"3650" doc:"Entries older than this many days are deleted (default 30)"`
}

// SettingsView is GET /logs/central/settings: the retention and what the
// store and its disk hold now.
type SettingsView struct {
	Settings
	EffectiveMaxSizeMB int        `json:"effective_max_size_mb" doc:"The size limit in force: max_size_mb, or less when the disk has less room than that"`
	MaxAllowedMB       int        `json:"max_allowed_mb" doc:"The largest max_size_mb the disk allows now (its free space plus what the log uses, less the reserve kept free)"`
	UsedBytes          int64      `json:"used_bytes" doc:"Disk space the entries and their search index take"`
	FileBytes          int64      `json:"file_bytes" doc:"The database files' size (with free pages the next entries reuse)"`
	Entries            int64      `json:"entries"`
	Oldest             *time.Time `json:"oldest,omitempty" required:"false" doc:"The oldest entry kept"`
	Newest             *time.Time `json:"newest,omitempty" required:"false"`
	DiskTotalBytes     int64      `json:"disk_total_bytes" doc:"The size of the file system the log is on"`
	DiskFreeBytes      int64      `json:"disk_free_bytes" doc:"Its free space now"`
	ReserveBytes       int64      `json:"reserve_bytes" doc:"Space always left free on that file system (10% of it, at least 1 GiB)"`
	Writing            bool       `json:"writing" doc:"Entries are being stored; false when the disk is nearly full (new entries are dropped and counted until there is room)"`
	Note               string     `json:"note,omitempty" required:"false"`
}

// Disk is a file system's size and free space.
type Disk struct{ Total, Free int64 }

// DiskOf reads the file system holding dir.
func DiskOf(dir string) (Disk, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return Disk{}, err
	}
	bs := int64(st.Bsize) //nolint:unconvert // the field's type differs between platforms
	return Disk{Total: int64(st.Blocks) * bs, Free: int64(st.Bavail) * bs}, nil
}

// Reserve is what is always left free on a file system: 10%, at least 1 GiB.
func (d Disk) Reserve() int64 { return max(d.Total/10, 1<<30) }

// allowedMB is the largest size limit the disk allows with used bytes in
// the log now.
func allowedMB(d Disk, used int64) int {
	b := d.Free + used - d.Reserve()
	if b < 0 {
		return 0
	}
	return int(b / mib)
}

// defaults fills unset retention values: 2 GiB, or what the disk allows.
func (st Settings) withDefaults(allowed int) Settings {
	if st.MaxSizeMB == 0 {
		st.MaxSizeMB = DefaultMaxSizeMB
		if allowed > 0 && allowed < st.MaxSizeMB {
			st.MaxSizeMB = max(allowed, MinSizeMB)
		}
	}
	if st.MaxAgeDays == 0 {
		st.MaxAgeDays = DefaultMaxAgeDays
	}
	return st
}

// InvalidError is a problem with the caller's input.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

func invalid(format string, a ...any) error { return &InvalidError{Err: fmt.Errorf(format, a...)} }

// check refuses a retention that would fill the disk.
func (st Settings) check(allowed int) error {
	switch {
	case st.MaxSizeMB < MinSizeMB:
		return invalid("max_size_mb: at least %d MiB", MinSizeMB)
	case st.MaxAgeDays < 1 || st.MaxAgeDays > MaxAgeDaysLimit:
		return invalid("max_age_days: 1 to %d", MaxAgeDaysLimit)
	case st.MaxSizeMB > allowed:
		return invalid("max_size_mb: %d MiB would fill the disk; at most %d MiB fit while the reserve stays free", st.MaxSizeMB, allowed)
	}
	return nil
}
