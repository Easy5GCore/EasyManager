package api

// The System page's About tab: the versions of EasyManager and of the
// software it runs, read from dpkg's status file (world-readable, so the
// API reads it itself; ProtectSystem=strict leaves /var/lib/dpkg readable).

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/auth"
)

// dpkgStatus is the file versions are read from (a test changes it).
var dpkgStatus = "/var/lib/dpkg/status"

// SoftwareVersion is one piece of software on the host.
type SoftwareVersion struct {
	Key       string `json:"key" doc:"Stable identifier (mariadb, chrony …)"`
	Title     string `json:"title" doc:"Display name"`
	Role      string `json:"role" doc:"What it does here"`
	Package   string `json:"package" doc:"The Debian package the version is read from"`
	Installed bool   `json:"installed" doc:"The package is installed"`
	Version   string `json:"version,omitempty" required:"false" doc:"Its version, as dpkg has it"`
}

// SystemVersions is what the About tab lists.
type SystemVersions struct {
	EasyManager string            `json:"easymanager" doc:"This API's version (and commit)"`
	Software    []SoftwareVersion `json:"software"`
	Error       string            `json:"error,omitempty" required:"false" doc:"Why the package versions couldn't be read"`
}

var softwareList = []SoftwareVersion{
	{Key: "mariadb", Title: "MariaDB", Role: "EasyManager's own database", Package: "mariadb-server"},
	{Key: "chrony", Title: "Chrony", Role: "the host's time", Package: "chrony"},
}

// installedVersions reads package → version for installed packages from a
// dpkg status file.
func installedVersions(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var pkg, ver, status string
	flush := func() {
		if pkg != "" && strings.HasSuffix(status, " installed") {
			out[pkg] = ver
		}
		pkg, ver, status = "", "", ""
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "Package: "):
			pkg = strings.TrimSpace(strings.TrimPrefix(line, "Package: "))
		case strings.HasPrefix(line, "Version: "):
			ver = strings.TrimSpace(strings.TrimPrefix(line, "Version: "))
		case strings.HasPrefix(line, "Status: "):
			status = strings.TrimSpace(strings.TrimPrefix(line, "Status: "))
		}
	}
	flush()
	return out, sc.Err()
}

func readSystemVersions() SystemVersions {
	out := SystemVersions{EasyManager: versionString(), Software: make([]SoftwareVersion, 0, len(softwareList))}
	var got map[string]string
	f, err := os.Open(dpkgStatus)
	if err == nil {
		got, err = installedVersions(f)
		_ = f.Close()
	}
	if err != nil {
		out.Error = "reading the installed packages: " + err.Error()
	}
	for _, sw := range softwareList {
		if v, ok := got[sw.Package]; ok {
			sw.Installed, sw.Version = true, v
		}
		out.Software = append(out.Software, sw)
	}
	return out
}

func (s *Server) registerSystemVersions() {
	huma.Register(s.api, huma.Operation{OperationID: "getSystemVersions", Method: http.MethodGet, Path: "/system/versions",
		Summary: "Versions of EasyManager and the software it runs (MariaDB, chrony)", Tags: []string{"system"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body SystemVersions }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			return &struct{ Body SystemVersions }{Body: readSystemVersions()}, nil
		})
}
