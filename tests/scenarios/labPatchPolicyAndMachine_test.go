package scenarios_test

// One lab PATCH that sets the policy to Local and changes the main machine
// at once is judged under the policy it sets: the browser must run the lab as
// it will be.

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

// firstLabPatchRefusal runs the lab PATCH's content hooks in priority order
// (topology and machine hooks at 20, the template hook at 1000) and returns
// the first refusal.
func firstLabPatchRefusal(t *testing.T, f labTopologyFixture, patch map[string]any) error {
	t.Helper()
	var lab models.Scenario
	require.NoError(t, f.db.First(&lab, "id = ?", f.lab.ID).Error)
	require.NotEqual(t, models.ScenarioMachineLocal, lab.Machine)
	ctx := &hooks.HookContext{EntityName: "Scenario", HookType: hooks.BeforeUpdate, EntityID: lab.ID, UserID: f.author,
		UserRoles: []string{"member"}, OldEntity: &lab, NewEntity: patch}
	run := []hooks.Hook{scenarioHooks.NewScenarioMachineHook()}
	for _, hook := range scenarioHooks.NewLabTopologyHooks(f.db) {
		if hook.GetEntityName() == "Scenario" && slices.Contains(hook.GetHookTypes(), hooks.BeforeUpdate) {
			run = append(run, hook)
		}
	}
	run = append(run, scenarioHooks.NewScenarioMachineTemplateHook(f.db))
	for _, hook := range run {
		if err := hook.Execute(ctx); err != nil {
			return err
		}
	}
	return nil
}

func requireBrowserImageRefusal(t *testing.T, err error) {
	t.Helper()
	var refusal *entityErrors.EntityError
	require.ErrorAs(t, err, &refusal, "no hook refused")
	require.Equal(t, models.LocalLabRunNoImage, refusal.Details["reason_key"])
}

func TestLabPatch_LocalPolicyWithItsMachineOnAlpine_Refused(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	requireBrowserImageRefusal(t, firstLabPatchRefusal(t, f, map[string]any{"machine": models.ScenarioMachineLocal, "os_type": "apk"}))
}

func TestLabPatch_LocalPolicyWithMainMachineRepointedToAlpine_Refused(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, f.db.Create(&models.ScenarioInstanceType{MachineTemplateID: &f.template.ID, InstanceType: "alpine", OsType: "apk"}).Error)
	requireBrowserImageRefusal(t, firstLabPatchRefusal(t, f, map[string]any{"machine": models.ScenarioMachineLocal, "machine_template_id": f.template.ID}))
}
