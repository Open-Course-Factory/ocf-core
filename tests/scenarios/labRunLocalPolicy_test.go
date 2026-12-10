package scenarios_test

// A lab the browser cannot hold (BrowserCapabilities) runs in containers: it
// can never be set to run in the learner's browser, from either side.

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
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

// A Local lab takes no machine on a distribution the browser does not boot,
// and a lab with one cannot be set to the browser.
func TestLabRunLocalPolicy_NoMachineOnAnotherDistribution(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Create(&models.ScenarioInstanceType{ScenarioID: f.lab.ID, MachineTemplateID: &f.template.ID, InstanceType: "alpine", OsType: "apk"}).Error)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineLocal).Error)

	code, body := f.addMachine(t, f.as(t, f.author), "poste", 1)
	assert.Equal(t, http.StatusBadRequest, code, body)

	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineIncus).Error)
	code, body = f.addMachine(t, f.as(t, f.author), "poste", 1)
	require.Equal(t, http.StatusCreated, code, body)
	assert.Error(t, f.setLabMachinePolicy(t, models.ScenarioMachineLocal))
}

// A desktop workstation is a machine on a desktop template: a Local lab that
// has its one desktop takes no second, added or made by moving a machine to
// such a template.
func TestLabRunLocalPolicy_NoSecondDesktop(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineLocal).Error)
	r := f.as(t, f.author)
	code, server := f.addMachine(t, r, "server", 1)
	require.Equal(t, http.StatusCreated, code, server)
	f.template = makeTemplate(t, f.db, "desktop", f.lab.OrganizationID, false)
	require.NoError(t, f.db.Model(&f.template).Update("machine_display", models.ScenarioMachineDisplayDesktop).Error)
	code, body := f.addMachine(t, r, "desk", 2)
	require.Equal(t, http.StatusCreated, code, body)

	code, body = f.addMachine(t, r, "desk2", 3)
	assert.Equal(t, http.StatusBadRequest, code, body)
	w := callTemplates(t, r, http.MethodPatch, ems.ResourceBasePath("ScenarioMachine")+"/"+server["id"].(string), map[string]any{"machine_template_id": f.template.ID})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "desktop")
}
