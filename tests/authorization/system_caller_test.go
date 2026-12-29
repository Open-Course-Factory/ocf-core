package authorization_tests

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	configModels "soli/formations/src/configuration/models"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

// openAdministratorGates points sqldb.DB at a database where every platform
// switch an AdministratorGate reads is on, so administrators pass every rule.
func openAdministratorGates(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&configModels.Feature{}))
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.MachineTemplatesFeatureKey, Name: "templates", Enabled: true}).Error)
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
	openAdministratorGates(t)
	service := ems.GlobalEntityRegistrationService
	checked := 0

	for entity := range service.GetAllDeclaredAccess() {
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
					assert.Equal(t, http.StatusForbidden, refusal.HTTPStatus, "%s %s", entity, hookType)
				}
			}
		}
	}
	assert.NotZero(t, checked, "no rule hook was found")
}

var writeHookTypes = map[hooks.HookType]bool{
	hooks.BeforeCreate: true, hooks.BeforeUpdate: true, hooks.BeforeDelete: true,
	hooks.BeforeArchive: true, hooks.BeforeUnarchive: true,
}
