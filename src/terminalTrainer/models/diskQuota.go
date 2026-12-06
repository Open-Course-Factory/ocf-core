package models

import (
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"

	config "soli/formations/src/configuration"
	orgModels "soli/formations/src/organizations/models"
)

// DiskQuotaExceededReason is the refusal code of a run whose extra disks do
// not fit what its organization has left.
const DiskQuotaExceededReason = "disk_quota_exceeded"

// DiskQuotaExceededError refuses a run whose extra disks, added to the ones
// its organization's runs hold, exceed the organization's quota.
type DiskQuotaExceededError struct {
	QuotaGB     int
	UsedGB      int
	RequestedGB int
}

func (e *DiskQuotaExceededError) Error() string {
	return fmt.Sprintf("This lab needs %d GB of extra disks; the organization's runs already use %d GB of its %d GB.",
		e.RequestedGB, e.UsedGB, e.QuotaGB)
}

// ExtraDiskUsage is the extra-disk quota of the scope a run of userID in orgID
// counts against, and what its live sessions hold now. A run outside any
// organization counts against the user's own runs outside one, under the
// platform default.
//
// Stopped sessions count: a persistent session keeps its disks while paused.
func ExtraDiskUsage(db *gorm.DB, userID string, orgID *uuid.UUID) (quotaGB, usedGB int, err error) {
	quotaGB = config.DefaultExtraDiskQuotaGB()
	q := db.Model(&Terminal{}).Scopes(UsageListScope).
		Where("COALESCE(terminals.session_id, '') NOT LIKE ?", LocalSessionIDPrefix+"%")
	if orgID == nil {
		q = q.Where("terminals.organization_id IS NULL AND terminals.user_id = ?", userID)
	} else {
		var org orgModels.Organization
		if err := db.Select("id", "extra_disk_quota_gb").First(&org, "id = ?", *orgID).Error; err != nil {
			return 0, 0, fmt.Errorf("read the organization's disk quota: %w", err)
		}
		quotaGB = org.EffectiveExtraDiskQuotaGB()
		q = q.Where("terminals.organization_id = ?", *orgID)
	}
	var used int64
	if err := q.Select("COALESCE(SUM(terminals.extra_disk_gb), 0)").Scan(&used).Error; err != nil {
		return 0, 0, fmt.Errorf("sum the extra disks in use: %w", err)
	}
	return quotaGB, int(used), nil
}

// DiskQuotaVerdict is the rule itself: a run asking no extra disk always
// passes, whatever is in use; any other must fit what is left.
func DiskQuotaVerdict(quotaGB, usedGB, requestedGB int) error {
	if requestedGB <= 0 || usedGB+requestedGB <= quotaGB {
		return nil
	}
	return &DiskQuotaExceededError{QuotaGB: quotaGB, UsedGB: usedGB, RequestedGB: requestedGB}
}

// ExtraDiskQuotaRefusal refuses a run asking requestedGB of extra disks that
// its scope (ExtraDiskUsage) cannot hold now. Called inside the transaction
// that reserves the run's rows, it serializes the scope's starts on PostgreSQL
// so that a class launching at once cannot all pass on the same reading.
func ExtraDiskQuotaRefusal(db *gorm.DB, userID string, orgID *uuid.UUID, requestedGB int) error {
	if requestedGB <= 0 {
		return nil
	}
	if db.Name() == "postgres" {
		scope := "user:" + userID
		if orgID != nil {
			scope = orgID.String()
		}
		if err := db.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "extra_disks:"+scope).Error; err != nil {
			return fmt.Errorf("lock the disk quota: %w", err)
		}
	}
	quotaGB, usedGB, err := ExtraDiskUsage(db, userID, orgID)
	if err != nil {
		return err
	}
	return DiskQuotaVerdict(quotaGB, usedGB, requestedGB)
}
