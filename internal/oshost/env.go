package oshost

import (
	"net"
	"strconv"

	"github.com/Easy5GCore/EasyManager/internal/diagenv"
	"github.com/Easy5GCore/EasyManager/internal/oscfgx"
)

// ProductionEnv is the Env of a real node: the host, the state directory, the config file and EasyManager's own ports.
func ProductionEnv(stateDir, configPath, listen, nodeFile string) *Env {
	port := 8443
	if _, p, err := net.SplitHostPort(listen); err == nil {
		if n, err := strconv.Atoi(p); err == nil {
			port = n
		}
	}
	return &Env{Sys: OSSys{}, StateDir: stateDir, ConfigPath: configPath, NodeFile: nodeFile, Units: DefaultUnits(),
		Held: []string{"mariadb-server", "mariadb-client", "frr", "frr-pythontools"}, FirewallBase: FirewallBase(port),
		Diag: diagenv.New(stateDir, -1)}
}

// FirewallBase is what EasyManager itself needs open: the web UI and API and SSH (both management ports), the pair's
// heartbeat and WireGuard link, the pair link interface, OSPF and ping.
func FirewallBase(webPort int) []oscfgx.BaseRule {
	return []oscfgx.BaseRule{
		{Rule: oscfgx.Rule{Name: "web", Proto: "tcp", Ports: []string{strconv.Itoa(webPort)}}, Management: true},
		{Rule: oscfgx.Rule{Name: "ssh", Proto: "tcp", Ports: []string{"22"}}, Management: true},
		{Rule: oscfgx.Rule{Name: "ha heartbeat", Proto: "udp", Ports: []string{"7843"}}},
		{Rule: oscfgx.Rule{Name: "ha wireguard", Proto: "udp", Ports: []string{"51844"}}},
		{Rule: oscfgx.Rule{Name: "ha link"}, Iface: "ha0"},
		{Rule: oscfgx.Rule{Name: "ospf", Proto: "ospf"}},
	}
}
