package services

import (
	"errors"
	"time"

	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// PathDates are the dates a class gives every lab of one of its paths.
type PathDates struct {
	StartDate *time.Time
	Deadline  *time.Time
}

// classAssignmentsOf is the query of the class's assignments of the labs.
func classAssignmentsOf(db *gorm.DB, groupID uuid.UUID, labIDs []uuid.UUID) *gorm.DB {
	return db.Model(&models.ScenarioAssignment{}).
		Where("scenario_assignments.group_id = ? AND scenario_assignments.scenario_id IN ?", groupID, labIDs)
}

// LabsAlreadyAssignedToClass are those of labIDs the class has an assignment
// of, live or switched off.
func LabsAlreadyAssignedToClass(db *gorm.DB, groupID uuid.UUID, labIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	var assigned []uuid.UUID
	if err := classAssignmentsOf(db, groupID, labIDs).Pluck("scenario_assignments.scenario_id", &assigned).Error; err != nil {
		return nil, err
	}
	found := map[uuid.UUID]bool{}
	for _, id := range assigned {
		found[id] = true
	}
	return found, nil
}

// PutClassAssignmentsOnPath gives the class's assignments of labIDs to the
// path, live, with its dates.
func PutClassAssignmentsOnPath(db *gorm.DB, groupID, pathID uuid.UUID, labIDs []uuid.UUID, dates PathDates) error {
	if len(labIDs) == 0 {
		return nil
	}
	return classAssignmentsOf(db, groupID, labIDs).Updates(map[string]any{
		"learning_path_id": pathID, "is_active": true, "start_date": dates.StartDate, "deadline": dates.Deadline,
	}).Error
}

// LabInAnotherPath names a lab that a class runs in another of its paths.
type LabInAnotherPath struct {
	LabTitle  string
	PathTitle string
}

// LabInAnotherPathOfClass finds one of labIDs that a live assignment of the
// class holds in a path other than pathID; nil when none does. A lab sits in
// one path of a class, so its rank there means one thing.
func LabInAnotherPathOfClass(db *gorm.DB, groupID, pathID uuid.UUID, labIDs []uuid.UUID) (*LabInAnotherPath, error) {
	var found []LabInAnotherPath
	err := classAssignmentsOf(db, groupID, labIDs).
		Select("scenarios.title AS lab_title, learning_paths.title AS path_title").
		Joins("JOIN scenarios ON scenarios.id = scenario_assignments.scenario_id").
		Joins("JOIN learning_paths ON learning_paths.id = scenario_assignments.learning_path_id AND learning_paths.deleted_at IS NULL").
		Where("scenario_assignments.is_active = ? AND scenario_assignments.learning_path_id <> ?", true, pathID).
		Limit(1).Scan(&found).Error
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

// ErrPathNotInClass: the class has no assignment of that path.
var ErrPathNotInClass = errors.New("the class has no such learning path")

// classPathAssignments is the query of the class's assignments of the path.
func classPathAssignments(db *gorm.DB, groupID, pathID uuid.UUID) *gorm.DB {
	return db.Model(&models.ScenarioAssignment{}).
		Where("scenario_assignments.group_id = ? AND scenario_assignments.learning_path_id = ?", groupID, pathID)
}

// SetPathDatesInClass writes the dates on every assignment of the path in the
// class (decision 7: a path's dates are set once, for all its labs).
func SetPathDatesInClass(db *gorm.DB, groupID, pathID uuid.UUID, dates PathDates) error {
	res := classPathAssignments(db, groupID, pathID).
		Updates(map[string]any{"start_date": dates.StartDate, "deadline": dates.Deadline})
	if res.Error == nil && res.RowsAffected == 0 {
		return ErrPathNotInClass
	}
	return res.Error
}

// DetachPathFromClass takes the path off the class: its labs stay assigned,
// each on its own. The course name goes too, so the startup migration of
// course names (MigrateCourseNamesToPaths) never brings the path back.
func DetachPathFromClass(db *gorm.DB, groupID, pathID uuid.UUID) error {
	res := classPathAssignments(db, groupID, pathID).
		Updates(map[string]any{"learning_path_id": nil, "course_name": ""})
	if res.Error == nil && res.RowsAffected == 0 {
		return ErrPathNotInClass
	}
	return res.Error
}
