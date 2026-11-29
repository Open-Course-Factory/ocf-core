package scenarioHooks

import (
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ChallengeScenarioHook refuses a challenge on a scenario no visitor may run
// (services.ChallengeScenarioProblem). The start route asks again, for a
// scenario edited after its challenge was saved.
type ChallengeScenarioHook struct {
	hooks.BaseHook
	db *gorm.DB
}

func NewChallengeScenarioHook(db *gorm.DB) hooks.Hook {
	return &ChallengeScenarioHook{
		BaseHook: hooks.BaseHook{
			Name:       "challenge_scenario",
			EntityName: "Challenge",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
			Enabled:    true,
			Priority:   10,
		},
		db: db,
	}
}

func (h *ChallengeScenarioHook) Execute(ctx *hooks.HookContext) error {
	var scenarioID uuid.UUID
	switch v := ctx.NewEntity.(type) {
	case *models.Challenge:
		scenarioID = v.ScenarioID
	case map[string]any:
		id, changed := v["scenario_id"].(uuid.UUID)
		if !changed {
			return nil // the scenario it keeps was checked when it was set
		}
		scenarioID = id
	default:
		return nil
	}
	var scenario models.Scenario
	if err := h.db.First(&scenario, "id = ?", scenarioID).Error; err != nil {
		return entityErrors.NewValidationError("scenario_id", "scenario not found")
	}
	if err := services.ChallengeScenarioProblem(h.db, &scenario); err != nil {
		return entityErrors.NewValidationError("scenario_id", err.Error())
	}
	return nil
}
