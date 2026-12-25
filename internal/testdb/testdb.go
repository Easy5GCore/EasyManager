// Package testdb runs a throwaway MariaDB for tests that need the real
// management database (auth, tokens, the cluster model): a private mariadbd
// on a Unix socket in a temporary directory, no networking, no grant
// tables, one fresh migrated database per test. A package that uses it
// runs its tests through Main:
//
//	func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }
//
// Tests skip when mariadbd (or mariadb-install-db) is not installed, or
// EASYMANAGER_TEST_NO_DB is set.
package testdb

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/db"
)

var (
	once    sync.Once
	dir     string
	cmd     *exec.Cmd
	sock    string
	errSkip string
	seq     atomic.Int64
)

// Main runs the tests and stops the server afterwards.
func Main(m *testing.M) int {
	code := m.Run()
	stop()
	return code
}

func start() {
	if os.Getenv("EASYMANAGER_TEST_NO_DB") != "" {
		errSkip = "EASYMANAGER_TEST_NO_DB is set"
		return
	}
	mysqld, err1 := exec.LookPath("mariadbd")
	install, err2 := exec.LookPath("mariadb-install-db")
	if err1 != nil || err2 != nil {
		errSkip = "mariadbd or mariadb-install-db is not installed"
		return
	}
	d, err := os.MkdirTemp("", "easymanager-testdb-")
	if err != nil {
		errSkip = err.Error()
		return
	}
	dir = d
	data := filepath.Join(d, "data")
	common := []string{"--no-defaults", "--datadir=" + data, "--innodb-buffer-pool-size=32M", "--innodb-log-file-size=8M"}
	user := []string{}
	if os.Geteuid() == 0 {
		user = []string{"--user=root"}
	}
	args := append(append(append([]string{}, common...), user...), "--skip-test-db", "--auth-root-authentication-method=normal")
	if out, err := exec.Command(install, args...).CombinedOutput(); err != nil {
		errSkip = fmt.Sprintf("mariadb-install-db: %v: %s", err, tail(out))
		return
	}
	sock = filepath.Join(d, "mysqld.sock")
	args = append(append(append([]string{}, common...), user...), "--socket="+sock, "--skip-networking", "--skip-grant-tables",
		"--pid-file="+filepath.Join(d, "mysqld.pid"), "--log-error="+filepath.Join(d, "error.log"))
	cmd = exec.Command(mysqld, args...)
	if err := cmd.Start(); err != nil {
		errSkip = "mariadbd: " + err.Error()
		return
	}
	for range 100 {
		if _, err := os.Stat(sock); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	b, _ := os.ReadFile(filepath.Join(d, "error.log"))
	errSkip = "mariadbd did not start: " + tail(b)
}

func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 500 {
		s = s[len(s)-500:]
	}
	return s
}

func stop() {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
		}
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// New returns a fresh database with every migration applied (the test
// skips when no MariaDB can run here).
func New(t testing.TB) *sql.DB {
	t.Helper()
	once.Do(start)
	if errSkip != "" {
		t.Skip("no test database: " + errSkip)
	}
	ctx := context.Background()
	root, err := db.Open(ctx, appconfig.Database{Socket: sock, User: "root"})
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	name := fmt.Sprintf("t%d_%d", os.Getpid(), seq.Add(1))
	if _, err := root.ExecContext(ctx, "CREATE DATABASE "+name+" CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(ctx, appconfig.Database{Socket: sock, User: "root", Name: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = d.Close()
		if r, err := db.Open(context.Background(), appconfig.Database{Socket: sock, User: "root"}); err == nil {
			_, _ = r.Exec("DROP DATABASE " + name)
			_ = r.Close()
		}
	})
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	return d
}
