package api

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// install.sh waits for the API on the path the setup wizard reads first
// (served without a sign-in), then prints the first administrator's token.
func TestInstallEnd(t *testing.T) {
	b, err := os.ReadFile("../../packaging/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^\s*if curl .*"https://\$listen/api/v1/setup/status"`).Match(b) {
		t.Fatal("install.sh: the readiness loop does not wait for /api/v1/setup/status")
	}
	if _, ok := operationAuth["getSetupStatus"]; !ok || !operationAuth["getSetupStatus"].Public {
		t.Fatal("getSetupStatus is not public: the installer's readiness check needs it without a sign-in")
	}
	i := bytes.Index(b, []byte("\ntoken=/var/lib/easymanager/setup-token\n"))
	if i < 0 {
		t.Fatal("install.sh: no setup-token block")
	}
	tok := filepath.Join(t.TempDir(), "setup-token")
	if err := os.WriteFile(tok, []byte("SECRET-TOKEN-VALUE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "LOG=/dev/null\n" + strings.ReplaceAll(string(b[i:]), "/var/lib/easymanager/setup-token", tok)
	out, err := exec.Command("bash", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !strings.Contains(string(out), "SECRET-TOKEN-VALUE") {
		t.Errorf("the token is not printed:\n%s", out)
	}
	// Nothing of the other products' installers is left (FRR is EasyManager's own: it carries the L3 network).
	for _, gone := range []string{"bind", "observability", "HA_NODE", "easydns"} {
		if bytes.Contains(bytes.ToLower(b), []byte(strings.ToLower(gone))) {
			t.Errorf("install.sh mentions %s", gone)
		}
	}
}
