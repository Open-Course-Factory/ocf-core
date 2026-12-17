package scenarios_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// A trainer starts the machine of one absent learner from the live view.

func TestStartScenarioForLearner_StartsThatLearnerAlone(t *testing.T) {
	dashSvc, ttMock, scenario, groupID := bulkStartFixture(t, "onestart", map[string][]string{
		"member": {"onestart-chosen", "onestart-other"},
	})

	result, err := dashSvc.StartScenarioForLearner(groupID, scenario.ID, "onestart-chosen", services.ScenarioProvisioning{Distribution: "Debian", Size: "xs"}, 0, "trainer")
	require.NoError(t, err)
	assert.Equal(t, 1, result.Created)
	assert.Len(t, ttMock.capturedInputs, 1)

	var runs []models.ScenarioSession
	require.NoError(t, sharedTestDB.Where("scenario_id = ?", scenario.ID).Find(&runs).Error)
	require.Len(t, runs, 1)
	assert.Equal(t, "onestart-chosen", runs[0].UserID)
}

// Starting for the class replaces the runs under way; starting for one learner
// never does: it would throw away the work of somebody who only lost their
// connection.
func TestStartScenarioForLearner_RunUnderWay_IsKept(t *testing.T) {
	dashSvc, ttMock, scenario, groupID := bulkStartFixture(t, "onekeep", map[string][]string{
		"member": {"onekeep-learner"},
	})
	run := models.ScenarioSession{ScenarioID: scenario.ID, UserID: "onekeep-learner", Status: "active", CurrentStep: 1, StartedAt: time.Now()}
	require.NoError(t, sharedTestDB.Create(&run).Error)

	_, err := dashSvc.StartScenarioForLearner(groupID, scenario.ID, "onekeep-learner", services.ScenarioProvisioning{Distribution: "Debian", Size: "xs"}, 0, "trainer")
	require.ErrorIs(t, err, services.ErrLearnerRunOpen)
	assert.Empty(t, ttMock.capturedInputs)
	require.NoError(t, sharedTestDB.First(&run, "id = ?", run.ID).Error)
	assert.Equal(t, "active", run.Status)
}

func TestStartScenarioForLearner_NotALearnerOfTheClass_IsRefused(t *testing.T) {
	dashSvc, ttMock, scenario, groupID := bulkStartFixture(t, "onestranger", map[string][]string{
		"member": {"onestranger-learner"}, "manager": {"onestranger-colleague"},
	})

	for _, userID := range []string{"nobody", "onestranger-colleague"} {
		_, err := dashSvc.StartScenarioForLearner(groupID, scenario.ID, userID, services.ScenarioProvisioning{Distribution: "Debian", Size: "xs"}, 0, "trainer")
		require.ErrorIs(t, err, services.ErrNotALearnerOfClass, userID)
	}
	assert.Empty(t, ttMock.capturedInputs)
}
