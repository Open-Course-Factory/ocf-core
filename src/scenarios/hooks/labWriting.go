package scenarioHooks

import (
	"soli/formations/src/auth/access"
	groupModels "soli/formations/src/groups/models"
	paymentServices "soli/formations/src/payment/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// CanWriteLabsIn is the whole answer to "may this user write labs in this
// organization", as the routes that write a new lab decide it: administrators,
// or one who teaches there (CanTeachInOrg, the rank or a class) on a plan
// there that includes writing labs (CanAuthorLabs). The editor opens on it.
func CanWriteLabsIn(db *gorm.DB, userID string, roles []string, orgID uuid.UUID) bool {
	if access.IsAdmin(roles) {
		return true
	}
	teaches, err := groupModels.CanTeachInOrg(db, orgID, userID)
	return err == nil && teaches && paymentServices.CanAuthorLabs(db, userID, roles, &orgID)
}

// WritesLabsSomewhere is CanWriteLabsIn in at least one of the user's
// organizations: whether the lab editor is theirs at all. Only members are
// asked, since the plan of a team organization resolves for members only.
func WritesLabsSomewhere(db *gorm.DB, userID string, roles []string) bool {
	if access.IsAdmin(roles) {
		return true
	}
	var orgIDs []uuid.UUID
	if err := access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleMember).Pluck("om.organization_id", &orgIDs).Error; err != nil {
		return false
	}
	for _, orgID := range orgIDs {
		if CanWriteLabsIn(db, userID, roles, orgID) {
			return true
		}
	}
	return false
}
