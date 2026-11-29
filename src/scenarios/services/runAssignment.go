package services

import (
	"time"

	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
)

// RunAssignment is what the learner's page says about the assignment a run
// goes through: the class's name, and the deadline. Either may be empty: an
// organization-wide assignment names no class, and not every one has a
// deadline.
type RunAssignment struct {
	GroupName string
	DueAt     *time.Time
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
		GroupName *string
		Deadline  *time.Time
	}
	if err := db.Model(&models.ScenarioAssignment{}).
		Select("class_groups.display_name AS group_name, scenario_assignments.deadline AS deadline").
		Joins("LEFT JOIN class_groups ON class_groups.id = scenario_assignments.group_id AND class_groups.deleted_at IS NULL").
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
	assignment := &RunAssignment{DueAt: rows[0].Deadline}
	if rows[0].GroupName != nil {
		assignment.GroupName = *rows[0].GroupName
	}
	return assignment, nil
}
