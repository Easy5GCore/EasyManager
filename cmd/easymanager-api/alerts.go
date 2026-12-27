package main

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/Easy5GCore/EasyManager/internal/alerts"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
	"github.com/Easy5GCore/EasyManager/internal/hostinfo"
	"github.com/Easy5GCore/EasyManager/internal/secretstore"
	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
	"github.com/Easy5GCore/EasyManager/internal/ws"
)

// topicAlerts says the alert list changed (the Alerts page and the badge refresh on it).
const topicAlerts = "status:alerts"

// newAlertService is the cluster alert engine: every node's own alerts, the
// cluster rules and EasyManager's own checks, read every 5 seconds, sent
// through the channels with a hold-down, reminders and a resolved message.
func newAlertService(database *sql.DB, store *secretstore.Store, fleetSvc *fleet.Service, tlsStore *tlsutil.Store, hub *ws.Hub, log *slog.Logger) *alerts.Service {
	local := alerts.LocalSources{
		Disks: func() []alerts.Usage {
			var out []alerts.Usage
			for _, d := range hostinfo.Disks() {
				out = append(out, alerts.Usage{Mount: d.Mount, Total: d.Total, Free: d.Free})
			}
			return out
		},
		CertNotAfter: func() (time.Time, error) {
			info, err := tlsStore.Info()
			return info.NotAfter, err
		},
	}
	return &alerts.Service{
		Store: alerts.NewStore(database), Secrets: store, Log: log,
		Gather: func(ctx context.Context, rules []alerts.Rule, in alerts.GatherInput) (alerts.Observation, error) {
			obs, err := fleetSvc.AlertObservation(ctx, rules, in)
			if err != nil {
				return obs, err
			}
			obs.Conditions = append(obs.Conditions, local.Conditions(time.Now().UTC())...)
			return obs, nil
		},
		Changed: func() { hub.Publish(ws.Event{Topic: topicAlerts, Type: "changed", TS: time.Now().UTC()}) },
	}
}
