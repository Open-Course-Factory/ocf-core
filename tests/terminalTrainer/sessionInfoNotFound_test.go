package terminalTrainer_tests

// Only a 404 answer from tt-backend says a session's container is gone. A
// call that failed is no answer, even when its error text holds "404" (in
// the session id or the server's port): the console gate must not end the
// learner's terminal over it.

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/terminalTrainer/models"
	"soli/formations/src/terminalTrainer/services"
)

func terminalWithSessionID(t *testing.T, sessionID string) *models.Terminal {
	t.Helper()
	db := setupTestDB(t)
	terminal, err := createTestTerminal(db, "gate-"+sessionID, "running", time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.NoError(t, db.Model(terminal).UpdateColumn("session_id", sessionID).Error)
	terminal.SessionID = sessionID
	return terminal
}

func TestValidateSessionAccess_UnreachableBackend_KeepsATerminalWhoseIDHolds404(t *testing.T) {
	terminal := terminalWithSessionID(t, "sess-404-a")
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer down.Close()
	configureTTServer(t, down.URL)

	_, _, err := services.NewTerminalTrainerService(sharedTestDB).ValidateSessionAccess(terminal.SessionID, true)

	assert.Error(t, err, "no answer is reported, not read as a vanished container")
	var stored models.Terminal
	require.NoError(t, sharedTestDB.Where("session_id = ?", terminal.SessionID).First(&stored).Error)
	assert.NotEqual(t, models.StateDeleted, stored.State)
}

func TestValidateSessionAccess_BackendAnswers404_EndsTheTerminal(t *testing.T) {
	terminal := terminalWithSessionID(t, "sess-gone-b")
	gone := httptest.NewServer(http.NotFoundHandler())
	defer gone.Close()
	configureTTServer(t, gone.URL)

	valid, reason, err := services.NewTerminalTrainerService(sharedTestDB).ValidateSessionAccess(terminal.SessionID, true)

	require.NoError(t, err)
	assert.False(t, valid)
	assert.Equal(t, "expired", reason)
	var stored models.Terminal
	require.NoError(t, sharedTestDB.Where("session_id = ?", terminal.SessionID).First(&stored).Error)
	assert.Equal(t, models.StateDeleted, stored.State)
}
