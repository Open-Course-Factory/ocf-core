// tests/auth/recordingConsentServerTime_test.go
//
// recording_acknowledged_at is consent evidence (RGPD): the server stamps its
// own time, whatever date the client sends, on both settings routes.
package auth_tests

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authModels "soli/formations/src/auth/models"
)

const backdatedConsent = "2020-01-01T00:00:00Z"

func TestUpdateMySettings_BackdatedConsent_StoresAndReturnsServerTime(t *testing.T) {
	r, db := setupMySettingsRoutes(t)
	before := time.Now()

	code, body := callMySettings(t, r, http.MethodPatch, "consent-user",
		`{"theme": "dark", "recording_acknowledged_at": "`+backdatedConsent+`"}`)

	require.Equal(t, http.StatusOK, code, "body: %v", body)
	var stored authModels.UserSettings
	require.NoError(t, db.First(&stored, "user_id = ?", "consent-user").Error)
	require.NotNil(t, stored.RecordingAcknowledgedAt)
	assert.WithinDuration(t, before, *stored.RecordingAcknowledgedAt, 5*time.Second)

	returned, err := time.Parse(time.RFC3339Nano, body["recording_acknowledged_at"].(string))
	require.NoError(t, err)
	assert.True(t, returned.Equal(*stored.RecordingAcknowledgedAt), "the response must carry the stored time")

	assert.Equal(t, "dark", stored.Theme)
	assert.Equal(t, "fr", stored.PreferredLanguage, "fields the request did not name stay as they were")
}

func TestUserSettingsGenericPatch_BackdatedConsent_StoresServerTime(t *testing.T) {
	db := setupUserSettingsTestDB(t)
	settings := createTestUserSettings(t, db, "consent-owner")
	before := time.Now()

	patchUserSettingsGeneric(t, db, settings.ID.String(), "consent-owner",
		`{"theme": "dark", "recording_acknowledged_at": "`+backdatedConsent+`"}`)

	var stored authModels.UserSettings
	require.NoError(t, db.First(&stored, "id = ?", settings.ID).Error)
	require.NotNil(t, stored.RecordingAcknowledgedAt)
	assert.WithinDuration(t, before, *stored.RecordingAcknowledgedAt, 5*time.Second)
	assert.Equal(t, "dark", stored.Theme)
	assert.Equal(t, "en", stored.PreferredLanguage, "fields the request did not name stay as they were")
}

// A null leaves the consent date as it is: a user cannot erase their
// consent record through either route.
func TestRecordingConsent_NullOnEitherRoute_KeepsTheRecord(t *testing.T) {
	r, db := setupMySettingsRoutes(t)
	code, _ := callMySettings(t, r, http.MethodPatch, "consent-user", `{"recording_acknowledged_at": "`+backdatedConsent+`"}`)
	require.Equal(t, http.StatusOK, code)
	var first authModels.UserSettings
	require.NoError(t, db.First(&first, "user_id = ?", "consent-user").Error)
	require.NotNil(t, first.RecordingAcknowledgedAt)

	code, body := callMySettings(t, r, http.MethodPatch, "consent-user", `{"recording_acknowledged_at": null}`)
	require.Equal(t, http.StatusOK, code, "body: %v", body)
	patchUserSettingsGeneric(t, db, first.ID.String(), "consent-user", `{"recording_acknowledged_at": null}`)

	var after authModels.UserSettings
	require.NoError(t, db.First(&after, "user_id = ?", "consent-user").Error)
	require.NotNil(t, after.RecordingAcknowledgedAt, "a null must not erase the consent record")
	assert.True(t, after.RecordingAcknowledgedAt.Equal(*first.RecordingAcknowledgedAt))
}
