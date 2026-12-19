package scenarios_test

// A lab of one machine in the browser starts from its template's build, as the
// machines of a larger lab do.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configModels "soli/formations/src/configuration/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

// newPrebuiltLoneLab is a browser lab of one machine, on a public template
// with a ready build, and its layer's recipe.
func newPrebuiltLoneLab(t *testing.T) (labRunFixture, string) {
	t.Helper()
	f, _, hash := newPrebuiltBrowserLab(t)
	for _, part := range []any{&models.ScenarioCable{}, &models.ScenarioSwitch{}} {
		require.NoError(t, f.db.Where("scenario_id = ?", f.lab.ID).Delete(part).Error)
	}
	require.NoError(t, f.db.Where(`scenario_id = ? AND "order" > 0`, f.lab.ID).Delete(&models.ScenarioMachine{}).Error)
	require.NoError(t, f.db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", f.lab.ID).Update("machine", "").Error)
	var template models.MachineTemplate
	require.NoError(t, f.db.First(&template, "recipe_hash = ?", hash).Error)
	pointLabAt(t, f.db, f.lab, template.ID)
	return f, hash
}

// loneRun launches f and gives its run's terminal and what its page reads.
func loneRun(t *testing.T, f labRunFixture) (terminalModels.Terminal, dto.SessionResponse, string) {
	t.Helper()
	run := f.launchedRun(t)
	w := httptest.NewRecorder()
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.ID.String()+"/info", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info dto.SessionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	return terminalRow(t, f.db, *run.TerminalSessionID), info, w.Body.String()
}

func TestLaunchLoneBrowserMachine_ReadyBuild_TheInfoNamesItsLayer(t *testing.T) {
	f, hash := newPrebuiltLoneLab(t)

	terminal, info, _ := loneRun(t, f)

	assert.Equal(t, hash, terminal.TemplateBuild)
	assert.Empty(t, terminal.LabRunID, "it stays a lone machine")
	assert.Equal(t, []string{"network"}, info.Layers)
	assert.Equal(t, &dto.TemplateLayer{URL: "https://layers.example.org/5tack001/labinux-template-" + hash + "-feed.erofs",
		Size: 13_000_000, On: []string{"ba5e", "0e7"}, SHA256: layerSHA256}, info.TemplateLayer)
}

// Without a build to use, the lone machine still boots the network layer,
// whose systemctl stand-in a lab written as for a server needs.
func TestLaunchLoneBrowserMachine_NoBuildToUse_BootsTheNetworkLayerAlone(t *testing.T) {
	f, hash := newPrebuiltLoneLab(t)
	require.NoError(t, models.RecordTemplateBuild(f.db, hash, browserBuildBackend, models.TemplateBuildBuilding, ""))

	terminal, info, _ := loneRun(t, f)

	assert.Empty(t, terminal.TemplateBuild)
	assert.Equal(t, []string{"network"}, info.Layers)
	assert.Nil(t, info.TemplateLayer)
}

func TestLoneBrowserBuild_AskedBeforeItsScriptIsSkipped(t *testing.T) {
	for name, hasLayer := range map[string]bool{"layer there": true, "layer left out": false} {
		t.Run(name, func(t *testing.T) {
			f, hash := newPrebuiltLoneLab(t)
			addToMachine(t, f, 0, "echo solo-addition")
			main, router := offeredRun(t, f, hash)
			require.NoError(t, f.db.Where("session_id = ?", router).Delete(&terminalModels.Terminal{}).Error)
			require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", main).
				Updates(map[string]any{"lab_run_id": "", "lab_machine": "", "template_build": hash}).Error)
			machines, want, state := &layeredMachines{}, []string{"router-setup", "solo-addition"}, terminalModels.BuildStateReady
			if hasLayer {
				machines.booted = map[string]string{main: hash}
				want, state = []string{"solo-addition"}, terminalModels.BuildStateCopied
			}

			buildRunOn(t, f, machines, main)

			assert.Equal(t, want, machines.setupsOf(main, "router-setup", "solo-addition"))
			assert.Equal(t, state, terminalRow(t, f.db, main).BuildState)
		})
	}
}

// A lone machine's page is told what it shows, not what its template prefers.
func TestLaunchLoneBrowserMachine_DisplayFollowsTheSwitch(t *testing.T) {
	for desktopOn, want := range map[bool]string{true: "desktop", false: "terminal"} {
		f, _ := newPrebuiltLoneLab(t)
		require.NoError(t, f.db.Create(&configModels.Feature{Key: terminalServices.LocalMachineDesktopFeatureKey, Name: "y", Enabled: desktopOn}).Error)
		require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("1 = 1").Update("machine_display", models.ScenarioMachineDisplayDesktop).Error)

		_, info, _ := loneRun(t, f)

		assert.Equal(t, want, info.MachineDisplay)
	}
}
