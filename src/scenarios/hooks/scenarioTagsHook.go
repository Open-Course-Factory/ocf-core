package scenarioHooks

import (
	"encoding/json"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

// scenarioTagsHook refuses, on the generic create and edit routes, a lab's
// tags that name a tag twice or a tag the platform has not
// (models.LabTagsProblem). The import paths check the same rule.
type scenarioTagsHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func NewScenarioTagsHook(db *gorm.DB) hooks.Hook {
	return &scenarioTagsHook{db: db, BaseHook: hooks.BaseHook{
		Name: "scenario_tags", EntityName: "Scenario", Enabled: true, Priority: 20,
		HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
	}}
}

func (h *scenarioTagsHook) Execute(ctx *hooks.HookContext) error {
	keys, sent, err := tagsSaved(ctx.NewEntity)
	if err != nil || !sent {
		return err
	}
	problem, err := models.LabTagsProblem(h.db, keys)
	if err != nil {
		return err
	}
	if problem != "" {
		return entityErrors.NewValidationError("tag_keys", problem)
	}
	return nil
}

// tagsSaved are the tags a create or an edit saves, and whether it saves any.
// The generic edit JSON-encodes them before the hooks run (serializer:json).
func tagsSaved(entity any) ([]string, bool, error) {
	switch v := entity.(type) {
	case *models.Scenario:
		return v.TagKeys, true, nil
	case map[string]any:
		switch raw := v["tag_keys"].(type) {
		case []string:
			return raw, true, nil
		case string:
			var keys []string
			if err := json.Unmarshal([]byte(raw), &keys); err != nil {
				return nil, true, entityErrors.NewValidationError("tag_keys", "tag_keys: not a list of keys")
			}
			return keys, true, nil
		}
	}
	return nil, false, nil
}
