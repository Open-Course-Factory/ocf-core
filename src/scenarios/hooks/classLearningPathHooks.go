package scenarioHooks

import (
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"
)

// NewPathAssignmentDatesHook refuses a date edit on one lab of a class's path
// (decision 7): the path's dates are set once, for all its labs, by
// PATCH /teacher/groups/:groupId/learning-paths/:pathId.
func NewPathAssignmentDatesHook() hooks.Hook {
	return &pathAssignmentDatesHook{BaseHook: hooks.BaseHook{
		Name: "path_assignment_dates", EntityName: "ScenarioAssignment", Enabled: true, Priority: 20,
		HookTypes: []hooks.HookType{hooks.BeforeUpdate},
	}}
}

type pathAssignmentDatesHook struct {
	hooks.BaseHook
}

func (h *pathAssignmentDatesHook) Execute(ctx *hooks.HookContext) error {
	assignment, ok := ctx.OldEntity.(*models.ScenarioAssignment)
	updates, isEdit := ctx.NewEntity.(map[string]any)
	if !ok || !isEdit || assignment.LearningPathID == nil || assignment.RemovedFromPath {
		return nil
	}
	_, start := updates["start_date"]
	_, deadline := updates["deadline"]
	if start || deadline {
		return entityErrors.NewConflictError("this lab takes the dates of its learning path: set them for the whole path "+
			"(PATCH /teacher/groups/{groupId}/learning-paths/{pathId})").WithDetails("reason", "date_set_by_path")
	}
	return nil
}
