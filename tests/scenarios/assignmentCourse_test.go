package scenarios_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/entityManagement/hooks"
	groupModels "soli/formations/src/groups/models"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// TestScenarioAssignmentCourse_NameIsTrimmedAndBounded: the course is a name
// the trainer types, and labs sharing it are shown together, so two spellings
// that differ only by spaces must be one course.
func TestScenarioAssignmentCourse_NameIsTrimmedAndBounded(t *testing.T) {
	hook := scenarioHooks.NewScenarioAssignmentCourseHook()
	tooLong := strings.Repeat("é", scenarioHooks.CourseNameMaxLength+1)

	created := &models.ScenarioAssignment{CourseName: "  Réseaux "}
	require.NoError(t, hook.Execute(&hooks.HookContext{HookType: hooks.BeforeCreate, NewEntity: created}))
	assert.Equal(t, "Réseaux", created.CourseName)
	assert.Error(t, hook.Execute(&hooks.HookContext{HookType: hooks.BeforeCreate, NewEntity: &models.ScenarioAssignment{CourseName: tooLong}}))

	patch := map[string]any{"course_name": " Linux "}
	require.NoError(t, hook.Execute(&hooks.HookContext{HookType: hooks.BeforeUpdate, NewEntity: patch}))
	assert.Equal(t, "Linux", patch["course_name"])
	assert.Error(t, hook.Execute(&hooks.HookContext{HookType: hooks.BeforeUpdate, NewEntity: map[string]any{"course_name": tooLong}}))
	assert.NoError(t, hook.Execute(&hooks.HookContext{HookType: hooks.BeforeUpdate, NewEntity: map[string]any{"course_name": tooLong[:2*scenarioHooks.CourseNameMaxLength]}}),
		"the limit counts characters, not bytes")

	other := map[string]any{"is_active": false}
	require.NoError(t, hook.Execute(&hooks.HookContext{HookType: hooks.BeforeUpdate, NewEntity: other}))
	assert.NotContains(t, other, "course_name", "an edit of something else leaves the course alone")
}

func TestGetGroupLiveProgress_NamesTheCourseOfEachLab(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "course-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "student", groupModels.GroupMemberRoleMember)
	lab := seedScenarioWithSteps(t, db, "routing", "One")
	assignment := createScenarioAssignment(t, db, lab.ID, &group.ID, nil, "group")
	require.NoError(t, db.Model(assignment).Update("course_name", "Réseaux").Error)

	rows, err := services.NewTeacherDashboardService(db, nil, nil).GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Assignments, 1)
	assert.Equal(t, "Réseaux", rows[0].Assignments[0].CourseName)
}
