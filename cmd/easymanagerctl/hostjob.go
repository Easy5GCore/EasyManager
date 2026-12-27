package main

// easymanagerctl hostjob: the root side of EasyManager's own release-push upgrade (EasyCore-HA's hostjob). The API
// queues a request into /var/lib/easymanager/hostjobs; easymanager-upgrade.path starts "hostjob process" as root,
// which runs the install in a transient unit (easymanager-job-<id>) so it outlives the API's restart.

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/diagenv"
	"github.com/Easy5GCore/EasyManager/internal/oshost"
	"github.com/Easy5GCore/EasyManager/internal/selfupgrade"
)

// HostjobDir is where the API queues requests (writable by the easymanager user, read by root).
const HostjobDir = "/var/lib/easymanager/hostjobs"

func hostjobEnv(cfg appconfig.Config, gid int) *selfupgrade.Env {
	exe := func(ctx context.Context, dir string, stdin io.Reader, name string, args ...string) ([]byte, error) {
		c := exec.CommandContext(ctx, name, args...)
		c.Dir = dir
		c.Stdin = stdin
		return c.CombinedOutput()
	}
	osEnv := oshost.ProductionEnv(cfg.StateDir, hostjobConfigPath(), cfg.HTTP.Listen, hanode.Path)
	// the captures and bundles of the diagnostics are read by the API's group
	osEnv.Diag = diagenv.New(cfg.StateDir, gid)
	if !cfg.HTTP.Insecure {
		osEnv.TLSCert, osEnv.TLSKey = cfg.HTTP.TLSCert, cfg.HTTP.TLSKey
	}
	return &selfupgrade.Env{StateDir: cfg.StateDir + "/upgrade", Releases: cfg.StateDir + "/releases", Database: cfg.Database.Name, Exec: exe,
		Extend: func(r *hostjob.Registry) { oshost.Register(r, osEnv) },
		Health: func(ctx context.Context) error {
			host, port, err := net.SplitHostPort(cfg.HTTP.Listen)
			if err != nil {
				return err
			}
			cl := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
				// the node's own address, the certificate is its own (self-signed by default): this is a liveness probe
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}}} //nolint:gosec
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+net.JoinHostPort(host, port)+"/healthz", nil)
			resp, err := cl.Do(req)
			if err != nil {
				return err
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("/healthz answered %d", resp.StatusCode)
			}
			return nil
		},
		Version: func(ctx context.Context) (string, error) {
			out, err := exec.CommandContext(ctx, "/usr/bin/easymanager-api", "-version").Output()
			if err != nil {
				return "", err
			}
			f := strings.Fields(string(out))
			if len(f) == 0 {
				return "", errors.New("easymanager-api -version printed nothing")
			}
			return f[0], nil
		},
		Restart: func(ctx context.Context) error {
			if out, err := exec.CommandContext(ctx, "systemctl", "restart", "easymanager-api.service").CombinedOutput(); err != nil {
				return fmt.Errorf("systemctl restart easymanager-api: %w: %s", err, strings.TrimSpace(string(out)))
			}
			return nil
		}}
}

func hostjobCmd(cfgPath string, args []string) error {
	if os.Geteuid() != 0 {
		return errors.New("run as root")
	}
	cfg, err := appconfig.Load(cfgPath)
	if err != nil {
		var vErr interface{ Unwrap() []error }
		if !errors.As(err, &vErr) {
			return err
		}
	}
	var uids []int
	if u, err := user.Lookup("easymanager"); err == nil {
		if n, err := strconv.Atoi(u.Uid); err == nil {
			uids = append(uids, n)
		}
	}
	gid := -1
	if g, err := user.LookupGroup("easymanager"); err == nil {
		if n, err := strconv.Atoi(g.Gid); err == nil {
			gid = n
		}
	}
	henv := hostjobEnv(cfg, gid)
	if err := diagenv.New(cfg.StateDir, gid).PrepareDirs(); err != nil {
		fmt.Fprintln(os.Stderr, "diagnostics output directories:", err)
	}
	ex := selfupgrade.NewExecutor(henv, hostjob.OSFS{}, hostjob.ExecSystemd{}, HostjobDir, "/usr/bin/easymanagerctl", uids)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if code := hostjob.RunCLI(ctx, ex, args, os.Stdout); code != 0 {
		return fmt.Errorf("hostjob exited %d", code)
	}
	return nil
}

// hostjobConfigPath is the configuration file the helper edits for cfg.settings and the management change.
func hostjobConfigPath() string {
	if p := os.Getenv("EASYMANAGER_CONFIG"); p != "" {
		return p
	}
	return appconfig.DefaultPath
}
