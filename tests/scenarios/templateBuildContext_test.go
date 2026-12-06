package scenarios_test

// B1: a build runs the setup script as a run would, and a run that carries
// lab context a build cannot have never copies one.

import (
	"encoding/json"
	"net/http"
	"strings"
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
	assert.Equal(t, "#!/bin/bash\n"+asRun("apt-get install -y nginx"), request.Script)
	assert.Equal(t, map[string]string{"OCF_SESSION_USER": "1000"}, request.Env)
}

// A run calls the shebang's interpreter itself, without its flags: the build
// names that same interpreter.
func TestTemplateBuild_ShebangAsARunReadsIt(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	_, template := prebuildableTemplate(t, db)
	for script, sent := range map[string]string{
		"#!/usr/bin/env bash\necho hi": "#!/bin/bash\n" + asRun("echo hi"),
		"#!/bin/bash -x\necho hi":      "#!/bin/bash\n" + asRun("echo hi"),
		"#!/bin/sh\nset -eu\necho hi":  "#!/bin/sh\n" + maskNetworkWait + "set -eu\necho hi",
	} {
		template.SetupScript = script
		services.NewTemplateBuildService(db).RequestBuild(template, "b1")
		requests := fake.requested()
		assert.Equal(t, sent, requests[len(requests)-1].Script, script)
	}
}

func TestRecipeHash_SessionUserChangesIt(t *testing.T) {
	template := baseRecipe()
	uid := 1000
	template.SessionUser = &uid
	assert.NotEqual(t, recipeOf(baseRecipe()), recipeOf(template))
}

func uncachedLab(edit func(*models.Scenario)) *models.Scenario {
	lab := &models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{SetupScript: "apt-get install -y nginx"})}
	edit(lab)
	return lab
}

func TestRunNeedsUncachedSetup_LabContextABuildCannotHave(t *testing.T) {
	db := freshTestDB(t)
	for name, lab := range map[string]*models.Scenario{
		"crash traps": uncachedLab(func(s *models.Scenario) { s.CrashTraps = true }),
		"extra disks": uncachedLab(func(s *models.Scenario) {
			s.MainTemplate().Disks = []models.MachineDisk{{Name: "data", SizeGB: 1, Type: "filesystem", Path: "/srv"}}
		}),
		"script reads the language": uncachedLab(func(s *models.Scenario) { s.MainTemplate().SetupScript = `echo "$OCF_LANG"` }),
		// A build keeps the disk as the script leaves it, not what it left running.
		"script starts a service with systemd-run": withScript("systemd-run --unit=web python3 -m http.server"),
		"script starts nohup work":                 withScript("nohup ./worker.sh >/dev/null 2>&1"),
		"script starts setsid work":                withScript("setsid ./worker.sh"),
		"script backgrounds a command":             withScript("./worker.sh &\necho done"),
		// Persistent runs mount a fresh /data over what the build left there.
		"script uses /data": withScript("mkdir -p /data/www"),
		// A build runs as tpl-<hash>: state derived from it is wrong in a run.
		"script reads the hostname": withScript(`echo "$(hostname)" > /etc/motd`),
	} {
		assert.True(t, services.RunNeedsUncachedSetup(db, lab, ""), name)
	}
	assert.False(t, services.RunNeedsUncachedSetup(db, uncachedLab(func(*models.Scenario) {}), ""), "a plain lab copies its build")
	for name, script := range map[string]string{
		"and-chain":         "apt-get update && apt-get install -y nginx",
		"another data path": "mkdir -p /var/lib/data",
		"sets the hostname": "hostnamectl set-hostname web",
	} {
		assert.False(t, services.RunNeedsUncachedSetup(db, withScript(script), ""), name)
	}
}

func withScript(script string) *models.Scenario {
	return uncachedLab(func(s *models.Scenario) { s.MainTemplate().SetupScript = script })
}

// A template no run can copy a build of refuses prebuild: it would build for
// nothing.
func TestMachineTemplate_PrebuildOnAMachineRunsCannotCopy_Refused(t *testing.T) {
	db := freshTestDB(t)
	teacher, template := prebuildableTemplate(t, db)
	require.NoError(t, db.Model(&template).Update("setup_script", "nohup ./worker.sh &").Error)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"prebuild": true})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	// The front shows the refusal next to the switch by the field, and
	// words it by the one keyword in the reason.
	var answer struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				Field  string `json:"field"`
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer), w.Body.String())
	assert.Equal(t, "ENT004", answer.Error.Code)
	assert.Equal(t, "prebuild", answer.Error.Details.Field)
	assert.Contains(t, answer.Error.Details.Reason, "background")
	assert.NotContains(t, answer.Error.Details.Reason, "disk", "one keyword per reason")
	assert.False(t, reloadTemplate(t, db, template.ID).Prebuild)
}

func TestRunNeedsUncachedSetup_LexiconForTheRunsLanguage(t *testing.T) {
	db, lab := lexiconScenario(t)
	require.NoError(t, db.Preload("Machines.MachineTemplate").First(&lab, "id = ?", lab.ID).Error)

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

// ocf-front words each refusal by the one keyword its reason holds: every
// reason holds exactly one, its own.
func TestWhyRunsCannotCopyABuild_OneFrontKeywordPerReason(t *testing.T) {
	keywords := []string{"disk", "OCF_LANG", "background", "/data", "hostname"}
	for keyword, template := range map[string]models.MachineTemplate{
		"disk":       {Disks: []models.MachineDisk{{Name: "data", SizeGB: 1, Type: "filesystem", Path: "/srv"}}},
		"OCF_LANG":   {SetupScript: `echo "$OCF_LANG"`},
		"background": {SetupScript: "nohup ./worker.sh &"},
		"/data":      {SetupScript: "mkdir -p /data/www"},
		"hostname":   {SetupScript: `echo "$(hostname)" > /etc/motd`},
	} {
		reason := template.WhyRunsCannotCopyABuild()
		for _, other := range keywords {
			assert.Equal(t, other == keyword, strings.Contains(reason, other), "%s reason %q and keyword %s", keyword, reason, other)
		}
	}
}
