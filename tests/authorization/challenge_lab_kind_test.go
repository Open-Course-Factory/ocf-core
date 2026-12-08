package authorization_tests

// A challenge runs challenge labs only (Scenario.Kind): a course lab is
// refused at either level, on create and on edit.

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	scenarioModels "soli/formations/src/scenarios/models"
	scenarioServices "soli/formations/src/scenarios/services"
)

func publicLab(t *testing.T, stack *matrixStack, name, kind string) scenarioModels.Scenario {
	t.Helper()
	lab := scenarioModels.Scenario{Name: name, Title: name, SourceType: "seed", CreatedByID: mxAdmin, IsPublic: true, Kind: kind}
	require.NoError(t, stack.db.Create(&lab).Error)
	return lab
}

func TestChallengeEntity_CourseLab_Refused(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	course := publicLab(t, stack, "course-lab", scenarioModels.ScenarioKindCourse)
	discovery := publicLab(t, stack, "discovery-lab", scenarioModels.ScenarioKindChallenge)
	expert := publicLab(t, stack, "expert-lab", scenarioModels.ScenarioKindChallenge)
	body := map[string]any{"number": 21, "scenario_id": course.ID, "publish_at": "2026-12-15T08:00:00Z", "title_fr": "Le serveur"}
	create := func() (int, string) {
		return stack.do(t, mxAdmin, matrixRequest{method: http.MethodPost, path: "/api/v1/challenges", body: body})
	}

	code, out := create()
	assert.Equal(t, http.StatusBadRequest, code, out)
	assert.Contains(t, out, "challenge lab")
	body["scenario_id"], body["expert_scenario_id"] = discovery.ID, course.ID
	code, out = create()
	assert.Equal(t, http.StatusBadRequest, code, "a course lab as expert: %s", out)

	body["expert_scenario_id"] = expert.ID
	code, out = create()
	require.Equal(t, http.StatusCreated, code, out)
	var saved scenarioModels.Challenge
	require.NoError(t, stack.db.First(&saved, "number = 21").Error)
	code, out = stack.do(t, mxAdmin, matrixRequest{method: http.MethodPatch, path: "/api/v1/challenges/" + saved.ID.String(),
		body: map[string]any{"scenario_id": course.ID}})
	assert.Equal(t, http.StatusBadRequest, code, "moving a challenge onto a course lab: %s", out)
}

// markChallengeLabs makes the world's labs challenge labs, so a test of
// another rule is not refused by this one.
func markChallengeLabs(t *testing.T, db *gorm.DB, ids ...uuid.UUID) {
	t.Helper()
	require.NoError(t, db.Model(&scenarioModels.Scenario{}).Where("id IN ?", ids).Update("kind", scenarioModels.ScenarioKindChallenge).Error)
}

// At startup, the labs the challenges already run become challenge labs; the
// others stay course labs, and running it again changes nothing.
func TestMarkChallengeLabs_BackfillsTheLabsChallengesRun(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	discovery := seedChallenge(t, stack.db, 31, scenarioModels.ScenarioMachineLocal, time.Now())
	expert := publicLab(t, stack, "expert-of-31", scenarioModels.ScenarioKindCourse)
	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 31").Update("expert_scenario_id", expert.ID).Error)
	gone := seedChallenge(t, stack.db, 32, scenarioModels.ScenarioMachineLocal, time.Now())
	require.NoError(t, stack.db.Where("number = 32").Delete(&scenarioModels.Challenge{}).Error)
	course := publicLab(t, stack, "plain-course", scenarioModels.ScenarioKindCourse)

	for range 2 {
		require.NoError(t, scenarioServices.MarkChallengeLabs(stack.db))
	}

	kinds := map[uuid.UUID]string{}
	for _, id := range []uuid.UUID{discovery, expert.ID, gone, course.ID} {
		var lab scenarioModels.Scenario
		require.NoError(t, stack.db.First(&lab, "id = ?", id).Error)
		kinds[id] = lab.Kind
	}
	assert.Equal(t, map[uuid.UUID]string{
		discovery: scenarioModels.ScenarioKindChallenge, expert.ID: scenarioModels.ScenarioKindChallenge,
		gone: scenarioModels.ScenarioKindCourse, course.ID: scenarioModels.ScenarioKindCourse,
	}, kinds, "a deleted challenge's lab is left as it is")
}

// The generic list filters on the kind: ?kind=challenge, ?kind=course.
func TestScenarioList_FiltersByKind(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	challenge := publicLab(t, stack, "only-challenge-lab", scenarioModels.ScenarioKindChallenge)

	code, body := stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: "/api/v1/scenarios?kind=challenge&size=100"})
	require.Equal(t, http.StatusOK, code, body)
	var page struct {
		Data []struct {
			ID   uuid.UUID `json:"id"`
			Kind string    `json:"kind"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &page))
	require.Len(t, page.Data, 1, body)
	assert.Equal(t, challenge.ID, page.Data[0].ID)
	assert.Equal(t, scenarioModels.ScenarioKindChallenge, page.Data[0].Kind)

	code, body = stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: "/api/v1/scenarios?kind=course&size=100"})
	require.Equal(t, http.StatusOK, code, body)
	assert.NotContains(t, body, challenge.ID.String())
	assert.Contains(t, body, `"kind":"course"`)
}
