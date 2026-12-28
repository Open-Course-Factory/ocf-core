package scenarios_test

// A lab the browser cannot hold (BrowserCapabilities) runs in containers: it
// can never be set to run in the learner's browser, from either side.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ems "soli/formations/src/entityManagement/entityManagementService"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// setLabMachinePolicy runs the lab's PATCH hooks for a new machine policy.
func (f labTopologyFixture) setLabMachinePolicy(t *testing.T, policy string) error {
	t.Helper()
	var lab models.Scenario
	require.NoError(t, f.db.First(&lab, "id = ?", f.lab.ID).Error)
	ctx := &hooks.HookContext{EntityName: "Scenario", HookType: hooks.BeforeUpdate, EntityID: lab.ID, UserID: f.author,
		UserRoles: []string{"member"}, OldEntity: &lab, NewEntity: map[string]any{"machine": policy}}
	for _, hook := range scenarioHooks.NewLabTopologyHooks(f.db) {
		if hook.GetEntityName() == "Scenario" {
			if err := hook.Execute(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

func TestLabRunLocalPolicy_ALocalLabTakesMachinesUpToWhatTheBrowserHolds(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineLocal).Error)
	r := f.as(t, f.author)

	code, body := f.addSwitch(t, r, "lan", models.SwitchKindLab)
	assert.Equal(t, http.StatusCreated, code, body)
	browser := terminalModels.BrowserCapabilities()
	for order := 1; order < browser.MaxMachines; order++ {
		code, body = f.addMachine(t, r, fmt.Sprintf("client%d", order), order)
		require.Equal(t, http.StatusCreated, code, body)
	}
	code, body = f.addMachine(t, r, "one-too-many", browser.MaxMachines)
	assert.Equal(t, http.StatusBadRequest, code, body)
}

// assertRefusedByTheBrowser: the answer tells the page why as data, next to
// the sentence, so it never reads the sentence. limits is nil when the sizes
// are not the matter.
func assertRefusedByTheBrowser(t *testing.T, answer map[string]any, reasonKey string, limits any) {
	t.Helper()
	refusal, _ := answer["error"].(map[string]any)
	details, _ := refusal["details"].(map[string]any)
	assert.Equal(t, "machine", details["field"], answer)
	assert.NotEmpty(t, details["reason"])
	assert.Equal(t, reasonKey, details["reason_key"])
	assert.Equal(t, limits, details["limits"])
}

// A new lab is refused with the same data as one being edited.
func TestLabRunLocalPolicy_ANewLabOnAnotherDistribution_SaysWhy(t *testing.T) {
	err := scenarioHooks.NewScenarioMachineHook().Execute(&hooks.HookContext{EntityName: "Scenario", HookType: hooks.BeforeCreate,
		NewEntity: &models.Scenario{Title: "New", Machine: models.ScenarioMachineLocal, Machines: models.MainMachineOn(&models.MachineTemplate{OsType: "apk"})}})

	var refusal *entityErrors.EntityError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "browser_image", refusal.Details["reason_key"])
}

func TestLabRunLocalPolicy_ALabBeyondTheBrowserCannotBeSetToIt(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	r := f.as(t, f.author)
	for order := 1; order <= terminalModels.BrowserCapabilities().MaxMachines; order++ {
		code, body := f.addMachine(t, r, fmt.Sprintf("client%d", order), order)
		require.Equal(t, http.StatusCreated, code, body)
	}

	assert.Error(t, f.setLabMachinePolicy(t, models.ScenarioMachineLocal))
	assert.NoError(t, f.setLabMachinePolicy(t, models.ScenarioMachineIncus))
}

func TestLabRunLocalPolicy_ALabBeyondTheBrowserCannotBeSetToByAccount(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	r := f.as(t, f.author)
	for order := 1; order <= terminalModels.BrowserCapabilities().MaxMachines; order++ {
		code, body := f.addMachine(t, r, fmt.Sprintf("client%d", order), order)
		require.Equal(t, http.StatusCreated, code, body)
	}

	err := f.setLabMachinePolicy(t, models.ScenarioMachineByAccount)

	var refusal *entityErrors.EntityError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, models.LocalLabRunOverLimits, refusal.Details["reason_key"])
}

