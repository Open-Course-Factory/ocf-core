package scenarios_test

// A Local lab the browser cannot run says why on its card, one reason per
// cause, so the page can tell the learner what is wrong rather than one
// sentence for all of them.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configModels "soli/formations/src/configuration/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

func TestGetAvailableScenarios_LocalLabWithAnExam_SaysTheExamNeedsAServer(t *testing.T) {
	db, userID, scenario, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesAllowed, models.ScenarioMachineLocal)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 1, Title: "Final quiz",
		StepType: models.StepTypeQuiz, ShowImmediateFeedback: false}).Error)

	got := cards(t, db, userID)

	require.Len(t, got, 1)
	assert.Equal(t, false, got[0]["launchable"])
	assert.Equal(t, "exam_needs_server", got[0]["block_reason"])
}

func TestGetAvailableScenarios_LocalLabOnAVirtualMachine_SaysTheMachineNeedsAServer(t *testing.T) {
	db, userID, scenario, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesAllowed, models.ScenarioMachineLocal)
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", scenario.MainMachine().MachineTemplateID).
		Update("instance_kind", models.InstanceKindVM).Error)

	got := cards(t, db, userID)

	require.Len(t, got, 1)
	assert.Equal(t, false, got[0]["launchable"])
	assert.Equal(t, "machine_needs_server", got[0]["block_reason"])
}

func TestGetAvailableScenarios_LocalLabBiggerThanTheBrowser_SaysTheLabIsTooBig(t *testing.T) {
	db, userID, scenario, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesAllowed, models.ScenarioMachineLocal)
	for _, key := range []string{terminalServices.MachineTemplatesFeatureKey, terminalServices.MultiMachineLabsFeatureKey} {
		require.NoError(t, db.Create(&configModels.Feature{Key: key, Name: key, Enabled: true}).Error)
	}
	for i := 0; i <= terminalModels.BrowserCapabilities().MaxSwitches; i++ {
		require.NoError(t, db.Create(&models.ScenarioSwitch{ScenarioID: scenario.ID, Name: fmt.Sprintf("lan%d", i), Kind: models.SwitchKindLab}).Error)
	}

	got := cards(t, db, userID)

	require.Len(t, got, 1)
	assert.Equal(t, false, got[0]["launchable"])
	assert.Equal(t, "lab_too_big_for_browser", got[0]["block_reason"])
}

// The launch answers the refusal with the card's reason, so the launcher shows
// the same sentence rather than the Go error.
func TestLaunchScenario_LocalLabWithAnExam_AnswersTheReason(t *testing.T) {
	db, userID, scenario, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesAllowed, models.ScenarioMachineLocal)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 1, Title: "Final quiz",
		StepType: models.StepTypeQuiz, ShowImmediateFeedback: false}).Error)

	w := launchScenarioForTest(t, setupPersistenceRouter(t, db, userID), scenario.ID)

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "exam_needs_server", body["reason"])
}
