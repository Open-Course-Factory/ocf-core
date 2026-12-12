package services

import (
	"fmt"

	access "soli/formations/src/auth/access"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
)

// rolesOrAccess returns the roles an entity's Casbin policies are built from:
// its Roles, or the ones derived from its Access declaration.
func rolesOrAccess(entityName string, roles entityManagementInterfaces.EntityRoles, declared *access.EntityAccess) entityManagementInterfaces.EntityRoles {
	if declared == nil {
		return roles
	}
	if len(roles.Roles) > 0 {
		panic(fmt.Sprintf("entity %q declares both Access and Roles: Roles is derived from Access, drop it", entityName))
	}
	return roles
}