// A Local lab takes no machine on a distribution the browser does not boot,
// and a lab with one cannot be set to the browser.
func TestLabRunLocalPolicy_NoMachineOnAnotherDistribution(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Create(&models.ScenarioInstanceType{ScenarioID: f.lab.ID, MachineTemplateID: &f.template.ID, InstanceType: "alpine", OsType: "apk"}).Error)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineLocal).Error)

	code, body := f.addMachine(t, f.as(t, f.author), "poste", 1)
	assert.Equal(t, http.StatusBadRequest, code, body)
	assertRefusedByTheBrowser(t, body, "browser_image", nil)

	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineIncus).Error)
	code, body = f.addMachine(t, f.as(t, f.author), "poste", 1)
	require.Equal(t, http.StatusCreated, code, body)
	assert.Error(t, f.setLabMachinePolicy(t, models.ScenarioMachineLocal))
}

// A cable is refused as a machine is, on a machine that has all the browser
// gives it. The switches have their own count.
func TestLabRunLocalPolicy_ALocalLabTakesCablesAndSwitchesUpToWhatTheBrowserHolds(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineLocal).Error)
	r := f.as(t, f.author)
	browser := terminalModels.BrowserCapabilities()
	f.template.Ports = nil
	for i := range browser.MaxPortsPerMachine + 1 {
		f.template.Ports = append(f.template.Ports, models.MachinePort{Name: fmt.Sprintf("p%d", i)})
	}
	require.NoError(t, f.db.Save(&f.template).Error)
	code, full := f.addMachine(t, r, "full", 1)
	require.Equal(t, http.StatusCreated, code, full)
	code, other := f.addMachine(t, r, "other", 2)
	require.Equal(t, http.StatusCreated, code, other)
	var lan map[string]any
	for i := range browser.MaxSwitches {
		code, lan = f.addSwitch(t, r, fmt.Sprintf("lan%d", i), models.SwitchKindLab)
		require.Equal(t, http.StatusCreated, code, lan)
	}
	cables := ems.ResourceBasePath("ScenarioCable")
	plug := func(machine map[string]any, port string) *httptest.ResponseRecorder {
		return callTemplates(t, r, http.MethodPost, cables, map[string]any{
			"scenario_id": f.lab.ID, "machine_id": machine["id"], "port": port, "switch_id": lan["id"]})
	}
	for i := range browser.MaxPortsPerMachine {
		w := plug(full, fmt.Sprintf("p%d", i))
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	}
	lastPort := fmt.Sprintf("p%d", browser.MaxPortsPerMachine)
	w := plug(other, "p0")
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var spare map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &spare))

	w = plug(full, lastPort)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), fmt.Sprintf("%d cables a machine", browser.MaxPortsPerMachine))
	var answer map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
	assertRefusedByTheBrowser(t, answer, "browser_limits", map[string]any{"machines": 4.0, "switches": 8.0, "cables_per_machine": 4.0})
	w = callTemplates(t, r, http.MethodPatch, cables+"/"+spare["id"].(string), map[string]any{"machine_id": full["id"], "port": lastPort})
	assert.Equal(t, http.StatusBadRequest, w.Code, "moved there from another machine: "+w.Body.String())
	assert.Contains(t, w.Body.String(), "browser_limits")
	w = callTemplates(t, r, http.MethodPatch, cables+"/"+spare["id"].(string), map[string]any{"port": "p1"})
	assert.Equal(t, http.StatusNoContent, w.Code, "a cable already there still moves to another port: "+w.Body.String())
	code, body := f.addSwitch(t, r, "one-too-many", models.SwitchKindLab)
	assert.Equal(t, http.StatusBadRequest, code, body)

	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineIncus).Error)
	w = plug(full, lastPort)
	assert.Equal(t, http.StatusCreated, w.Code, "a server takes it: "+w.Body.String())
}

// repointMainMachine runs the lab PATCH's hooks that move its main machine to
// templateID.
func (f labTopologyFixture) repointMainMachine(t *testing.T, templateID any) error {
	t.Helper()
	var lab models.Scenario
	require.NoError(t, f.db.First(&lab, "id = ?", f.lab.ID).Error)
	return scenarioHooks.NewScenarioMachineTemplateHook(f.db).Execute(&hooks.HookContext{
		EntityName: "Scenario", HookType: hooks.BeforeUpdate, OldEntity: &lab,
		NewEntity: map[string]any{"machine_template_id": templateID}, UserID: f.author, UserRoles: []string{"member"},
	})
}

