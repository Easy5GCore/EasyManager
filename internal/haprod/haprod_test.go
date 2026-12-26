package haprod

import (
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
)

// The module's paths and units carry EasyManager's name and nothing of the
// default product.
func TestNames(t *testing.T) {
	for name, v := range map[string]string{
		"node.yaml": hanode.Path, "run dir": hanode.RunDir, "target": hanode.ActiveTarget, "render unit": hanode.RenderUnit,
		"config dir": hanode.ConfigDir, "wireguard key": hanode.WireGuardKeyFile, "status": ha.StatusFile, "state": ha.StateFile,
		"pair key": ha.PairKeyFile,
	} {
		if !strings.Contains(v, "easymanager") || strings.Contains(v, "easyopen5gs") {
			t.Errorf("%s = %q", name, v)
		}
	}
	if p := hanode.Current(); p.Mongo || len(p.Databases) != 1 || p.Databases[0] != "easymanager" {
		t.Errorf("product: %+v", p)
	}
}
