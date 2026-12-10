package scenarios_test

// Each machine of a lab run copies its template's build, as a lone machine
// does: tt-backend creates it from the build instead of running its setup.

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
)

// labBuildBackend is the backend the lab fixture's runs start on once it
// lists its backends.
const labBuildBackend = "b1"

// prebuildLabMachines makes the templates of the named machines public ones
// that ask for builds (no author's plan bounds their builds), each built and
// ready on labBuildBackend, and returns each
// machine's recipe hash.
func prebuildLabMachines(t *testing.T, f labRunFixture, machines ...string) map[string]string {
	t.Helper()
	f.tt.backends = []map[string]any{{"id": labBuildBackend, "connected": true, "is_default": true}}
	var labMachines []models.ScenarioMachine
	require.NoError(t, f.db.Where("scenario_id = ?", f.lab.ID).Find(&labMachines).Error)
	hashes := map[string]string{}
	for _, machine := range labMachines {
		name := machine.Name
		if machine.Order == models.MainMachineOrder {
			name = "main"
		}
		if !slices.Contains(machines, name) {
			continue
		}
		require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("id = ?", machine.MachineTemplateID).UpdateColumns(map[string]any{"prebuild": true, "is_public": true}).Error)
		template := reloadTemplate(t, f.db, machine.MachineTemplateID)
		require.NotEmpty(t, template.RecipeHash)
		require.NoError(t, models.RecordTemplateBuild(f.db, template.RecipeHash, labBuildBackend, models.TemplateBuildReady, ""))
		hashes[name] = template.RecipeHash
	}
	return hashes
}

// labMachineBuilds is the template build each machine of the last lab run
// asked tt-backend to copy, by machine name.
func (tt *labTTBackend) labMachineBuilds() map[string]any {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	builds := map[string]any{}
	for _, m := range tt.labBodies[len(tt.labBodies)-1]["machines"].([]any) {
		machine := m.(map[string]any)
		builds[machine["name"].(string)] = machine["template_build"]
	}
	return builds
}

func TestLaunchLab_ReadyTemplateBuilds_EachMachineAsksForItsBuild(t *testing.T) {
	f := newLabRunFixture(t, true)
	hashes := prebuildLabMachines(t, f, "main", "router")

	w := f.launch(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	builds := f.tt.labMachineBuilds()
	assert.Equal(t, hashes["router"], builds["router"])
	assert.Len(t, builds, 2)
	for name, build := range builds {
		if name != "router" {
			assert.Equal(t, hashes["main"], build, "the main machine")
		}
	}
}

func TestLaunchLab_EveryMachineCopiedFromItsBuild_NoSetupScriptRuns(t *testing.T) {
	f := newLabRunFixture(t, true)
	hashes := prebuildLabMachines(t, f, "main", "router")

	w := f.launch(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	terminals := f.labTerminals(t)
	require.Len(t, terminals, 2)
	assert.Equal(t, hashes["router"], terminals["router"].TemplateBuild)
	for _, terminal := range terminals {
		scripts := strings.Join(f.tt.scriptsOn(terminal.SessionID), "\n")
		assert.NotContains(t, scripts, "router-setup", terminal.LabMachine)
		assert.NotContains(t, scripts, "main-setup", terminal.LabMachine)
	}
}

// tt-backend lost the router's build: the run starts again with no build at
// all, every machine runs its setup script, and the router's build alone is
// forgotten and asked for again.
func TestLaunchLab_TemplateBuildMissingOnTheBackend_RunStartsAgainWithoutBuilds(t *testing.T) {
	f := newLabRunFixture(t, true)
	hashes := prebuildLabMachines(t, f, "main", "router")
	f.tt.lostBuildOf = "router"

	w := f.launch(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	for name, build := range f.tt.labMachineBuilds() {
		assert.Nil(t, build, name)
	}
	terminals := f.labTerminals(t)
	require.Len(t, terminals, 2)
	for name, terminal := range terminals {
		assert.Empty(t, terminal.TemplateBuild, name)
	}
	assert.Contains(t, strings.Join(f.tt.scriptsOn(terminals["router"].SessionID), "\n"), "router-setup")
	require.Eventually(t, func() bool {
		builds := storedBuilds(f.db, hashes["router"])
		return len(builds) == 1 && builds[0].Status == models.TemplateBuildBuilding
	}, 5*time.Second, 20*time.Millisecond, "the router's build is asked for again, and its answer kept")
	assert.Equal(t, 1, f.tt.callsTo(http.MethodPost+" /1.0/admin/template-builds"))
	mainBuilds := storedBuilds(f.db, hashes["main"])
	require.Len(t, mainBuilds, 1)
	assert.Equal(t, models.TemplateBuildReady, mainBuilds[0].Status, "the main machine's build is kept")
}

// callsTo counts the calls to call ("METHOD /path") that no other case answers.
func (tt *labTTBackend) callsTo(call string) int {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	count := 0
	for _, c := range tt.otherCalls {
		if c == call {
			count++
		}
	}
	return count
}

// Only the main machine's template asks for builds: the router is built from
// its distribution and runs its setup script, as before builds existed.
func TestLaunchLab_OneMachineWithoutABuild_ThatMachineRunsItsSetup(t *testing.T) {
	f := newLabRunFixture(t, true)
	hashes := prebuildLabMachines(t, f, "main")

	w := f.launch(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Nil(t, f.tt.labMachineBuilds()["router"])
	terminals := f.labTerminals(t)
	require.Len(t, terminals, 2)
	assert.Empty(t, terminals["router"].TemplateBuild)
	assert.Contains(t, strings.Join(f.tt.scriptsOn(terminals["router"].SessionID), "\n"), "router-setup")
	for name, terminal := range terminals {
		if name != "router" {
			assert.Equal(t, hashes["main"], terminal.TemplateBuild, "the main machine")
			assert.NotContains(t, strings.Join(f.tt.scriptsOn(terminal.SessionID), "\n"), "main-setup")
		}
	}
}

// A crash-traps lab hands its flags to each machine's setup: no build can
// hold them, so no machine copies one (RunNeedsUncachedSetup).
func TestLaunchLab_CrashTraps_NoMachineCopiesABuild(t *testing.T) {
	f := newLabRunFixture(t, true)
	prebuildLabMachines(t, f, "main", "router")
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).UpdateColumn("crash_traps", true).Error)

	w := f.launch(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	for name, build := range f.tt.labMachineBuilds() {
		assert.Nil(t, build, name)
	}
}
