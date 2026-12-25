package audit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// The spool keeps audit entries written where the audit table cannot be:
// an HA standby, whose MariaDB is a read-only replica (the Leave the pair
// dialog on its standby page), and the root CLI. The next API start that
// can write the table imports them (with the time they happened) and
// removes the file. Every spooled entry also goes to the journal at once.

// SpoolName is the spool's file name in the API's state directory.
const SpoolName = "audit-spool.jsonl"

// SpoolPath is the spool in stateDir.
func SpoolPath(stateDir string) string { return filepath.Join(stateDir, SpoolName) }

// spooled is one line of the spool.
type spooled struct {
	At    time.Time `json:"at"`
	Entry Entry     `json:"entry"`
}

// AppendSpool appends e (details redacted) to the spool at path, created
// 0640 and owned like its directory (the API's), so the API can import it
// when root wrote it.
func AppendSpool(path string, at time.Time, e Entry) error {
	if e.Details != nil {
		d, _ := Redact(e.Details).(map[string]any)
		e.Details = d
	}
	b, err := json.Marshal(spooled{At: at.UTC(), Entry: e})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(filepath.Dir(path)); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
			_ = f.Chown(int(st.Uid), int(st.Gid))
		}
	}
	// The importer holds the lock while it reads and empties the spool.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// ImportSpool writes the spooled entries into the audit log, each with
// details.at (when it happened) and details.spooled, then empties the spool.
// A line that does not parse is skipped. Entries written before a failure
// stay written; the rest stays for the next import. The spool is locked
// throughout and emptied, never removed, so an entry the root CLI appends
// meanwhile waits for the lock and is kept.
func (l *Logger) ImportSpool(ctx context.Context, path string) (int, error) {
	return ImportSpool(ctx, path, l.Write)
}

// ImportSpool is Logger.ImportSpool with the writer given.
func ImportSpool(ctx context.Context, path string, write func(context.Context, Entry) error) (int, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return 0, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return 0, err
	}
	keep := func(rest []byte) error {
		if err := f.Truncate(0); err != nil {
			return err
		}
		_, err := f.WriteAt(rest, 0)
		return err
	}
	n := 0
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var rest [][]byte
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var s spooled
		if json.Unmarshal(line, &s) != nil || s.Entry.Action == "" {
			continue
		}
		if s.Entry.Details == nil {
			s.Entry.Details = map[string]any{}
		}
		s.Entry.Details["at"] = s.At.Format(time.RFC3339)
		s.Entry.Details["spooled"] = true
		if err := write(ctx, s.Entry); err != nil {
			rest = append(rest, append([]byte(nil), line...))
			for sc.Scan() {
				rest = append(rest, append([]byte(nil), sc.Bytes()...))
			}
			_ = keep(append(bytes.Join(rest, []byte("\n")), '\n'))
			return n, fmt.Errorf("audit spool: %w", err)
		}
		n++
	}
	return n, f.Truncate(0)
}

// WatchSpool imports the spool now and then every interval until ctx ends:
// the root CLI (easymanagerctl) spools its entry when the
// API already runs in normal mode, and the audit log must show it without
// waiting for the API's next start. report gets each import that did
// something or failed.
func WatchSpool(ctx context.Context, path string, every time.Duration, write func(context.Context, Entry) error, report func(n int, err error)) {
	for {
		if n, err := ImportSpool(ctx, path, write); n > 0 || err != nil {
			report(n, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
