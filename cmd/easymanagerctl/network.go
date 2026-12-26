package main

// easymanagerctl network: EasyManager's own routed (L3) network. The root
// helper behind System > Network (see internal/netcfg). The API never runs
// this; the path unit easymanager-network.path starts "network process" when
// the API writes a request, and the installer calls "network apply".

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/netcfg"
)

const networkUsage = `usage: easymanagerctl [-config FILE] network <command>

  render [--out DIR]            print the files the settings render (or write them under DIR); changes nothing
  apply [--adopt] [--no-confirm]
                                write the files, restart networkd/FRR only when they changed; unless
                                --no-confirm, restore the previous files after 120 s without "confirm"
  confirm                       keep the applied change (cancels the automatic revert)
  revert [--auto --id ID]       restore the files of the last apply (--auto: only when ID still waits)
  status [--json]               the live state: transit interface, OSPF neighbours, routes
  process                       run the request the API queued (easymanager-network.service does this)

The settings are the ones saved in the GUI (/var/lib/easymanager/network/settings.json), else the
network: section of the configuration file. apply, confirm, revert and process need root.`

// networkUsageErr prints the usage and returns the error for it.
func networkUsageErr() error {
	fmt.Fprintln(os.Stderr, networkUsage)
	return errors.New("missing or unknown network command")
}

func networkCmd(cfgPath string, args []string) error {
	if len(args) == 0 {
		return networkUsageErr()
	}
	cfg, err := appconfig.Load(cfgPath)
	if err != nil {
		// Only a bad network section matters here; the listener and database are not used.
		if nerr := cfg.Network.Validate(nil); nerr != nil {
			return nerr
		}
	}
	if cfgPath == "" {
		cfgPath = os.Getenv("EASYMANAGER_CONFIG")
	}
	if cfgPath == "" {
		cfgPath = appconfig.DefaultPath
	}
	h, host := newNetworkHelper(cfg, cfgPath)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	fs := flag.NewFlagSet("network "+args[0], flag.ContinueOnError)
	out := fs.String("out", "", "write the rendered files under DIR")
	adopt := fs.Bool("adopt", false, "replace files EasyManager never wrote (kept as <file>.pre-kit)")
	noConfirm := fs.Bool("no-confirm", false, "do not arm the automatic revert")
	auto := fs.Bool("auto", false, "the automatic revert's call")
	id := fs.String("id", "", "the apply an automatic revert belongs to")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	needRoot := func() error {
		if os.Geteuid() != 0 {
			return errors.New("run as root")
		}
		return nil
	}
	report := func(r netcfg.Result) error {
		fmt.Printf("%s: %s", r.Action, r.Status)
		if r.Message != "" {
			fmt.Printf(": %s", r.Message)
		}
		fmt.Println()
		for _, p := range r.Changed {
			fmt.Println("  written", p)
		}
		for _, p := range r.Kept {
			fmt.Println("  kept (edited by hand; the new version is next to it as .new)", p)
		}
		if r.Error != "" {
			return errors.New(r.Error)
		}
		return nil
	}
	switch args[0] {
	case "render":
		n, err := h.Settings()
		if err != nil {
			return err
		}
		n = n.Normalized()
		if err := n.Validate(nil); err != nil {
			return err
		}
		haNode, err := h.HA()
		if err != nil {
			return err
		}
		files := netcfg.RenderHA(n, host, haNode)
		if len(files) == 0 {
			fmt.Println("# management-only: no network files")
		}
		for _, f := range files {
			if *out != "" {
				p := filepath.Join(*out, f.Path)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(p, []byte(f.Content), os.FileMode(f.Mode)); err != nil {
					return err
				}
				continue
			}
			fmt.Printf("==> %s\n%s\n", f.Path, f.Content)
		}
		return nil
	case "apply":
		if err := needRoot(); err != nil {
			return err
		}
		return report(h.Apply(ctx, netcfg.NewID(), netcfg.ApplyOptions{Adopt: *adopt, NoConfirm: *noConfirm}))
	case "confirm":
		if err := needRoot(); err != nil {
			return err
		}
		return report(h.Confirm(ctx, netcfg.NewID()))
	case "revert":
		if err := needRoot(); err != nil {
			return err
		}
		r := h.Revert(ctx, netcfg.NewID(), *auto, *id)
		if r.Status == "" {
			return nil // an automatic revert that found nothing waiting
		}
		return report(r)
	case "process":
		if err := needRoot(); err != nil {
			return err
		}
		r, err := h.Process(ctx)
		if err != nil || r == nil {
			return err
		}
		return report(*r)
	case "status":
		st, err := h.Status(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.MarshalIndent(st, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		fmt.Printf("mode: %s\n", st.Mode)
		if st.Mode != appconfig.NetworkL3 {
			return nil
		}
		fmt.Printf("transit: present=%v up=%v %v\nservice /32 on svc0: %v, announced: %v\nospfd: %v\n", st.TransitPresent, st.TransitUp, st.TransitAddresses, st.ServiceOnHost, st.ServiceAnnounced, st.OSPFRunning)
		for _, n := range st.Neighbors {
			fmt.Printf("  neighbour %s %s on %s: %s\n", n.RouterID, n.Address, n.Interface, n.State)
		}
		for _, r := range st.Routes {
			fmt.Printf("  route %s via %s %s\n", r.Prefix, r.Nexthop, r.Interface)
		}
		for _, e := range st.Errors {
			fmt.Println("  note:", e)
		}
		return nil
	}
	return networkUsageErr()
}

// newNetworkHelper is the root helper for the settings of cfg: the node's pair
// identity (when it has one) decides how the files render.
func newNetworkHelper(cfg appconfig.Config, cfgPath string) (*netcfg.Helper, string) {
	store := netcfg.NewStore(cfg.StateDir)
	host, _ := os.Hostname()
	if i := strings.Index(host, "."); i > 0 {
		host = host[:i]
	}
	return &netcfg.Helper{Private: netcfg.DefaultPrivateDir, Store: store, Exec: netcfg.OSExec{}, Clock: netcfg.RealClock{}, Hostname: host,
		Settings: func() (appconfig.Network, error) { return store.Effective(cfg) }, Listen: cfg.HTTP.Listen,
		Self: "/usr/bin/easymanagerctl", ConfigPath: cfgPath,
		HA: func() (*netcfg.HA, error) { return netcfg.LoadHA(hanode.Path, hanode.AppliedFile) }}, host
}
