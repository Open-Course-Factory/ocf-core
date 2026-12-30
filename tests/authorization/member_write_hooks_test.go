package authorization_tests

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/mocks"
	authModels "soli/formations/src/auth/models"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	"soli/formations/src/initialization"
	"soli/formations/src/payment"
	testTools "soli/formations/tests/testTools"
)

// bootProductionEntitiesAndHooks registers every entity and hook in the order
// main.go does, against a throwaway registry restored on cleanup. It returns
// the empty database the hooks were given.
func bootProductionEntitiesAndHooks(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)

	prevEnforcer, prevRegistry, prevDB := casdoor.Enforcer, ems.GlobalEntityRegistrationService, sqldb.DB
	t.Cleanup(func() {
		casdoor.Enforcer, ems.GlobalEntityRegistrationService, sqldb.DB = prevEnforcer, prevRegistry, prevDB
		hooks.GlobalHookRegistry.ClearAllHooks()
	})
	sqldb.DB = db // the rule hooks read the framework's database, as in main.go
	casdoor.Enforcer = mocks.NewMockEnforcer()
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry.ClearAllHooks()
	registerProductionEntities(db)
	initialization.InitHooks(db, offlineAccounts{})
	return db
}

// registerProductionEntities is main.go's list of entity registrations, in
// its order, wired to db. main.go then registers the permissions and the
// Layer 2 enforcers, and calls initialization.InitHooks.
func registerProductionEntities(db *gorm.DB) {
	initialization.RegisterEntities()
	payment.InitPaymentEntities(db)
}

// offlineAccounts stands in for the Casdoor account client main.go gives
// InitHooks: forbidding or allowing an account succeeds and changes nothing,
// and every user id has the account accountEmail(id).
type offlineAccounts struct{ testTools.EmailAccounts }

func (offlineAccounts) SetForbidden(string, bool) error { return nil }

var accountEmail = testTools.AccountEmail

// TestMemberWritesWithoutBeforeHook_RealRegistry_ReportsNone asserts that
// every generic write a member may call runs at least one Before hook. Layer 2
// never enforces entity CRUD routes, so an unguarded one is open to every
// user.
func TestMemberWritesWithoutBeforeHook_RealRegistry_ReportsNone(t *testing.T) {
	bootProductionEntitiesAndHooks(t)

	assert.Empty(t, ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook(),
		"member-writable generic routes with no Before hook: add a hook (or an OwnershipConfig) for each")
}

// TestMemberWritesWithoutBeforeHook_GroupMemberRuleHookMissing_ReportsEveryWrite
// replays the 0.67.2 hole, when GroupMember PATCH let any member make
// themselves class owner: its writes are guarded by its rule hook now, and
// without it every one of them is reported.
func TestMemberWritesWithoutBeforeHook_GroupMemberRuleHookMissing_ReportsEveryWrite(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	require.NoError(t, hooks.GlobalHookRegistry.UnregisterHook(hooks.RuleHookName("GroupMember")))

	assert.Equal(t, []string{"GroupMember DELETE", "GroupMember PATCH", "GroupMember POST"}, ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

// CreatorGrantThing is a minimal generic entity for the creator-grant cases.
type CreatorGrantThing struct {
	entityManagementModels.BaseModel
	UserID string `json:"user_id"`
}

type creatorGrantThingDto struct {
	UserID string `json:"user_id"`
}

// bootCreatorGrantThing registers only CreatorGrantThing, with every generic
// route mounted unless mountCreate is false, and turns ownershipOps into
// hooks. "create" is always guarded so only PATCH/DELETE are under test.
func bootCreatorGrantThing(t *testing.T, memberMethods string, mountCreate bool, ownershipOps ...string) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)

	prevEnforcer, prevRegistry := casdoor.Enforcer, ems.GlobalEntityRegistrationService
	t.Cleanup(func() {
		casdoor.Enforcer, ems.GlobalEntityRegistrationService = prevEnforcer, prevRegistry
		hooks.GlobalHookRegistry.ClearAllHooks()
	})
	casdoor.Enforcer = mocks.NewMockEnforcer()
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry.ClearAllHooks()

	swaggerCfg := testTools.CRUDSwaggerConfig("creator-grant-things")
	if !mountCreate {
		swaggerCfg.Create = nil
	}
	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, "CreatorGrantThing",
		entityManagementInterfaces.TypedEntityRegistration[CreatorGrantThing, creatorGrantThingDto, creatorGrantThingDto, creatorGrantThingDto]{
			Converters: entityManagementInterfaces.TypedEntityConverters[CreatorGrantThing, creatorGrantThingDto, creatorGrantThingDto, creatorGrantThingDto]{
				ModelToDto: func(e *CreatorGrantThing) (creatorGrantThingDto, error) { return creatorGrantThingDto{UserID: e.UserID}, nil },
				DtoToModel: func(d creatorGrantThingDto) *CreatorGrantThing { return &CreatorGrantThing{UserID: d.UserID} },
			},
			Roles: entityManagementInterfaces.EntityRoles{Roles: map[string]string{
				access.RoleMember:        memberMethods,
				access.RoleAdministrator: "(GET|POST|PATCH|DELETE)",
			}},
			SwaggerConfig:   &swaggerCfg,
			OwnershipConfig: &access.OwnershipConfig{OwnerField: "UserID", Operations: append([]string{"create"}, ownershipOps...)},
		})
	ems.RegisterOwnershipHooks(db)
}

