package auth

import "slices"

// Permission is a fine-grained capability checked by API operations.
type Permission string

// Permissions. Keep in sync with the UI (web/src/lib/permissions.ts).
const (
	PermSystemRead  Permission = "system.read"
	PermSystemWrite Permission = "system.write"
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
)

// AllPermissions lists every permission with a description.
var AllPermissions = []struct {
	Name        Permission `json:"name"`
	Description string     `json:"description"`
}{
	{PermSystemRead, "View system status and settings"},
	{PermSystemWrite, "Change system settings (the UI certificate)"},
	{PermUsersManage, "Manage users, roles, service accounts and API tokens"},
	{PermAuditRead, "Read the audit log"},
	{PermJobsRead, "View jobs and workflow progress"},
	{PermClusterRead, "View the cluster: its pairs, nodes, roles, versions and the live view read from the packet core"},
	{PermClusterWrite, "Adopt a cluster (pin the packet core's certificate, store its API token) and forget it"},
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
			PermClusterRead, PermClusterWrite,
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
