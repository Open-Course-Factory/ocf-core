package services

import (
	"fmt"
	"maps"
	"strings"

	access "soli/formations/src/auth/access"
	"soli/formations/src/entityManagement/hooks"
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
	for _, method := range []string{"POST", "PATCH", "DELETE"} {
		if rule := declared.RuleFor(method); rule != nil && rule.AdmitsAnonymous() {
			panic(fmt.Sprintf("entity %q: its %s rule admits anonymous callers; a write needs at least a logged-in member", entityName, method))
		}
	}
	return rolesFromAccess(*declared)
}

// crudMethods is in the order today's Roles strings list them, so derived
// policies are byte-identical to hand-written ones.
var crudMethods = []string{"GET", "POST", "PATCH", "DELETE"}

// rolesFromAccess grants administrators every operation that has a rule, and
// members those whose rule admits them. A role granted nothing gets no key.
func rolesFromAccess(declared access.EntityAccess) entityManagementInterfaces.EntityRoles {
	var memberMethods, adminMethods []string
	for _, method := range crudMethods {
		rule := declared.RuleFor(method)
		if rule == nil {
			continue
		}
		adminMethods = append(adminMethods, method)
		if rule.AdmitsMembers() {
			memberMethods = append(memberMethods, method)
		}
	}
	roles := map[string]string{}
	for role, methods := range map[string][]string{access.RoleMember: memberMethods, access.RoleAdministrator: adminMethods} {
		if len(methods) > 0 {
			roles[role] = "(" + strings.Join(methods, "|") + ")"
		}
	}
	return entityManagementInterfaces.EntityRoles{Roles: roles}
}

var notOffered = access.AccessRule{Type: access.AdminOnly, Description: "No one: the operation is not offered"}

// describeOperation states who may call a CRUD operation: from its declared
// rule when the entity has Access, else derived from Roles and ownership.
func describeOperation(entityName, method string, roles entityManagementInterfaces.EntityRoles, ownership *access.OwnershipConfig, declared *access.EntityAccess) access.AccessRule {
	if declared == nil {
		return deriveAccessRule(roles, method, entityName, ownership)
	}
	if rule := declared.RuleFor(method); rule != nil {
		return rule.Describe()
	}
	return notOffered
}

// offersArchive reports whether an archivable entity gets its archive and
// unarchive actions: they follow the update rule, so an entity that declares
// Access without one offers no archiving to anyone.
func offersArchive(declared *access.EntityAccess) bool {
	return declared == nil || declared.RuleFor("PATCH") != nil
}

// GetAllDeclaredAccess returns the Access declaration of every entity that has
// one, keyed by entity name.
func (s *EntityRegistrationService) GetAllDeclaredAccess() map[string]*access.EntityAccess {
	return maps.Clone(s.declaredAccess)
}

// declaredMemberWritesWithoutBeforeHook lists the mounted writes of an Access
// entity a member may call while no Before hook guards them.
func declaredMemberWritesWithoutBeforeHook(entityName string, declared access.EntityAccess) []string {
	var unguarded []string
	create := declared.RuleFor("POST")
	memberCreates := create != nil && create.AdmitsMembers()
	for _, route := range memberWriteRoutes {
		rule := declared.RuleFor(route.method)
		if rule == nil || !memberMayCall(route.method, rule.AdmitsMembers(), memberCreates) {
			continue
		}
		if len(hooks.GlobalHookRegistry.GetHooks(entityName, route.hookType)) == 0 {
			unguarded = append(unguarded, entityName+" "+route.method)
		}
	}
	return unguarded
}

// documentDeclaredAccess makes an Access entity's Swagger tell what its rules
// enforce: an operation without a rule is not mounted, so it is not documented,
// and an operation needs a token unless its rule admits anonymous callers.
func documentDeclaredAccess(config *entityManagementInterfaces.EntitySwaggerConfig, declared access.EntityAccess) {
	if config == nil {
		return
	}
	for _, op := range []struct {
		method    string
		operation **entityManagementInterfaces.SwaggerOperation
	}{
		{"GET", &config.GetAll},
		{"GET", &config.GetOne},
		{"POST", &config.Create},
		{"PATCH", &config.Update},
		{"DELETE", &config.Delete},
	} {
		if *op.operation == nil {
			continue
		}
		rule := declared.RuleFor(op.method)
		if rule == nil {
			*op.operation = nil
			continue
		}
		(*op.operation).Security = !rule.AdmitsAnonymous()
	}
}
