package auth_tests

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/casdoor"
	registration "soli/formations/src/auth/entityRegistration"
	"soli/formations/src/auth/mocks"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	controller "soli/formations/src/entityManagement/routes"
)

// The generic PATCH /user-settings/:id decodes the body with mapstructure
// before the registration's DtoToMap runs: snake_case keys were dropped (#695).
func TestUserSettingsGenericPatch_SnakeCaseFields_AreStored(t *testing.T) {
	db := setupUserSettingsTestDB(t)
	settings := createTestUserSettings(t, db, "user-owner-123")
	before := time.Now()

	patchUserSettingsGeneric(t, db, settings.ID.String(), "user-owner-123", `{
		"default_landing_page": "/labs",
		"preferred_language": "fr",
		"compact_mode": true,
		"email_notifications": false,
		"desktop_notifications": true,
		"recording_acknowledged_at": "2026-12-01T10:00:00Z"
	}`)

	var got authModels.UserSettings
	require.NoError(t, db.First(&got, "id = ?", settings.ID).Error)
	assert.Equal(t, "/labs", got.DefaultLandingPage)
	assert.Equal(t, "fr", got.PreferredLanguage)
	assert.True(t, got.CompactMode)
	assert.False(t, got.EmailNotifications, "seeded true by the column default")
	assert.True(t, got.DesktopNotifications)
	require.NotNil(t, got.RecordingAcknowledgedAt)
	assert.WithinDuration(t, before, *got.RecordingAcknowledgedAt, 5*time.Second, "the server stamps its own time")
}

// patchUserSettingsGeneric sends body through the real generic
// PATCH /user-settings/:id handler as userID, and requires a 204.
func patchUserSettingsGeneric(t *testing.T, db *gorm.DB, id, userID, body string) {
	t.Helper()
	prevSvc, prevHooks, prevEnforcer := ems.GlobalEntityRegistrationService, hooks.GlobalHookRegistry, casdoor.Enforcer
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry = hooks.NewHookRegistry()
	casdoor.Enforcer = mocks.NewMockEnforcer()
	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService, hooks.GlobalHookRegistry, casdoor.Enforcer = prevSvc, prevHooks, prevEnforcer
	})
	registration.RegisterUserSettings(ems.GlobalEntityRegistrationService)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	gc := controller.NewGenericController(db, nil)
	r.PATCH("/api/v1/user-settings/:id", func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{"member"})
		gc.EditEntity(c)
	})
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/user-settings/"+id, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}
