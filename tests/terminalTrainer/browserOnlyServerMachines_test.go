package terminalTrainer_tests

// A plan that runs labs in the browser only (LocalMachinesBrowserOnly) gives
// no machine on the servers outside the showcase lab: the machines menu
// refuses it, offering a paid plan (needs_paid_plan).

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	terminalDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalController "soli/formations/src/terminalTrainer/routes"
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

// catalogWithAFeatureStub is a tt-backend catalog of two sizes and one
// feature the distribution supports.
func catalogWithAFeatureStub(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/distributions"):
			_ = json.NewEncoder(w).Encode([]map[string]any{{"name": "ubuntu-24.04", "prefix": "ubuntu", "os_type": "deb",
				"supported_features": []string{"network"}, "default_size_key": "S"}})
		case strings.HasSuffix(r.URL.Path, "/sizes"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"key": "XS", "name": "Extra Small", "sort_order": 10, "cpu": 1, "memory": "256MB"},
				{"key": "S", "name": "Small", "sort_order": 20, "cpu": 1, "memory": "512MB"},
			})
		case strings.HasSuffix(r.URL.Path, "/features"):
			_ = json.NewEncoder(w).Encode([]map[string]any{{"key": "network", "name": "Network"}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestGetSessionOptions_BrowserOnlyPlan_EverySizeAndFeatureNeedsPaidPlan(t *testing.T) {
	ttServer := catalogWithAFeatureStub(t)
	defer ttServer.Close()
	t.Setenv("TERMINAL_TRAINER_URL", ttServer.URL)
	t.Setenv("TERMINAL_TRAINER_ADMIN_KEY", "test-admin-key")
	t.Setenv("TERMINAL_TRAINER_API_VERSION", "1.0")
	freshTestDB(t)
	userID := "browser-only-options-user"
	seedBrowserOnlyPlanForUser(t, userID)
	require.NoError(t, sharedTestDB.Model(&paymentModels.SubscriptionPlan{}).Where("1 = 1").Update("network_access_enabled", true).Error)

	options := sessionOptionsFor(t, userID, "ubuntu-24.04")

	require.NotEmpty(t, options.AllowedSizes)
	for _, size := range options.AllowedSizes {
		assert.False(t, size.Allowed, size.Key)
		assert.Equal(t, "needs_paid_plan", size.Reason, size.Key)
	}
	require.Len(t, options.AllowedFeatures, 1)
	assert.False(t, options.AllowedFeatures[0].Allowed)
	assert.Equal(t, "needs_paid_plan", options.AllowedFeatures[0].Reason)
}

// A browser-only plan still starts a blank machine of a distribution it lists
// in its trial distributions (the free plan's Alpine), within its sizes and
// budget.
func TestStartComposedSession_BrowserOnlyPlan_TrialDistributionStarts(t *testing.T) {
	ttServer := startComposedTTBackendStub(t)
	defer ttServer.Close()
	t.Setenv("TERMINAL_TRAINER_URL", ttServer.URL)
	t.Setenv("TERMINAL_TRAINER_ADMIN_KEY", "test-admin-key")
	t.Setenv("TERMINAL_TRAINER_API_VERSION", "1.0")
	freshTestDB(t)
	userID := "browser-only-trial-user"
	seedBrowserOnlyPlanForUser(t, userID)
	require.NoError(t, sharedTestDB.Model(&paymentModels.SubscriptionPlan{}).Where("1 = 1").
		Update("trial_distributions", `["ubuntu-24.04"]`).Error)
	_, err := createTestUserKey(sharedTestDB, userID)
	require.NoError(t, err)
	router := setupBudgetHTTPRouter(t, userID, terminalServices.NewTerminalTrainerService(sharedTestDB))

	body, _ := json.Marshal(map[string]any{"distribution": "ubuntu-24.04", "size": "XS", "terms": "accepted"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/terminals/start-composed-session", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var terminals int64
	sharedTestDB.Model(&terminalModels.Terminal{}).Where("user_id = ?", userID).Count(&terminals)
	assert.EqualValues(t, 1, terminals)
}

// sessionOptionsFor is GET /terminals/session-options of distribution for
// userID, through the plan chain.
func sessionOptionsFor(t *testing.T, userID, distribution string) terminalDto.SessionOptionsResponse {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", userID); c.Set("userRoles", []string{"member"}); c.Next() })
	ctrl := terminalController.NewTerminalControllerWithService(sharedTestDB, terminalServices.NewTerminalTrainerService(sharedTestDB))
	router.GET("/api/v1/terminals/session-options", paymentMiddleware.InjectOrgContext(),
		paymentMiddleware.InjectEffectivePlan(paymentServices.NewEffectivePlanService(sharedTestDB)),
		paymentMiddleware.RequirePlan(), ctrl.GetSessionOptions)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/terminals/session-options?distribution="+distribution, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var options terminalDto.SessionOptionsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &options))
	return options
}

func TestGetSessionOptions_BrowserOnlyPlan_TrialDistributionKeepsThePlansVerdicts(t *testing.T) {
	ttServer := catalogWithAFeatureStub(t)
	defer ttServer.Close()
	t.Setenv("TERMINAL_TRAINER_URL", ttServer.URL)
	t.Setenv("TERMINAL_TRAINER_ADMIN_KEY", "test-admin-key")
	t.Setenv("TERMINAL_TRAINER_API_VERSION", "1.0")
	freshTestDB(t)
	userID := "browser-only-trial-options-user"
	seedBrowserOnlyPlanForUser(t, userID)
	require.NoError(t, sharedTestDB.Model(&paymentModels.SubscriptionPlan{}).Where("1 = 1").
		Update("trial_distributions", `["ubuntu-24.04"]`).Error)

	options := sessionOptionsFor(t, userID, "ubuntu-24.04")

	require.NotEmpty(t, options.AllowedSizes)
	for _, size := range options.AllowedSizes {
		assert.True(t, size.Allowed, "%s: %s", size.Key, size.Reason)
	}
}

// seedFreePlanForUser is the free plan as staging has it: browser only, with
// ubuntu-24.04 (the stub's distribution) as its trial distribution, and the
// budget of one XS machine.
func seedFreePlanForUser(t *testing.T, userID string) {
	t.Helper()
	planID := seedBudgetPlanForUser(t, userID, 500, 256)
	require.NoError(t, sharedTestDB.Model(&paymentModels.SubscriptionPlan{}).Where("id = ?", planID).Updates(map[string]any{
		"local_machines": paymentModels.LocalMachinesBrowserOnly, "trial_distributions": `["ubuntu-24.04"]`,
	}).Error)
}

// On a trial distribution the free plan's budget still decides, as on any
// plan: the options say how many of each size fit (remaining_count), XS one,
// bigger none.
func TestGetSessionOptions_FreePlan_TrialDistributionFitsOneXSOnly(t *testing.T) {
	ttServer := startComposedTTBackendStub(t)
	defer ttServer.Close()
	t.Setenv("TERMINAL_TRAINER_URL", ttServer.URL)
	t.Setenv("TERMINAL_TRAINER_ADMIN_KEY", "test-admin-key")
	t.Setenv("TERMINAL_TRAINER_API_VERSION", "1.0")
	freshTestDB(t)
	userID := "free-plan-options-user"
	seedFreePlanForUser(t, userID)

	options := sessionOptionsFor(t, userID, "ubuntu-24.04")

	remaining := map[string]int{}
	for _, size := range options.AllowedSizes {
		remaining[size.Key] = size.RemainingCount
	}
	assert.Equal(t, map[string]int{"XS": 1, "S": 0, "M": 0, "L": 0, "XL": 0}, remaining)
}

// The budget is enforced at start: an XL on the free plan's trial
// distribution is refused with the structured budget answer, and nothing runs.
func TestStartComposedSession_FreePlan_XLOnTheTrialDistributionRefused(t *testing.T) {
	ttServer := startComposedTTBackendStub(t)
	defer ttServer.Close()
	t.Setenv("TERMINAL_TRAINER_URL", ttServer.URL)
	t.Setenv("TERMINAL_TRAINER_ADMIN_KEY", "test-admin-key")
	t.Setenv("TERMINAL_TRAINER_API_VERSION", "1.0")
	freshTestDB(t)
	userID := "free-plan-xl-user"
	seedFreePlanForUser(t, userID)
	_, err := createTestUserKey(sharedTestDB, userID)
	require.NoError(t, err)
	router := setupBudgetHTTPRouter(t, userID, terminalServices.NewTerminalTrainerService(sharedTestDB))

	body, _ := json.Marshal(map[string]any{"distribution": "ubuntu-24.04", "size": "XL", "terms": "accepted"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/terminals/start-composed-session", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	assert.Equal(t, "budget", payload["source"])
	assert.Equal(t, "budget_exhausted", payload["reason"], "a composed session answers the coarse budget code")
	var terminals int64
	sharedTestDB.Model(&terminalModels.Terminal{}).Where("user_id = ?", userID).Count(&terminals)
	assert.Zero(t, terminals)
}
