package scenarioHooks

import (
	"slices"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	sqldb "soli/formations/src/db"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// LearningPathReaders read a public path when their plan follows paths; an
// organization's shared path when they teach there (CanTeachInOrg), and any of
// its paths when they manage it; and their own while they teach there. A
// learner of the organization reads none of its paths: a class's paths reach
// its learners through the class's assignments. An author who left or was
// demoted loses their paths to the organization's managers; a platform path,
// of no organization, is its administrators' alone.
var LearningPathReaders = rules.AllOf(rules.AnyMember(), rules.AnyOf(
	rules.AllOf(rules.Flag("IsPublic"), pathFollowerPlan{}),
	rules.AllOf(rules.Flag("SharedInOrg"), teachesInPathOrganization{}),
	rules.OrgRoleAtLeast("OrganizationID", access.RoleManager),
	authorTeachingInPathOrganization,
))

// LearningPathAuthors create a path of an organization where they teach
// (CanTeachInOrg) and whose plan runs classrooms (CanRunClassrooms). A public
// path, or one of no organization, is the platform's: administrators only.
var LearningPathAuthors = rules.AllOf(rules.Not(rules.Flag("IsPublic")), authorsInPathOrganization{})

// LearningPathManagers edit and delete a path: its author while they may
// write the organization's paths (CanWriteLearningPathsIn: an edit reaches its
// classes), or a manager of it.
var LearningPathManagers = rules.AnyOf(
	rules.AllOf(rules.Owner("CreatedByID"), authorsInPathOrganization{}),
	rules.OrgRoleAtLeast("OrganizationID", access.RoleManager),
)

var authorTeachingInPathOrganization = rules.AllOf(rules.Owner("CreatedByID"), teachesInPathOrganization{})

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

// teachesInPathOrganization admits the rows of the organizations where the
// caller teaches (CanTeachInOrg): its scope reads them as subqueries, a page
// at once through TeachingOrganizations.
type teachesInPathOrganization struct{}

func (teachesInPathOrganization) AdmitsMembers() bool { return true }

func (teachesInPathOrganization) AdmitsAnonymous() bool { return false }

func (teachesInPathOrganization) Describe() access.AccessRule {
	return access.AccessRule{Type: access.OrgRole, Field: "OrganizationID", MinRole: access.RoleMinimumForClassrooms,
		Description: "who teaches in the row's organization"}
}

func (teachesInPathOrganization) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	ranked, managed := teachingOrganizationQueries(q.Session(&gorm.Session{NewDB: true}), caller.UserID)
	column := clause.Column{Table: clause.CurrentTable, Name: "organization_id"}
	return q.Where(clause.Expr{SQL: "(? IN (?) OR ? IN (?))", Vars: []any{column, ranked, column, managed}})
}

func (r teachesInPathOrganization) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return r.AllowsIn(sqldb.DB, caller, rows)
}

func (teachesInPathOrganization) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	teaching, err := TeachingOrganizations(db, caller.UserID)
	if err != nil {
		return nil, err
	}
	for i, row := range rows {
		path, ok := row.(*models.LearningPath)
		allowed[i] = ok && path.OrganizationID != nil && slices.Contains(teaching, *path.OrganizationID)
	}
	return allowed, nil
}

// authorsInPathOrganization admits, on a path of an organization, a caller
// who may write its paths (CanWriteLearningPathsIn). It only guards writes,
// so it scopes no list.
type authorsInPathOrganization struct{}

func (authorsInPathOrganization) AdmitsMembers() bool { return true }

func (authorsInPathOrganization) AdmitsAnonymous() bool { return false }

func (authorsInPathOrganization) Describe() access.AccessRule {
	return access.AccessRule{Type: access.OrgRole, Field: "OrganizationID", MinRole: access.RoleMinimumForClassrooms,
		Description: "who teaches in the row's organization, with a plan that runs classrooms"}
}

func (authorsInPathOrganization) Scope(q *gorm.DB, _ access.Caller) *gorm.DB { return q.Where("1 = 0") }

func (r authorsInPathOrganization) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return r.AllowsIn(sqldb.DB, caller, rows)
}

// AllowsIn asks CanWriteLearningPathsIn once per organization of the page, as
// templatePlan does: a page's rights cost as many queries whatever its size.
func (authorsInPathOrganization) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	writesIn := map[uuid.UUID]bool{}
	for i, row := range rows {
		path, ok := row.(*models.LearningPath)
		if !ok || path.OrganizationID == nil {
			continue
		}
		orgID := *path.OrganizationID
		if _, asked := writesIn[orgID]; !asked {
			writes, err := CanWriteLearningPathsIn(db, caller.UserID, orgID)
			if err != nil {
				return nil, err
			}
			writesIn[orgID] = writes
		}
		allowed[i] = writesIn[orgID]
	}
	return allowed, nil
}

// CanWriteLearningPathsIn is the one answer to "may this user write the
// organization's paths": they teach there (CanTeachInOrg) and their plan runs
// classrooms there (CanRunClassrooms, which takes the classroom rank). Creating
// a path and the trainer's lab picker both ask it.
func CanWriteLearningPathsIn(db *gorm.DB, userID string, orgID uuid.UUID) (bool, error) {
	teaches, err := CanTeachInOrg(db, orgID, userID)
	if err != nil || !teaches {
		return false, err
	}
	return paymentServices.NewEffectivePlanService(db).CanRunClassrooms(userID, &orgID).Allowed, nil
}
