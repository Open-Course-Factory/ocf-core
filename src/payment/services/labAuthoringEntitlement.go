package services

import (
	"soli/formations/src/auth/access"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// LabAuthoringDeniedReason is the reason code of a lab write refused because
// the plan that applies does not include writing labs.
const LabAuthoringDeniedReason = "plan_lacks_lab_authoring"

// CanAuthorLabs is the one answer to "does the plan let this user write labs
// in this organization" (#710): administrators always, everyone else when the
// plan that applies to them there (GetUserEffectivePlan) has
// LabAuthoringEnabled. No plan resolved means no. It is the plan half only:
// who may edit which lab inside the organization stays with
// scenarios/hooks.CanManageScenario, which asks this.
//
// A nil organization asks the user's highest plan across all their
// organizations, the answer for a lab of the platform or a menu with no
// organization in hand.
func CanAuthorLabs(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID) bool {
	if access.IsAdmin(roles) {
		return true
	}
	if userID == "" {
		return false
	}
	result, err := NewEffectivePlanService(db).GetUserEffectivePlan(userID, orgID)
	return err == nil && result != nil && result.Plan != nil && result.Plan.LabAuthoringEnabled
}
