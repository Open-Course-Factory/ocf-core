package scenarioHooks

import (
	"fmt"

	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

// NewLearningPathHooks guard writes to the learning paths. Who writes them is
// the registration's access.
func NewLearningPathHooks(db *gorm.DB) []hooks.Hook {
	return []hooks.Hook{
		&learningPathSaveHook{db: db, BaseHook: hooks.BaseHook{
			Name: "learning_path_save", EntityName: "LearningPath", Enabled: true, Priority: 20,
			HookTypes: []hooks.HookType{hooks.BeforeCreate},
		}},
	}
}

type learningPathSaveHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *learningPathSaveHook) Execute(ctx *hooks.HookContext) error {
	path, ok := ctx.NewEntity.(*models.LearningPath)
	if !ok {
		return fmt.Errorf("learning path: unexpected %T", ctx.NewEntity)
	}
	path.CreatedByID = ctx.UserID
	return nil
}
