// Package appconfig loads the EasyManager management-plane configuration from
// /etc/easymanager/easymanager.yaml (or EASYMANAGER_CONFIG), with environment overrides.
//
// This file configures EasyManager itself (listen address, database, the
// key-encryption key). Everything else is set in the web UI.
package appconfig

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
)

// DefaultPath is the default configuration file location.
const DefaultPath = "/etc/easymanager/easymanager.yaml"

// Config is the management-plane configuration.
type Config struct {
	// HTTP is the UI/API listener.
	HTTP HTTP `yaml:"http"`
	// Database is the EasyManager management database (MariaDB).
	Database Database `yaml:"database"`
	// Secrets configures the key-encryption key source.
	Secrets Secrets `yaml:"secrets"`
	// Log configures logging.
	Log Log `yaml:"log"`
	// Auth tunes authentication.
	Auth Auth `yaml:"auth"`
	// Owner configures how EasyManager presents itself to the products it owns.
	Owner Owner `yaml:"owner"`
	// Network is EasyManager's own routed (L3) network: the transit interface,
	// the service /32 and OSPF. Applied by the root helper (easymanagerctl network).
	Network Network `yaml:"network"`
	// Fleet tunes how EasyManager reads the cluster.
	Fleet Fleet `yaml:"fleet"`
	// StateDir holds runtime state (snapshots, drafts cache).
	StateDir string `yaml:"state_dir"`
	// WebDir, if set, serves the UI from disk instead of the embedded build.
	WebDir string `yaml:"web_dir"`
}

// MinServiceInterval is the shortest allowed read interval of the Overview's Radio and Voice card.
const MinServiceInterval = 2 * time.Second

// Fleet settings.
type Fleet struct {
	// ServiceInterval is how often the products are read for the Overview's
	// Radio and Voice card (default 3 s, minimum 2 s).
	ServiceInterval time.Duration `yaml:"service_interval"`
}

// Owner settings: what EasyManager tells the products it owns about itself.
type Owner struct {
	// WebURL is EasyManager's web UI address as the products and users reach
	// it (https://host:port). Default: the listen address.
	WebURL string `yaml:"web_url"`
	// CallerAddresses are the addresses EasyManager calls the products from:
	// their owner token works only from them. Default: the listen address
	// (when it is a specific one), else empty (from anywhere).
	CallerAddresses []string `yaml:"caller_addresses"`
	// Transit and Address are EasyManager's transit address and its service
	// /32, shown on its card in every product's cluster diagram. Empty until
	// EasyManager has its own routed network.
	Transit string `yaml:"transit"`
	Address string `yaml:"address"`
}

// Network modes.
const (
	// NetworkL3 puts EasyManager on the cluster's routed transit network: a
	// transit address, a service /32 announced into OSPF, policy routing.
	NetworkL3 = "l3"
	// NetworkManagementOnly leaves EasyManager on its management network only.
	NetworkManagementOnly = "management-only"
)

// Network is EasyManager's network: management-only, or L3 on the transit.
type Network struct {
	// Mode is l3 or management-only (the default).
	Mode string `yaml:"mode" json:"mode"`
	// Transit is the OSPF transit NIC.
	Transit NetworkTransit `yaml:"transit" json:"transit"`
	// ServiceAddress is EasyManager's service /32 (IPv4, on the svc0 dummy).
	ServiceAddress string `yaml:"service_address" json:"service_address"`
	// Loopback is this node's own /32 on the loop0 dummy, announced into OSPF
	// (node-unique: a pair needs one per node; empty on a single node). On a
	// paired node node.yaml is the authority and the pairing writes it here.
	Loopback string `yaml:"loopback,omitempty" json:"loopback,omitempty"`
	// ServiceNetworks are the networks whose /32s are imported from OSPF.
	ServiceNetworks []string `yaml:"service_networks" json:"service_networks"`
	// OSPF settings.
	OSPF NetworkOSPF `yaml:"ospf" json:"ospf"`
}

// NetworkTransit is the transit interface.
type NetworkTransit struct {
	Interface string `yaml:"interface" json:"interface"`
	// Address is the transit address in CIDR form (198.51.100.2/24).
	Address string `yaml:"address" json:"address"`
	// Gateway is the transit network's router, the default route of table 200.
	Gateway string `yaml:"gateway" json:"gateway"`
	// MTU is the interface MTU; 0 leaves it as it is.
	MTU int `yaml:"mtu" json:"mtu"`
}

// NetworkOSPF is the OSPF area (default 0.0.0.0).
type NetworkOSPF struct {
	Area string `yaml:"area" json:"area"`
	// AuthKey turns on OSPF MD5 authentication (key id 1) on the transit interface. Never shown by the API: it comes
	// back as OSPFKeyMask, and sending the mask back keeps the key.
	AuthKey string `yaml:"auth_key,omitempty" json:"auth_key,omitempty"`
	// Hello and Dead are the transit interface's timers in seconds (0: FRR's defaults, 10 and 40).
	Hello int `yaml:"hello,omitempty" json:"hello,omitempty"`
	Dead  int `yaml:"dead,omitempty" json:"dead,omitempty"`
	// Cost is the transit interface's OSPF cost (0: FRR's default).
	Cost int `yaml:"cost,omitempty" json:"cost,omitempty"`
}

// OSPFKeyMask stands for a saved OSPF key in what the API returns.
const OSPFKeyMask = "********"

