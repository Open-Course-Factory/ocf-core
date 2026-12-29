package services

import (
	"errors"
	"fmt"
	"slices"
	"time"

	groupModels "soli/formations/src/groups/models"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/scenarios/dto"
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
		"learning_path_id": pathID, "removed_from_path": false, "is_active": true, "start_date": dates.StartDate, "deadline": dates.Deadline,
	}).Error
}

// LabInAnotherPath names a lab that a class runs in another of its paths.
type LabInAnotherPath struct {
	LabTitle  string
	PathTitle string
}

// Refusal is the conflict a second path holding the lab meets: reason
// lab_in_other_path, the lab's and the other path's titles, for the front to
// word.
func (e *LabInAnotherPath) Refusal() error {
	return entityErrors.NewConflictError(fmt.Sprintf("the lab %q is already in the path %q of this class", e.LabTitle, e.PathTitle)).
		WithDetails("reason", "lab_in_other_path").WithDetails("scenario_title", e.LabTitle).WithDetails("learning_path_title", e.PathTitle)
}

// LabInAnotherPathOfClass finds one of labIDs that an assignment of the class
// holds in a path other than pathID, switched off by its trainer or not; nil
// when none does. A lab sits in one path of a class, so its rank there means
// one thing; one its path removed is free.
func LabInAnotherPathOfClass(db *gorm.DB, groupID, pathID uuid.UUID, labIDs []uuid.UUID) (*LabInAnotherPath, error) {
	var found []LabInAnotherPath
	err := classAssignmentsOf(db, groupID, labIDs).
		Select("scenarios.title AS lab_title, learning_paths.title AS path_title").
		Joins("JOIN scenarios ON scenarios.id = scenario_assignments.scenario_id").
		Joins("JOIN learning_paths ON learning_paths.id = scenario_assignments.learning_path_id AND learning_paths.deleted_at IS NULL").
		Where("scenario_assignments.removed_from_path = ? AND scenario_assignments.learning_path_id <> ?", false, pathID).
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
	res := classPathAssignments(db, groupID, pathID).Where("removed_from_path = ?", false).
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
		Updates(map[string]any{"learning_path_id": nil, "removed_from_path": false, "course_name": ""})
	if res.Error == nil && res.RowsAffected == 0 {
		return ErrPathNotInClass
	}
	return res.Error
}

// SyncClassesWithPath is the one place a path's edit reaches the open classes
// that run it (decision 6), from their next launch on. It brings each class
// back in line with the path's labs as readers get them (models.LabsOnPath),
// whatever the edit was:
//   - a class's assignment of a lab no longer on the path is switched off and
//     marked removed from it (RemovedFromPath), never deleted: the class's
//     results still show it under its former path;
//   - an assignment the path removed comes back when the lab does;
//   - a lab assigned to the class on its own joins the path as its trainer
//     left it, switched on or off;
//   - a lab the class has no assignment of is assigned there, with the path's
//     dates in that class (pathDatesInClass), when it may go to the class's
//     organization (models.LabMayGoToOrganization).
//
// The trainer's own choices stand: an assignment they deleted stays deleted,
// one another path holds stays that path's. Order and lock are read live from
// the path, so they need nothing here. createdBy names the new assignments'
// author. It answers the classes it reached.
func SyncClassesWithPath(db *gorm.DB, path *models.LearningPath, createdBy string) ([]uuid.UUID, error) {
	classes, err := openClassesRunningPath(db, path.ID)
	if err != nil || len(classes) == 0 {
		return nil, err
	}
	labs, err := models.LabsOnPath(db, path)
	if err != nil {
		return nil, err
	}
	classIDs := make([]uuid.UUID, len(classes))
	for i, class := range classes {
		classIDs[i] = class.ID
	}
	if err := switchOffLabsThatLeftThePath(db, path.ID, labs, classIDs); err != nil {
		return nil, err
	}
	for _, class := range classes {
		if err := bringClassInLineWithPath(db, class, path.ID, labs, createdBy); err != nil {
			return nil, err
		}
	}
	return classIDs, nil
}

// openClassesRunningPath are the open classes that run the path
// (models.OpenClassesRunningPaths): an archived class's assignments, results
// and grades are history, and an edit leaves them alone.
func openClassesRunningPath(db *gorm.DB, pathID uuid.UUID) ([]groupModels.ClassGroup, error) {
	var classes []groupModels.ClassGroup
	err := models.OpenClassesRunningPaths(db, []uuid.UUID{pathID}).
		Distinct("class_groups.id", "class_groups.organization_id").Scan(&classes).Error
	return classes, err
}

func switchOffLabsThatLeftThePath(db *gorm.DB, pathID uuid.UUID, labs, classIDs []uuid.UUID) error {
	left := db.Model(&models.ScenarioAssignment{}).Where("learning_path_id = ? AND group_id IN ?", pathID, classIDs)
	if len(labs) > 0 {
		left = left.Where("scenario_id NOT IN ?", labs)
	}
	return left.Updates(map[string]any{"is_active": false, "removed_from_path": true}).Error
}

// classLabsToSync sorts a class's assignments of the path's labs, deleted ones
// included, by what the sync does with them.
type classLabsToSync struct {
	joining   []uuid.UUID // on their own: join the path as they are
	returning []uuid.UUID // removed by the path: come back
	missing   []uuid.UUID // no assignment at all: created
}

