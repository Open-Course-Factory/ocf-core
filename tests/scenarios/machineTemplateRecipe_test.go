package scenarios_test

// Pins the recipe hash: what a template build bakes, and only that. A change
// to it is a new build; a change to anything a run applies on its own is not.

import (
	"net/http"
	"regexp"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementController "soli/formations/src/entityManagement/routes"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
)

func recipeOf(t models.MachineTemplate) string {
	return t.ComputeRecipeHash()
}

func baseRecipe() models.MachineTemplate {
	return models.MachineTemplate{InstanceType: "s", OsType: "deb", InstanceKind: models.InstanceKindContainer,
		SetupScript: "apt-get install -y nginx", BuildFeatures: `["network"]`,
		CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "debian-12", Priority: 0}}}
}

func TestRecipeHash_SixteenLowercaseHex(t *testing.T) {
	assert.Regexp(t, regexp.MustCompile(`^[0-9a-f]{16}$`), recipeOf(baseRecipe()))
}

func TestRecipeHash_WhatABuildBakesChangesIt(t *testing.T) {
	base := recipeOf(baseRecipe())
	for name, edit := range map[string]func(*models.MachineTemplate){
		"setup script":      func(m *models.MachineTemplate) { m.SetupScript = "apt-get install -y apache2" },
		"distribution":      func(m *models.MachineTemplate) { m.CompatibleInstanceTypes[0].InstanceType = "ubuntu-24" },
		"os type":           func(m *models.MachineTemplate) { m.OsType = "rpm" },
		"instance kind":     func(m *models.MachineTemplate) { m.InstanceKind = models.InstanceKindVM },
		"build features":    func(m *models.MachineTemplate) { m.BuildFeatures = `["network","docker"]` },
		"required features": func(m *models.MachineTemplate) { m.RequiredFeatures = `["docker"]` },
		"size":              func(m *models.MachineTemplate) { m.InstanceType = "xl" },
		"organization":      func(m *models.MachineTemplate) { org := uuid.New(); m.OrganizationID = &org },
	} {
		template := baseRecipe()
		edit(&template)
		assert.NotEqual(t, base, recipeOf(template), name)
	}
}

// Every run applies these itself, on the copied machine: a change to them
// keeps the build.
func TestRecipeHash_WhatARunAppliesKeepsIt(t *testing.T) {
	base := recipeOf(baseRecipe())
	for name, edit := range map[string]func(*models.MachineTemplate){
		"name and title": func(m *models.MachineTemplate) { m.Name, m.Title = "other", "Other" },
		"hostname":       func(m *models.MachineTemplate) { m.Hostname = "web01" },
		"shell prompt":   func(m *models.MachineTemplate) { m.ShellPrompt = "$ " },
		"disks": func(m *models.MachineTemplate) {
			m.Disks = []models.MachineDisk{{Name: "data", SizeGB: 1, Type: "filesystem", Path: "/srv"}}
		},
		"ports":         func(m *models.MachineTemplate) { m.Ports = []models.MachinePort{{Name: "eth1"}} },
		"feature order": func(m *models.MachineTemplate) { m.BuildFeatures = `[ "network" ]` },
		"size key case": func(m *models.MachineTemplate) { m.InstanceType = "S" },
		"blank extra image": func(m *models.MachineTemplate) {
			m.CompatibleInstanceTypes = append(m.CompatibleInstanceTypes, models.ScenarioInstanceType{InstanceType: " ", Priority: 1})
		},
	} {
		template := baseRecipe()
		edit(&template)
		assert.Equal(t, base, recipeOf(template), name)
	}
}

// The stored hash follows every write: create, template edit, and the lab's
// own machine edit.
func TestRecipeHash_StoredOnCreateAndKeptCurrent(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "lab", teacher, &orgID, false)
	stored := reloadTemplate(t, db, lab.MainMachine().MachineTemplateID)
	require.NotEmpty(t, stored.RecipeHash, "set on create")

	r := machineTemplateRouter(t, db, teacher, []string{"member"})
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+lab.MainMachine().MachineTemplateID.String(),
		map[string]any{"setup_script": "echo template edit", "mode": "all"}).Code)
	afterTemplateEdit := reloadTemplate(t, db, lab.MainMachine().MachineTemplateID)
	assert.NotEqual(t, stored.RecipeHash, afterTemplateEdit.RecipeHash)

	patch := setupScenarioPatchRouter(t, db, teacher, []string{"member"})
	require.Equal(t, http.StatusNoContent, callTemplates(t, patch, http.MethodPatch, "/scenarios/"+lab.ID.String(),
		map[string]any{"setup_script": "echo lab edit"}).Code)
	afterLabEdit := reloadTemplate(t, db, lab.MainMachine().MachineTemplateID)
	assert.NotEqual(t, afterTemplateEdit.RecipeHash, afterLabEdit.RecipeHash)
	assert.Equal(t, recipeOf(withImages(t, afterLabEdit)), afterLabEdit.RecipeHash)
}

