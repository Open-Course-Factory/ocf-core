package scenarioHooks

import (
	"fmt"
	"slices"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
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
	if err := labTwiceOnPath(path); err != nil {
		return err
	}
	return h.labReadersWouldNotGet(path)
}

// labTwiceOnPath refuses a path that names a lab twice: its rank would not
// say where the learner stands.
func labTwiceOnPath(path *models.LearningPath) error {
	seen := map[uuid.UUID]bool{}
	for _, id := range path.ScenarioIDs {
		if seen[id] {
			return entityErrors.NewValidationError("scenario_ids", fmt.Sprintf("scenario_ids: the lab %s is there twice", id))
		}
		seen[id] = true
	}
	return nil
}

// labReadersWouldNotGet refuses a lab the path's readers would not get
// (models.LabsOnPath).
func (h *learningPathSaveHook) labReadersWouldNotGet(path *models.LearningPath) error {
	resolving, err := models.LabsOnPath(h.db, path)
	if err != nil {
		return err
	}
	for _, id := range path.ScenarioIDs {
		if !slices.Contains(resolving, id) {
			return entityErrors.NewValidationError("scenario_ids",
				fmt.Sprintf("scenario_ids: the lab %s does not exist, is archived, or is outside the public catalogue on a public path", id))
		}
	}
	return nil
}
