// Package app defines explicit policy contracts shared across CLI and MCP entrypoints.
package app

// IndexRole identifies whether a host owns its local index store or reads a shared index.
type IndexRole string

const (
	// RoleLocalOwner builds and maintains its own local index store.
	RoleLocalOwner IndexRole = "local-owner"
	// RoleSharedClient reads an externally managed shared-group index without building locally.
	RoleSharedClient IndexRole = "shared-client"
)

// RoleInput captures the store and environment state needed to classify an index role.
type RoleInput struct {
	SharedGroup bool
	Manual      bool
	HasManifest bool
	IndexState  string
}

// RolePolicy captures the resolved lifecycle decisions for a store role.
type RolePolicy struct {
	role RoleInput
	kind IndexRole
}

// ResolveRolePolicy derives the index ownership role and install policy from RoleInput.
func ResolveRolePolicy(in RoleInput) RolePolicy {
	kind := RoleLocalOwner
	if in.SharedGroup && in.Manual {
		kind = RoleSharedClient
	}
	return RolePolicy{role: in, kind: kind}
}

// Role returns the resolved IndexRole.
func (p RolePolicy) Role() IndexRole {
	return p.kind
}

// AutoBuildOnInstall reports whether an install run should probe local stores and build an index.
func (p RolePolicy) AutoBuildOnInstall() bool {
	return !p.role.Manual && !p.role.HasManifest
}

// ReadyClient reports whether a shared-index client already has a usable index to read.
func (p RolePolicy) ReadyClient() bool {
	return p.kind == RoleSharedClient && p.role.IndexState == "ok"
}

// SuppressStoreDenied reports whether unreadable local store warnings should be omitted.
func (p RolePolicy) SuppressStoreDenied() bool {
	return p.kind == RoleSharedClient
}
