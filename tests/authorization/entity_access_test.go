package authorization_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	"soli/formations/src/entityManagement/swagger"
)

type AccessThing struct {
	entityManagementModels.BaseModel
	entityManagementModels.Archivable
	Name string
}

type accessThingDto struct {
	Name string `json:"name"`
}

type accessThingRegistration = entityManagementInterfaces.TypedEntityRegistration[AccessThing, accessThingDto, accessThingDto, accessThingDto]

func registerAccessThing(t *testing.T, reg accessThingRegistration) *mocks.MockEnforcer {
	t.Helper()
	enforcer := mocks.NewMockEnforcer()
	prevEnforcer, prevRegistry := casdoor.Enforcer, ems.GlobalEntityRegistrationService
	t.Cleanup(func() {
		casdoor.Enforcer, ems.GlobalEntityRegistrationService = prevEnforcer, prevRegistry
		access.RouteRegistry.Reset()
	})
	casdoor.Enforcer = enforcer
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	access.RouteRegistry.Reset()

	reg.Converters = entityManagementInterfaces.TypedEntityConverters[AccessThing, accessThingDto, accessThingDto, accessThingDto]{
		ModelToDto: func(e *AccessThing) (accessThingDto, error) { return accessThingDto{Name: e.Name}, nil },
		DtoToModel: func(d accessThingDto) *AccessThing { return &AccessThing{Name: d.Name} },
	}
	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, "AccessThing", reg)
	return enforcer
}

func TestRegisterTypedEntity_AccessAndRoles_RefusesToBoot(t *testing.T) {
	assert.Panics(t, func() {
		registerAccessThing(t, accessThingRegistration{
			Access: &access.EntityAccess{Read: rules.AnyMember()},
			Roles:  entityManagementInterfaces.EntityRoles{Roles: map[string]string{access.RoleMember: "(GET)"}},
		})
	})
}

func TestRegisterTypedEntity_Access_DerivesCasbinRolesFromRules(t *testing.T) {
	enforcer := registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember(), Write: rules.AdminOnly()},
	})

	assert.Equal(t, map[string]string{
		access.RoleMember:        "(GET)",
		access.RoleAdministrator: "(GET|POST|PATCH|DELETE)",
	}, ems.GlobalEntityRegistrationService.GetAllEntityRoles()["AccessThing"].Roles)
	assert.Contains(t, enforcer.AddPolicyCalls, []any{access.RoleMember, "/api/v1/access-things/:id", "(GET)"})
	assert.NotContains(t, enforcer.AddPolicyCalls, []any{access.RoleMember, "/api/v1/access-things/:id", "(GET|POST|PATCH|DELETE)"})
}

func TestRegisterTypedEntity_AccessWithoutRuleForAnOperation_GrantsItToNoOne(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AdminOnly()},
	})

	assert.Equal(t, map[string]string{access.RoleAdministrator: "(GET)"},
		ems.GlobalEntityRegistrationService.GetAllEntityRoles()["AccessThing"].Roles)
}

func TestRegisterTypedEntity_Access_PermissionsPageStatesTheRules(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember(), Create: rules.AdminOnly()},
	})

	entities := access.RouteRegistry.GetReference().Entities
	assert.Equal(t, []access.EntityCRUDPermissions{{
		Entity: "AccessThing",
		Read:   access.AccessRule{Type: access.Public, Description: "Any logged-in user"},
		Create: access.AccessRule{Type: access.AdminOnly, Description: "Platform administrators only"},
		Update: access.AccessRule{Type: access.AdminOnly, Description: "No one: the operation is not offered"},
		Delete: access.AccessRule{Type: access.AdminOnly, Description: "No one: the operation is not offered"},
	}}, entities)
}

func TestRegisterTypedEntity_ArchivableWithAccess_ArchiveActionsFollowTheUpdateRule(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access:     &access.EntityAccess{Read: rules.AnyMember(), Update: rules.AnyMember()},
		Archivable: true,
	})

	routes := access.RouteRegistry.GetReference().Categories[0].Routes
	assert.Len(t, routes, 2)
	for _, route := range routes {
		assert.Equal(t, access.RoleMember, route.Role, route.Path)
		assert.Equal(t, rules.AnyMember().Describe(), route.Access, route.Path)
	}
}

func TestRegisterTypedEntity_ArchivableWithoutUpdateRule_OffersNoArchiveAction(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access:     &access.EntityAccess{Read: rules.AnyMember(), Create: rules.AdminOnly()},
		Archivable: true,
	})

	assert.Empty(t, ems.GlobalEntityRegistrationService.GetActions("AccessThing"))
	assert.Empty(t, access.RouteRegistry.GetReference().Categories)
}

