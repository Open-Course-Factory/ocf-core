package scenarioHooks

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const maxCategoryNameLength = 40

// NewMachineTemplateCategoryHooks guard writes to the categories: a name on
// every save, and no template left filed under a deleted one. Only platform
// administrators write them (the registration's roles).
func NewMachineTemplateCategoryHooks(db *gorm.DB) []hooks.Hook {
	return []hooks.Hook{
		&machineTemplateCategoryNameHook{BaseHook: hooks.BaseHook{
			Name: "machine_template_category_name", EntityName: "MachineTemplateCategory", Enabled: true, Priority: 10,
			HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
		}},
		&machineTemplateCategoryDeleteHook{db: db, BaseHook: hooks.BaseHook{
			Name: "machine_template_category_delete", EntityName: "MachineTemplateCategory", Enabled: true, Priority: 10,
			HookTypes: []hooks.HookType{hooks.BeforeDelete},
		}},
	}
}

type machineTemplateCategoryNameHook struct {
	hooks.BaseHook
}

// Execute trims the names: the French one is required, the English one
// optional, and neither may be too long.
func (h *machineTemplateCategoryNameHook) Execute(ctx *hooks.HookContext) error {
	switch entity := ctx.NewEntity.(type) {
	case *models.MachineTemplateCategory:
		name, err := categoryName(entity.Name)
		entity.Name = name
		if err != nil {
			return err
		}
		entity.NameEn, err = englishCategoryName(entity.NameEn)
		return err
	case map[string]any:
		return settleEditedCategoryNames(entity)
	}
	return fmt.Errorf("machine template category: unexpected %T", ctx.NewEntity)
}

// settleEditedCategoryNames checks the names an edit sends; a blank English
// name takes it off.
func settleEditedCategoryNames(updates map[string]any) error {
	if raw, named := updates["name"].(string); named {
		name, err := categoryName(raw)
		updates["name"] = name
		if err != nil {
			return err
		}
	}
	raw, named := updates["name_en"].(string)
	if !named {
		return nil
	}
	nameEn, err := englishCategoryName(&raw)
	if nameEn == nil {
		updates["name_en"] = nil
	} else {
		updates["name_en"] = *nameEn
	}
	return err
}

func categoryName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return name, entityErrors.NewValidationError("name", "name: a category needs a name")
	}
	return name, categoryNameLength("name", name)
}

// englishCategoryName is the trimmed English name, none when blank.
func englishCategoryName(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	name := strings.TrimSpace(*raw)
	if name == "" {
		return nil, nil
	}
	return &name, categoryNameLength("name_en", name)
}

func categoryNameLength(field, name string) error {
	if utf8.RuneCountInString(name) > maxCategoryNameLength {
		return entityErrors.NewValidationError(field, fmt.Sprintf("%s: at most %d characters", field, maxCategoryNameLength))
	}
	return nil
}

// machineTemplateCategoryDeleteHook takes the category off its templates:
// the generic delete is soft, so the foreign key's ON DELETE SET NULL,
// which covers a hard delete, never runs.
type machineTemplateCategoryDeleteHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *machineTemplateCategoryDeleteHook) Execute(ctx *hooks.HookContext) error {
	category, ok := ctx.NewEntity.(*models.MachineTemplateCategory)
	if !ok {
		return fmt.Errorf("machine template category delete: unexpected %T", ctx.NewEntity)
	}
	return h.db.Model(&models.MachineTemplate{}).Where("category_id = ?", category.ID).Update("category_id", nil).Error
}

// machineTemplateCategoryRefHook checks the category a template is saved
// under exists. A created template carries it, so the create answer names
// it. On an edit it turns the sent id into what the column holds: an empty
// string takes the category off.
type machineTemplateCategoryRefHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *machineTemplateCategoryRefHook) Execute(ctx *hooks.HookContext) error {
	switch entity := ctx.NewEntity.(type) {
	case *models.MachineTemplate:
		if entity.CategoryID == nil {
			return nil
		}
		category, err := h.existingCategory(*entity.CategoryID)
		entity.Category = category
		return err
	case map[string]any:
		return h.settleEditedCategory(entity)
	}
	return fmt.Errorf("machine template: unexpected %T", ctx.NewEntity)
}

func (h *machineTemplateCategoryRefHook) settleEditedCategory(updates map[string]any) error {
	raw, sent := updates["category_id"].(string)
	if !sent {
		return nil
	}
	if raw == "" {
		updates["category_id"] = nil
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return entityErrors.NewValidationError("category_id", "category_id: not an id")
	}
	updates["category_id"] = id
	_, err = h.existingCategory(id)
	return err
}

func (h *machineTemplateCategoryRefHook) existingCategory(id uuid.UUID) (*models.MachineTemplateCategory, error) {
	var category models.MachineTemplateCategory
	err := h.db.First(&category, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, entityErrors.NewValidationError("category_id", "category_id: no such category")
	}
	if err != nil {
		return nil, err
	}
	return &category, nil
}
