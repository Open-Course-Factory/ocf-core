package scenarios_test

// A Local lab the browser cannot run says why on its card, one reason per
// cause, so the page can tell the learner what is wrong rather than one
// sentence for all of them.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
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
