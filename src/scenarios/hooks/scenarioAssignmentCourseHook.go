package scenarioHooks

import (
	"fmt"
	"strings"
	"unicode/utf8"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"
)

// CourseNameMaxLength is the most characters a course name may have
// (models.ScenarioAssignment.CourseName is a column of that size).
const CourseNameMaxLength = 100

type scenarioAssignmentCourseHook struct {
	hooks.BaseHook
}

func NewScenarioAssignmentCourseHook() hooks.Hook {
	return &scenarioAssignmentCourseHook{BaseHook: hooks.BaseHook{
		Name:       "scenario_assignment_course",
		EntityName: "ScenarioAssignment",
		HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
		Enabled:    true,
		Priority:   20,
	}}
}

// Execute trims the course name being saved and refuses one too long: labs
// sharing a name make one course, so a stray space would split it.
func (h *scenarioAssignmentCourseHook) Execute(ctx *hooks.HookContext) error {
	switch entity := ctx.NewEntity.(type) {
	case *models.ScenarioAssignment:
		entity.CourseName = strings.TrimSpace(entity.CourseName)
		return checkCourseName(entity.CourseName)
	case map[string]any:
		raw, named := entity["course_name"].(string)
		if !named {
			return nil
		}
		name := strings.TrimSpace(raw)
		entity["course_name"] = name
		return checkCourseName(name)
	}
	return fmt.Errorf("scenario assignment course: unexpected %T", ctx.NewEntity)
}

func checkCourseName(name string) error {
	if utf8.RuneCountInString(name) > CourseNameMaxLength {
		return entityErrors.NewValidationError("course_name", fmt.Sprintf("a course name has at most %d characters", CourseNameMaxLength))
	}
	return nil
}
