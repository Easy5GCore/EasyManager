package hanet

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// GuardTable is the egress guard's nftables table. The HA controller is its
// only writer.
const GuardTable = "easymanager-ha-guard"

// GuardScript is the nftables script that sets the guard (on) or removes it
// (off), atomically: the table is created empty if missing, deleted, and (on)
// written again with the floating set.
func GuardScript(on bool, floating []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "add table inet %s\ndelete table inet %s\n", GuardTable, GuardTable)
	if !on {
		return b.String()
	}
	fmt.Fprintf(&b, "table inet %s {\n", GuardTable)
	b.WriteString("\tset floating {\n\t\ttype ipv4_addr\n")
	if len(floating) > 0 {
		fmt.Fprintf(&b, "\t\telements = { %s }\n", strings.Join(floating, ", "))
	}
	b.WriteString("\t}\n")
	b.WriteString("\tchain egress {\n\t\ttype filter hook postrouting priority 300; policy accept;\n")
	b.WriteString("\t\toifname != \"lo\" ip saddr @floating counter drop comment \"EasyManager HA guard: no floating source leaves a node that is not active\"\n")
	b.WriteString("\t}\n}\n")
	return b.String()
}

// Guard sets (on) or removes (off) the egress guard: packets from the
// floating service /32 that leave through any interface but lo are dropped.
func (n *Net) Guard(ctx context.Context, on bool) error {
	var addrs []string
	if on {
		for _, a := range sortedAddrs(n.floatingSet()) {
			addrs = append(addrs, a.String())
		}
	}
	err := step(ctx, fmt.Sprintf("egress guard on=%t", on), func() error {
		if err := os.MkdirAll(filepath.Dir(n.paths.GuardFile), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(n.paths.GuardFile, []byte(GuardScript(on, addrs)), 0o600); err != nil {
			return err
		}
		_, err := n.run.Run(ctx, "nft", "-f", n.paths.GuardFile)
		return err
	})
	if err != nil {
		return fmt.Errorf("egress guard (on=%t): %w", on, err)
	}
	return nil
}

// guardState reads the guard: "on", "partial", "off" or "unknown".
func (n *Net) guardState(ctx context.Context) string {
	out, err := n.run.Run(ctx, "nft", "list", "table", "inet", GuardTable)
	if err != nil {
		if strings.Contains(out+err.Error(), "No such file or directory") {
			return "off"
		}
		return "unknown"
	}
	if !strings.Contains(out, "drop") {
		return "partial"
	}
	for a := range n.floatingSet() {
		if !strings.Contains(out, a.String()) {
			return "partial"
		}
	}
	return "on"
}
