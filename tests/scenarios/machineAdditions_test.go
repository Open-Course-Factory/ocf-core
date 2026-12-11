package scenarios_test

// What a lab adds to one of its machines: a setup script of its own, run after
// the machine template's, on a machine that started from its template's build
// too.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// addToMachine gives the lab's machine of that order a setup script of its own.
func addToMachine(t *testing.T, f labRunFixture, order int, script string) {
	t.Helper()
	require.NoError(t, f.db.Model(&models.ScenarioMachine{}).Where(map[string]any{"scenario_id": f.lab.ID, "order": order}).
		Update("setup_script", script).Error)
}

// setupsOf are the machine's setup scripts as they ran, in order.
func (m *layeredMachines) setupsOf(sessionID string, names ...string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ran := []string{}
	for _, script := range m.scripts[sessionID] {
		for _, name := range names {
			if strings.Contains(script, name) {
				ran = append(ran, name)
			}
		}
	}
	return ran
}

func TestMachineAddition_PlainMachine_RunsAfterItsTemplatesScript(t *testing.T) {
	f, _, _ := newPrebuiltBrowserLab(t)
	addToMachine(t, f, 1, "echo router-addition")
	main, router := offeredRun(t, f, "")
	machines := &layeredMachines{}

	buildRunOn(t, f, machines, main)

	assert.Equal(t, []string{"router-setup", "router-addition"}, machines.setupsOf(router, "router-setup", "router-addition"))
	assert.Equal(t, terminalModels.BuildStateReady, terminalRow(t, f.db, router).BuildState)
	assert.Empty(t, machines.setupsOf(main, "router-addition"), "on its machine only")
}

func TestMachineAddition_MachineStartedFromItsBuild_RunsAlone(t *testing.T) {
	f, _, hash := newPrebuiltBrowserLab(t)
	addToMachine(t, f, 1, "echo router-addition")
	main, router := offeredRun(t, f, hash)
	machines := &layeredMachines{booted: map[string]string{router: hash}}
	var while string
	machines.onScript = func(script string) {
		if strings.Contains(script, "router-addition") {
			while = terminalRow(t, f.db, router).BuildState
		}
	}

	buildRunOn(t, f, machines, main)

	assert.Equal(t, []string{"router-addition"}, machines.setupsOf(router, "router-setup", "router-addition"))
	assert.Equal(t, terminalModels.BuildStateSetup, while, "the learner sees it being set up")
	assert.Equal(t, terminalModels.BuildStateCopied, terminalRow(t, f.db, router).BuildState)
}

// On a server, the main machine copied from its build and nothing else to run:
// the addition still takes the build off the request and runs.
func TestMachineAddition_MainMachineCopiedOnAServer_Runs(t *testing.T) {
	f := newLabRunFixture(t, true)
	prebuildLabMachines(t, f, "main")
	addToMachine(t, f, 0, "#!/usr/bin/env python3\nprint('main-addition')")

	require.Equal(t, 200, f.launch(t).Code)

	main := f.labTerminals(t)[f.lab.MainMachine().Name]
	scripts := strings.Join(f.tt.scriptsOn(main.SessionID), "\n")
	assert.NotContains(t, scripts, "main-setup")
	assert.Contains(t, scripts, "main-addition")
	assert.Equal(t, terminalModels.BuildStateCopied, main.BuildState)
}

func TestMachineAddition_Fails_TheRunSaysSo(t *testing.T) {
	f := newLabRunFixture(t, true)
	addToMachine(t, f, 1, "echo router-addition")
	f.tt.failScript = "router-addition"

	run := f.launchedRun(t)

	assert.Equal(t, "setup_failed", run.Status)
	assert.Equal(t, "failed", buildStates(f.preparation(t, run))["router"])
}

// The page waits for a build as long as its scripts may take: what the lab
// adds to a machine is one more.
func TestMachineAddition_TheLaunchsTimeoutCountsIt(t *testing.T) {
	f := newLabRunFixture(t, true)
	run := f.launchedRun(t)
	run.Status = "provisioning"
	timeout := func() int {
		return services.NewScenarioSessionService(f.db, &mockFlagService{}, &mockVerificationService{}).CurrentStepProvisioningTimeout(&run)
	}
	plain := timeout()

	addToMachine(t, f, 0, "echo main-addition")
	withMain := timeout()
	addToMachine(t, f, 1, "echo router-addition")

	assert.Greater(t, withMain, plain)
	assert.Equal(t, withMain-plain, timeout()-withMain, "as much for another machine's")
}

