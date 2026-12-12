package scenarios_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// The trainer reads, for each learner's run, where it ran, why when the quota
// moved it, and whether its results are the learner's own word: a run in the
// browser checks its steps on a machine the learner holds.
func TestGetScenarioResults_SaysWhereEachRunRanAndWhetherItsResultsAreSelfReported(t *testing.T) {
	db := freshTestDB(t)
	groupID := uuid.New()
	scenario := models.Scenario{Name: "where", Title: "Where", CreatedByID: "c1",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"})}
	require.NoError(t, db.Create(&scenario).Error)
	runs := map[string]models.ScenarioSession{
		"server-learner":  {Machine: models.ScenarioMachineIncus},
		"browser-learner": {Machine: models.ScenarioMachineLocal, MachineReason: services.MachineReasonQuota, SelfReported: true},
	}
	for userID, run := range runs {
		require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{GroupID: groupID, UserID: userID, Role: "member", JoinedAt: time.Now(), IsActive: true}).Error)
		run.ScenarioID, run.UserID, run.Status, run.StartedAt = scenario.ID, userID, "active", time.Now()
		require.NoError(t, db.Create(&run).Error)
	}

	results, err := services.NewTeacherDashboardService(db, nil, nil).GetScenarioResults(groupID, scenario.ID, nil, nil)

	require.NoError(t, err)
	byUser := map[string]services.ScenarioResultItem{}
	for _, item := range results.Items {
		byUser[item.UserID] = item
	}
	assert.Equal(t, "incus", byUser["server-learner"].Runtime)
	assert.False(t, byUser["server-learner"].SelfReported)
	assert.Empty(t, byUser["server-learner"].MachineReason)
	assert.Equal(t, "local", byUser["browser-learner"].Runtime)
	assert.True(t, byUser["browser-learner"].SelfReported)
	assert.Equal(t, services.MachineReasonQuota, byUser["browser-learner"].MachineReason)
}

// Runs started in the browser before self_reported existed are marked once:
// their checks ran on a machine the learner held. Running it again changes
// nothing.
func TestMarkBrowserRunsSelfReported_BackfillsOldBrowserRuns(t *testing.T) {
	db := freshTestDB(t)
	browser := models.ScenarioSession{ScenarioID: uuid.New(), UserID: "l1", Machine: models.ScenarioMachineLocal, Status: "completed", StartedAt: time.Now()}
	server := models.ScenarioSession{ScenarioID: uuid.New(), UserID: "l2", Machine: models.ScenarioMachineIncus, Status: "completed", StartedAt: time.Now()}
	require.NoError(t, db.Create(&browser).Error)
	require.NoError(t, db.Create(&server).Error)

	require.NoError(t, models.MarkBrowserRunsSelfReported(db))
	require.NoError(t, models.MarkBrowserRunsSelfReported(db))

	require.NoError(t, db.First(&browser, "id = ?", browser.ID).Error)
	require.NoError(t, db.First(&server, "id = ?", server.ID).Error)
	assert.True(t, browser.SelfReported)
	assert.False(t, server.SelfReported)
}
