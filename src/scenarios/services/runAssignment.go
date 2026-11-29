package services

import (
	"time"

	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
)

// RunAssignment is what the learner's page says about the assignment a run
// goes through: the class, the class it is part of, the organization, and the
// deadline. Any may be empty: an organization-wide assignment names no class,
// a class need not have a parent or an organization, and not every
// assignment has a deadline.
type RunAssignment struct {
	GroupName        string
	ParentGroupName  string
	OrganizationName string
	DueAt            *time.Time
}

// RunAssignmentOf finds the assignment a learner's run of a scenario goes
// through, among the active ones reaching them (AssignmentsReachingUser). A
// session stores no assignment, so this is derived. A class assignment is
// preferred to an organization-wide one, being the closer of the two, then
// the most recent. The deadline is read whether or not it has passed.
//
// A preview, a guest's run or a personal launch has none, and returns nil.
func RunAssignmentOf(db *gorm.DB, session *models.ScenarioSession) (*RunAssignment, error) {
	if session.IsPreview {
		return nil, nil
	}
	reaching, err := AssignmentsReachingUser(db, session.UserID)
	if err != nil || reaching == nil {
		return nil, err
	}
	var rows []struct {
		GroupName        *string
		ParentGroupName  *string
		OrganizationName *string
		Deadline         *time.Time
	}
	// The organization is the class's for a class assignment, the
	// assignment's own for an organization-wide one.
	if err := db.Model(&models.ScenarioAssignment{}).
		Select("class_groups.display_name AS group_name, parent_groups.display_name AS parent_group_name, " +
			"organizations.display_name AS organization_name, scenario_assignments.deadline AS deadline").
		Joins("LEFT JOIN class_groups ON class_groups.id = scenario_assignments.group_id AND class_groups.deleted_at IS NULL").
		Joins("LEFT JOIN class_groups parent_groups ON parent_groups.id = class_groups.parent_group_id AND parent_groups.deleted_at IS NULL").
		Joins("LEFT JOIN organizations ON organizations.id = COALESCE(class_groups.organization_id, scenario_assignments.organization_id) AND organizations.deleted_at IS NULL").
		Where("scenario_assignments.scenario_id = ? AND scenario_assignments.is_active = ?", session.ScenarioID, true).
		Scopes(reaching).
		Order("CASE WHEN scenario_assignments.scope = 'group' THEN 0 ELSE 1 END, scenario_assignments.created_at DESC").
		Limit(1).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[0]
	return &RunAssignment{
		GroupName:        orDefault(row.GroupName, ""),
		ParentGroupName:  orDefault(row.ParentGroupName, ""),
		OrganizationName: orDefault(row.OrganizationName, ""),
		DueAt:            row.Deadline,
	}, nil
}
