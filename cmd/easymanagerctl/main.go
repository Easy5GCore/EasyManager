// Command easymanagerctl is the local recovery and maintenance tool. It talks
// to the management database directly and is meant for root on the
// host (for example when every administrator is locked out).
package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/db"
	"github.com/Easy5GCore/EasyManager/internal/secrets"
	"github.com/Easy5GCore/EasyManager/internal/version"
)

const usage = `easymanagerctl: EasyManager local maintenance

Usage:
  easymanagerctl [-config FILE] <command> [args]

Commands:
  version                         print the version
  migrate                         apply database migrations
  db-status                       show the schema version
  user list                       list users
  user create USER [ROLE...]      create a user (password prompted; default role admin)
  user reset-password USER        set a new password (ends the user's sessions)
  user unlock USER                clear a lockout and re-enable the account
  user disable-mfa USER           remove two-factor sign-in (authenticator app and passkeys)
  audit verify                    verify the audit log hash chain
  kek generate                    print a new random key-encryption key (hex)
  ha run|process|join-code|status|switchover|maintenance|leave
                                  EasyManager as a pair (see "ha" for its options)
  hostjob run|process|reconcile ...  the root side of the release-push upgrade (easymanager-upgrade.path starts "process")
  release manifest|sign ...       a release tree's release.json and its signature (make dist)
  network render|apply|status|confirm|revert|process
                                  EasyManager's own L3 network (root helper; see "network" for its options)
`

func main() {
	cfgPath := flag.String("config", "", "configuration file")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*cfgPath, args); err != nil {
		fmt.Fprintln(os.Stderr, "easymanagerctl:", err)
		os.Exit(1)
	}
}

