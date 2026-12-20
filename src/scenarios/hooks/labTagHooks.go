package scenarioHooks

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

const maxLabTagNameLength = 60

// labTagKeyPattern is a slug: lowercase letters and digits, words joined by
// single dashes, at most 40 characters.
var labTagKeyPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// NewLabTagHooks guard writes to the lab tags. Only platform administrators
// write them (the registration's access).
func NewLabTagHooks(db *gorm.DB) []hooks.Hook {
	return []hooks.Hook{
		&labTagSaveHook{db: db, BaseHook: hooks.BaseHook{
			Name: "lab_tag_save", EntityName: "LabTag", Enabled: true, Priority: 10,
			HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
		}},
	}
}

type labTagSaveHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *labTagSaveHook) Execute(ctx *hooks.HookContext) error {
	switch entity := ctx.NewEntity.(type) {
	case *models.LabTag:
		return h.checkNewTag(entity)
	case map[string]any:
		return checkLabTagEdit(entity)
	}
	return fmt.Errorf("lab tag: unexpected %T", ctx.NewEntity)
}

// checkNewTag checks every field of a new tag, its key unique among the tags.
func (h *labTagSaveHook) checkNewTag(tag *models.LabTag) error {
	tag.NameFr, tag.NameEn = strings.TrimSpace(tag.NameFr), strings.TrimSpace(tag.NameEn)
	if err := cmp.Or(labTagKeyProblem(tag.Key), labTagNameProblem("name_fr", tag.NameFr),
		labTagNameProblem("name_en", tag.NameEn), labTagColorProblem(tag.Color)); err != nil {
		return err
	}
	var used int64
	if err := h.db.Model(&models.LabTag{}).Where("key = ?", tag.Key).Count(&used).Error; err != nil {
		return err
	}
	if used > 0 {
		return entityErrors.NewValidationError("key", fmt.Sprintf("key: %q is already a tag's", tag.Key))
	}
	return nil
}

// checkLabTagEdit checks the fields an edit sends. The key is refused: a lab
// names its tags by key, and would name one that is gone.
func checkLabTagEdit(updates map[string]any) error {
	if _, sent := updates["key"]; sent {
		return entityErrors.NewValidationError("key", "key: a tag's key never changes, create another tag")
	}
	for _, field := range []string{"name_fr", "name_en"} {
		if raw, sent := updates[field].(string); sent {
			updates[field] = strings.TrimSpace(raw)
			if err := labTagNameProblem(field, updates[field].(string)); err != nil {
				return err
			}
		}
	}
	if color, sent := updates["color"].(string); sent {
		return labTagColorProblem(color)
	}
	return nil
}

func labTagKeyProblem(key string) error {
	if len(key) > 40 || !labTagKeyPattern.MatchString(key) {
		return entityErrors.NewValidationError("key", fmt.Sprintf("key: %q is not a slug (lowercase letters and digits, words joined by dashes, at most 40)", key))
	}
	return nil
}

func labTagNameProblem(field, name string) error {
	if name == "" {
		return entityErrors.NewValidationError(field, field+": a tag needs a name")
	}
	if utf8.RuneCountInString(name) > maxLabTagNameLength {
		return entityErrors.NewValidationError(field, fmt.Sprintf("%s: at most %d characters", field, maxLabTagNameLength))
	}
	return nil
}

func labTagColorProblem(color string) error {
	if !slices.Contains(models.LabTagColors, color) {
		return entityErrors.NewValidationError("color", fmt.Sprintf("color: %q is not one of %s", color, strings.Join(models.LabTagColors, ", ")))
	}
	return nil
}
