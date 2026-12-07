package scenarios_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func preparedRun(t *testing.T, db *gorm.DB, terminalID string, preparedAt time.Time) *models.ScenarioSession {
	t.Helper()
	run := &models.ScenarioSession{ScenarioID: uuid.New(), UserID: "learner-" + uuid.NewString(),
		TerminalSessionID: &terminalID, Status: "active", StartedAt: preparedAt, ClockStartsOnOpen: true}
	require.NoError(t, db.Create(run).Error)
	return run
}

// A run a trainer prepared starts its clock when the learner first opens its
// console, not when it was prepared; later opens leave it alone.
func TestLearnerConsoleAttached_PreparedRun_StartsClockOnce(t *testing.T) {
	db := freshTestDB(t)
	terminalID := "terminal-" + uuid.NewString()
	run := preparedRun(t, db, terminalID, time.Now().Add(-time.Hour))
	svc := services.NewScenarioSessionService(db, nil, nil)
	var restarted []string
	svc.SetTerminalClockRestartFunc(func(id string) error {
		restarted = append(restarted, id)
		return nil
	})

	opened := time.Now()
	svc.LearnerConsoleAttached(terminalID)
	svc.LearnerConsoleAttached(terminalID)

	assert.Equal(t, []string{terminalID}, restarted)
	var stored models.ScenarioSession
	require.NoError(t, db.First(&stored, "id = ?", run.ID).Error)
	assert.WithinDuration(t, opened, stored.StartedAt, 5*time.Second)
	assert.False(t, stored.ClockStartsOnOpen)
}

// When tt-backend cannot restart the machines' expiry, the run keeps waiting
// for its learner: the next attach tries again.
func TestLearnerConsoleAttached_RestartRefused_RunStillWaitsForItsLearner(t *testing.T) {
	db := freshTestDB(t)
	terminalID := "terminal-" + uuid.NewString()
	preparedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	run := preparedRun(t, db, terminalID, preparedAt)
	svc := services.NewScenarioSessionService(db, nil, nil)
	svc.SetTerminalClockRestartFunc(func(string) error { return errors.New("tt-backend unreachable") })

	svc.LearnerConsoleAttached(terminalID)

	var stored models.ScenarioSession
	require.NoError(t, db.First(&stored, "id = ?", run.ID).Error)
	assert.True(t, stored.ClockStartsOnOpen)
	assert.True(t, preparedAt.Equal(stored.StartedAt), "started_at = %v, want %v", stored.StartedAt, preparedAt)
}

// A run the learner launched themself has its clock running already.
func TestLearnerConsoleAttached_OwnRun_LeavesClockAlone(t *testing.T) {
	db := freshTestDB(t)
	terminalID := "terminal-" + uuid.NewString()
	run := preparedRun(t, db, terminalID, time.Now().Add(-time.Hour))
	require.NoError(t, db.Model(run).Update("clock_starts_on_open", false).Error)
	svc := services.NewScenarioSessionService(db, nil, nil)
	restarts := 0
	svc.SetTerminalClockRestartFunc(func(string) error { restarts++; return nil })

	svc.LearnerConsoleAttached(terminalID)

	assert.Zero(t, restarts)
}

// The run page reads the mark to know the clock it shows is about to restart.
func TestGetSessionInfo_PreparedRunNotYetOpened_SaysItsClockWaits(t *testing.T) {
	db := freshTestDB(t)
	run := gradedRunFixture(t, db, false, false)
	require.NoError(t, db.Model(&run.session).Updates(map[string]any{"user_id": "test-user-123", "clock_starts_on_open": true}).Error)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.session.ID.String()+"/info", nil)
	setupTestRouter(db).ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, true, body["clock_starts_on_open"])
}
