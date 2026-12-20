package scenarios_test

import (
	"encoding/json"
	"net/http"
	"testing"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A browser-only plan's launch of a server lab is refused with a reason the
// launcher maps to its paid-plan offer, and starts nothing.
func TestLaunchScenario_BrowserOnlyPlan_ServerLabNeedsPaidPlan(t *testing.T) {
	db, userID, scenario, rec := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineIncus)

	w := launchWithBody(t, db, userID, map[string]any{"scenario_id": scenario.ID.String()})

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, "body=%s", w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "needs_paid_plan", body["reason"])
	assert.Equal(t, 0, rec.calls)
}

// A browser-only plan's launch of a By account lab from a browser that
// cannot run it is refused, offering another browser or a paid plan; it never
// starts a container instead.
func TestLaunchScenario_BrowserOnlyPlan_ByAccountLabNeedsPaidPlanOrDevice(t *testing.T) {
	db, userID, scenario, rec := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineByAccount)

	w := launchWithBody(t, db, userID, map[string]any{"scenario_id": scenario.ID.String(), "local_machine_unavailable": "browser"})

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, "body=%s", w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "needs_paid_plan_or_device", body["reason"])
	assert.Equal(t, 0, rec.calls)
}

// The card of a server lab on a browser-only plan shows it blocked, with the
// reason the launch gives.
func TestGetAvailableScenarios_BrowserOnlyPlan_ServerLabCardNeedsPaidPlan(t *testing.T) {
	db, userID, _, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineIncus)

	got := cards(t, db, userID)

	require.Len(t, got, 1)
	assert.Equal(t, false, got[0]["launchable"])
	assert.Equal(t, "needs_paid_plan", got[0]["block_reason"])
}

// A By account lab with an exam runs on a server with a paid plan: a free
// learner is offered that, not told the lab must be set to run on a server.
func TestGetAvailableScenarios_BrowserOnlyPlan_ByAccountLabWithAnExamNeedsPaidPlan(t *testing.T) {
	db, userID, scenario, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineByAccount)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 1, Title: "Final quiz",
		StepType: models.StepTypeQuiz, ShowImmediateFeedback: false}).Error)

	got := cards(t, db, userID)

	require.Len(t, got, 1)
	assert.Equal(t, false, got[0]["launchable"])
	assert.Equal(t, "needs_paid_plan", got[0]["block_reason"])
}
