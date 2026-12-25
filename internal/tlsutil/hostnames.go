package tlsutil

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// HostNames returns the DNS names a first certificate should carry: the
// short hostname, the host's fully qualified name when it has one (passkeys
// need a name with a dot), and localhost.
func HostNames() []string {
	host, _ := os.Hostname()
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		host = "easymanager"
	}
	names := []string{host}
	if fq := fqdn(host); fq != "" && fq != host {
		names = append(names, fq)
	}
	return append(names, "localhost")
}

// fqdn finds the host's fully qualified name: `hostname --fqdn` (resolver
// canonical name), else an /etc/hosts line that lists the short name.
func fqdn(host string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "hostname", "--fqdn").Output(); err == nil {
		if n := cleanFQDN(string(out)); n != "" {
			return n
		}
	}
	f, err := os.Open("/etc/hosts")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		short := strings.Split(host, ".")[0]
		for _, n := range fields[1:] {
			if c := cleanFQDN(n); c != "" && strings.Split(c, ".")[0] == short {
				return c
			}
		}
	}
	return ""
}

// cleanFQDN returns s lowercased if it is a dotted host name worth putting
// in a certificate, else "".
func cleanFQDN(s string) string {
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	if !strings.Contains(s, ".") || len(s) > 253 || strings.HasPrefix(s, "localhost") {
		return ""
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return ""
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return ""
			}
		}
	}
	if strings.Trim(s, "0123456789.") == "" {
		return "" // an IPv4 address
	}
	return s
}
