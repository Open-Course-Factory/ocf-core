package scenarios_test

// The free-text course a trainer filed a class's labs under becomes a private
// learning path (#713): one per class and course, its labs in the order they
// were assigned, unlocked. The product owner reviews each by hand.

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// fileUnderCourse assigns the lab to the class under the course, at.
func fileUnderCourse(t *testing.T, db *gorm.DB, class uuid.UUID, lab models.Scenario, course, author string, at time.Time) models.ScenarioAssignment {
	t.Helper()
	a := models.ScenarioAssignment{ScenarioID: lab.ID, GroupID: &class, Scope: "group", CreatedByID: author, IsActive: true, CourseName: course}
	a.CreatedAt = at
	require.NoError(t, db.Create(&a).Error)
	return a
}

func pathsOf(t *testing.T, db *gorm.DB) []models.LearningPath {
	t.Helper()
	var paths []models.LearningPath
	require.NoError(t, db.Order("created_at").Find(&paths).Error)
	return paths
}

func TestMigrateCourseNamesToPaths_OnePrivatePathPerClassAndCourse(t *testing.T) {
	db := freshTestDB(t)
	school := createTestOrg(t, db, "school-owner")
	class := createTestGroupInOrg(t, db, school, "school-teacher")
	first, second, other := *createTestScenarioForOrg(t, db, school, "first"), *createTestScenarioForOrg(t, db, school, "second"), *createTestScenarioForOrg(t, db, school, "other")
	now := time.Now()
	b := fileUnderCourse(t, db, class, second, "Réseaux", "teacher-b", now)
	a := fileUnderCourse(t, db, class, first, "Réseaux", "teacher-a", now.Add(-time.Hour))
	alone := fileUnderCourse(t, db, class, other, "", "teacher-a", now)

	require.NoError(t, services.MigrateCourseNamesToPaths(db))

	paths := pathsOf(t, db)
	require.Len(t, paths, 1)
	path := paths[0]
	assert.Equal(t, "Réseaux", path.Title)
	require.NotNil(t, path.OrganizationID)
	assert.Equal(t, school, *path.OrganizationID)
	assert.Equal(t, "teacher-a", path.CreatedByID, "the first assignment's author")
	assert.Equal(t, []uuid.UUID{first.ID, second.ID}, path.ScenarioIDs, "in the order they were assigned")
	assert.False(t, path.LockedOrder)
	assert.False(t, path.SharedInOrg)
	assert.False(t, path.IsPublic)
	for _, id := range []uuid.UUID{a.ID, b.ID} {
		var reloaded models.ScenarioAssignment
		require.NoError(t, db.First(&reloaded, "id = ?", id).Error)
		require.NotNil(t, reloaded.LearningPathID)
		assert.Equal(t, path.ID, *reloaded.LearningPathID)
		assert.Equal(t, "Réseaux", reloaded.CourseName, "the course name stays until slice 4")
	}
	var untouched models.ScenarioAssignment
	require.NoError(t, db.First(&untouched, "id = ?", alone.ID).Error)
	assert.Nil(t, untouched.LearningPathID)

	require.NoError(t, services.MigrateCourseNamesToPaths(db))
	assert.Len(t, pathsOf(t, db), 1, "a second run makes nothing new")
}

// A class of no organization files its path under its owner's personal
// organization; one whose owner has none is left, and logged.
func TestMigrateCourseNamesToPaths_AClassOfNoOrganizationUsesItsOwners(t *testing.T) {
	db := freshTestDB(t)
	personal := createPersonalOrgOf(t, db, "solo-trainer")
	owned := createClassGroup(t, db, "solo-class", "solo-trainer", nil)
	orphan := createClassGroup(t, db, "orphan-class", "gone-trainer", nil)
	lab := newLaunchableScenario(t, db, "course-lab")
	fileUnderCourse(t, db, owned.ID, lab, "Linux", "solo-trainer", time.Now())
	fileUnderCourse(t, db, orphan.ID, lab, "Linux", "gone-trainer", time.Now())

	require.NoError(t, services.MigrateCourseNamesToPaths(db))

	paths := pathsOf(t, db)
	require.Len(t, paths, 1)
	require.NotNil(t, paths[0].OrganizationID)
	assert.Equal(t, personal, *paths[0].OrganizationID)
}

// Taking a migrated path off its class survives a restart: the migration
// never makes it again.
func TestMigrateCourseNamesToPaths_ADetachSurvivesARestart(t *testing.T) {
	db := freshTestDB(t)
	school := createTestOrg(t, db, "school-owner")
	class := createTestGroupInOrg(t, db, school, "school-teacher")
	fileUnderCourse(t, db, class, *createTestScenarioForOrg(t, db, school, "lab"), "Réseaux", "teacher-a", time.Now())
	require.NoError(t, services.MigrateCourseNamesToPaths(db))
	paths := pathsOf(t, db)
	require.Len(t, paths, 1)

	require.NoError(t, services.DetachPathFromClass(db, class, paths[0].ID))
	require.NoError(t, services.MigrateCourseNamesToPaths(db))

	assert.Len(t, pathsOf(t, db), 1, "no new path")
	var pathless int64
	require.NoError(t, db.Model(&models.ScenarioAssignment{}).Where("group_id = ? AND learning_path_id IS NULL", class).Count(&pathless).Error)
	assert.EqualValues(t, 1, pathless, "the lab stays on its own")
}

// A course of a deleted class is left, and every other course still
// migrates: one bad course never stops the step.
func TestMigrateCourseNamesToPaths_ADeletedClassDoesNotStopTheRest(t *testing.T) {
	db := freshTestDB(t)
	school := createTestOrg(t, db, "school-owner")
	gone := createTestGroupInOrg(t, db, school, "school-teacher")
	kept := createTestGroupInOrg(t, db, school, "school-teacher")
	lab := *createTestScenarioForOrg(t, db, school, "lab")
	fileUnderCourse(t, db, gone, lab, "Réseaux", "teacher-a", time.Now())
	fileUnderCourse(t, db, kept, lab, "Linux", "teacher-a", time.Now())
	require.NoError(t, db.Delete(&groupModels.ClassGroup{}, "id = ?", gone).Error)

	require.NoError(t, services.MigrateCourseNamesToPaths(db))

	paths := pathsOf(t, db)
	require.Len(t, paths, 1)
	assert.Equal(t, "Linux", paths[0].Title)
}
