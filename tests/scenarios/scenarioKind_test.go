package scenarios_test

// A lab is a course lab or a challenge lab (Scenario.Kind): course by default,
// set on the generic routes and checked there.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	"soli/formations/src/scenarios/models"
)

func TestCreateScenario_KindDefaultsToCourse(t *testing.T) {
	db := freshTestDB(t)
	scenario := &models.Scenario{Name: "kind-default", Title: "Kind default", InstanceType: "S", SourceType: "builtin", CreatedByID: "creator"}
	require.NoError(t, db.Create(scenario).Error)
	var stored models.Scenario
	require.NoError(t, db.First(&stored, "id = ?", scenario.ID).Error)
	assert.Equal(t, models.ScenarioKindCourse, stored.Kind)
	assert.Equal(t, models.ScenarioKindCourse, scenarioRegistration.ScenarioToOutput(&stored).Kind)
}

func TestPATCHScenario_Kind_ChallengeStored_UnknownRefused(t *testing.T) {
	db := freshTestDB(t)
	scenario := &models.Scenario{Name: "kind", Title: "Kind", InstanceType: "S", SourceType: "builtin", CreatedByID: "creator"}
	require.NoError(t, db.Create(scenario).Error)
	r := setupScenarioPatchRouter(t, db, "creator", []string{"administrator"})
	withScenarioHooks(t, db)
	url := "/scenarios/" + scenario.ID.String()
	storedKind := func() string {
		var s models.Scenario
		require.NoError(t, db.First(&s, "id = ?", scenario.ID).Error)
		return s.Kind
	}

	require.Equal(t, http.StatusNoContent, sendJSON(t, r, http.MethodPatch, url, map[string]any{"kind": models.ScenarioKindChallenge}).Code)
	assert.Equal(t, models.ScenarioKindChallenge, storedKind())
	for _, refused := range []string{"exam", ""} {
		w := sendJSON(t, r, http.MethodPatch, url, map[string]any{"kind": refused})
		assert.Equal(t, http.StatusBadRequest, w.Code, "%q: %s", refused, w.Body.String())
	}
	assert.Equal(t, models.ScenarioKindChallenge, storedKind(), "a refused kind changes nothing")
}
