package services

import (
	"errors"
	"log"

	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// classCourse is a class and a course name its trainer filed labs under.
type classCourse struct {
	GroupID    uuid.UUID
	CourseName string
}

// MigrateCourseNamesToPaths turns each course a class's labs are filed under
// (scenario_assignments.course_name) into a private learning path, which the
// product owner reviews by hand (#713, decision 10). Idempotent: it reads the
// courses none of whose assignments has a path yet, so a second run makes
// nothing, and a course taken off its class by DetachPathFromClass, which
// blanks the name, never comes back. The course name stays until slice 4.
func MigrateCourseNamesToPaths(db *gorm.DB) error {
	courses, err := classCoursesWithoutPath(db)
	if err != nil {
		return err
	}
	migrated := 0
	for _, course := range courses {
		done, err := migrateClassCourse(db, course)
		if err != nil {
			log.Printf("[LEARNING-PATH-MIGRATION] class %s, course %q: %v", course.GroupID, course.CourseName, err)
		}
		if done {
			migrated++
		}
	}
	if migrated > 0 {
		log.Printf("[LEARNING-PATH-MIGRATION] turned %d class course(s) into private learning paths", migrated)
	}
	return nil
}

// classCoursesWithoutPath are the named courses of live classes none of whose
// assignments has a path yet.
func classCoursesWithoutPath(db *gorm.DB) ([]classCourse, error) {
	onAPath := db.Table("scenario_assignments p").Select("1").
		Where("p.deleted_at IS NULL AND p.group_id = scenario_assignments.group_id").
		Where("p.course_name = scenario_assignments.course_name AND p.learning_path_id IS NOT NULL")
	var courses []classCourse
	err := db.Model(&models.ScenarioAssignment{}).
		Select("DISTINCT scenario_assignments.group_id, scenario_assignments.course_name").
		Joins("JOIN class_groups ON class_groups.id = scenario_assignments.group_id AND class_groups.deleted_at IS NULL").
		Where("scenario_assignments.course_name <> ''").
		Where("NOT EXISTS (?)", onAPath).
		Scan(&courses).Error
	return courses, err
}

// errCourseMigratedElsewhere: another instance put the course's assignments on
// a path between the read and the write.
var errCourseMigratedElsewhere = errors.New("the course was migrated by another instance")

// migrateClassCourse makes the course's path and puts its assignments on it;
// false when the class's organization cannot be told.
func migrateClassCourse(db *gorm.DB, course classCourse) (bool, error) {
	orgID, err := ClassPathOrganization(db, course.GroupID)
	if err != nil {
		return false, err
	}
	if orgID == nil {
		log.Printf("[LEARNING-PATH-MIGRATION] class %s has no organization and its owner none of their own: course %q skipped", course.GroupID, course.CourseName)
		return false, nil
	}
	var assignments []models.ScenarioAssignment
	if err := db.Where("group_id = ? AND course_name = ?", course.GroupID, course.CourseName).
		Order("created_at, id").Find(&assignments).Error; err != nil || len(assignments) == 0 {
		return false, err // none: deleted since the courses were read
	}
	path := models.LearningPath{Title: course.CourseName, OrganizationID: orgID, CreatedByID: assignments[0].CreatedByID,
		ScenarioIDs: distinctLabs(assignments)}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&path).Error; err != nil {
			return err
		}
		res := tx.Model(&models.ScenarioAssignment{}).
			Where("group_id = ? AND course_name = ? AND learning_path_id IS NULL", course.GroupID, course.CourseName).
			Update("learning_path_id", path.ID)
		if res.Error == nil && res.RowsAffected == 0 {
			return errCourseMigratedElsewhere
		}
		return res.Error
	})
	if errors.Is(err, errCourseMigratedElsewhere) {
		return false, nil // another instance migrated it meanwhile: its path stands, ours is rolled back
	}
	return err == nil, err
}

// ClassPathOrganization is the one answer to "which organization do a class's
// learning paths belong to": the class's, or for a class of none, its owner's
// personal organization; nil when neither can be found. The migration files a
// class's course there, and the class path routes match paths against it.
func ClassPathOrganization(db *gorm.DB, groupID uuid.UUID) (*uuid.UUID, error) {
	var class groupModels.ClassGroup
	if err := db.Select("id", "organization_id", "owner_user_id").First(&class, "id = ?", groupID).Error; err != nil {
		return nil, err
	}
	if class.OrganizationID != nil {
		return class.OrganizationID, nil
	}
	var personal []orgModels.Organization
	if err := db.Select("id").Where("owner_user_id = ? AND organization_type = ?", class.OwnerUserID, orgModels.OrgTypePersonal).
		Limit(1).Find(&personal).Error; err != nil || len(personal) == 0 {
		return nil, err
	}
	return &personal[0].ID, nil
}

func distinctLabs(assignments []models.ScenarioAssignment) []uuid.UUID {
	labs := []uuid.UUID{}
	seen := map[uuid.UUID]bool{}
	for _, a := range assignments {
		if !seen[a.ScenarioID] {
			seen[a.ScenarioID] = true
			labs = append(labs, a.ScenarioID)
		}
	}
	return labs
}
