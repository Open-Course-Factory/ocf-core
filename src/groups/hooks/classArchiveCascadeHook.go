package groupHooks

import (
	"fmt"
	"time"

	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/groups/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ClassArchiveCascadeHook archives a class's groups with it, and brings them
// back with it (#701): a group is a part of its class, not a class of its own.
type ClassArchiveCascadeHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func NewClassArchiveCascadeHook(db *gorm.DB) hooks.Hook {
	return &ClassArchiveCascadeHook{
		db: db,
		BaseHook: hooks.BaseHook{
			Name:       "class_archive_cascade",
			EntityName: "ClassGroup",
			HookTypes:  []hooks.HookType{hooks.AfterArchive, hooks.AfterUnarchive},
			Enabled:    true,
			Priority:   20,
		},
	}
}

func (h *ClassArchiveCascadeHook) Execute(ctx *hooks.HookContext) error {
	classID, ok := ctx.EntityID.(uuid.UUID)
	if !ok {
		return fmt.Errorf("class_archive_cascade: unexpected entity id %T", ctx.EntityID)
	}
	groups := h.db.Model(&models.ClassGroup{}).Where("parent_group_id = ?", classID)
	if ctx.HookType == hooks.AfterArchive {
		return groups.Where("archived_at IS NULL").Update("archived_at", time.Now()).Error
	}
	return groups.Update("archived_at", nil).Error
}
