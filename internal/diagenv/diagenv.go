// Package diagenv tells the shared diagnostics package (EasyCore-HA diag) what EasyManager is: its
// units, configuration files, secrets and state. The root helper registers the diag kinds from it
// and the API builds the Manager from the same Config.
package diagenv

import (
	"context"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/diag"

	"github.com/Easy5GCore/EasyManager/internal/version"
)

// Units are the units whose journal and status the diagnostics may read.
var Units = []string{
	"easymanager-api.service", "easymanager-ha.service", "easymanager-hostjob-guard.service",
	"mariadb.service", "chrony.service", "rsyslog.service", "frr.service", "nftables.service",
	"systemd-networkd.service", "systemd-resolved.service", "ssh.service",
}

// Rules are EasyManager's own redaction rules, added to the shared ones: the owner tokens it holds
// for the other products, the secret key and the database password are not configuration a bundle may show.
var Rules = []diag.Rule{
	{Pattern: regexp.MustCompile(`(?i)(\b(?:owner[-_ ]?token|secret[-_ ]?key|master[-_ ]?key|db[-_ ]?password|dsn)\b["']?\s*[:=]\s*)\S+`), Replace: "${1}" + diag.Mask},
}

// Redactor is the product's redactor.
var Redactor diag.Redactor = diag.NewRedactor("easymanager", Rules...)

// Files are the configuration files of a bundle.
func Files() []diag.FileSpec {
	return []diag.FileSpec{
		{Path: "/etc/easymanager/easymanager.yaml"}, {Path: "/etc/easymanager/*.yaml"},
		{Path: "/etc/frr/frr.conf"}, {Path: "/etc/frr/daemons"}, {Path: "/etc/chrony/chrony.conf"},
		{Path: "/etc/systemd/network/*.network"}, {Path: "/etc/systemd/network/*.netdev"},
		{Path: "/etc/mysql/mariadb.conf.d/*.cnf"},
		{Path: "/run/easymanager/ha/*"},
		{Path: "/etc/systemd/system/easymanager*.service.d/*.conf"},
	}
}

// New is the Config for a node; stateDir is /var/lib/easymanager, gid the API user's group (-1: leave as is).
func New(stateDir string, gid int) *diag.Config {
	if stateDir == "" {
		stateDir = "/var/lib/easymanager"
	}
	return &diag.Config{
		Product: "easymanager", JobsDir: filepath.Join(stateDir, "hostjobs"), Dir: filepath.Join(stateDir, "diag"), GID: gid,
		Units: Units, Packages: []string{"mariadb-server", "frr", "chrony", "nftables"},
		Versions: func(ctx context.Context) map[string]string {
			v := map[string]string{"easymanager": version.Version}
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(ctx, "/usr/bin/easymanager-api", "-version").Output(); err == nil {
				v["api"] = strings.TrimSpace(string(out))
			}
			return v
		},
		Files: Files(), DiskPaths: []string{stateDir, "/var/log"}, Redactor: Redactor,
	}
}
