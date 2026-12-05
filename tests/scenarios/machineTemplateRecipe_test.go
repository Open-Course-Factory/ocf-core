package scenarios_test

// Pins the recipe hash: what a template build bakes, and only that. A change
// to it is a new build; a change to anything a run applies on its own is not.

import (
	"net/http"
	"regexp"
	"testing"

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
		"size":           func(m *models.MachineTemplate) { m.InstanceType = "xl" },
		"hostname":       func(m *models.MachineTemplate) { m.Hostname = "web01" },
		"shell prompt":   func(m *models.MachineTemplate) { m.ShellPrompt = "$ " },
		"session user":   func(m *models.MachineTemplate) { uid := 1000; m.SessionUser = &uid },
		"disks": func(m *models.MachineTemplate) {
			m.Disks = []models.MachineDisk{{Name: "data", SizeGB: 1, Type: "filesystem", Path: "/srv"}}
		},
		"ports":         func(m *models.MachineTemplate) { m.Ports = []models.MachinePort{{Name: "eth1"}} },
		"feature order": func(m *models.MachineTemplate) { m.BuildFeatures = `[ "network" ]` },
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
	stored := reloadTemplate(t, db, *lab.MachineTemplateID)
	require.NotEmpty(t, stored.RecipeHash, "set on create")

	r := machineTemplateRouter(t, db, teacher, []string{"member"})
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+lab.MachineTemplateID.String(),
		map[string]any{"setup_script": "echo template edit", "mode": "all"}).Code)
	afterTemplateEdit := reloadTemplate(t, db, *lab.MachineTemplateID)
	assert.NotEqual(t, stored.RecipeHash, afterTemplateEdit.RecipeHash)

	patch := setupScenarioPatchRouter(t, db, teacher, []string{"member"})
	require.Equal(t, http.StatusNoContent, callTemplates(t, patch, http.MethodPatch, "/scenarios/"+lab.ID.String(),
		map[string]any{"setup_script": "echo lab edit"}).Code)
	afterLabEdit := reloadTemplate(t, db, *lab.MachineTemplateID)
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
