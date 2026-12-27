// Package hostinfo reads the host's summary (name, OS, kernel, uptime,
// load, memory, interfaces and disks) from files every user may read, so the
// unprivileged API serves it itself: EasyManager has no privileged agent in
// its first phase.
package hostinfo

import (
	"bufio"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Info is the host's summary.
type Info struct {
	Hostname      string      `json:"hostname"`
	OS            string      `json:"os"`
	Kernel        string      `json:"kernel"`
	UptimeSeconds float64     `json:"uptime_seconds"`
	Load1         float64     `json:"load1"`
	Load5         float64     `json:"load5"`
	Load15        float64     `json:"load15"`
	MemTotal      uint64      `json:"mem_total"`
	MemAvailable  uint64      `json:"mem_available"`
	CPUs          int         `json:"cpus"`
	Interfaces    []Interface `json:"interfaces" doc:"The host's network interfaces and their addresses"`
	Disks         []Disk      `json:"disks" doc:"The file systems holding /, /var/lib and /var/log (each file system once)"`
}

// Disk is a mounted file system's size.
type Disk struct {
	Mount string `json:"mount"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free" doc:"Bytes available to unprivileged writers"`
}

// Interface is one network interface.
type Interface struct {
	Name      string   `json:"name"`
	Up        bool     `json:"up"`
	Loopback  bool     `json:"loopback"`
	MAC       string   `json:"mac,omitempty" required:"false"`
	MTU       int      `json:"mtu"`
	Addresses []string `json:"addresses" doc:"CIDR notation"`
}

// Read returns the host's summary now; what cannot be read stays empty.
func Read() Info {
	h := Info{CPUs: runtime.NumCPU()}
	h.Hostname, _ = os.Hostname()
	var u unix.Utsname
	if unix.Uname(&u) == nil {
		h.Kernel = unix.ByteSliceToString(u.Release[:])
	}
	h.OS = osPrettyName()
	h.Interfaces = interfaces()
	h.Disks = disks()
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			h.UptimeSeconds, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(b)); len(f) >= 3 {
			h.Load1, _ = strconv.ParseFloat(f[0], 64)
			h.Load5, _ = strconv.ParseFloat(f[1], 64)
			h.Load15, _ = strconv.ParseFloat(f[2], 64)
		}
	}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) < 2 {
				continue
			}
			v, _ := strconv.ParseUint(fs[1], 10, 64)
			switch fs[0] {
			case "MemTotal:":
				h.MemTotal = v * 1024
			case "MemAvailable:":
				h.MemAvailable = v * 1024
			}
		}
		_ = f.Close()
	}
	return h
}

func osPrettyName() string {
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// disks sizes the file systems holding /, /var/lib and /var/log, each once
// (by file system id).
func disks() []Disk {
	out := []Disk{}
	seen := map[unix.Fsid]bool{}
	for _, m := range []string{"/", "/var/lib", "/var/log"} {
		var st unix.Statfs_t
		if unix.Statfs(m, &st) != nil || seen[st.Fsid] {
			continue
		}
		seen[st.Fsid] = true
		bs := uint64(st.Bsize)
		out = append(out, Disk{Mount: m, Total: st.Blocks * bs, Free: st.Bavail * bs})
	}
	return out
}

func interfaces() []Interface {
	out := []Interface{}
	ifs, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, i := range ifs {
		hi := Interface{Name: i.Name, Up: i.Flags&net.FlagUp != 0, Loopback: i.Flags&net.FlagLoopback != 0,
			MAC: i.HardwareAddr.String(), MTU: i.MTU, Addresses: []string{}}
		if addrs, err := i.Addrs(); err == nil {
			for _, a := range addrs {
				hi.Addresses = append(hi.Addresses, a.String())
			}
		}
		out = append(out, hi)
	}
	return out
}

// Disks sizes the file systems holding /, /var/lib and /var/log, each once.
func Disks() []Disk { return disks() }
