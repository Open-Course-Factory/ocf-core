package services

import (
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/payment/models"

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
