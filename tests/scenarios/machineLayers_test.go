package scenarios_test

// A machine template may boot, in the learner's browser, extra image layers
// over the network layer (MachineTemplate.MachineLayers), from the platform's
// list (models.LocalMachineLayers): k3s for a Kubernetes lab.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func TestMachineTemplate_MachineLayers_FromTheListSaved_OthersRefused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})
	body := func(name, layers string, prebuild bool) map[string]any {
		return map[string]any{"name": name, "title": name, "instance_type": "s", "organization_id": orgID,
			"machine_layers": layers, "prebuild": prebuild}
	}

	w := callTemplates(t, r, http.MethodPost, "/machine-templates", body("k3s-node", `["k3s"]`, false))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	created := createdTemplate(t, db, w.Body.Bytes())
	assert.Equal(t, `["k3s"]`, created.MachineLayers)

	w = callTemplates(t, r, http.MethodPost, "/machine-templates", body("docker-node", `["docker"]`, false))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "k3s", "the refusal names the list")
	// Prebuilt on the servers (k3s installed by its script), layers in the
	// browser, which builds no layer of it (browserTemplateBuilder.BackendsOf).
	w = callTemplates(t, r, http.MethodPost, "/machine-templates", body("prebuilt-k3s", `["k3s"]`, true))
	assert.Equal(t, http.StatusCreated, w.Code, "a template booting layers may be prebuilt on the servers: %s", w.Body.String())

	plain := makeTemplate(t, db, "plain", &orgID, false)
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+plain.ID.String(),
		map[string]any{"machine_layers": `["k3s"]`}).Code)
	assert.Equal(t, `["k3s"]`, reloadTemplate(t, db, plain.ID).MachineLayers)
}

// A copy of a template (a lab's duplicate, a frozen version) boots what it
// boots.
func TestMachineTemplate_ACopyKeepsTheMachineLayers(t *testing.T) {
	assert.Equal(t, `["k3s"]`, models.MachineTemplate{MachineLayers: `["k3s"]`}.MachineCopy().MachineLayers)
}

// runInfo is the info page of userID's run of the lab.
func runInfo(t *testing.T, db *gorm.DB, userID string) dto.SessionResponse {
	t.Helper()
	var run models.ScenarioSession
	require.NoError(t, db.First(&run, "user_id = ?", userID).Error)
	w := httptest.NewRecorder()
	setupTestRouterWithUser(db, userID).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.ID.String()+"/info", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info dto.SessionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	return info
}

// A machine of a browser lab boots its template's layers over the network
// layer, which they need (its systemctl stand-in runs k3s).
func TestBrowserLab_AMachineBootsItsTemplatesLayersOverTheNetworkLayer(t *testing.T) {
	f := newBrowserLabFixture(t)
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("name = ?", "router").Update("machine_layers", `["k3s"]`).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)

	info := runInfo(t, f.db, f.learner)

	require.NotNil(t, info.Lab)
	layers := map[string][]string{}
	for _, machine := range info.Lab.Machines {
		layers[machine.Name] = machine.Layers
	}
	assert.Equal(t, []string{"network", "k3s"}, layers["router"])
	assert.Equal(t, []string{"network"}, layers[f.lab.MainMachine().Name], "a machine without layers of its own boots as before")
}

// A lab of one machine in the browser boots its template's layers too, with
// no build of it; on a server it boots none.
func TestLoneMachine_BootsItsTemplatesLayersInTheBrowserOnly(t *testing.T) {
	for _, inTheBrowser := range []bool{true, false} {
		db, userID, scenario, _ := localLaunchFixture(t, inTheBrowser, paymentModels.LocalMachinesAllowed, models.ScenarioMachineLocal)
		if !inTheBrowser {
			require.NoError(t, db.Model(scenario).Update("machine", models.ScenarioMachineIncus).Error)
		}
		require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", scenario.MainMachine().MachineTemplateID).
			Update("machine_layers", `["k3s"]`).Error)
		require.Equal(t, http.StatusOK, launchScenarioForTest(t, setupPersistenceRouter(t, db, userID), scenario.ID).Code)

		info := runInfo(t, db, userID)

		if inTheBrowser {
			assert.Equal(t, []string{"network", "k3s"}, info.Layers)
		} else {
			assert.Empty(t, info.Layers, "a server boots no image layers")
		}
	}
}

// A lab whose machine boots k3s in the browser needs a device of two CPUs:
// its card says so, so the page warns before launch. A lab without such a
// layer, or one that would run in a container, says nothing.
func TestGetAvailableScenarios_CardCarriesTheLocalMachineMinCPUs(t *testing.T) {
	for name, c := range map[string]struct {
		inTheBrowser bool
		layers       string
		want         any
	}{
		"k3s in the browser": {true, `["k3s"]`, float64(2)},
		"no layer":           {true, ``, nil},
		"k3s in a container": {false, `["k3s"]`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			db, userID, scenario, _ := localLaunchFixture(t, c.inTheBrowser, paymentModels.LocalMachinesAllowed, models.ScenarioMachineLocal)
			require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", scenario.MainMachine().MachineTemplateID).
				Update("machine_layers", c.layers).Error)

			got := cards(t, db, userID)

			require.Len(t, got, 1)
			assert.Equal(t, c.want, got[0]["local_machine_min_cpus"])
		})
	}
}

