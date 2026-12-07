package terminalTrainer_tests

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/terminalTrainer/models"
	"soli/formations/src/terminalTrainer/services"
)

// expiryRestartTTServer answers POST /1.0/sessions/{id}/expiry with
// expiresAt and records each session asked and the expiry it was sent.
func expiryRestartTTServer(t *testing.T, expiresAt int64) (*httptest.Server, map[string]float64) {
	t.Helper()
	asked := map[string]float64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/expiry") {
			http.Error(w, "unexpected: "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		sessionID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/1.0/sessions/"), "/expiry")
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Expiry float64 `json:"expiry"`
		}
		_ = json.Unmarshal(raw, &body)
		asked[sessionID] = body.Expiry
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"expires_at": expiresAt})
	}))
	t.Cleanup(srv.Close)
	return srv, asked
}

func runningPlannedTerminal(t *testing.T, db *gorm.DB, userID, labRunID string, planID uuid.UUID, keyID uuid.UUID) string {
	t.Helper()
	sessionID := "sess-" + uuid.New().String()
	require.NoError(t, db.Create(&models.Terminal{
		SessionID:          sessionID,
		UserID:             userID,
		Name:               "prepared",
		State:              models.StateRunning,
		ExpiresAt:          time.Now().Add(10 * time.Minute),
		InstanceType:       "test",
		MachineSize:        "S",
		SubscriptionPlanID: &planID,
		UserTerminalKeyID:  keyID,
		LabRunID:           labRunID,
	}).Error)
	return sessionID
}

// A run prepared ahead of time restarts its plan duration from now, and its
// row reads the end tt-backend answered.
func TestRestartClock_RunningSession_SendsPlanDurationAndStoresNewEnd(t *testing.T) {
	newEnd := time.Now().Add(5 * time.Minute).Unix()
	srv, asked := expiryRestartTTServer(t, newEnd)
	configureTTServer(t, srv.URL)
	db := freshTestDB(t)
	userID := "clock-user-" + uuid.New().String()
	key, err := createTestUserKey(db, userID)
	require.NoError(t, err)
	plan := makePlanWithDuration(5)
	require.NoError(t, db.Create(plan).Error)
	sessionID := runningPlannedTerminal(t, db, userID, "", plan.ID, key.ID)

	require.NoError(t, services.NewTerminalTrainerService(db).RestartClock(sessionID))

	assert.Equal(t, map[string]float64{sessionID: 300}, asked)
	var stored models.Terminal
	require.NoError(t, db.First(&stored, "session_id = ?", sessionID).Error)
	assert.Equal(t, newEnd, stored.ExpiresAt.Unix())
}

// A lab run lives or ends as a whole: each of its machines gets the new end,
// or the first to reach its old one would tear the run down.
func TestRestartClock_LabRun_RestartsEveryMachine(t *testing.T) {
	newEnd := time.Now().Add(5 * time.Minute).Unix()
	srv, asked := expiryRestartTTServer(t, newEnd)
	configureTTServer(t, srv.URL)
	db := freshTestDB(t)
	userID := "clock-user-" + uuid.New().String()
	key, err := createTestUserKey(db, userID)
	require.NoError(t, err)
	plan := makePlanWithDuration(5)
	require.NoError(t, db.Create(plan).Error)
	labRunID := "lab-" + uuid.New().String()
	main := runningPlannedTerminal(t, db, userID, labRunID, plan.ID, key.ID)
	router := runningPlannedTerminal(t, db, userID, labRunID, plan.ID, key.ID)

	require.NoError(t, services.NewTerminalTrainerService(db).RestartClock(main))

	assert.Equal(t, map[string]float64{main: 300, router: 300}, asked)
	var machines []models.Terminal
	require.NoError(t, db.Where("lab_run_id = ?", labRunID).Find(&machines).Error)
	require.Len(t, machines, 2)
	for _, machine := range machines {
		assert.Equal(t, newEnd, machine.ExpiresAt.Unix(), machine.SessionID)
	}
}