func openSwaggerConfig() *entityManagementInterfaces.EntitySwaggerConfig {
	open := func() *entityManagementInterfaces.SwaggerOperation {
		return &entityManagementInterfaces.SwaggerOperation{Summary: "documented", Security: false}
	}
	return &entityManagementInterfaces.EntitySwaggerConfig{Tag: "access-things", GetAll: open(), GetOne: open(), Create: open(), Update: open(), Delete: open()}
}

func TestRegisterDocumentedRoutes_Access_LoginFollowsRulesNotSwagger(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access:        &access.EntityAccess{Read: rules.Public(), Write: rules.AdminOnly()},
		SwaggerConfig: openSwaggerConfig(),
	})

	assert.Equal(t, map[string]string{
		"GET /access-things":        "identify",
		"GET /access-things/:id":    "identify",
		"POST /access-things":       "login",
		"PATCH /access-things/:id":  "login",
		"DELETE /access-things/:id": "login",
	}, mountedEntityRoutes(t))
}

func TestMemberWritesWithoutBeforeHook_AccessWithoutSwaggerConfig_ReportsMemberWrites(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember(), Write: rules.AnyMember(), Delete: rules.AdminOnly()},
	})

	// DELETE is admin-only, but the member who created a row may still call
	// it on that row, so it needs a hook too.
	assert.Equal(t, []string{"AccessThing DELETE", "AccessThing PATCH", "AccessThing POST"},
		ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

func TestGenerateOpenAPISpec_Access_DocumentsMountedOperationsAndTheirLogin(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access:        &access.EntityAccess{Read: rules.Public(), Create: rules.AdminOnly()},
		SwaggerConfig: openSwaggerConfig(),
	})

	paths := swagger.NewDocumentationGenerator().GenerateOpenAPISpec()["paths"].(map[string]any)
	documented := map[string]bool{}
	for path, item := range paths {
		for method, op := range item.(map[string]any) {
			_, bearer := op.(map[string]any)["security"]
			documented[method+" "+path] = bearer
		}
	}
	assert.Equal(t, map[string]bool{
		"get /access-things":      false,
		"get /access-things/{id}": false,
		"post /access-things":     true,
	}, documented)
}

func TestRegisterDocumentedRoutes_AnyMemberRead_RequiresLogin(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access:        &access.EntityAccess{Read: rules.AnyMember()},
		SwaggerConfig: openSwaggerConfig(),
	})

	assert.Equal(t, map[string]string{
		"GET /access-things":     "login",
		"GET /access-things/:id": "login",
	}, mountedEntityRoutes(t))
}

// A member who creates a row gets Casbin PATCH and DELETE on it
// (AddDefaultAccessesForEntity), whatever the update and delete rules say.
func TestMemberWritesWithoutBeforeHook_MemberCreatesAdminUpdates_ReportsCreatorGrant(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember(), Create: rules.AnyMember(), Update: rules.AdminOnly()},
	})

	assert.Equal(t, []string{"AccessThing PATCH", "AccessThing POST"}, ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

func TestRegisterTypedEntity_PublicWriteRule_RefusesToBoot(t *testing.T) {
	for name, declared := range map[string]access.EntityAccess{
		"create": {Create: rules.Public()},
		"update": {Update: rules.Public()},
		"delete": {Delete: rules.Public()},
		"write":  {Write: rules.Public()},
	} {
		assert.Panics(t, func() { registerAccessThing(t, accessThingRegistration{Access: &declared}) }, name)
	}
}

type accessThingBusinessHook struct{}

func (accessThingBusinessHook) GetName() string       { return "access_thing_business_hook" }
func (accessThingBusinessHook) GetEntityName() string { return "AccessThing" }
func (accessThingBusinessHook) GetHookTypes() []hooks.HookType {
	return []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate, hooks.BeforeDelete}
}
func (accessThingBusinessHook) IsEnabled() bool                  { return true }
func (accessThingBusinessHook) GetPriority() int                 { return 50 }
func (accessThingBusinessHook) Execute(*hooks.HookContext) error { return nil }

// A business hook is no substitute for the rule hook of a write whose rule
// narrows who may pass: only the rule hook enforces that rule.
func TestMemberWritesWithoutBeforeHook_NarrowingRuleWithOnlyABusinessHook_ReportsTheWrite(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember(), Create: rules.AnyMember(), Update: rules.AdminOnly()},
	})
	hooks.GlobalHookRegistry.ClearAllHooks()
	t.Cleanup(hooks.GlobalHookRegistry.ClearAllHooks)
	require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(accessThingBusinessHook{}))

	assert.Equal(t, []string{"AccessThing PATCH"}, ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

func TestRegisterTypedEntity_OwnerRule_PermissionsPageNamesTheEntity(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.Owner("OwnerIDs")},
	})

	read := access.RouteRegistry.GetReference().Entities[0].Read
	assert.Equal(t, access.AccessRule{Type: access.EntityOwner, Entity: "AccessThing", Field: "OwnerIDs", Description: "The row's owner"}, read)
}

