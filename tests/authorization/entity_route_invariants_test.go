package authorization_tests

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	controller "soli/formations/src/entityManagement/routes"
)

// Every generic route the real registry mounts follows its entity's
// declaration: a route of an Access entity has a rule, needs a login unless
// that rule admits anonymous callers, and is open to members in Casbin iff the
// rule admits them; a route of a Roles entity needs a login unless its
// SwaggerOperation says Security: false. Action routes always need a login.
// A new entity is covered without a test of its own. Member writes are
// checked by TestMemberWritesWithoutBeforeHook_RealRegistry_ReportsNone.
func TestEntityRoutes_RealRegistry_FollowTheirDeclaration(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	routes := mountedEntityRoutes(t)
	enforcer := casdoor.Enforcer.(*mocks.MockEnforcer)
	service := ems.GlobalEntityRegistrationService
	entityOf := entityByPath()
	declaredAccess := service.GetAllDeclaredAccess()

	for route, guard := range routes {
		method, path, _ := strings.Cut(route, " ")
		entity := entityOf(path)
		if entity == "" {
			continue
		}
		base := ems.ResourceBasePath(entity)
		if path != base && path != base+"/:id" {
			assert.Equal(t, "login", guard, "%s: action %s is mounted without login", entity, route)
			continue
		}
		if declared := declaredAccess[entity]; declared != nil {
			assertRouteFollowsRule(t, enforcer, entity, route, guard, declared.RuleFor(method))
			continue
		}
		op := swaggerOperation(service.GetSwaggerConfig(entity), method, path == base)
		if assert.NotNil(t, op, "%s: %s is mounted without a SwaggerOperation", entity, route) {
			assert.Equal(t, op.Security, guard == "login", "%s: %s login does not match Security: %v", entity, route, op.Security)
		}
	}
}

// The generic handlers find their entity from the request path. Singularizing
// the path broke every entity whose name is plural (UsageMetrics → 500).
func TestEntityRoutes_RealRegistry_PathResolvesToItsEntity(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	entityOf := entityByPath()

	for route := range mountedEntityRoutes(t) {
		_, path, _ := strings.Cut(route, " ")
		if entity := entityOf(path); entity != "" {
			assert.Equal(t, entity, controller.GetEntityNameFromPath("/api/v1"+path), route)
		}
	}
}

func assertRouteFollowsRule(t *testing.T, enforcer *mocks.MockEnforcer, entity, route, guard string, rule access.Rule) {
	t.Helper()
	if !assert.NotNil(t, rule, "%s: %s is mounted without a rule", entity, route) {
		return
	}
	wantGuard := "login"
	if rule.AdmitsAnonymous() {
		wantGuard = "identify"
	}
	assert.Equal(t, wantGuard, guard, "%s: %s guard does not match its rule (%s)", entity, route, rule.Describe().Description)

	method, path, _ := strings.Cut(route, " ")
	assert.Equal(t, rule.AdmitsMembers(), memberGrantedMethod(enforcer, "/api/v1"+path, method),
		"%s: %s member Casbin policy does not match its rule (%s)", entity, route, rule.Describe().Description)
}

func memberGrantedMethod(enforcer *mocks.MockEnforcer, path, method string) bool {
	for _, call := range enforcer.AddPolicyCalls {
		if call[0] == access.RoleMember && call[1] == path && strings.Contains(fmt.Sprint(call[2]), method) {
			return true
		}
	}
	return false
}

func swaggerOperation(config *entityManagementInterfaces.EntitySwaggerConfig, method string, list bool) *entityManagementInterfaces.SwaggerOperation {
	if config == nil {
		return nil
	}
	switch {
	case method == "GET" && list:
		return config.GetAll
	case method == "GET" && !list:
		return config.GetOne
	case method == "POST":
		return config.Create
	case method == "PATCH":
		return config.Update
	case method == "DELETE":
		return config.Delete
	}
	return nil
}

// Every declared entity of the real registry has its rule hook exactly on
// the writes whose rule narrows who may pass, archive and unarchive following
// the update rule. An entity that moves to Access is covered without a table
// to edit.
func TestRuleHooks_RealRegistry_GuardExactlyTheNarrowingWrites(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	ruleOf := map[hooks.HookType]string{
		hooks.BeforeCreate: "POST", hooks.BeforeUpdate: "PATCH", hooks.BeforeDelete: "DELETE",
		hooks.BeforeArchive: "PATCH", hooks.BeforeUnarchive: "PATCH",
	}

	for entity, declared := range ems.GlobalEntityRegistrationService.GetAllDeclaredAccess() {
		for hookType, method := range ruleOf {
			rule := declared.RuleFor(method)
			narrows := rule != nil && !access.AdmitsEveryMember(rule)
			hasRuleHook := slices.ContainsFunc(hooks.GlobalHookRegistry.GetHooks(entity, hookType), func(h hooks.Hook) bool {
				return h.GetName() == hooks.RuleHookName(entity)
			})
			assert.Equal(t, narrows, hasRuleHook, "%s: rule hook on %s", entity, hookType)
		}
	}
}

// Every entity action the real registry declares (archive actions included)
// uses a rule type Layer 2 can enforce: an unknown type passes every caller.
// The strict permission guard sees only module routes, not entity actions.
func TestEntityActions_RealRegistry_UseEnforcedRuleTypes(t *testing.T) {
	access.RouteRegistry.Reset()
	access.ResetEnforcers()
	t.Cleanup(access.RouteRegistry.Reset)
	t.Cleanup(access.ResetEnforcers)
	bootProductionEntitiesAndHooks(t)
	access.RegisterBuiltinEnforcers(&mockEntityLoader{}, &mockMembershipChecker{})

	err := access.ValidatePermissionSetupStrict(newStrictTestRouter())
	if err == nil {
		return
	}
	for _, category := range access.RouteRegistry.GetReference().Categories {
		for _, route := range category.Routes {
			if strings.Contains(err.Error(), string(route.Access.Type)) {
				t.Errorf("%s: %s %s uses rule type %q, which has no enforcer", category.Name, route.Method, route.Path, route.Access.Type)
			}
		}
	}
}
