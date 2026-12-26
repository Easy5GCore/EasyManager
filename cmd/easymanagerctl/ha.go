package main

// easymanagerctl ha: EasyManager as a pair. "run" is the controller
// (easymanager-ha.service, root); "process" is the helper the API starts
// through easymanager-ha-request.path; the rest are the console's way to the
// same actions. Every one of them is also an API call (System > High
// Availability).

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"syscall"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/hajoin"
	"github.com/Easy5GCore/EasyManager/internal/hanet"
	"github.com/Easy5GCore/EasyManager/internal/hapair"
	"github.com/Easy5GCore/EasyManager/internal/logging"
	"github.com/Easy5GCore/EasyManager/internal/netcfg"
	"github.com/Easy5GCore/EasyManager/internal/version"
)

const haUsage = `usage: easymanagerctl [-config FILE] ha <command>

  run                      the high-availability controller (easymanager-ha.service; a single node has nothing to do)
  process                  run the request the API queued (easymanager-ha-request.service does this)
  join-code [--ttl 15m]    make a one-time join code for the node that is added (run on the NEW node, as the
                           easymanager user: runuser -u easymanager -- easymanagerctl ha join-code) and print it
                           with this node's certificate fingerprint
  status [--json]          the pair's state
  switchover               planned switchover (the standby becomes active)
  maintenance on|off       the pair's maintenance mode
  leave [--force]          turn this node back into a single node (root; the peer must be off)`