func sortClassLabs(owned []models.ScenarioAssignment, pathID uuid.UUID, labs []uuid.UUID) classLabsToSync {
	var sorted classLabsToSync
	assigned := map[uuid.UUID]bool{}
	for _, a := range owned {
		assigned[a.ScenarioID] = true
		switch {
		case a.DeletedAt.Valid: // the trainer deleted it: their choice
		case a.LearningPathID == nil:
			sorted.joining = append(sorted.joining, a.ScenarioID)
		case *a.LearningPathID == pathID && a.RemovedFromPath:
			sorted.returning = append(sorted.returning, a.ScenarioID)
		}
	}
	for _, lab := range labs {
		if !assigned[lab] {
			sorted.missing = append(sorted.missing, lab)
		}
	}
	return sorted
}

// bringClassInLineWithPath gives the class the path's labs it lacks in the
// path, as SyncClassesWithPath says.
func bringClassInLineWithPath(db *gorm.DB, class groupModels.ClassGroup, pathID uuid.UUID, labs []uuid.UUID, createdBy string) error {
	var owned []models.ScenarioAssignment
	if err := classAssignmentsOf(db.Unscoped(), class.ID, labs).Find(&owned).Error; err != nil {
		return err
	}
	sorted := sortClassLabs(owned, pathID, labs)
	if len(sorted.joining)+len(sorted.returning)+len(sorted.missing) == 0 {
		return nil
	}
	dates, err := pathDatesInClass(db, class.ID, pathID)
	if err != nil {
		return err
	}
	if err := classAssignmentsOf(db, class.ID, sorted.joining).Updates(map[string]any{
		"learning_path_id": pathID, "start_date": dates.StartDate, "deadline": dates.Deadline}).Error; err != nil {
		return err
	}
	if err := PutClassAssignmentsOnPath(db, class.ID, pathID, sorted.returning, dates); err != nil {
		return err
	}
	return createPathAssignments(db, class, pathID, sorted.missing, dates, createdBy)
}

// createPathAssignments assigns the class the labs it has no assignment of,
// those that may go to its organization.
func createPathAssignments(db *gorm.DB, class groupModels.ClassGroup, pathID uuid.UUID, labIDs []uuid.UUID, dates PathDates, createdBy string) error {
	if len(labIDs) == 0 {
		return nil
	}
	var labs []models.Scenario
	if err := db.Select("id", "organization_id").Where("id IN ?", labIDs).Find(&labs).Error; err != nil {
		return err
	}
	for _, lab := range labs {
		if !models.LabMayGoToOrganization(&lab, class.OrganizationID) {
			continue
		}
		row := models.ScenarioAssignment{ScenarioID: lab.ID, GroupID: &class.ID, Scope: "group", CreatedByID: createdBy,
			IsActive: true, StartDate: dates.StartDate, Deadline: dates.Deadline, LearningPathID: &pathID}
		if err := db.Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// pathDatesInClass are the dates a lab added to the path takes in the class:
// the earliest start and the latest deadline among the path's assignments
// there, none when one of them has none. When the trainer set the path's
// dates, they are all equal anyway.
func pathDatesInClass(db *gorm.DB, classID, pathID uuid.UUID) (PathDates, error) {
	var assignments []models.ScenarioAssignment
	if err := classPathAssignments(db, classID, pathID).Where("removed_from_path = ?", false).
		Select("start_date", "deadline").Find(&assignments).Error; err != nil {
		return PathDates{}, err
	}
	return widestDates(assignments), nil
}

func widestDates(assignments []models.ScenarioAssignment) PathDates {
	if len(assignments) == 0 {
		return PathDates{}
	}
	dates := PathDates{StartDate: assignments[0].StartDate, Deadline: assignments[0].Deadline}
	for _, a := range assignments[1:] {
		if a.StartDate == nil || (dates.StartDate != nil && a.StartDate.Before(*dates.StartDate)) {
			dates.StartDate = a.StartDate
		}
		if a.Deadline == nil || (dates.Deadline != nil && a.Deadline.After(*dates.Deadline)) {
			dates.Deadline = a.Deadline
		}
	}
	return dates
}

// PathPlaces knows where the labs of some paths sit in them, for the pages
// that show a class's labs by path.
type PathPlaces map[uuid.UUID]pathOrder

type pathOrder struct {
	title string
	labs  []uuid.UUID
}

// LoadPathPlaces reads the paths of pathIDs and their labs in order, in one
// query set.
func LoadPathPlaces(db *gorm.DB, pathIDs []uuid.UUID) (PathPlaces, error) {
	places := PathPlaces{}
	if len(pathIDs) == 0 {
		return places, nil
	}
	var paths []models.LearningPath
	if err := db.Where("id IN ?", pathIDs).Find(&paths).Error; err != nil {
		return nil, err
	}
	labs, err := models.LabsOnPaths(db, paths)
	if err != nil {
		return nil, err
	}
	for i, path := range paths {
		places[path.ID] = pathOrder{title: path.Title, labs: labs[i]}
	}
	return places, nil
}

// Of is the place of the lab in the path, nil for no path or a path gone.
func (p PathPlaces) Of(pathID *uuid.UUID, labID uuid.UUID) *dto.PathPlace {
	if pathID == nil {
		return nil
	}
	order, found := p[*pathID]
	if !found {
		return nil
	}
	return &dto.PathPlace{LearningPathID: *pathID, LearningPathTitle: order.title,
		Position: slices.Index(order.labs, labID) + 1, LabCount: len(order.labs)}
}