// The lab PATCH that moves a Local lab's main machine is held to the rule the
// machine routes follow: a template the browser does not boot is refused.
func TestLabRunLocalPolicy_RepointToAnotherDistribution_Refused(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Create(&models.ScenarioInstanceType{MachineTemplateID: &f.template.ID, InstanceType: "alpine", OsType: "apk"}).Error)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineLocal).Error)
	before := labTemplateID(t, f.db, f.lab.ID)

	err := f.repointMainMachine(t, f.template.ID)

	var refusal *entityErrors.EntityError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, models.LocalLabRunNoImage, refusal.Details["reason_key"])
	assert.Equal(t, before, labTemplateID(t, f.db, f.lab.ID))
}

// A template edit made under every lab that runs it (mode all) is held to the
// rule too: a Local lab's machine cannot become a virtual machine.
func TestLabRunLocalPolicy_TemplateEditToAVirtualMachine_Refused(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineLocal).Error)
	templateID := labTemplateID(t, f.db, f.lab.ID)
	r := machineTemplateRouter(t, f.db, "admin-1", []string{"administrator"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+templateID.String(),
		map[string]any{"instance_kind": models.InstanceKindVM, "mode": "all"})

	var answer map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &answer)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assertRefusedByTheBrowser(t, answer, models.LocalLabRunNeedsServer, nil)
	assert.NotEqual(t, models.InstanceKindVM, reloadTemplate(t, f.db, templateID).InstanceKind)
}

// A file is held to the rule too: a Local lab with more machines than the
// browser holds is refused, and nothing of it is written.
func TestLabRunLocalPolicy_ByAccountTemplateEditToAVirtualMachine_Refused(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineByAccount).Error)
	templateID := labTemplateID(t, f.db, f.lab.ID)
	r := machineTemplateRouter(t, f.db, "admin-1", []string{"administrator"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+templateID.String(),
		map[string]any{"instance_kind": models.InstanceKindVM, "mode": "all"})

	var answer map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &answer)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assertRefusedByTheBrowser(t, answer, models.LocalLabRunNeedsServer, nil)
	assert.NotEqual(t, models.InstanceKindVM, reloadTemplate(t, f.db, templateID).InstanceKind)
}

func TestLabRunLocalPolicy_ImportBeyondTheBrowser_Refused(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	input := networkLabInput()
	local := models.ScenarioMachineLocal
	input.Machine = &local
	for order := len(input.Topology.Machines); order <= terminalModels.BrowserCapabilities().MaxMachines; order++ {
		input.Topology.Machines = append(input.Topology.Machines, dto.SeedLabMachineInput{Name: fmt.Sprintf("pc%d", order), Order: order, Template: "public-router"})
	}

	_, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)

	var contentErr *services.ScenarioContentError
	require.ErrorAs(t, err, &contentErr)
	assert.Zero(t, countLabRows(t, db, &models.Scenario{}), "nothing of the file is written")
}

// The lab PATCH that edits a Local lab's own machine is held to the rule too:
// its machine cannot move to a distribution the browser does not boot.
func TestLabRunLocalPolicy_ByAccountImportBeyondTheBrowser_Refused(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	input := networkLabInput()
	byAccount := models.ScenarioMachineByAccount
	input.Machine = &byAccount
	for order := len(input.Topology.Machines); order <= terminalModels.BrowserCapabilities().MaxMachines; order++ {
		input.Topology.Machines = append(input.Topology.Machines, dto.SeedLabMachineInput{Name: fmt.Sprintf("pc%d", order), Order: order, Template: "public-router"})
	}

	_, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)

	var contentErr *services.ScenarioContentError
	require.ErrorAs(t, err, &contentErr)
	assert.Contains(t, err.Error(), "set it to run in containers first")
	assert.Zero(t, countLabRows(t, db, &models.Scenario{}), "nothing of the file is written")
}

func TestLabRunLocalPolicy_LabPatchOfItsMachineToAnotherDistribution_Refused(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineLocal).Error)
	var lab models.Scenario
	require.NoError(t, f.db.First(&lab, "id = ?", f.lab.ID).Error)

	err := scenarioHooks.NewScenarioMachineTemplateHook(f.db).Execute(&hooks.HookContext{
		EntityName: "Scenario", HookType: hooks.BeforeUpdate, OldEntity: &lab,
		NewEntity: map[string]any{"os_type": "apk"}, UserID: f.author, UserRoles: []string{"member"},
	})

	var refusal *entityErrors.EntityError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, models.LocalLabRunNoImage, refusal.Details["reason_key"])
	assert.NotEqual(t, "apk", reloadTemplate(t, f.db, labTemplateID(t, f.db, f.lab.ID)).OsType)
}
