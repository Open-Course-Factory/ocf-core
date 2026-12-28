package services

import (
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
