package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/centrallog"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
	"github.com/Easy5GCore/EasyManager/internal/oshost"
	"github.com/Easy5GCore/EasyManager/internal/secretstore"
)

// newCentralLog builds the central log: every owned node's log read by API,
// the ePDG nodes' syslog on TCP 5514, and EasyManager's own journal, in a
// SQLite store under <state>/central-log.
func newCentralLog(cfg appconfig.Config, database *sql.DB, store *secretstore.Store, fleetSvc *fleet.Service,
	osSvc *oshost.Service, manager func() fleet.Manager, identity func() fleet.Identity, log *slog.Logger) (*centrallog.Service, error) {
	self := selfNode(manager)
	svc, err := centrallog.New(centrallog.Options{
		Dir:      filepath.Join(cfg.StateDir, "central-log"),
		Fleet:    centrallog.FromFleet(fleetSvc),
		Settings: centrallog.DBSettings{DB: database},
		Secrets:  store,
		Log:      log,
		Self:     self,
		Advertise: func() string {
			return advertiseAddress(identity())
		},
		SelfAddresses: selfAddresses,
		Firewall: func(_ context.Context, from []string) error {
			return openLogSources(osSvc, centrallog.DefaultSyslogPort, from)
		},
	})
	if err != nil {
		return nil, err
	}
	fleetSvc.OnRelease(svc.BeforeRelease)
	return svc, nil
}

// selfNode is EasyManager's host name and, on a pair, this node's letter
// (read every 10 s: the pair view reads the controller's status).
func selfNode(manager func() fleet.Manager) func() (string, string) {
	var mu sync.Mutex
	var host, node string
	var at time.Time
	return func() (string, string) {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(at) < 10*time.Second && host != "" {
			return host, node
		}
		m := manager()
		host, node, at = m.Hostname, "", time.Now()
		if host == "" {
			host, _ = os.Hostname()
		}
		for _, n := range m.Nodes {
			if strings.EqualFold(n.Name, host) {
				node = n.ID
			}
		}
		return host, node
	}
}

// advertiseAddress is the address the ePDG nodes send their syslog to:
// EasyManager's management address (the network its calls to them use),
// else its web address's host, else its service or transit address.
func advertiseAddress(id fleet.Identity) string {
	if id.Management != "" {
		return id.Management
	}
	if u, err := url.Parse(id.WebURL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	if id.Address != "" {
		return id.Address
	}
	return id.Transit
}

// selfAddresses are this host's addresses.
func selfAddresses() []string {
	var out []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			out = append(out, n.IP.String())
		}
	}
	return out
}

// openLogSources queues os.logsources when the senders differ from the
// saved ones (the root helper opens TCP 5514 to them in the firewall).
func openLogSources(osSvc *oshost.Service, port int, from []string) error {
	from = slices.Clone(from)
	slices.Sort(from)
	cur := osSvc.LogSources()
	saved := slices.Clone(cur.From)
	slices.Sort(saved)
	if cur.Port == port && slices.Equal(saved, from) {
		return nil
	}
	sum := sha256.Sum256([]byte(strconv.Itoa(port) + "|" + strings.Join(from, ",")))
	// the time slot lets a failed job be tried again later with the same senders
	key := "logsources-" + hex.EncodeToString(sum[:8]) + "-" + strconv.FormatInt(time.Now().Unix()/300, 10)
	_, err := osSvc.Queue(oshost.KindLogSources, oshost.LogSourcesArgs{LogSources: oshost.LogSources{Port: port, From: from}},
		hostjob.Actor{Type: "system", ID: "easymanager", Via: "central-log"}, key)
	return err
}
