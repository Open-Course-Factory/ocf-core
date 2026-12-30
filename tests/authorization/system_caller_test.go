package authorization_tests

import (
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	configModels "soli/formations/src/configuration/models"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

// switchAdministratorGates points sqldb.DB at a database where every platform
// switch an AdministratorGate reads is on or off.
func switchAdministratorGates(t *testing.T, on bool) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&configModels.Feature{}))
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.MachineTemplatesFeatureKey, Name: "templates"}).Error)
	require.NoError(t, db.Model(&configModels.Feature{}).Where("key = ?", terminalServices.MachineTemplatesFeatureKey).Update("enabled", on).Error)
	prev := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = prev })
}

// Every narrowing write rule of the real registry lets the system caller
// through, as it lets an administrator, and still refuses a write made with
// no user: internal writers (crons, cascades, webhooks) state that they act as
// the system, an empty user never does. An entity that moves to Access is
// covered without a test of its own.
func TestRuleHooks_RealRegistry_AdmitTheSystemCallerAndRefuseAnEmptyUser(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	switchAdministratorGates(t, true)
	service := ems.GlobalEntityRegistrationService
	checked := 0

	for entity, declared := range service.GetAllDeclaredAccess() {
		ops, ok := service.GetEntityOps(entity)
		require.True(t, ok, entity)
		for hookType := range writeHookTypes {
			for _, hook := range hooks.GlobalHookRegistry.GetHooks(entity, hookType) {
				if hook.GetName() != hooks.RuleHookName(entity) {
					continue
				}
				checked++
				row := ops.NewModelInstance()
				system := &hooks.HookContext{EntityName: entity, HookType: hookType, NewEntity: row, OldEntity: row, System: true}
				assert.NoError(t, hook.Execute(system), "%s %s: the system caller is refused", entity, hookType)

				anonymous := &hooks.HookContext{EntityName: entity, HookType: hookType, NewEntity: row, OldEntity: row}
				err := hook.Execute(anonymous)
				var refusal *entityErrors.EntityError
				if assert.ErrorAs(t, err, &refusal, "%s %s: a write with no user passes", entity, hookType) {
					assert.Equal(t, refusalStatusForNoUser(hookType, declared.Read), refusal.HTTPStatus, "%s %s", entity, hookType)
				}
			}
		}
	}
	assert.NotZero(t, checked, "no rule hook was found")
}

// refusalStatusForNoUser: a write on a loaded row the caller may not read
// answers as for a missing id; a create, which loads none, or a row anyone
// reads, is a 403.
func refusalStatusForNoUser(hookType hooks.HookType, read access.Rule) int {
	if hookType == hooks.BeforeCreate || read == nil || read.AdmitsAnonymous() {
		return http.StatusForbidden
	}
	return http.StatusNotFound
}

// writeHookTypes maps each write hook to the method whose rule guards it.
var writeHookTypes = map[hooks.HookType]string{
	hooks.BeforeCreate: "POST", hooks.BeforeUpdate: "PATCH", hooks.BeforeDelete: "DELETE",
	hooks.BeforeArchive: "PATCH", hooks.BeforeUnarchive: "PATCH",
}

// A platform switch that holds administrators holds the system caller too:
// while machine templates are off, no internal code writes them either.
func TestRuleHooks_RealRegistry_ClosedAdministratorGateRefusesTheSystemCaller(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	switchAdministratorGates(t, false)
	service := ems.GlobalEntityRegistrationService
	checked := 0

	for entity, declared := range service.GetAllDeclaredAccess() {
		ops, _ := service.GetEntityOps(entity)
		for hookType, method := range writeHookTypes {
			rule := declared.RuleFor(method)
			if rule == nil || !access.GatesAdministrators(rule) {
				continue
			}
			for _, hook := range hooks.GlobalHookRegistry.GetHooks(entity, hookType) {
				if hook.GetName() != hooks.RuleHookName(entity) {
					continue
				}
				checked++
				row := ops.NewModelInstance()
				system := &hooks.HookContext{EntityName: entity, HookType: hookType, NewEntity: row, OldEntity: row, System: true}
				assert.Error(t, hook.Execute(system), "%s %s: the system caller passes a closed gate", entity, hookType)
			}
		}
	}
	assert.NotZero(t, checked, "no gated rule hook was found")
}

