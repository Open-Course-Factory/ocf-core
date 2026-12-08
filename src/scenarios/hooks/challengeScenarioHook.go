package scenarioHooks

import (
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ChallengeScenarioHook refuses a challenge on a lab that is not a challenge
// lab (Scenario.Kind) or that no visitor may run
// (services.ChallengeScenarioProblem), for either level, and an expert level
// on the discovery level's own lab. The start route asks the second again,
// for a lab edited after its challenge was saved.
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

// challengeLevels is the pair of scenarios a challenge is saved with, and
// which of them the write sets: the ones it keeps were checked when set.
type challengeLevels struct {
	discovery, expert               uuid.UUID // expert: uuid.Nil for none
	discoveryChanged, expertChanged bool
}

func (h *ChallengeScenarioHook) Execute(ctx *hooks.HookContext) error {
	levels, err := h.levelsOf(ctx)
	if err != nil {
		return err
	}
	if levels.expert != uuid.Nil && levels.expert == levels.discovery {
		return entityErrors.NewValidationError("expert_scenario_id", "the expert level needs a lab of its own")
	}
	if levels.discoveryChanged {
		if err := h.checkScenario("scenario_id", levels.discovery); err != nil {
			return err
		}
	}
	if levels.expertChanged && levels.expert != uuid.Nil {
		return h.checkScenario("expert_scenario_id", levels.expert)
	}
	return nil
}

func (h *ChallengeScenarioHook) levelsOf(ctx *hooks.HookContext) (challengeLevels, error) {
	switch v := ctx.NewEntity.(type) {
	case *models.Challenge:
		levels := challengeLevels{discovery: v.ScenarioID, discoveryChanged: true, expertChanged: v.ExpertScenarioID != nil}
		if v.ExpertScenarioID != nil {
			levels.expert = *v.ExpertScenarioID
		}
		return levels, nil
	case map[string]any:
		return h.patchedLevels(ctx.EntityID, v)
	}
	return challengeLevels{}, nil
}

// patchedLevels is the saved pair with an edit's changes over it.
func (h *ChallengeScenarioHook) patchedLevels(id any, updates map[string]any) (challengeLevels, error) {
	discovery, discoveryChanged := updates["scenario_id"].(uuid.UUID)
	expert, expertChanged := updates["expert_scenario_id"].(*uuid.UUID)
	levels := challengeLevels{discoveryChanged: discoveryChanged, expertChanged: expertChanged}
	if !discoveryChanged && !expertChanged {
		return levels, nil
	}
	var saved models.Challenge
	if err := h.db.First(&saved, "id = ?", id).Error; err != nil {
		return levels, entityErrors.NewValidationError("id", "challenge not found")
	}
	levels.discovery = saved.ScenarioID
	if discoveryChanged {
		levels.discovery = discovery
	}
	if saved.ExpertScenarioID != nil {
		levels.expert = *saved.ExpertScenarioID
	}
	if expertChanged {
		levels.expert = uuid.Nil
		if expert != nil {
			levels.expert = *expert
		}
	}
	return levels, nil
}

func (h *ChallengeScenarioHook) checkScenario(field string, scenarioID uuid.UUID) error {
	var scenario models.Scenario
	if err := h.db.First(&scenario, "id = ?", scenarioID).Error; err != nil {
		return entityErrors.NewValidationError(field, "lab not found")
	}
	if scenario.Kind != models.ScenarioKindChallenge {
		return entityErrors.NewValidationError(field, "a challenge runs a challenge lab: set this lab's kind to challenge first")
	}
	if err := services.ChallengeScenarioProblem(h.db, &scenario); err != nil {
		return entityErrors.NewValidationError(field, err.Error())
	}
	return nil
}
