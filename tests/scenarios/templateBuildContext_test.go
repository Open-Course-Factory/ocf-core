package scenarios_test

// B1: a build runs the setup script as a run would, and a run that carries
// lab context a build cannot have never copies one.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// The script a build runs is the one a run runs: set -e under its shebang,
// with the console user the run's scripts are told about.
func TestTemplateBuild_ScriptAndEnvironmentAsARunHasThem(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	uid := 1000
	require.NoError(t, db.Model(&template).Updates(map[string]any{"setup_script": "#!/bin/bash\napt-get install -y nginx", "session_user": uid}).Error)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"prebuild": true}).Code)

	waitForStoredBuilds(t, db, 1)
	require.Len(t, fake.requested(), 1)
	request := fake.requested()[0]
	assert.Equal(t, "#!/bin/bash\nset -e\napt-get install -y nginx", request.Script)
	assert.Equal(t, map[string]string{"OCF_SESSION_USER": "1000"}, request.Env)
}

func TestRecipeHash_SessionUserChangesIt(t *testing.T) {
	template := baseRecipe()
	uid := 1000
	template.SessionUser = &uid
	assert.NotEqual(t, recipeOf(baseRecipe()), recipeOf(template))
}

func uncachedLab(edit func(*models.Scenario)) *models.Scenario {
	lab := &models.Scenario{MachineTemplate: &models.MachineTemplate{SetupScript: "apt-get install -y nginx"}}
	edit(lab)
	return lab
}

func TestRunNeedsUncachedSetup_LabContextABuildCannotHave(t *testing.T) {
	db := freshTestDB(t)
	for name, lab := range map[string]*models.Scenario{
		"crash traps": uncachedLab(func(s *models.Scenario) { s.CrashTraps = true }),
		"extra disks": uncachedLab(func(s *models.Scenario) {
			s.MachineTemplate.Disks = []models.MachineDisk{{Name: "data", SizeGB: 1, Type: "filesystem", Path: "/srv"}}
		}),
		"script reads the language": uncachedLab(func(s *models.Scenario) { s.MachineTemplate.SetupScript = `echo "$OCF_LANG"` }),
	} {
		assert.True(t, services.RunNeedsUncachedSetup(db, lab, ""), name)
	}
	assert.False(t, services.RunNeedsUncachedSetup(db, uncachedLab(func(*models.Scenario) {}), ""), "a plain lab copies its build")
}

func TestRunNeedsUncachedSetup_LexiconForTheRunsLanguage(t *testing.T) {
	db, lab := lexiconScenario(t)
	require.NoError(t, db.Preload("MachineTemplate").First(&lab, "id = ?", lab.ID).Error)

	assert.True(t, services.RunNeedsUncachedSetup(db, &lab, "fr"))
	assert.True(t, services.RunNeedsUncachedSetup(db, &lab, ""), "no language picked: the lab's default, which has a lexicon")
}

// Through the launch route: a crash-traps lab builds its machine even with a
// ready build.
func TestLaunch_CrashTrapsLabWithAReadyBuild_BuildsItsMachine(t *testing.T) {
	fake := newFakeTemplateBuildTT(t)
	_, _, code := launchPrebuiltLabWith(t, fake, models.TemplateBuildReady, func(lab *models.Scenario) { lab.CrashTraps = true })
	require.Equal(t, http.StatusOK, code)

	_, named := fake.sessionBodies()[0]["template_build"]
	assert.False(t, named)
}

func TestRunNeedsUncachedSetup_NoLabOrNoMachine_BuildsItsMachine(t *testing.T) {
	db := freshTestDB(t)
	assert.True(t, services.RunNeedsUncachedSetup(db, nil, ""))
	assert.True(t, services.RunNeedsUncachedSetup(db, &models.Scenario{}, ""))
}
