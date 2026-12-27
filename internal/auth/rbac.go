package auth

import "slices"

// Permission is a fine-grained capability checked by API operations.
type Permission string

// Permissions. Keep in sync with the UI (web/src/lib/permissions.ts).
const (
	PermSystemRead  Permission = "system.read"
	PermSystemWrite Permission = "system.write"
	// PermSystemPower reboots or shuts down this node. Admin only by default: a shutdown cannot be undone from the API.
	PermSystemPower Permission = "system.power"
	PermUsersManage Permission = "users.manage"
	PermAuditRead   Permission = "audit.read"
	PermJobsRead    Permission = "jobs.read"
	// PermClusterRead views the cluster EasyManager holds: its pairs and
	// nodes, the live view it reads from the packet core, and the adoption
	// (never the core's token).
	PermClusterRead Permission = "cluster.read"
	// PermClusterWrite adopts a cluster (pins the core's certificate and
	// stores its token) and forgets it. Admin and operator.
	PermClusterWrite Permission = "cluster.write"
	// PermClusterControl switches pairs over (Make Active) through the
	// packet core and confirms the core's second node's certificate. Admin
	// and operator. The core checks its own ha.write of the stored token.
	PermClusterControl Permission = "cluster.control"
	// PermProductsWrite changes a product's settings through EasyManager's API forwarder (/products/{core|ims|dns}/...), which
	// calls the product with EasyManager's owner token: for automation (the Claude skill, scripts) with a service-account token.
	PermProductsWrite Permission = "products.write"
	// PermBackupFull makes, downloads, inspects, schedules and restores the unified cluster backup. The file holds every
	// key and subscriber of the cluster, so only admin has it by default.
	PermBackupFull Permission = "backup.full"
	// PermDiagRun runs the diagnostic tools of this node (ping, traceroute, dig, port checks, interface and socket dumps,
	// journal reads, a packet capture) and builds and downloads the support bundles, its own and the cluster's. A capture
	// holds subscriber traffic and a bundle holds the configuration, so it is admin and operator only.
	PermDiagRun Permission = "diag.run"
)

// AllPermissions lists every permission with a description.
var AllPermissions = []struct {
	Name        Permission `json:"name"`
	Description string     `json:"description"`
}{
	{PermSystemRead, "View system status and settings"},
	{PermSystemWrite, "Change system settings (the UI certificate)"},
	{PermSystemPower, "Reboot or shut down this node (a shut-down node can be started again only by its hypervisor)"},
	{PermUsersManage, "Manage users, roles, service accounts and API tokens"},
	{PermAuditRead, "Read the audit log"},
	{PermJobsRead, "View jobs and workflow progress"},
	{PermClusterRead, "View the cluster: its pairs, nodes, roles, versions and the live view read from the packet core"},
	{PermClusterWrite, "Adopt a cluster (pin the packet core's certificate, store its API token) and forget it"},
	{PermClusterControl, "Control the cluster: make a node of any pair active (switchover) through the packet core"},
	{PermProductsWrite, "Change product settings through the API forwarder (/products/{core|ims|dns}/api/v1/...): EasyManager calls the product with its owner token and audits every write; also lets a token read the products' backups, secrets and accounts that way"},
	{PermDiagRun, "Run the diagnostic tools (ping, traceroute, dig, port check, packet capture, journal reads) and build and download the support bundle, of this node and of every node of the cluster (a capture holds subscriber traffic)"},
	{PermBackupFull, "Make, download, inspect, schedule and restore the unified cluster backup (it holds every secret of the cluster: SIM keys, SUCI keys, certificates, owner tokens)"},
}

// BuiltinRole describes a role created at first start.
type BuiltinRole struct {
	Name        string
	Description string
	Permissions []Permission
}

// BuiltinRoles are seeded on first start; they can't be deleted.
var BuiltinRoles = []BuiltinRole{
	{
		Name:        "admin",
		Description: "Full control, including users and service accounts",
		Permissions: allPerms(),
	},
	{
		Name:        "operator",
		Description: "Day-to-day operation: the cluster, its adoption, jobs and the audit log",
		Permissions: []Permission{
			PermSystemRead, PermAuditRead, PermJobsRead,
			PermClusterRead, PermClusterWrite, PermClusterControl, PermDiagRun,
		},
	},
	{
		Name:        "viewer",
		Description: "Read-only access",
		Permissions: []Permission{
			PermSystemRead, PermJobsRead, PermClusterRead,
		},
	},
}

// Built-in roles for service accounts (automation); people can hold them
// too.
func init() {
	var reads []Permission
	for _, p := range AllPermissions {
		if len(p.Name) > 5 && string(p.Name[len(p.Name)-5:]) == ".read" {
			reads = append(reads, p.Name)
		}
	}
	BuiltinRoles = append(BuiltinRoles,
		BuiltinRole{Name: "automation-readonly", Description: "Machines: read everything, change nothing", Permissions: reads},
	)
}

func allPerms() []Permission {
	out := make([]Permission, 0, len(AllPermissions))
	for _, p := range AllPermissions {
		out = append(out, p.Name)
	}
	return out
}

// ValidPermission reports whether p is a known permission.
func ValidPermission(p Permission) bool {
	return slices.Contains(allPerms(), p)
}
