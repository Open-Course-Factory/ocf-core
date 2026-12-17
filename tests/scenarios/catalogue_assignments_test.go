package scenarios_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
)

// availableCards is the learner's catalogue (personal context), by scenario id.
func availableCards(t *testing.T, db *gorm.DB, userID string) map[string]map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/available", nil)
	setupMemberRouter(db, userID).ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var cards []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cards))
	byID := make(map[string]map[string]any, len(cards))
	for _, c := range cards {
		byID[c["id"].(string)] = c
	}
	return byID
}

// A removed assignment no longer brings its scenario to the learner: the launch
// refuses it, so the catalogue must not offer it either.
func TestCatalogue_RemovedAssignment_IsNotListed(t *testing.T) {
	db := freshTestDB(t)
	scenario := newLaunchableScenario(t, db, "removed-assignment")
	group := newGroupWithMember(t, db, "removed-assignment-class", "learner-removed")
	a := createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")
	require.Contains(t, availableCards(t, db, "learner-removed"), scenario.ID.String())

	require.NoError(t, db.Delete(&models.ScenarioAssignment{}, "id = ?", a.ID).Error)

	assert.NotContains(t, availableCards(t, db, "learner-removed"), scenario.ID.String())
}

// A learner's card reads the server the assignment names: one they may not use
// says so, rather than "no compatible machine".
func TestCatalogue_ReadsTheAssignedServer_ForLearners(t *testing.T) {
	db := freshTestDB(t)
	scenario := newLaunchableScenario(t, db, "catalogue-server")
	group := newGroupWithMember(t, db, "catalogue-server-class", "learner-catalogue")
	assignWithBackend(t, db, createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group"), "elsewhere")

	card := availableCards(t, db, "learner-catalogue")[scenario.ID.String()]
	require.NotNil(t, card)
	assert.Equal(t, false, card["launchable"])
	assert.Equal(t, "server_not_allowed", card["block_reason"])
}

// The learner's page shows a class's labs by course: each card names the
// classes that bring the lab, the course the trainer filed it under in each,
// and when it is due.
func TestCatalogue_NamesTheClassAndCourseOfEachLab(t *testing.T) {
	db := freshTestDB(t)
	learner := "learner-courses"
	filed := newLaunchableScenario(t, db, "filed-lab")
	open := newLaunchableScenario(t, db, "open-lab")
	require.NoError(t, db.Model(&open).Update("is_public", true).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: filed.ID, Order: 7, Title: "Last", StepType: "terminal"}).Error)
	var steps int64
	require.NoError(t, db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", filed.ID).Count(&steps).Error)

	morning := newGroupWithMember(t, db, "morning-class", learner)
	evening := newGroupWithMember(t, db, "evening-class", learner)
	deadline := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	assignment := createScenarioAssignment(t, db, filed.ID, &morning.ID, nil, "group")
	require.NoError(t, db.Model(assignment).Updates(map[string]any{"course_name": "Networks", "deadline": deadline}).Error)
	createScenarioAssignment(t, db, filed.ID, &evening.ID, nil, "group")

	cards := availableCards(t, db, learner)

	card := cards[filed.ID.String()]
	require.NotNil(t, card)
	assert.EqualValues(t, steps, card["step_count"])
	places := card["assignments"].([]any)
	require.Len(t, places, 2)
	first, second := places[0].(map[string]any), places[1].(map[string]any)
	assert.Equal(t, morning.ID.String(), first["group_id"])
	assert.Equal(t, morning.DisplayName, first["group_name"])
	assert.Equal(t, "Networks", first["course_name"])
	due, err := time.Parse(time.RFC3339, first["deadline"].(string))
	require.NoError(t, err)
	assert.True(t, deadline.Equal(due))
	assert.Equal(t, evening.ID.String(), second["group_id"])
	assert.Equal(t, "", second["course_name"])
	assert.NotContains(t, second, "deadline")

	require.Contains(t, cards, open.ID.String())
	assert.NotContains(t, cards[open.ID.String()], "assignments", "a lab open to all belongs to no class")
}
