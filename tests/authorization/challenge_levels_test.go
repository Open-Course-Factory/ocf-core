package authorization_tests

// Two levels per public challenge: one story, a discovery lab (ScenarioID) and
// an optional expert lab (ExpertScenarioID), each with its own steps and clock.

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	scenarioModels "soli/formations/src/scenarios/models"
)

// seedExpertLevel gives challenge number an expert level: a fresh public
// scenario of stepCount steps, running in the browser.
func seedExpertLevel(t *testing.T, db *gorm.DB, number, stepCount int) uuid.UUID {
	t.Helper()
	scenario := scenarioModels.Scenario{
		Name: "expert-" + uuid.NewString(), Title: "Expert", InstanceType: "s", SourceType: "seed", CreatedByID: mxAdmin,
		Machine: scenarioModels.ScenarioMachineLocal, IsPublic: true,
	}
	for i := range stepCount {
		scenario.Steps = append(scenario.Steps, scenarioModels.ScenarioStep{Order: i, Title: "Step", TextContent: "Repair it"})
	}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Model(&scenarioModels.Challenge{}).Where("number = ?", number).
		Updates(map[string]any{"expert_scenario_id": scenario.ID, "expert_estimated_minutes": 25}).Error)
	return scenario.ID
}

// completedExpertRun is a completed guest run of challenge number's expert
// level, as completedGuestRun's: 100 s, two hints on its one step.
func completedExpertRun(t *testing.T, db *gorm.DB, number int) seededGuestRun {
	t.Helper()
	seedChallenge(t, db, number, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	run := seedGuestRun(t, db, seedExpertLevel(t, db, number, 1))
	ready := time.Now().Add(-10 * time.Minute)
	done := ready.Add(100 * time.Second)
	require.NoError(t, db.Model(&scenarioModels.ScenarioSession{}).Where("id = ?", run.id).
		Updates(map[string]any{"status": "completed", "ready_at": ready, "completed_at": done}).Error)
	require.NoError(t, db.Model(&scenarioModels.ScenarioStepProgress{}).Where("session_id = ?", run.id).
		Updates(map[string]any{"status": "completed", "completed_at": done, "hints_revealed": 2}).Error)
	return run
}

func TestChallengeLevels_ExpertRun_TimedAndSignedAsAChallenge(t *testing.T) {
	stack := subscriberStack(t)
	run := completedExpertRun(t, stack.db, 7)

	assert.Regexp(t, `^145\.2\.`, resultShareOf(t, stack, run), "the expert run's hints cost what they cost on discovery")

	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("min_step_seconds", 200).Error)
	assert.Empty(t, resultShareOf(t, stack, run), "the challenge's minimum step time judges the expert run too")
}

func TestChallengeEntity_ExpertLevel_CheckedLikeDiscovery(t *testing.T) {
	stack := newMatrixStack(t)
	w := stack.freshWorld(t)
	expert := scenarioModels.Scenario{Name: "expert", Title: "Expert", SourceType: "seed", CreatedByID: mxAdmin, IsPublic: true}
	require.NoError(t, stack.db.Create(&expert).Error)
	body := map[string]any{
		"number": 12, "scenario_id": w.scenPub, "publish_at": "2026-11-29T08:00:00Z", "title_fr": "Le serveur",
		"expert_scenario_id": w.scenA, "expert_estimated_minutes": 30,
	}
	create := func() (int, string) {
		return stack.do(t, mxAdmin, matrixRequest{method: http.MethodPost, path: "/api/v1/challenges", body: body})
	}
	code, out := create()
	assert.Equal(t, http.StatusBadRequest, code, "an organization's scenario as expert: %s", out)
	body["expert_scenario_id"] = w.scenPub
	code, out = create()
	assert.Equal(t, http.StatusBadRequest, code, "the discovery scenario again: %s", out)
	body["expert_scenario_id"] = expert.ID
	code, out = create()
	require.Equal(t, http.StatusCreated, code, out)
	assert.Contains(t, out, `"expert_scenario_id":"`+expert.ID.String()+`"`)
	assert.Contains(t, out, `"expert_estimated_minutes":30`)

	var saved scenarioModels.Challenge
	require.NoError(t, stack.db.First(&saved, "number = 12").Error)
	require.NotNil(t, saved.ExpertScenarioID)
	assert.Equal(t, expert.ID, *saved.ExpertScenarioID)
	assert.Equal(t, 30, saved.ExpertEstimatedMinutes)

	patch := func(body map[string]any) (int, string) {
		return stack.do(t, mxAdmin, matrixRequest{method: http.MethodPatch, path: "/api/v1/challenges/" + saved.ID.String(), body: body})
	}
	code, out = patch(map[string]any{"scenario_id": expert.ID})
	assert.Equal(t, http.StatusBadRequest, code, "discovery moved onto the expert scenario: %s", out)
	code, out = patch(map[string]any{"expert_scenario_id": w.scenA})
	assert.Equal(t, http.StatusBadRequest, code, "expert moved onto an organization's scenario: %s", out)
	code, out = patch(map[string]any{"expert_scenario_id": uuid.Nil})
	require.Equal(t, http.StatusNoContent, code, out)
	var cleared scenarioModels.Challenge
	require.NoError(t, stack.db.First(&cleared, "number = 12").Error)
	assert.Nil(t, cleared.ExpertScenarioID, "the nil id takes the expert level away")
}
