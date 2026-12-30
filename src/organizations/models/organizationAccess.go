package models

import (
	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
)

// OrganizationReaders is who reads an organization: one with a live
// membership row there, whatever their role. An owner without a row does not
// read it, as under the membership read scope.
var OrganizationReaders = rules.OrgRoleAtLeast("ID", access.RoleMember)

// OrganizationManagers is who edits an organization: CanUserManageOrganization
// asks it too.
var OrganizationManagers = managersOf("ID")

// OrganizationOwners is who deletes an organization and sets how long its data
// is kept.
var OrganizationOwners = ownersOf("ID")

// managersOf: an active manager or owner of the live organization field names,
// or its owner_user_id, who manages it without a membership row (as
// CanUserManageOrganization always did; CheckOrgRole, on the custom routes,
// still asks for the row).
func managersOf(field string) access.Rule {
	return rules.AnyOf(rules.OrgRoleAtLeast(field, access.RoleManager), rules.OrganizationOwnedBy(field))
}

// ownersOf: an active owner of the live organization field names, or its
// owner_user_id, as in managersOf.
func ownersOf(field string) access.Rule {
	return rules.AnyOf(rules.OrgRoleAtLeast(field, access.RoleOwner), rules.OrganizationOwnedBy(field))
}
