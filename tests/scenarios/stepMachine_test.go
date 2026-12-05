package scenarios_test

// A step names the lab machine its scripts run on; empty is the main machine.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementController "soli/formations/src/entityManagement/routes"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func runStepMachineHook(t *testing.T, hookType hooks.HookType, newEntity, oldEntity any) error {
	t.Helper()
	return scenarioHooks.NewScenarioStepMachineHook(sharedTestDB).Execute(&hooks.HookContext{
		EntityName: "ScenarioStep", HookType: hookType, NewEntity: newEntity, OldEntity: oldEntity,
		UserID: "creator-1", UserRoles: []string{"member"},
	})
}

func TestStepMachine_MustNameAMachineOfTheLab(t *testing.T) {
	db := freshTestDB(t)
	lab := makeScenario(t, db, "step-machine-lab", "creator-1", nil, false)
	other := makeScenario(t, db, "other-lab", "creator-1", nil, false)
	require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: other.ID, Name: "client", Order: 1,
		MachineTemplateID: other.MainMachine().MachineTemplateID}).Error)
	require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: lab.ID, Name: "server", Order: 1,
		MachineTemplateID: lab.MainMachine().MachineTemplateID}).Error)

	step := func(machine string) *models.ScenarioStep {
		return &models.ScenarioStep{ScenarioID: lab.ID, Title: "Step", Machine: machine}
	}
	assert.NoError(t, runStepMachineHook(t, hooks.BeforeCreate, step(""), nil), "empty is the main machine")
	assert.NoError(t, runStepMachineHook(t, hooks.BeforeCreate, step("server"), nil))
	assert.Error(t, runStepMachineHook(t, hooks.BeforeCreate, step("client"), nil), "a machine of another lab")

	stored := step("")
	assert.Error(t, runStepMachineHook(t, hooks.BeforeUpdate, map[string]any{"machine": "nowhere"}, stored))
	assert.NoError(t, runStepMachineHook(t, hooks.BeforeUpdate, map[string]any{"machine": "server"}, stored))
	assert.NoError(t, runStepMachineHook(t, hooks.BeforeUpdate, map[string]any{"title": "Renamed"}, stored))
}

// A step copied into a lab without its machine runs on that lab's main
// machine instead of naming one the lab does not have.
func TestCopySteps_MachineTheTargetLacks_RunsOnItsMainMachine(t *testing.T) {
	db := freshTestDB(t)
	source := makeScenario(t, db, "source-lab", "creator-1", nil, false)
	target := makeScenario(t, db, "target-lab", "creator-1", nil, false)
	for _, lab := range []*models.Scenario{source, target} {
		require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: lab.ID, Name: "client", Order: 1,
			MachineTemplateID: lab.MainMachine().MachineTemplateID}).Error)
	}
	require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: source.ID, Name: "server", Order: 2,
		MachineTemplateID: source.MainMachine().MachineTemplateID}).Error)
	onServer := models.ScenarioStep{ScenarioID: source.ID, Title: "On server", Machine: "server"}
	onClient := models.ScenarioStep{ScenarioID: source.ID, Title: "On client", Order: 1, Machine: "client"}
	require.NoError(t, db.Create(&onServer).Error)
	require.NoError(t, db.Create(&onClient).Error)

	copies, err := services.NewScenarioDuplicateService(db).CopySteps(target.ID, []uuid.UUID{onServer.ID, onClient.ID}, nil)

	require.NoError(t, err)
	require.Len(t, copies, 2)
	assert.Equal(t, "", copies[0].Machine, "the target has no server")
	assert.Equal(t, "client", copies[1].Machine)
}

// stepRouter serves the generic step routes with the real registration and
// the step machine hook.
func stepRouter(t *testing.T, db *gorm.DB) *gin.Engine {
	t.Helper()
	original := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = original })
	scenarioRegistration.RegisterScenarioStep(ems.GlobalEntityRegistrationService)
	hook := scenarioHooks.NewScenarioStepMachineHook(db)
	_ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName())
	require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(hook))
	t.Cleanup(func() { _ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName()) })
	enforcer := authMocks.NewMockEnforcer()
	enforcer.EnforceFunc = func(params ...any) (bool, error) { return true, nil }
	originalEnforcer := casdoor.Enforcer
	casdoor.Enforcer = enforcer
	t.Cleanup(func() { casdoor.Enforcer = originalEnforcer })

	gen := entityManagementController.NewGenericController(db, nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", "admin-1")
		c.Set("userRoles", []string{"administrator"})
		c.Next()
	})
	base := ems.ResourceBasePath("ScenarioStep")
	api.POST(base, gen.AddEntity)
	api.PATCH(base+"/:id", gen.EditEntity)
	return r
}

// A step's machine goes through the generic step routes and back.
func TestStepMachine_ThroughTheStepRoutes_RoundTrip(t *testing.T) {
	db := freshTestDB(t)
	lab := makeScenario(t, db, "routed-steps", "creator-1", nil, false)
	require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: lab.ID, Name: "router", Order: 1,
		MachineTemplateID: lab.MainMachine().MachineTemplateID}).Error)
	r := stepRouter(t, db)
	base := ems.ResourceBasePath("ScenarioStep")

	w := callTemplates(t, r, http.MethodPost, base, map[string]any{"scenario_id": lab.ID, "title": "On the router", "order": 0, "machine": "router"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	assert.Equal(t, "router", created["machine"])
	url := base + "/" + created["id"].(string)

	assert.Equal(t, http.StatusBadRequest, callTemplates(t, r, http.MethodPatch, url, map[string]any{"machine": "nowhere"}).Code)
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, url, map[string]any{"machine": ""}).Code)
	var stored models.ScenarioStep
	require.NoError(t, db.First(&stored, "id = ?", created["id"]).Error)
	assert.Equal(t, "", stored.Machine, "back on the main machine")
}