// The editor reads and writes it on the machine's routes, the main machine
// included; emptied, the machine is its template's again.
func TestMachineAddition_WrittenAndReadOnTheMachine(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	r := f.as(t, f.author)
	main := ems.ResourceBasePath("ScenarioMachine") + "/" + f.lab.MainMachine().ID.String()
	read := func() any {
		var machine map[string]any
		require.NoError(t, json.Unmarshal(callTemplates(t, r, http.MethodGet, main, nil).Body.Bytes(), &machine))
		return machine["setup_script"]
	}

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, main, map[string]any{"setup_script": "echo mine"}).Code)
	assert.Equal(t, "echo mine", read())
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, main, map[string]any{"setup_script": ""}).Code)
	assert.Equal(t, "", read())

	w := callTemplates(t, r, http.MethodPost, ems.ResourceBasePath("ScenarioMachine"), map[string]any{"scenario_id": f.lab.ID,
		"name": "client", "machine_template_id": f.template.ID, "order": 1, "setup_script": "echo client"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "echo client")
}

// It may hold the lab's answers: who only sees the lab, as anyone does in the
// public catalogue, reads its machines without it.
func TestMachineAddition_HiddenFromWhoMayNotRunTheLab(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).
		Updates(map[string]any{"is_public": true, "organization_id": nil}).Error)
	require.NoError(t, f.db.Model(&models.ScenarioMachine{}).Where("scenario_id = ?", f.lab.ID).Update("setup_script", "echo the-answer").Error)
	learner := f.as(t, "learner-1")
	base := ems.ResourceBasePath("ScenarioMachine")

	one := callTemplates(t, learner, http.MethodGet, base+"/"+f.lab.MainMachine().ID.String(), nil)
	list := callTemplates(t, learner, http.MethodGet, base+"?scenario_id="+f.lab.ID.String(), nil)

	require.Equal(t, http.StatusOK, one.Code, one.Body.String())
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	for _, body := range []string{one.Body.String(), list.Body.String()} {
		assert.Contains(t, body, f.lab.MainMachine().ID.String())
		assert.NotContains(t, body, "the-answer")
	}
}

// A lab of one machine on a template it shares is named as the lab names it,
// as a machine of a larger lab is; on a template of its own, whose hostname
// the lab's editor writes, after that; a test boot, of no lab, after the
// template's.
func TestRunHostname_TheMachinesNameInTheLabWins(t *testing.T) {
	frozenAt := time.Now()
	for name, c := range map[string]struct {
		machine models.ScenarioMachine
		want    string
	}{
		"shared template":    {models.ScenarioMachine{Name: "poste-1", MachineTemplate: &models.MachineTemplate{Hostname: "poste"}}, "poste-1"},
		"never named":        {models.ScenarioMachine{Name: "main", MachineTemplate: &models.MachineTemplate{Hostname: "poste"}}, "poste"},
		"its frozen version": {models.ScenarioMachine{Name: "poste-1", MachineTemplate: &models.MachineTemplate{Hostname: "poste", LabOwned: true, FrozenAt: &frozenAt}}, "poste-1"},
		"the lab's own":      {models.ScenarioMachine{Name: "main", MachineTemplate: &models.MachineTemplate{Hostname: "web", LabOwned: true}}, "web"},
		"no lab":             {models.ScenarioMachine{MachineTemplate: &models.MachineTemplate{Hostname: "poste"}}, "poste"},
	} {
		lab := &models.Scenario{Title: "Lab", Machines: []models.ScenarioMachine{c.machine}}

		input, err := services.LocalProvisioning(*lab).ComposedSessionInput(freshTestDB(t), "learner", lab, "", nil, nil)

		require.NoError(t, err)
		assert.Equal(t, c.want, input.Hostname, name)
		assert.Equal(t, c.want, services.RunHostname(lab), name)
	}
}