func haCmd(cfgPath string, args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, haUsage)
		return errors.New("missing ha command")
	}
	cfg, err := appconfig.Load(cfgPath)
	if err != nil {
		// Listener validation errors do not matter here; the paths do.
		var vErr interface{ Unwrap() []error }
		if !errors.As(err, &vErr) {
			return err
		}
	}
	if cfgPath == "" {
		cfgPath = os.Getenv("EASYMANAGER_CONFIG")
	}
	if cfgPath == "" {
		cfgPath = appconfig.DefaultPath
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rest := args[1:]
	switch args[0] {
	case "run":
		return haRun(ctx, cfg)
	case "process":
		if os.Geteuid() != 0 {
			return errors.New("run as root")
		}
		return haProcess(ctx, cfg, cfgPath)
	case "join-code":
		fs := flag.NewFlagSet("ha join-code", flag.ContinueOnError)
		ttl := fs.Duration("ttl", hajoin.DefaultTTL, "how long the code works")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		return haJoinCode(cfg, *ttl)
	case "status":
		fs := flag.NewFlagSet("ha status", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "print JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		return haStatus(cfg, *asJSON)
	case "switchover":
		r, err := hactl.Control{}.Switchover(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("accepted=%v: %s\n", r.Accepted, r.Reason)
		if !r.Accepted {
			return errors.New("the switchover was refused")
		}
		return nil
	case "maintenance":
		if len(rest) != 1 || (rest[0] != "on" && rest[0] != "off") {
			return errors.New("usage: easymanagerctl ha maintenance on|off")
		}
		st, err := hactl.Control{}.Maintenance(ctx, rest[0] == "on")
		if err != nil {
			return err
		}
		fmt.Printf("maintenance: %v\n", st.Maintenance)
		return nil
	case "leave":
		if os.Geteuid() != 0 {
			return errors.New("run as root")
		}
		fs := flag.NewFlagSet("ha leave", flag.ContinueOnError)
		force := fs.Bool("force", false, "leave although the peer is still heard")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		env, err := haEnv(ctx, cfg, cfgPath)
		if err != nil {
			return err
		}
		env.Sink = hapair.FileSink{Path: hapair.ExchangeFor(cfg).ProgressPath()}
		return env.Leave(ctx, hapair.LeaveInput{Force: *force})
	}
	fmt.Fprintln(os.Stderr, haUsage)
	return errors.New("unknown ha command")
}

// haEnv is the real host's environment of the pairing steps.
func haEnv(ctx context.Context, cfg appconfig.Config, cfgPath string) (*hapair.Env, error) {
	h, _ := newNetworkHelper(cfg, cfgPath)
	log := slog.Default()
	data := func(n hanode.Node) hapair.DataSetup { return hadb.New(n, hadb.Deps{Log: log}) }
	kek := hapair.SystemdCreds{Name: cfg.Secrets.KEKCredential, Path: hapair.DefaultKEKPath}
	status := func() (ha.Status, bool, error) { return hactl.Control{}.ReadStatus() }
	env := hapair.NewEnv(data, kek, netApplier{h: h, store: h.Store, cfg: cfg}, status, version.Version)
	env.StateDir = cfg.StateDir
	env.Fingerprint = hapair.OfferFor(cfg).Fingerprint
	return env, nil
}

// netApplier saves and applies the network settings through the same root
// helper as System > Network (no confirm window: a pairing keeps each node's
// management address, and the helper's checks still guard the change).
type netApplier struct {
	h     *netcfg.Helper
	store *netcfg.Store
	cfg   appconfig.Config
}

func (n netApplier) Effective() (appconfig.Network, error) { return n.store.Effective(n.cfg) }

func (n netApplier) Apply(ctx context.Context, s appconfig.Network) error {
	if err := n.store.Save(s); err != nil {
		return err
	}
	r := n.h.Apply(ctx, netcfg.NewID(), netcfg.ApplyOptions{NoConfirm: true})
	if r.Error != "" {
		return errors.New(r.Error)
	}
	return nil
}

func haProcess(ctx context.Context, cfg appconfig.Config, cfgPath string) error {
	env, err := haEnv(ctx, cfg, cfgPath)
	if err != nil {
		return err
	}
	return hapair.Process(ctx, hapair.ExchangeFor(cfg), env)
}

func haJoinCode(cfg appconfig.Config, ttl time.Duration) error {
	offer := hapair.OfferFor(cfg)
	code, exp, err := offer.Make(ttl)
	if err != nil {
		return err
	}
	fp, ferr := offer.Fingerprint()
	fmt.Printf("Join code:    %s\n", code)
	fmt.Printf("Valid until:  %s (once)\n", exp.Local().Format("2006-01-02 15:04:05 MST"))
	if ferr == nil {
		fmt.Printf("Certificate:  %s\n", fp)
	}
	fmt.Println("Enter the code and this node's management address under System > High Availability > Add Second Node on the node that is already running.")
	return nil
}

func haStatus(cfg appconfig.Config, asJSON bool) error {
	c := hactl.Control{}
	role := c.Role()
	if asJSON {
		b, _ := json.MarshalIndent(role, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if !role.Paired {
		fmt.Println("single node (no node identity)")
		return nil
	}
	fmt.Printf("node %s: role %s, term %d, peer %s (lost: %v)\n", role.Node, role.Role, role.Term, role.PeerManagement, role.PeerLost)
	_ = cfg
	return nil
}

// haRun is the controller: an unpaired host has nothing to do and exits.
func haRun(ctx context.Context, cfg appconfig.Config) error {
	log := logging.New(logging.Options{Level: logging.ParseLevel(cfg.Log.Level), JSON: cfg.Log.JSON})
	node, err := hanode.Load(hanode.Path)
	if errors.Is(err, hanode.ErrNotPaired) {
		log.Info("single node (no node identity): the HA controller has nothing to do", "file", hanode.Path)
		return nil
	}
	if err != nil {
		return fmt.Errorf("node identity: %w", err)
	}
	key, err := ha.LoadPairKey(ha.PairKeyFile)
	if err != nil {
		return fmt.Errorf("pair key: %w", err)
	}
	st := netcfg.NewStore(cfg.StateDir)
	n, err := st.Effective(cfg)
	if err != nil {
		return fmt.Errorf("network settings: %w", err)
	}
	svc, err := netip.ParsePrefix(n.Normalized().ServiceAddress)
	if err != nil {
		return fmt.Errorf("network.service_address: %w (a pair needs the L3 network)", err)
	}
	network := hanet.New(node, svc.Addr(), hanet.WithLogger(log))
	data := hadb.New(node, hadb.Deps{Log: log})
	defer data.Close()
	actions, err := ha.NewActions(network, data)
	if err != nil {
		return err
	}
	gid := -1
	var uids []uint32
	if u, err := user.Lookup("easymanager"); err == nil {
		if v, err := strconv.ParseUint(u.Uid, 10, 32); err == nil {
			uids = append(uids, uint32(v))
		}
		if g, err := strconv.Atoi(u.Gid); err == nil {
			gid = g
		}
	} else {
		log.Warn("service user not found; only root may use the control socket", "user", "easymanager")
	}
	ctl, err := ha.New(ha.Config{Node: node, Key: key, Actions: actions, Log: log, SocketGID: gid, AllowedUIDs: uids})
	if err != nil {
		return err
	}
	log.Info("starting the HA controller", "version", version.Version, "node", string(node.ID), "peer", string(node.Peer.ID))
	return ctl.Run(ctx)
}
