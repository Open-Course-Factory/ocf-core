package scenarios_test

// Each machine of a lab run copies its template's build, as a lone machine
// does: tt-backend creates it from the build instead of running its setup.

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
)

// labBuildBackend is the backend the lab fixture's runs start on once it
// lists its backends.
const labBuildBackend = "b1"

// prebuildLabMachines makes the templates of the named machines ask for
// builds, each built and ready on labBuildBackend, and returns each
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
		require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("id = ?", machine.MachineTemplateID).UpdateColumn("prebuild", true).Error)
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
