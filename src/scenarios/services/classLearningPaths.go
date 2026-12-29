package services

import (
	"errors"
	"fmt"
	"slices"
	"time"

	entityErrors "soli/formations/src/entityManagement/errors"
	groupModels "soli/formations/src/groups/models"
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

// ClassLabsPlan is what joining a path does to each of its labs in a class
// (PlanClassLabs).
type ClassLabsPlan struct {
	// OnTheirOwn are assigned to the class outside any path: they join it.
	OnTheirOwn []uuid.UUID
	// Freed were taken off a path, this one or another: they join it, back on.
	Freed []uuid.UUID
	// Missing have no assignment to join: they are created.
	Missing []uuid.UUID
	// Taken is a live assignment another path of the class still holds.
	Taken *models.ScenarioAssignment
}

// PlanClassLabs is the one rule for "this lab's assignment is taken", which
// assigning a path to a class and a path's edit both follow, over the class's
// assignments of the labs it is given (ClassAssignmentsOfLabs). Which rows it
// is given is the caller's say: assigning the path, the trainer's explicit
// act, gives the live rows only, so every lab of the path is assigned; the
// sync gives the deleted rows too (Unscoped), so a lab the trainer took off
// this path stays off. Only a deleted assignment of this path keeps a lab
// out: an old deleted one outside the path does not, and one another path
// removed is free. A lab sits in one path of a class, so one another path
// still holds, switched off or not, is Taken.
func PlanClassLabs(rows []models.ScenarioAssignment, pathID uuid.UUID, labs []uuid.UUID) ClassLabsPlan {
	var plan ClassLabsPlan
	present := map[uuid.UUID]bool{}
	for i, row := range rows {
		onThisPath := row.LearningPathID != nil && *row.LearningPathID == pathID
		switch {
		case row.DeletedAt.Valid:
			present[row.ScenarioID] = present[row.ScenarioID] || onThisPath
		case row.LearningPathID == nil:
			present[row.ScenarioID] = true
			plan.OnTheirOwn = append(plan.OnTheirOwn, row.ScenarioID)
		case row.RemovedFromPath:
			present[row.ScenarioID] = true
			plan.Freed = append(plan.Freed, row.ScenarioID)
		case onThisPath:
			present[row.ScenarioID] = true
		default:
			present[row.ScenarioID] = true
			if plan.Taken == nil {
				plan.Taken = &rows[i]
			}
		}
	}
	for _, lab := range labs {
		if !present[lab] {
			plan.Missing = append(plan.Missing, lab)
		}
	}
	return plan
}

// ClassAssignmentsOfLabs are the class's assignments of the labs, as db
// scopes them: pass db.Unscoped() to read the deleted ones too.
func ClassAssignmentsOfLabs(db *gorm.DB, classID uuid.UUID, labs []uuid.UUID) ([]models.ScenarioAssignment, error) {
	var rows []models.ScenarioAssignment
	err := classAssignmentsOf(db, classID, labs).Order("created_at").Find(&rows).Error
	return rows, err
}

// TakenRefusal is the conflict assigning a path meets on a lab another path
// of the class holds, naming both.
func TakenRefusal(db *gorm.DB, taken *models.ScenarioAssignment) error {
	var found LabInAnotherPath
	if err := db.Table("scenarios").Select("scenarios.title AS lab_title, learning_paths.title AS path_title").
		Joins("JOIN learning_paths ON learning_paths.id = ?", *taken.LearningPathID).
		Where("scenarios.id = ?", taken.ScenarioID).Scan(&found).Error; err != nil {
		return err
	}
	return found.Refusal()
}

// ErrPathNotInClass: the class has no assignment of that path.
var ErrPathNotInClass = errors.New("the class has no such learning path")

// classPathAssignments is the query of the class's assignments of the path.
func classPathAssignments(db *gorm.DB, groupID, pathID uuid.UUID) *gorm.DB {
	return db.Model(&models.ScenarioAssignment{}).
		Where("scenario_assignments.group_id = ? AND scenario_assignments.learning_path_id = ?", groupID, pathID)
}

// SetPathDatesInClass writes the date columns given (start_date, deadline)
// on every assignment of the path in the class the path did not remove
// (decision 7: a path's dates are set once, for all its labs).
func SetPathDatesInClass(db *gorm.DB, groupID, pathID uuid.UUID, dates map[string]any) error {
	res := classPathAssignments(db, groupID, pathID).Where("removed_from_path = ?", false).Updates(dates)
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
	classes, err := openClassesWithPath(db, path.ID)
	if err != nil || len(classes) == 0 {
		return nil, err
	}
	classIDs := make([]uuid.UUID, len(classes))
	for i, class := range classes {
		classIDs[i] = class.ID
	}
	if err := switchOffLabsThatLeftThePath(db, path, classIDs); err != nil {
		return nil, err
	}
	labs, err := models.LabsOnPath(db, path)
	if err != nil {
		return nil, err
	}
	for _, class := range classes {
		if err := bringClassInLineWithPath(db, class, path.ID, labs, createdBy); err != nil {
			return nil, err
		}
	}
	return classIDs, nil
}

// openClassesWithPath are the open classes with any assignment of the path
// (models.PathAssignmentsInClasses, removed ones included): an archived
// class's assignments, results and grades are history, and an edit leaves
// them alone.
func openClassesWithPath(db *gorm.DB, pathID uuid.UUID) ([]groupModels.ClassGroup, error) {
	var classes []groupModels.ClassGroup
	err := models.PathAssignmentsInClasses(db, []uuid.UUID{pathID}).Scopes(models.OpenClasses).
		Distinct("class_groups.id").Scan(&classes).Error
	return classes, err
}

// switchOffLabsThatLeftThePath switches off the classes' assignments of labs
// the path no longer stores. It reads the stored list, not the labs that
// resolve: an archived lab is still the path's, and a path all of whose labs
// are archived does not cut its classes off.
func switchOffLabsThatLeftThePath(db *gorm.DB, path *models.LearningPath, classIDs []uuid.UUID) error {
	left := db.Model(&models.ScenarioAssignment{}).Where("learning_path_id = ? AND group_id IN ?", path.ID, classIDs)
	if len(path.ScenarioIDs) > 0 {
		left = left.Where("scenario_id NOT IN ?", path.ScenarioIDs)
	}
	return left.Updates(map[string]any{"is_active": false, "removed_from_path": true}).Error
}

// bringClassInLineWithPath gives the class the path's labs it lacks in the
// path, as SyncClassesWithPath says, by PlanClassLabs.
func bringClassInLineWithPath(db *gorm.DB, class groupModels.ClassGroup, pathID uuid.UUID, labs []uuid.UUID, createdBy string) error {
	rows, err := ClassAssignmentsOfLabs(db.Unscoped(), class.ID, labs)
	if err != nil {
		return err
	}
	plan := PlanClassLabs(rows, pathID, labs)
	if len(plan.OnTheirOwn)+len(plan.Freed)+len(plan.Missing) == 0 {
		return nil
	}
	dates, err := pathDatesInClass(db, class.ID, pathID)
	if err != nil {
		return err
	}
	if err := classAssignmentsOf(db, class.ID, plan.OnTheirOwn).Updates(map[string]any{
		"learning_path_id": pathID, "start_date": dates.StartDate, "deadline": dates.Deadline}).Error; err != nil {
		return err
	}
	if err := PutClassAssignmentsOnPath(db, class.ID, pathID, plan.Freed, dates); err != nil {
		return err
	}
	return createPathAssignments(db, class.ID, pathID, plan.Missing, dates, createdBy)
}

// createPathAssignments assigns the class the labs it has no assignment of,
// those that may go to the organization its paths belong to
// (ClassPathOrganization).
func createPathAssignments(db *gorm.DB, classID, pathID uuid.UUID, labIDs []uuid.UUID, dates PathDates, createdBy string) error {
	if len(labIDs) == 0 {
		return nil
	}
	orgID, err := ClassPathOrganization(db, classID)
	if err != nil {
		return err
	}
	var labs []models.Scenario
	if err := db.Select("id", "organization_id").Where("id IN ?", labIDs).Find(&labs).Error; err != nil {
		return err
	}
	for _, lab := range labs {
		if !models.LabMayGoToOrganization(&lab, orgID) {
			continue
		}
		row := models.ScenarioAssignment{ScenarioID: lab.ID, GroupID: &classID, Scope: "group", CreatedByID: createdBy,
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
