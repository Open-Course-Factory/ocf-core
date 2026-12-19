package groupHooks

import (
	"fmt"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/groups/models"
	"soli/formations/src/groups/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// GroupNestingValidationHook refuses a class placed where #701 forbids it (the
// rules live in services.ValidateParentClass), and a class deleted while it
// still has groups.
type GroupNestingValidationHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func NewGroupNestingValidationHook(db *gorm.DB) hooks.Hook {
	return &GroupNestingValidationHook{
		db: db,
		BaseHook: hooks.BaseHook{
			Name:       "group_nesting_validation",
			EntityName: "ClassGroup",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate, hooks.BeforeDelete},
			Enabled:    true,
			Priority:   6,
		},
	}
}

func (h *GroupNestingValidationHook) Execute(ctx *hooks.HookContext) error {
	if ctx.HookType == hooks.BeforeDelete {
		return h.validateDelete(ctx)
	}
	switch payload := ctx.NewEntity.(type) {
	case *models.ClassGroup:
		if payload.ParentGroupID == nil || *payload.ParentGroupID == uuid.Nil {
			return nil
		}
		if err := services.ValidateParentClass(h.db, uuid.Nil, payload.OrganizationID, *payload.ParentGroupID); err != nil {
			return err
		}
		return h.authorizeParent(ctx, *payload.ParentGroupID)

	case map[string]any:
		return h.validateUpdate(ctx, payload)

	default:
		return fmt.Errorf("group_nesting_validation: unexpected payload %T", ctx.NewEntity)
	}
}

// validateUpdate checks a new parent. The organization is not re-checked: a
// class never leaves it (GroupPlacementValidationHook.refuseMove).
func (h *GroupNestingValidationHook) validateUpdate(ctx *hooks.HookContext, updates map[string]any) error {
	rawParent, parentChanges := updates["parent_group_id"]
	if !parentChanges {
		return nil
	}
	parentID, err := parseUUID(rawParent, "parent class")
	if err != nil {
		return err
	}
	if parentID == uuid.Nil {
		return nil
	}

	groupID, ok := ctx.EntityID.(uuid.UUID)
	if !ok {
		return fmt.Errorf("group_nesting_validation: unexpected entity id %T", ctx.EntityID)
	}
	var group models.ClassGroup
	if err := h.db.Select("id", "organization_id", "parent_group_id").Where("id = ?", groupID).First(&group).Error; err != nil {
		return fmt.Errorf("failed to load class %s: %w", groupID, err)
	}
	// Edit forms send the whole class back: re-stating its parent is no move.
	if group.ParentGroupID != nil && *group.ParentGroupID == parentID {
		return nil
	}
	if err := services.ValidateParentClass(h.db, groupID, group.OrganizationID, parentID); err != nil {
		return err
	}
	return h.authorizeParent(ctx, parentID)
}

// validateDelete keeps a class with groups: deleting it would leave them
// pointing at a class that is gone. Its groups are deleted or moved first.
func (h *GroupNestingValidationHook) validateDelete(ctx *hooks.HookContext) error {
	classID, ok := ctx.EntityID.(uuid.UUID)
	if !ok {
		return fmt.Errorf("group_nesting_validation: unexpected entity id %T", ctx.EntityID)
	}
	hasGroups, err := services.HasGroups(h.db, classID)
	if err != nil {
		return err
	}
	if hasGroups {
		return entityErrors.NewConflictError("this class still has groups: delete them or move them to another class first")
	}
	return nil
}

// authorizeParent refuses to hang a group on a class the caller does not
// manage: the group's creator joins the class, with its learners and places.
// An empty caller is an internal write; a platform administrator manages all.
func (h *GroupNestingValidationHook) authorizeParent(ctx *hooks.HookContext, parentID uuid.UUID) error {
	if ctx.UserID == "" || ctx.IsAdmin() {
		return nil
	}
	manages, err := services.NewGroupService(h.db).CanUserManageGroup(parentID, ctx.UserID)
	if err != nil {
		return fmt.Errorf("failed to check rights on class %s: %w", parentID, err)
	}
	if !manages {
		return entityErrors.NewForbiddenError("only someone who manages this class can add a group to it")
	}
	return nil
}
