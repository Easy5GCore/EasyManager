package oshost

// EasyManager's UI certificate follows a management re-address (the same as the products and the ePDG kit): the commit
// of a confirmed change signs the self-signed (or appliance-CA) certificate again with its own key, so the SPKI pin an
// owner holds stays valid, adds the new listen address to the names and drops the old one unless the host still holds
// it. An uploaded certificate is left alone and the job log says so. The API is restarted by the commit anyway and
// reads the files again; nothing else is restarted.

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
)

// followCertificate signs the UI certificate again for the move of http.listen from oldListen (host:port, as it was in
// the configuration) to newIP. A failure is logged and does not fail the re-address.
func (e *Env) followCertificate(c *hostjob.Call, oldListen string, newIP netip.Addr, stillHeld []netip.Addr) {
	if e.TLSCert == "" || e.TLSKey == "" {
		return
	}
	store, err := tlsutil.NewStore(e.TLSCert, e.TLSKey)
	if err != nil {
		if !os.IsNotExist(err) {
			c.Logf("the UI certificate was not signed again: %v", err)
		}
		return
	}
	uid, gid := tlsOwner(e.TLSKey) // read before the store rewrites the files (it runs as root)
	to := netip.AddrPortFrom(newIP, 0).String()
	held := func(a netip.Addr) bool {
		for _, h := range stillHeld {
			if h.Unmap() == a.Unmap() {
				return true
			}
		}
		return false
	}
	add, drop := tlsutil.ListenChange(oldListen, to, held)
	notes, err := store.FollowAddress(add, drop)
	for _, n := range notes {
		c.Logf("%s", n)
	}
	if err != nil {
		c.Logf("the UI certificate was not signed again: %v", err)
	}
	e.keepTLSOwner(uid, gid)
}

// tlsOwner is the owner and group of the key file (-1: unknown).
func tlsOwner(key string) (uid, gid int) {
	fi, err := os.Stat(key)
	if err != nil {
		return -1, -1
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid), int(st.Gid)
	}
	return -1, -1
}

// keepTLSOwner gives the files the store wrote (this runs as root) the owner and group the key had, which the API reads.
func (e *Env) keepTLSOwner(uid, gid int) {
	if uid < 0 {
		return
	}
	dir := filepath.Dir(e.TLSKey)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, en := range ents {
		n := en.Name()
		if !strings.HasPrefix(n, filepath.Base(e.TLSCert)) && !strings.HasPrefix(n, filepath.Base(e.TLSKey)) {
			continue
		}
		if f, err := en.Info(); err == nil {
			if fs, ok := f.Sys().(*syscall.Stat_t); ok && (int(fs.Uid) != uid || int(fs.Gid) != gid) {
				_ = os.Chown(filepath.Join(dir, n), uid, gid)
			}
		}
	}
}