// HTTP listener settings. Listen must be an explicit address: EasyManager never
// binds 0.0.0.0/:: by default (brief §networking).
type HTTP struct {
	Listen   string `yaml:"listen"`
	TLSCert  string `yaml:"tls_cert"`
	TLSKey   string `yaml:"tls_key"`
	Insecure bool   `yaml:"insecure"` // plain HTTP; development only
}

// Database connection settings.
type Database struct {
	// Socket is the MariaDB Unix socket (preferred) or empty to use Address.
	Socket   string `yaml:"socket"`
	Address  string `yaml:"address"`
	Name     string `yaml:"name"`
	User     string `yaml:"user"`
	Password string `yaml:"password"` // only if not using socket auth
}

// Secrets settings.
type Secrets struct {
	// KEKCredential is the systemd credential name holding the KEK.
	KEKCredential string `yaml:"kek_credential"`
	// KEKFile is a fallback file path (development only).
	KEKFile string `yaml:"kek_file"`
}

// Log settings.
type Log struct {
	Level string `yaml:"level"`
	JSON  bool   `yaml:"json"`
}

// Auth settings.
type Auth struct {
	SessionTTL      time.Duration `yaml:"session_ttl"`
	SessionIdle     time.Duration `yaml:"session_idle"`
	LoginRatePerMin int           `yaml:"login_rate_per_min"`
	LockoutAfter    int           `yaml:"lockout_after"`
	LockoutFor      time.Duration `yaml:"lockout_for"`
	CookieSecure    bool          `yaml:"cookie_secure"`
}

// Defaults returns the built-in defaults.
func Defaults() Config {
	return Config{
		HTTP:     HTTP{Listen: "127.0.0.1:8443", TLSCert: "/var/lib/easymanager/tls/cert.pem", TLSKey: "/var/lib/easymanager/tls/key.pem"},
		Database: Database{Socket: "/run/mysqld/mysqld.sock", Name: "easymanager", User: "easymanager"},
		Secrets:  Secrets{KEKCredential: "easymanager-kek"},
		Log:      Log{Level: "info", JSON: true},
		Auth: Auth{
			SessionTTL:      12 * time.Hour,
			SessionIdle:     30 * time.Minute,
			LoginRatePerMin: 10,
			LockoutAfter:    10,
			LockoutFor:      15 * time.Minute,
			CookieSecure:    true,
		},
		Fleet:    Fleet{ServiceInterval: 3 * time.Second},
		Network:  Network{Mode: NetworkManagementOnly, OSPF: NetworkOSPF{Area: "0.0.0.0"}},
		StateDir: "/var/lib/easymanager",
	}
}

// Load reads the file at path (if it exists) over the defaults, then applies
// EASYMANAGER_* environment overrides.
func Load(path string) (Config, error) {
	c := Defaults()
	if path == "" {
		path = os.Getenv("EASYMANAGER_CONFIG")
	}
	if path == "" {
		path = DefaultPath
	}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := yaml.Unmarshal(b, &c); err != nil {
			return c, fmt.Errorf("parse %s: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
		// defaults only
	default:
		return c, fmt.Errorf("read %s: %w", path, err)
	}
	applyEnv(&c)
	return c, c.Validate()
}

func applyEnv(c *Config) {
	set := func(key string, dst *string) {
		if v, ok := os.LookupEnv(key); ok {
			*dst = v
		}
	}
	set("EASYMANAGER_HTTP_LISTEN", &c.HTTP.Listen)
	set("EASYMANAGER_DB_SOCKET", &c.Database.Socket)
	set("EASYMANAGER_DB_ADDRESS", &c.Database.Address)
	set("EASYMANAGER_DB_NAME", &c.Database.Name)
	set("EASYMANAGER_DB_USER", &c.Database.User)
	set("EASYMANAGER_DB_PASSWORD", &c.Database.Password)
	set("EASYMANAGER_KEK_FILE", &c.Secrets.KEKFile)
	set("EASYMANAGER_LOG_LEVEL", &c.Log.Level)
	set("EASYMANAGER_STATE_DIR", &c.StateDir)
	set("EASYMANAGER_WEB_DIR", &c.WebDir)
	if v, ok := os.LookupEnv("EASYMANAGER_HTTP_INSECURE"); ok {
		c.HTTP.Insecure = v == "1" || strings.EqualFold(v, "true")
		if c.HTTP.Insecure {
			c.Auth.CookieSecure = false
		}
	}
}

// Validate checks the configuration for unsafe or incomplete values.
func (c Config) Validate() error {
	var errs []error
	if c.Fleet.ServiceInterval < MinServiceInterval {
		errs = append(errs, fmt.Errorf("fleet.service_interval %s is below the minimum %s", c.Fleet.ServiceInterval, MinServiceInterval))
	}
	host := c.HTTP.Listen
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	host = strings.Trim(host, "[]")
	if host == "" || host == "0.0.0.0" || host == "::" {
		errs = append(errs, fmt.Errorf("http.listen %q: an explicit address is required (wildcard binds are not allowed by default)", c.HTTP.Listen))
	}
	if !c.HTTP.Insecure && (c.HTTP.TLSCert == "" || c.HTTP.TLSKey == "") {
		errs = append(errs, errors.New("http.tls_cert and http.tls_key are required unless http.insecure is set (development only)"))
	}
	if c.Database.Name == "" || c.Database.User == "" {
		errs = append(errs, errors.New("database.name and database.user are required"))
	}
	if c.Database.Socket == "" && c.Database.Address == "" {
		errs = append(errs, errors.New("database.socket or database.address is required"))
	}
	if err := c.Network.Validate(nil); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