func withImages(t *testing.T, template models.MachineTemplate) models.MachineTemplate {
	t.Helper()
	require.NoError(t, sharedTestDB.Where("machine_template_id = ?", template.ID).Find(&template.CompatibleInstanceTypes).Error)
	return template
}

func TestMachineTemplate_PrebuildSetOnCreateAndEdit(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateOrgRouter(t, db, teacher, []string{"member"})
	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "box", "instance_type": "s", "prebuild": true,
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	created := createdTemplate(t, db, w.Body.Bytes())
	assert.True(t, created.Prebuild)

	edit := machineTemplateRouter(t, db, teacher, []string{"member"})
	require.Equal(t, http.StatusNoContent, callTemplates(t, edit, http.MethodPatch, "/machine-templates/"+created.ID.String(), map[string]any{"prebuild": false}).Code)
	assert.False(t, reloadTemplate(t, db, created.ID).Prebuild)
}

// Images added through the administrators' image routes change the recipe:
// the stored hash follows.
func TestRecipeHash_ImageAddedThroughTheImageRoutes_Refreshed(t *testing.T) {
	db := freshTestDB(t)
	lab := makeScenario(t, db, "lab", "author", nil, false)
	before := reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).RecipeHash
	registerScenarioImageHooks(t, db)

	w := callTemplates(t, scenarioImageRouter(t, db), http.MethodPost, "/scenario-instance-types",
		map[string]any{"scenario_id": lab.ID, "instance_type": "debian-12", "priority": 0})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	after := reloadTemplate(t, db, lab.MainMachine().MachineTemplateID)
	assert.NotEqual(t, before, after.RecipeHash)
	assert.Equal(t, recipeOf(withImages(t, after)), after.RecipeHash)
}

func registerScenarioImageHooks(t *testing.T, db *gorm.DB) {
	t.Helper()
	hook := scenarioHooks.NewScenarioImageRecipeHook(db)
	_ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName())
	require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(hook))
	t.Cleanup(func() { _ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName()) })
}

func scenarioImageRouter(t *testing.T, db *gorm.DB) *gin.Engine {
	t.Helper()
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterScenarioInstanceType(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = originalSvc })
	gen := entityManagementController.NewGenericController(db, nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", "admin-1")
		c.Set("userRoles", []string{"administrator"})
		c.Next()
	})
	api.POST("/scenario-instance-types", gen.AddEntity)
	return r
}

// A lab given its own template keeps its images, and so its recipe.
func TestGiveMachineItsOwnTemplate_ImagesCopied(t *testing.T) {
	db := freshTestDB(t)
	lab := makeScenario(t, db, "lab", "author", nil, false)
	require.NoError(t, models.ReplaceTemplateImages(db, lab.MainMachine().MachineTemplateID, lab.ID,
		[]models.ScenarioInstanceType{{InstanceType: "debian-12", OsType: "deb"}}))
	shared := reloadTemplate(t, db, lab.MainMachine().MachineTemplateID)

	_, err := models.GiveMachineItsOwnTemplate(db, lab, *lab.MainMachine())
	require.NoError(t, err)
	require.NoError(t, db.Preload("Machines").First(lab, "id = ?", lab.ID).Error)

	own := withImages(t, reloadTemplate(t, db, lab.MainMachine().MachineTemplateID))
	require.NotEqual(t, shared.ID, own.ID)
	require.Len(t, own.CompatibleInstanceTypes, 1)
	assert.Equal(t, "debian-12", own.CompatibleInstanceTypes[0].InstanceType)
	assert.Equal(t, shared.RecipeHash, own.RecipeHash)
}

// No features is no features, however the list is written.
func TestRecipeHash_EmptyFeatureListsAreOneRecipe(t *testing.T) {
	unset := baseRecipe()
	unset.BuildFeatures, unset.RequiredFeatures = "", ""
	empty := baseRecipe()
	empty.BuildFeatures, empty.RequiredFeatures = "[]", "[]"
	assert.Equal(t, recipeOf(unset), recipeOf(empty))
}
