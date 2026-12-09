package terminalTrainer_tests

// A teacher reads how much of the organization's extra-disk quota its runs
// hold (GET /organizations/:id/disk-quota): the same numbers a launch is
// refused on.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/terminalTrainer/models"
	terminalController "soli/formations/src/terminalTrainer/routes"
)

func TestGetOrgDiskQuota_AnswersTheQuotaAndWhatLiveRunsHold(t *testing.T) {
	t.Setenv("OCF_DEFAULT_EXTRA_DISK_QUOTA_GB", "")
	db := setupTestDBWithOrgs(t)
	org := createTestOrgForHistory(t, db, "owner1")
	for _, run := range []struct {
		diskGB int
		state  models.TerminalState
	}{{8, models.StateRunning}, {4, models.StateStopped}, {16, models.StateDeleted}} {
		require.NoError(t, db.Create(&models.Terminal{SessionID: "disk-" + uuid.NewString(), UserID: "learner",
			OrganizationID: &org.ID, State: run.state, ExpiresAt: time.Now().Add(time.Hour), ExtraDiskGB: run.diskGB,
			UserTerminalKeyID: uuid.New()}).Error)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", "teacher"); c.Set("userRoles", []string{"member"}); c.Next() })
	router.GET("/organizations/:id/disk-quota", terminalController.NewTerminalController(db).GetOrgDiskQuota)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/organizations/"+org.ID.String()+"/disk-quota", nil))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.EqualValues(t, 64, body["disk_quota_gb"], "the platform default")
	assert.EqualValues(t, 12, body["disk_used_gb"], "a paused run keeps its disks; an ended one holds none")

	require.NoError(t, db.Model(&orgModels.Organization{}).Where("id = ?", org.ID).Update("extra_disk_quota_gb", 0).Error)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/organizations/"+org.ID.String()+"/disk-quota", nil))
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.EqualValues(t, 0, body["disk_quota_gb"], "0 is no extra disk, not unlimited")
}
