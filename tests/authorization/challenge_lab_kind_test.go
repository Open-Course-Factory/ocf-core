package authorization_tests

// A challenge runs challenge labs only (Scenario.Kind): a course lab is
// refused at either level, on create and on edit.

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	scenarioModels "soli/formations/src/scenarios/models"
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