func TestRegisterTypedEntity_OwnerRuleOnAFieldThatCannotHoldAnOwner_RefusesToBoot(t *testing.T) {
	for _, field := range []string{"NoSuchField", "ID", "CreatedAt"} {
		assert.Panics(t, func() {
			registerAccessThing(t, accessThingRegistration{Access: &access.EntityAccess{Read: rules.Owner(field)}})
		}, field)
	}
	assert.NotPanics(t, func() {
		registerAccessThing(t, accessThingRegistration{Access: &access.EntityAccess{Read: rules.Owner("Name"), Write: rules.Owner("OwnerIDs")}})
	})
}

func TestMemberWritesWithoutBeforeHook_RuleHooksWired_ReportsOnlyWritesOpenToEveryMember(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember(), Create: rules.AnyMember(), Write: rules.Owner("OwnerIDs")},
	})
	hooks.GlobalHookRegistry.ClearAllHooks()
	t.Cleanup(hooks.GlobalHookRegistry.ClearAllHooks)
	ems.RegisterOwnershipHooks(nil)

	assert.Equal(t, []string{"AccessThing POST"}, ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

func TestMemberWritesWithoutBeforeHook_MemberCreatesAdminUpdates_RuleHookGuardsTheCreatorGrant(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember(), Create: rules.AnyMember(), Update: rules.AdminOnly()},
	})
	hooks.GlobalHookRegistry.ClearAllHooks()
	t.Cleanup(hooks.GlobalHookRegistry.ClearAllHooks)
	ems.RegisterOwnershipHooks(nil)

	assert.Equal(t, []string{"AccessThing POST"}, ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

func TestRegisterTypedEntity_OwnerCreateRule_PermissionsPageSaysSelfScoped(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.Owner("OwnerIDs"), Create: rules.Owner("OwnerIDs")},
	})

	create := access.RouteRegistry.GetReference().Entities[0].Create
	assert.Equal(t, access.AccessRule{Type: access.SelfScoped, Description: "Any logged-in user, recorded as the row's owner"}, create)
}

type squattingRuleHook struct{ accessThingBusinessHook }

func (squattingRuleHook) GetName() string { return hooks.RuleHookName("AccessThing") }

// A rule hook that cannot be registered leaves its writes unguarded: the boot
// must stop rather than log.
func TestRegisterOwnershipHooks_RuleHookRegistrationFails_RefusesToBoot(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("OwnerIDs")},
	})
	hooks.GlobalHookRegistry.ClearAllHooks()
	t.Cleanup(hooks.GlobalHookRegistry.ClearAllHooks)
	require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(squattingRuleHook{}))

	assert.Panics(t, func() { ems.RegisterOwnershipHooks(nil) })
}

type squattingOwnershipHook struct{ accessThingBusinessHook }

func (squattingOwnershipHook) GetName() string { return "AccessThingOwnershipHook" }

// The same holds for an ownership hook: without it, any member writes any row.
func TestRegisterOwnershipHooks_OwnershipHookRegistrationFails_RefusesToBoot(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Roles:           entityManagementInterfaces.EntityRoles{Roles: map[string]string{access.RoleMember: "(GET|POST|PATCH|DELETE)"}},
		OwnershipConfig: &access.OwnershipConfig{OwnerField: "Name", Operations: []string{"create", "update", "delete"}},
	})
	hooks.GlobalHookRegistry.ClearAllHooks()
	t.Cleanup(hooks.GlobalHookRegistry.ClearAllHooks)
	require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(squattingOwnershipHook{}))

	assert.Panics(t, func() { ems.RegisterOwnershipHooks(nil) })
}

// Archive and unarchive follow the update rule: when it admits every member,
// a member reaches them and some Before hook must guard them, as for PATCH.
func TestMemberWritesWithoutBeforeHook_ArchivableWithEveryMemberUpdate_ReportsArchiveActions(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access:     &access.EntityAccess{Read: rules.AnyMember(), Update: rules.AnyMember()},
		Archivable: true,
	})
	hooks.GlobalHookRegistry.ClearAllHooks()
	t.Cleanup(hooks.GlobalHookRegistry.ClearAllHooks)

	assert.Equal(t, []string{"AccessThing PATCH", "AccessThing archive", "AccessThing unarchive"},
		ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}
