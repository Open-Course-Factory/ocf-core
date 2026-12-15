package terminalTrainer_tests

// ExtraDiskQuotaRefusal: a run's extra disks against the quota they count
// in, the organization's or, for a personal run, the platform default for
// the learner alone. The quota itself may be filled exactly.

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/terminalTrainer/models"
)

// holdExtraDisks stores a live run of userID, in orgID when not nil, that
// holds diskGB of extra disks.
func holdExtraDisks(t *testing.T, db *gorm.DB, userID string, orgID *uuid.UUID, diskGB int) {
	t.Helper()
	require.NoError(t, db.Create(&models.Terminal{SessionID: "disk-" + uuid.NewString(), UserID: userID, OrganizationID: orgID,
		State: models.StateRunning, ExpiresAt: time.Now().Add(time.Hour), ExtraDiskGB: diskGB, UserTerminalKeyID: uuid.New()}).Error)
}

func assertDiskQuotaExceeded(t *testing.T, err error, quotaGB, usedGB, requestedGB int) {
	t.Helper()
	var exceeded *models.DiskQuotaExceededError
	require.True(t, errors.As(err, &exceeded), "refused for the disk quota, got %v", err)
	assert.Equal(t, models.DiskQuotaExceededError{QuotaGB: quotaGB, UsedGB: usedGB, RequestedGB: requestedGB}, *exceeded)
}

func TestExtraDiskQuotaRefusal_OrganizationsQuota_FilledExactlyThenRefused(t *testing.T) {
	t.Setenv("OCF_DEFAULT_EXTRA_DISK_QUOTA_GB", "")
	db := setupTestDBWithOrgs(t)
	org := createTestOrgForHistory(t, db, "owner1")
	quota := 20
	require.NoError(t, db.Model(&orgModels.Organization{}).Where("id = ?", org.ID).Update("extra_disk_quota_gb", quota).Error)
	holdExtraDisks(t, db, "learner-a", &org.ID, 12)
	holdExtraDisks(t, db, "learner-b", nil, 30) // a personal run counts in no organization's quota

	assert.NoError(t, models.ExtraDiskQuotaRefusal(db, "learner-c", &org.ID, 8), "12 + 8 fills the 20 GB exactly")
	assertDiskQuotaExceeded(t, models.ExtraDiskQuotaRefusal(db, "learner-c", &org.ID, 9), quota, 12, 9)
}

func TestExtraDiskQuotaRefusal_PersonalRun_TheDefaultQuotaForTheLearnerAlone(t *testing.T) {
	t.Setenv("OCF_DEFAULT_EXTRA_DISK_QUOTA_GB", "16")
	db := setupTestDBWithOrgs(t)
	org := createTestOrgForHistory(t, db, "owner1")
	holdExtraDisks(t, db, "learner-a", nil, 10)
	holdExtraDisks(t, db, "learner-b", nil, 10)     // another learner's personal run
	holdExtraDisks(t, db, "learner-a", &org.ID, 10) // the learner's run in an organization

	assert.NoError(t, models.ExtraDiskQuotaRefusal(db, "learner-a", nil, 6), "10 + 6 fills the 16 GB exactly")
	assertDiskQuotaExceeded(t, models.ExtraDiskQuotaRefusal(db, "learner-a", nil, 7), 16, 10, 7)
}
