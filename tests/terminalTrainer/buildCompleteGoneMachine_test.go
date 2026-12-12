package terminalTrainer_tests

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/terminalTrainer/models"
	"soli/formations/src/terminalTrainer/services"
)

// A machine already deleted (a failed setup stops an ephemeral one before its
// build window is closed) holds no build feature: nothing to take back, and
// no server to ask. A stopped one may start again with them, so it is asked.
func TestBuildComplete_DeletedMachine_NothingToClose(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/sessions/") { // not the service's own enum fetch
			asked.Add(1)
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	configureTTServer(t, srv.URL)
	db := freshTestDB(t)
	terminal := models.Terminal{SessionID: "gone-" + uuid.NewString(), UserID: "learner-1", Name: "gone", State: models.StateDeleted,
		ExpiresAt: time.Now().Add(time.Hour), UserTerminalKeyID: uuid.New()}
	require.NoError(t, db.Create(&terminal).Error)

	assert.NoError(t, services.NewTerminalTrainerService(db).BuildComplete(terminal.SessionID))
	assert.Zero(t, asked.Load(), "no server is asked")
}