// TestMemberWritesWithoutBeforeHook_MemberCreatesNoUpdateDeleteHook_ReportsCreatorGrant
// covers the implicit per-row grant: after a generic create the creator may
// PATCH and DELETE that row, so both need a Before hook even when the declared
// member roles only say GET|POST.
func TestMemberWritesWithoutBeforeHook_MemberCreatesNoUpdateDeleteHook_ReportsCreatorGrant(t *testing.T) {
	bootCreatorGrantThing(t, "(GET|POST)", true)

	assert.Equal(t, []string{"CreatorGrantThing DELETE", "CreatorGrantThing PATCH"},
		ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

func TestMemberWritesWithoutBeforeHook_MemberCreatesWithUpdateDeleteHooks_ReportsNone(t *testing.T) {
	bootCreatorGrantThing(t, "(GET|POST)", true, "update", "delete")

	assert.Empty(t, ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

func TestMemberWritesWithoutBeforeHook_MemberCreatesWithUpdateHookOnly_ReportsDelete(t *testing.T) {
	bootCreatorGrantThing(t, "(GET|POST)", true, "update")

	assert.Equal(t, []string{"CreatorGrantThing DELETE"},
		ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

func TestMemberWritesWithoutBeforeHook_CreateNotMounted_ReportsNone(t *testing.T) {
	bootCreatorGrantThing(t, "(GET|POST)", false)

	assert.Empty(t, ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

func TestMemberWritesWithoutBeforeHook_CreateNotOpenToMember_ReportsNone(t *testing.T) {
	bootCreatorGrantThing(t, "(GET)", true)

	assert.Empty(t, ems.GlobalEntityRegistrationService.MemberWritesWithoutBeforeHook())
}

// Template builds are platform operations: administrators read them, no
// Member route exists.
func TestTemplateBuildRoutes_RealRegistry_AdministratorsOnly(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	enforcer := casdoor.Enforcer.(*mocks.MockEnforcer)

	var roles []string
	for _, policy := range enforcer.AddPolicyCalls {
		if len(policy) >= 2 && strings.HasPrefix(fmt.Sprint(policy[1]), "/api/v1/template-builds") {
			roles = append(roles, fmt.Sprint(policy[0]))
		}
	}
	require.NotEmpty(t, roles, "the registry grants the template-build routes")
	assert.NotContains(t, roles, string(authModels.Member), "a Member gets 403 on every template-build route")
}

// Switching a hook off at runtime turned off whatever it guarded: a rule hook,
// an ownership hook or a hand-written one such as group_member_role_change,
// opening that write to every member past Casbin (#699). Nothing used the
// toggle, nor the listing, which was hardcoded, so the generic hooks routes are
// gone; only the payment module's Stripe sync toggle remains.
func TestProductionPermissions_GenericHooksRoutes_AreNotDeclared(t *testing.T) {
	access.RouteRegistry.Reset()
	t.Cleanup(access.RouteRegistry.Reset)
	registerAllProductionPermissions()

	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/hooks"},
		{http.MethodPost, "/api/v1/hooks/:hook_name/enable"},
		{http.MethodPost, "/api/v1/hooks/:hook_name/disable"},
	} {
		_, declared := access.RouteRegistry.Lookup(route.method, route.path)
		assert.False(t, declared, route.method+" "+route.path)
	}
	_, declared := access.RouteRegistry.Lookup(http.MethodPost, "/api/v1/hooks/stripe/toggle")
	assert.True(t, declared, "the Stripe sync toggle stays")
}
