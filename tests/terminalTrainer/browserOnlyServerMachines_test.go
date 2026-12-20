package terminalTrainer_tests

// A plan that runs labs in the browser only (LocalMachinesBrowserOnly) gives
// no machine on the servers outside the showcase lab: the machines menu
// refuses it, offering a paid plan (needs_paid_plan).

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	paymentModels "soli/formations/src/payment/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

// seedBrowserOnlyPlanForUser is a plan whose budget would hold any size, so
// only its browser-only setting can refuse.
func seedBrowserOnlyPlanForUser(t *testing.T, userID string) {
	t.Helper()
	planID := seedBudgetPlanForUser(t, userID, 8000, 8192)
	require.NoError(t, sharedTestDB.Model(&paymentModels.SubscriptionPlan{}).Where("id = ?", planID).
		Update("local_machines", paymentModels.LocalMachinesBrowserOnly).Error)
}

func TestStartComposedSession_BrowserOnlyPlan_AnswersNeedsPaidPlan(t *testing.T) {
	ttServer := startComposedTTBackendStub(t)
	defer ttServer.Close()
	t.Setenv("TERMINAL_TRAINER_URL", ttServer.URL)
	t.Setenv("TERMINAL_TRAINER_ADMIN_KEY", "test-admin-key")
	t.Setenv("TERMINAL_TRAINER_API_VERSION", "1.0")
	freshTestDB(t)
	userID := "browser-only-composed-user"
	seedBrowserOnlyPlanForUser(t, userID)
	_, err := createTestUserKey(sharedTestDB, userID)
	require.NoError(t, err)
	router := setupBudgetHTTPRouter(t, userID, terminalServices.NewTerminalTrainerService(sharedTestDB))

	body, _ := json.Marshal(map[string]any{"distribution": "ubuntu-24.04", "size": "XS", "terms": "accepted"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/terminals/start-composed-session", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	assert.Equal(t, "needs_paid_plan", payload["reason"])
	assert.EqualValues(t, http.StatusUnprocessableEntity, payload["error_code"])
	assert.NotEmpty(t, payload["error_message"])
	var terminals int64
	sharedTestDB.Model(&terminalModels.Terminal{}).Where("user_id = ?", userID).Count(&terminals)
	assert.Zero(t, terminals, "no machine is started")
}
