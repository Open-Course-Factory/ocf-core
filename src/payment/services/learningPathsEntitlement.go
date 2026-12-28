package services

import (
	"soli/formations/src/auth/access"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// CanFollowLearningPaths is the one answer to "does the plan let this user
// follow the public learning paths" (#713): administrators always, everyone
// else when the plan that applies to them (GetUserEffectivePlan) has
// LearningPathsEnabled. A nil organization asks the user's highest plan across
// all their organizations, the answer for the platform's public paths.
func CanFollowLearningPaths(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID) bool {
	if access.IsAdmin(roles) {
		return true
	}
	if userID == "" {
		return false
	}
	result, err := NewEffectivePlanService(db).GetUserEffectivePlan(userID, orgID)
	return err == nil && result != nil && result.Plan != nil && result.Plan.LearningPathsEnabled
}
