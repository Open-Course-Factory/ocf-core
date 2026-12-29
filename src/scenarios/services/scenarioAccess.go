package services

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	entityManagementModels "soli/formations/src/entityManagement/models"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// OpenClassMembershipIDs lists the classes userID is an active member of,
// skipping archived ones and those the user is blocked in, in the class or in
// its organization: an assignment on any of them authorises nothing, which is
// why every access decision below reads its groups here.
func OpenClassMembershipIDs(db *gorm.DB, userID string) ([]uuid.UUID, error) {
	var groupIDs []uuid.UUID
	err := db.Model(&groupModels.GroupMember{}).
		Joins("JOIN class_groups ON class_groups.id = group_members.group_id AND class_groups.deleted_at IS NULL").
		Where("group_members.user_id = ? AND group_members.is_active = true", userID).
		Scopes(entityManagementModels.NotArchived("class_groups"), terminalModels.ExcludeClassBlocked,
			terminalModels.ExcludeOrgBlocked("group_members.user_id", "class_groups.organization_id")).
		Pluck("group_members.group_id", &groupIDs).Error
	return groupIDs, err
}

// CheckScenarioAccess checks if a user has access to a scenario via group or org assignments
func CheckScenarioAccess(db *gorm.DB, userID string, scenarioID uuid.UUID) (bool, error) {
	// Public scenarios are accessible to everyone
	var scenario models.Scenario
	if err := db.First(&scenario, "id = ?", scenarioID).Error; err == nil && scenario.InPublicCatalogue() {
		return true, nil
	}

	return OpenAssignmentReachesUser(db, userID, scenarioID)
}

// OpenAssignmentReachesUser says whether an assignment of the scenario open
// right now reaches the user.
func OpenAssignmentReachesUser(db *gorm.DB, userID string, scenarioID uuid.UUID) (bool, error) {
	assignments, err := OpenAssignmentsReachingUser(db, userID, []uuid.UUID{scenarioID})
	return len(assignments) > 0, err
}

// OpenAssignmentsReachingUser are the assignments of the scenarios open right
// now that reach the user (AssignmentsReachingUser, models.OpenAssignments),
// with their scenario, class and learning path.
func OpenAssignmentsReachingUser(db *gorm.DB, userID string, scenarioIDs []uuid.UUID) ([]models.ScenarioAssignment, error) {
	reaching, err := AssignmentsReachingUser(db, userID)
	if err != nil || reaching == nil || len(scenarioIDs) == 0 {
		return nil, err
	}
	var assignments []models.ScenarioAssignment
	err = db.Model(&models.ScenarioAssignment{}).
		Select("scenario_assignments.id", "scenario_assignments.scenario_id", "scenario_assignments.group_id", "scenario_assignments.learning_path_id").
		Where("scenario_assignments.scenario_id IN ?", scenarioIDs).
		Scopes(models.OpenAssignments(time.Now()), reaching).
		Find(&assignments).Error
	return assignments, err
}

// AssignmentsReachingUser is the one definition of the assignments that reach
// a user: a class assignment on a class they are an open member of, or an
// organization assignment on an organization they actively belong to and are
// not blocked in. It returns a scope over scenario_assignments, or nil when
// the user has neither, so no assignment can reach them. Whether an
// assignment is active, or open today, is the caller's.
func AssignmentsReachingUser(db *gorm.DB, userID string) (func(*gorm.DB) *gorm.DB, error) {
	groupIDs, err := OpenClassMembershipIDs(db, userID)
	if err != nil {
		return nil, err
	}
	var orgIDs []uuid.UUID
	if err := db.Model(&orgModels.OrganizationMember{}).
		Where("organization_members.user_id = ? AND organization_members.is_active = true", userID).
		Scopes(terminalModels.ExcludeOrgBlocked("organization_members.user_id", "organization_members.organization_id")).
		Pluck("organization_members.organization_id", &orgIDs).Error; err != nil {
		return nil, err
	}

	// Qualified: a caller may join a table with columns of the same names.
	var conditions []string
	var args []any
	if len(groupIDs) > 0 {
		conditions = append(conditions, "(scenario_assignments.scope = 'group' AND scenario_assignments.group_id IN ?)")
		args = append(args, groupIDs)
	}
	if len(orgIDs) > 0 {
		conditions = append(conditions, "(scenario_assignments.scope = 'org' AND scenario_assignments.organization_id IN ?)")
		args = append(args, orgIDs)
	}
	if len(conditions) == 0 {
		return nil, nil
	}
	combined := strings.Join(conditions, " OR ")
	return func(q *gorm.DB) *gorm.DB { return q.Where(combined, args...) }, nil
}
