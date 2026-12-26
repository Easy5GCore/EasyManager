package oshost

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
)

// Callers is /var/lib/easymanager/callers.json: addresses EasyManager adds to (Add) or drops from (Remove) the caller
// addresses it tells the products, on top of easymanager.yaml. A management change writes it BEFORE the address moves,
// so every product already accepts the new address when it does.
type Callers struct {
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
}

func callersPath(stateDir string) string { return filepath.Join(stateDir, "callers.json") }

// LoadCallers reads the file (empty when missing). An address in Add that no interface of this host holds is dropped:
// a change that was reverted leaves nothing behind.
func LoadCallers(stateDir string) Callers {
	var c Callers
	b, err := os.ReadFile(callersPath(stateDir))
	if err != nil || json.Unmarshal(b, &c) != nil {
		return Callers{}
	}
	local := localAddrs()
	c.Add = slices.DeleteFunc(c.Add, func(a string) bool { return !local[a] })
	return c
}

// SaveCallers writes the file (the API user owns the state directory).
func SaveCallers(stateDir string, c Callers) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return OSSys{}.Write(callersPath(stateDir), b, 0o640)
}

// Apply returns in with Add added and Remove removed.
func (c Callers) Apply(in []string) []string {
	out := slices.Clone(in)
	for _, a := range c.Add {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return slices.DeleteFunc(out, func(a string) bool { return slices.Contains(c.Remove, a) })
}

// ListenExtra reads listen.json: the addresses to listen on next to http.listen.
func ListenExtra(stateDir string) []string {
	var l Listen
	b, err := os.ReadFile(filepath.Join(stateDir, "listen.json"))
	if err != nil || json.Unmarshal(b, &l) != nil {
		return nil
	}
	return l.Addresses
}

func localAddrs() map[string]bool {
	m := map[string]bool{}
	as, _ := net.InterfaceAddrs()
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			m[p.Addr().String()] = true
		}
	}
	return m
}