func run(cfgPath string, args []string) error {
	switch args[0] {
	case "version":
		fmt.Println(version.Version, version.Commit)
		return nil
	case "kek":
		if len(args) < 2 || args[1] != "generate" {
			return errors.New("usage: easymanagerctl kek generate")
		}
		k, err := secrets.GenerateKEK()
		if err != nil {
			return err
		}
		fmt.Println(k)
		return nil
	case "ha":
		return haCmd(cfgPath, args[1:])
	case "network":
		return networkCmd(cfgPath, args[1:])
	case "hostjob":
		return hostjobCmd(cfgPath, args[1:])
	case "release":
		return releaseCmd(args[1:])
	}

	cfg, err := appconfig.Load(cfgPath)
	if err != nil {
		var vErr interface{ Unwrap() []error }
		if !errors.As(err, &vErr) {
			return err
		}
		// Listener validation errors don't matter here.
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	d, err := db.Open(ctx, cfg.Database)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer d.Close()

	switch args[0] {
	case "migrate":
		if err := db.Migrate(ctx, d); err != nil {
			return err
		}
		cur, latest, err := db.Status(ctx, d)
		if err != nil {
			return err
		}
		fmt.Printf("schema at version %d (latest %d)\n", cur, latest)
		return nil
	case "db-status":
		cur, latest, err := db.Status(ctx, d)
		if err != nil {
			return err
		}
		fmt.Printf("schema at version %d (latest %d)\n", cur, latest)
		return nil
	case "audit":
		if len(args) < 2 || args[1] != "verify" {
			return errors.New("usage: easymanagerctl audit verify")
		}
		res, err := audit.New(d).Verify(ctx)
		if err != nil {
			return err
		}
		if res.OK {
			fmt.Printf("audit chain intact (%d records)\n", res.Checked)
			return nil
		}
		return fmt.Errorf("audit chain broken at record %d: %s", res.BrokenAt, res.Reason)
	case "user":
		return userCmd(ctx, cfg, d, args[1:])
	}
	flag.Usage()
	return fmt.Errorf("unknown command %q", args[0])
}

func userCmd(ctx context.Context, cfg appconfig.Config, d *sql.DB, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: easymanagerctl user <list|create|reset-password|unlock|disable-mfa>")
	}
	kek, err := secrets.LoadKEK(cfg.Secrets.KEKCredential, cfg.Secrets.KEKFile)
	if err != nil {
		return fmt.Errorf("load key-encryption key: %w", err)
	}
	box, err := secrets.New(kek)
	if err != nil {
		return err
	}
	svc := auth.NewService(d, box, cfg.Auth)
	if err := svc.SeedBuiltinRoles(ctx); err != nil {
		return err
	}
	al := audit.New(d)
	actor := audit.Actor{Type: "system", Name: "easymanagerctl"}
	find := func(name string) (*auth.User, error) {
		us, err := svc.ListUsers(ctx)
		if err != nil {
			return nil, err
		}
		for i := range us {
			if strings.EqualFold(us[i].Username, name) {
				return &us[i], nil
			}
		}
		return nil, fmt.Errorf("no user %q", name)
	}
	switch args[0] {
	case "list":
		us, err := svc.ListUsers(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tUSERNAME\tROLES\tAPP CODE\tPASSKEYS\tDISABLED\tLAST LOGIN")
		for _, u := range us {
			last := "-"
			if u.LastLoginAt != nil {
				last = u.LastLoginAt.Local().Format(time.DateTime)
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%v\t%d\t%v\t%s\n", u.ID, u.Username, strings.Join(u.Roles, ","), u.TOTPEnabled, u.Passkeys, u.Disabled, last)
		}
		return tw.Flush()
	case "create":
		if len(args) < 2 {
			return errors.New("usage: easymanagerctl user create USER [ROLE...]")
		}
		roles := args[2:]
		if len(roles) == 0 {
			roles = []string{"admin"}
		}
		pw, err := promptPassword()
		if err != nil {
			return err
		}
		u, err := svc.CreateUser(ctx, args[1], "", pw, roles)
		if err != nil {
			return err
		}
		_ = al.Write(ctx, audit.Entry{Actor: actor, Action: "user.create", TargetType: "user", TargetID: u.Username, Details: map[string]any{"roles": roles}})
		fmt.Printf("created %s\n", u.Username)
		return nil
	case "reset-password":
		if len(args) < 2 {
			return errors.New("usage: easymanagerctl user reset-password USER")
		}
		u, err := find(args[1])
		if err != nil {
			return err
		}
		pw, err := promptPassword()
		if err != nil {
			return err
		}
		if err := svc.SetPassword(ctx, u.ID, pw, nil); err != nil {
			return err
		}
		_ = al.Write(ctx, audit.Entry{Actor: actor, Action: "user.password_reset", TargetType: "user", TargetID: u.Username})
		fmt.Printf("password set for %s; their sessions were ended\n", u.Username)
		return nil
	case "unlock":
		if len(args) < 2 {
			return errors.New("usage: easymanagerctl user unlock USER")
		}
		u, err := find(args[1])
		if err != nil {
			return err
		}
		f := false
		if _, err := svc.UpdateUser(ctx, u.ID, auth.UserUpdate{Unlock: true, Disabled: &f}); err != nil {
			return err
		}
		_ = al.Write(ctx, audit.Entry{Actor: actor, Action: "user.unlock", TargetType: "user", TargetID: u.Username})
		fmt.Printf("%s unlocked and enabled\n", u.Username)
		return nil
	case "disable-mfa":
		if len(args) < 2 {
			return errors.New("usage: easymanagerctl user disable-mfa USER")
		}
		u, err := find(args[1])
		if err != nil {
			return err
		}
		if err := svc.ResetMFA(ctx, u.ID); err != nil {
			return err
		}
		_ = al.Write(ctx, audit.Entry{Actor: actor, Action: "auth.mfa_reset", TargetType: "user", TargetID: u.Username})
		fmt.Printf("two-factor sign-in removed for %s (authenticator app and passkeys); their sessions were ended\n", u.Username)
		return nil
	}
	return fmt.Errorf("unknown user command %q", args[0])
}

func promptPassword() (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		// Non-interactive: read one line from stdin.
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", errors.New("no password on stdin")
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprint(os.Stderr, "New password: ")
	a, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Repeat: ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New("passwords don't match")
	}
	if err := auth.CheckPolicy(string(a)); err != nil {
		return "", err
	}
	return string(a), nil
}
