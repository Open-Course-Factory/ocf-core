package scenarioHooks

import (
	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	sqldb "soli/formations/src/db"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// LearningPathReaders read a public path when their plan follows paths, an
// organization's shared path when they belong to it, and their own.
var LearningPathReaders = rules.AllOf(rules.AnyMember(), rules.AnyOf(
	rules.AllOf(rules.Flag("IsPublic"), pathFollowerPlan{}),
	rules.AllOf(rules.Flag("SharedInOrg"), rules.OrgRoleAtLeast("OrganizationID", access.RoleMember)),
	// The author's own: today only administrators write paths, who pass
	// anyway; this is for the trainer-authored paths of slice 2.
	rules.Owner("CreatedByID"),
))

// ReadableLearningPaths are the paths userID may read, as the generic list
// scopes them.
func ReadableLearningPaths(db *gorm.DB, userID string, roles []string) *gorm.DB {
	return access.ScopeFor(LearningPathReaders, db.Model(&models.LearningPath{}), access.Caller{UserID: userID, Roles: roles})
}

// CanReadLearningPath says whether userID may read the path, as
// CanReadMachineTemplate does for templates.
func CanReadLearningPath(db *gorm.DB, userID string, roles []string, pathID uuid.UUID) (bool, error) {
	var count int64
	err := ReadableLearningPaths(db, userID, roles).Where("learning_paths.id = ?", pathID).Count(&count).Error
	return count > 0, err
}

// pathFollowerPlan admits every row to a caller whose plan follows paths
// (paymentServices.CanFollowLearningPaths), none to anyone else. It adds no
// condition when it admits, so it only ever sits under an AllOf: under AnyOf
// it would admit every row.
type pathFollowerPlan struct{}

func (pathFollowerPlan) AdmitsMembers() bool { return true }

func (pathFollowerPlan) AdmitsAnonymous() bool { return false }

func (pathFollowerPlan) Describe() access.AccessRule {
	return access.AccessRule{Type: access.Public, Description: "with a plan that follows learning paths"}
}

func (pathFollowerPlan) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	if !followsPaths(q.Session(&gorm.Session{NewDB: true}), caller) {
		return q.Where("1 = 0")
	}
	return q
}

func (p pathFollowerPlan) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return p.AllowsIn(sqldb.DB, caller, rows)
}

func (pathFollowerPlan) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	if followsPaths(db, caller) {
		for i := range allowed {
			allowed[i] = true
		}
	}
	return allowed, nil
}

// followsPaths asks with no organization: the public paths belong to none.
func followsPaths(db *gorm.DB, caller access.Caller) bool {
	return caller.UserID != "" && paymentServices.CanFollowLearningPaths(db, caller.UserID, caller.Roles, nil)
}
