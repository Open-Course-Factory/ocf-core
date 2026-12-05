package scenarios_test

// A lab of several machines, or with a switch, runs in containers: it can
// never be set to run in the learner's browser, from either side.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/entityManagement/hooks"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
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

func TestLabRunLocalPolicy_ALocalLabTakesNoSecondMachineNorSwitch(t *testing.T) {
	f := newLabTopologyFixture(t, true, 4)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineLocal).Error)
	r := f.as(t, f.author)

	code, body := f.addMachine(t, r, "client", 1)
	assert.Equal(t, http.StatusBadRequest, code, body)
	code, body = f.addSwitch(t, r, "lan", models.SwitchKindLab)
	assert.Equal(t, http.StatusBadRequest, code, body)
}

func TestLabRunLocalPolicy_ALabRunCannotBeSetToTheBrowser(t *testing.T) {
	f := newLabTopologyFixture(t, true, 4)
	require.NoError(t, f.setLabMachinePolicy(t, models.ScenarioMachineLocal), "a lone machine may run in the browser")

	code, body := f.addMachine(t, f.as(t, f.author), "client", 1)
	require.Equal(t, http.StatusCreated, code, body)

	assert.Error(t, f.setLabMachinePolicy(t, models.ScenarioMachineLocal))
	assert.NoError(t, f.setLabMachinePolicy(t, models.ScenarioMachineIncus))
}