// A lab file names its machine's layers (machine_layers): the seed reads them,
// the export writes them back, and a re-seed that says nothing keeps them.
func TestSeedScenario_MachineLayers_ReadExportedAndKeptWhenAbsent(t *testing.T) {
	db := freshTestDB(t)
	seeder := services.NewScenarioSeedService(db)
	org := uuid.New()
	input := dto.SeedScenarioInput{Title: "Kubernetes in the browser", InstanceType: "alpine", MachineLayers: []string{"k3s"},
		Steps: []dto.SeedStepInput{{Title: "Look", TextContent: "kubectl get nodes"}}}

	seeded, _, err := seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)
	layersOf := func() string {
		var lab models.Scenario
		require.NoError(t, db.Preload("Machines.MachineTemplate").First(&lab, "id = ?", seeded.ID).Error)
		return lab.MainTemplate().MachineLayers
	}
	assert.Equal(t, `["k3s"]`, layersOf())

	exported, err := services.NewScenarioExportService(db).ExportAsJSON(seeded.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"k3s"}, exported.MachineLayers)

	input.MachineLayers = nil
	_, _, err = seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)
	assert.Equal(t, `["k3s"]`, layersOf(), "absent keeps")

	input.MachineLayers = []string{}
	_, _, err = seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)
	assert.Empty(t, layersOf(), "an empty list takes them off")

	input.MachineLayers = []string{"docker"}
	_, _, err = seeder.SeedScenario(input, "author", nil, &org)
	assert.Error(t, err, "a layer of no list is refused")
}

// A browser build is made over the network layer only, so it would hold none
// of what a template's own layers bring: the browser builds no layer of a
// template with machine layers. The servers, which boot no layers, still
// prebuild it (k3s installed by its script).
func TestTemplateBuilds_MachineLayers_BuiltOnTheServersOnly(t *testing.T) {
	db := freshTestDB(t)
	servers := newFakeTemplateBuildTT(t)
	browser := newFakeBrowserBuilds(t)
	switchMachineTemplates(t, db, true)
	template := browserTemplate(t, db, func(m *models.MachineTemplate) { m.MachineLayers = `["k3s"]` })

	services.NewTemplateBuildService(db).RequestBuilds(template)
	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Empty(t, browser.requested(), "no browser build")
	assert.Len(t, servers.requested(), 1, "the servers build it")
}

// A browser run of a template with layers of its own is offered no build, even
// one ready for its recipe: a build holds none of what the layers bring. The
// page boots the layers and runs the script.
func TestLaunchLoneBrowserMachine_TemplateWithLayers_NoBuildOffered(t *testing.T) {
	f, hash := newPrebuiltLoneLab(t)
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("recipe_hash = ?", hash).Update("machine_layers", `["k3s"]`).Error)

	terminal, info, _ := loneRun(t, f)

	assert.Empty(t, terminal.TemplateBuild, "no build offered")
	assert.Equal(t, []string{"network", "k3s"}, info.Layers)
	assert.Nil(t, info.TemplateLayer)
}

// A lab file that puts its machines on a public template with layers (the k3s
// lab's serveur-k3s) need not repeat them: its machines run on that template,
// whose layers the run reads (RunLabOf, LoneMachineLayers).
func TestLabFile_MachinesOnATemplateWithLayers_RunOnItsLayers(t *testing.T) {
	db := freshTestDB(t)
	input, workstation := workstationLabInput(t, db)
	require.NoError(t, db.Model(&workstation).Updates(map[string]any{"machine_layers": `["k3s"]`, "build_features": `["network"]`}).Error)
	input.Topology.Machines = append(input.Topology.Machines, dto.SeedLabMachineInput{Name: "node", Order: 3, Template: "workstation"})
	require.Nil(t, input.MachineLayers, "the lab file says nothing of layers")

	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)

	require.NoError(t, err)
	var machines []models.ScenarioMachine
	require.NoError(t, db.Preload("MachineTemplate").Where("scenario_id = ? AND name IN ?", lab.ID, []string{"admin", "node"}).Order(`"order"`).Find(&machines).Error)
	require.Len(t, machines, 2, "the main machine and another, both on the template")
	for _, machine := range machines {
		assert.Equal(t, workstation.ID, machine.MachineTemplateID, machine.Name)
		layers, err := machine.MachineTemplate.GetMachineLayers()
		require.NoError(t, err)
		assert.Equal(t, []string{"k3s"}, layers, machine.Name)
	}
}