// Most labs have one machine: its template, its name and what the lab adds to
// it are edited without the switch of multi-machine labs, which still guards
// every machine, switch and cable to add.
func TestLabMachines_SwitchOff_TheMainMachineIsStillEdited(t *testing.T) {
	f := newLabTopologyFixture(t, false)
	r := f.as(t, f.author)
	main := ems.ResourceBasePath("ScenarioMachine") + "/" + f.lab.MainMachine().ID.String()

	w := callTemplates(t, r, http.MethodPatch, main, map[string]any{"setup_script": "echo mine", "machine_template_id": f.template.ID})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	machine := labMachines(t, f.db, f.lab.ID)[0]
	assert.Equal(t, "echo mine", machine.SetupScript)
	assert.Equal(t, f.template.ID, machine.MachineTemplateID)
	assert.Equal(t, http.StatusForbidden, callTemplates(t, f.as(t, "learner-1"), http.MethodPatch, main, map[string]any{"setup_script": "echo theirs"}).Code)
	code, _ := f.addMachine(t, r, "client", 1)
	assert.Equal(t, http.StatusForbidden, code)
	code, _ = f.addSwitch(t, r, "lan", models.SwitchKindLab)
	assert.Equal(t, http.StatusForbidden, code)
}

// A lab made while the switch was on keeps its other machines as they are.
func TestLabMachines_SwitchOff_AnotherMachineIsNotEdited(t *testing.T) {
	f := newLabTopologyFixture(t, false)
	client := models.ScenarioMachine{ScenarioID: f.lab.ID, Name: "client", Order: 1, MachineTemplateID: f.template.ID}
	require.NoError(t, f.db.Create(&client).Error)

	w := callTemplates(t, f.as(t, f.author), http.MethodPatch, ems.ResourceBasePath("ScenarioMachine")+"/"+client.ID.String(), map[string]any{"setup_script": "echo mine"})

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// Nothing a learner reads of a lab or of their run of it carries what the lab
// adds to a machine: the lab and its list, its machines, the run's info.
func TestMachineAddition_NoAnswerToALearnerCarriesIt(t *testing.T) {
	f := newLabRunFixture(t, true)
	addToMachine(t, f, 0, "echo the-answer")
	addToMachine(t, f, 1, "echo the-answer")
	run := f.launchedRun(t)
	lab, member := f.lab.ID.String(), []string{"member"}
	read := func(router *gin.Engine, paths ...string) {
		for _, path := range paths {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			require.Equal(t, http.StatusOK, w.Code, "%s: %s", path, w.Body.String())
			assert.Contains(t, w.Body.String(), lab, path)
			assert.NotContains(t, w.Body.String(), "the-answer", path)
		}
	}

	read(setupScenarioReadAuthzTest(t, f.db, f.learner, member, "/scenarios"),
		"/api/v1/scenarios/"+lab+"?include=Machines,Steps", "/api/v1/scenarios?include=Machines")
	machines := "/api/v1" + ems.ResourceBasePath("ScenarioMachine")
	read(labTopologyRouter(t, f.db, f.learner, member),
		machines+"?scenario_id="+lab, machines+"/"+f.lab.MainMachine().ID.String())
	read(setupTestRouterWithUser(f.db, f.learner), "/api/v1/scenario-sessions/"+run.ID.String()+"/info",
		"/api/v1/scenario-sessions/by-terminal/"+*run.TerminalSessionID)
}

// Most labs: one machine, on a shared template, with a script of the lab's.
func TestMachineAddition_LabOfOneMachine_RunsAfterItsTemplatesScript(t *testing.T) {
	db := freshTestDB(t)
	lab := makeScenario(t, db, "solo", "author", nil, true)
	pointLabAt(t, db, lab, makeTemplate(t, db, "desk", nil, true).ID)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: lab.ID, Title: "One", StepType: "terminal"}).Error)
	f := labRunFixture{db: db, learner: "solo-learner", lab: lab}
	addToMachine(t, f, 0, "echo solo-addition")
	terminal := terminalModels.LocalSessionIDPrefix + "solo"
	require.NoError(t, db.Create(&terminalModels.Terminal{SessionID: terminal, UserID: f.learner, State: terminalModels.StateRunning,
		ExpiresAt: time.Now().Add(time.Hour), Backend: terminalModels.LocalBackend}).Error)
	machines := &layeredMachines{}

	buildRunOn(t, f, machines, terminal)

	assert.Equal(t, []string{"echo desk", "solo-addition"}, machines.setupsOf(terminal, "echo desk", "solo-addition"))
	assert.Equal(t, terminalModels.BuildStateReady, terminalRow(t, db, terminal).BuildState)
}