// Every ownership hook of the real registry lets the system caller through as
// it lets an administrator: an update or delete passes, and a create keeps the
// owner it names. A write with no user is still refused.
func TestOwnershipHooks_RealRegistry_AdmitTheSystemCallerAndRefuseAnEmptyUser(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	service := ems.GlobalEntityRegistrationService
	checked := 0

	for entity, config := range service.GetAllOwnershipConfigs() {
		ops, ok := service.GetEntityOps(entity)
		require.True(t, ok, entity)
		for hookType := range writeHookTypes {
			for _, hook := range hooks.GlobalHookRegistry.GetHooks(entity, hookType) {
				if hook.GetName() != entity+"OwnershipHook" {
					continue
				}
				checked++
				row := ops.NewModelInstance()
				owner := reflect.ValueOf(row).Elem().FieldByName(config.OwnerField)
				owner.SetString("named-owner")
				system := &hooks.HookContext{EntityName: entity, HookType: hookType, EntityID: "any", NewEntity: row, System: true}
				assert.NoError(t, hook.Execute(system), "%s %s: the system caller is refused", entity, hookType)
				assert.Equal(t, "named-owner", owner.String(), "%s %s: the system caller lost the named owner", entity, hookType)

				if hookType == hooks.BeforeCreate {
					continue // a create with no user is stamped, not refused
				}
				anonymous := &hooks.HookContext{EntityName: entity, HookType: hookType, EntityID: "any", NewEntity: row}
				var refusal *entityErrors.EntityError
				if assert.ErrorAs(t, hook.Execute(anonymous), &refusal, "%s %s: a write with no user passes", entity, hookType) {
					assert.Equal(t, http.StatusForbidden, refusal.HTTPStatus, "%s %s", entity, hookType)
				}
			}
		}
	}
	assert.NotZero(t, checked, "no ownership hook was found")
}

// checksBeforeRights are the hand-written Before hooks allowed to run before
// the rights hooks of their entity. Each writes nothing.
var checksBeforeRights = map[string]string{
	"machine_template_authorization": "answers 404 for a template the caller cannot read, and says why a write is refused",
	"group_member_class_required":    "answers 400 to every caller for a roster row naming no class: the class is mandatory",
}

// The generated rights hooks (rule and ownership) run before every other
// hand-written Before hook of the same entity and type, so no business hook,
// a cascade above all, acts on a write the rights then refuse. An entity that
// moves to Access is covered without a test of its own.
func TestRightsHooks_RealRegistry_RunBeforeEveryHandWrittenBeforeHook(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	service := ems.GlobalEntityRegistrationService
	guarded := map[string]bool{}
	for entity := range service.GetAllDeclaredAccess() {
		guarded[entity] = true
	}
	for entity := range service.GetAllOwnershipConfigs() {
		guarded[entity] = true
	}
	checked := 0

	for entity := range guarded {
		isRightsHook := func(h hooks.Hook) bool {
			return h.GetName() == hooks.RuleHookName(entity) || h.GetName() == entity+"OwnershipHook"
		}
		mayRunFirst := func(h hooks.Hook) bool {
			_, listed := checksBeforeRights[h.GetName()]
			return listed || isRightsHook(h)
		}
		for hookType := range writeHookTypes {
			ordered := hooks.GlobalHookRegistry.GetHooks(entity, hookType)
			for i, hook := range ordered {
				if isRightsHook(hook) {
					checked++
					assert.False(t, slices.ContainsFunc(ordered[:i], func(h hooks.Hook) bool { return !mayRunFirst(h) }),
						"%s %s: %s runs after a hand-written hook", entity, hookType, hook.GetName())
				}
			}
		}
	}
	assert.NotZero(t, checked, "no rights hook was found")
}
