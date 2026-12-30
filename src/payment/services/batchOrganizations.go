package services

import (
	access "soli/formations/src/auth/access"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/payment/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// batchesOfOrganizations selects the ids of the seat batches that belong to
// the organizations orgIDs (a value or a subquery of organization ids).
//
// This is the one answer to "which organization does a batch belong to": the
// organization of the class it is linked to, otherwise every team organization
// whose owner (the active owner membership row) bought it. The seat rung of a
// team organization reads it: a seat applies where its batch belongs.
func batchesOfOrganizations(db *gorm.DB, orgIDs any) *gorm.DB {
	classes := db.Model(&groupModels.ClassGroup{}).Select("id").Where("organization_id IN (?)", orgIDs)
	owners := db.Model(&orgModels.OrganizationMember{}).Select("organization_members.user_id").
		Joins("JOIN organizations ON organizations.id = organization_members.organization_id AND organizations.organization_type = ?", orgModels.OrgTypeTeam).
		Where("organization_members.organization_id IN (?) AND organization_members.role = ? AND organization_members.is_active = ?",
			orgIDs, orgModels.OrgRoleOwner, true)
	return db.Model(&models.SubscriptionBatch{}).Select("id").
		Where("group_id IN (?) OR (group_id IS NULL AND purchaser_user_id IN (?))", classes, owners)
}

// CanManageBatchSeats is the one rule on who may see a batch's seats, hand
// them out and take them back: its purchaser, or a manager or owner of an
// organization the batch belongs to. A training organisation's manager thus
// runs the seats a teacher bought for one of its classes, and a purchaser who
// leaves does not orphan them. Layer 2 (BatchSeatManager) and the service
// both ask it.
//
// Changing the quantity and deleting the batch spend the purchaser's money and
// are his alone (IsBatchPurchaser).
func CanManageBatchSeats(db *gorm.DB, batch *models.SubscriptionBatch, userID string) (bool, error) {
	if IsBatchPurchaser(batch, userID) {
		return true, nil
	}
	managed := access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleManager)
	return batchBelongsToOneOf(db, batch.ID, managed)
}

// batchBelongsToOneOf reports whether the batch belongs to one of orgIDs (a
// value or a subquery of organization ids), by batchesOfOrganizations.
func batchBelongsToOneOf(db *gorm.DB, batchID uuid.UUID, orgIDs any) (bool, error) {
	var count int64
	err := db.Model(&models.SubscriptionBatch{}).
		Where("id = ? AND id IN (?)", batchID, batchesOfOrganizations(db, orgIDs)).
		Count(&count).Error
	return count > 0, err
}

// stopMachinesWhereTheSeatApplied stops userID's running machines in the
// organizations his seat from batchID applied in, the ones it belongs to: a
// seat applies nowhere else, so revoking it must not stop his personal space
// or his other organizations (#736).
func stopMachinesWhereTheSeatApplied(db *gorm.DB, batchID uuid.UUID, userID string) error {
	var memberships []orgModels.OrganizationMember
	if err := db.Where("user_id = ? AND is_active = ?", userID, true).Find(&memberships).Error; err != nil {
		return err
	}
	for _, membership := range memberships {
		applied, err := batchBelongsToOneOf(db, batchID, membership.OrganizationID)
		if err != nil {
			return err
		}
		if !applied {
			continue
		}
		if err := TerminateUserTerminals(db, userID, &membership.OrganizationID); err != nil {
			return err
		}
	}
	return nil
}

// IsBatchPurchaser reports whether userID bought the batch. An empty userID
// never matches, whatever the row holds.
func IsBatchPurchaser(batch *models.SubscriptionBatch, userID string) bool {
	return userID != "" && batch.PurchaserUserID == userID
}
