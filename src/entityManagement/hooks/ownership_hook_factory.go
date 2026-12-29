package hooks

import (
	entityErrors "soli/formations/src/entityManagement/errors"
	"fmt"
	"reflect"
	"strings"

	access "soli/formations/src/auth/access"

	"gorm.io/gorm"
)

// ownershipHook is a generic Hook that enforces entity ownership checks
// using reflection, driven by OwnershipConfig.
type ownershipHook struct {
	entityName   string
	config       access.OwnershipConfig
	hookTypes    []HookType
	entityLoader access.EntityLoader
}

// NewOwnershipHook creates a generic ownership hook for any entity.
// The hook uses reflection to get/set the ownership field specified in config.
func NewOwnershipHook(db *gorm.DB, entityName string, config access.OwnershipConfig) Hook {
	hookTypes := operationsToHookTypes(config.Operations)

	return &ownershipHook{
		entityName:   entityName,
		config:       config,
		hookTypes:    hookTypes,
		entityLoader: access.NewGormEntityLoader(db),
	}
}

func (h *ownershipHook) GetName() string {
	return h.entityName + "OwnershipHook"
}

func (h *ownershipHook) GetEntityName() string {
	return h.entityName
}

func (h *ownershipHook) GetHookTypes() []HookType {
	return h.hookTypes
}

func (h *ownershipHook) IsEnabled() bool {
	return true
}

func (h *ownershipHook) GetPriority() int {
	return RightsHookPriority
}

func (h *ownershipHook) Execute(ctx *HookContext) error {
	switch ctx.HookType {
	case BeforeCreate:
		return h.handleBeforeCreate(ctx)
	case BeforeUpdate:
		return h.handleBeforeUpdate(ctx)
	case BeforeDelete:
		return h.handleBeforeDelete(ctx)
	}
	return nil
}

func (h *ownershipHook) handleBeforeCreate(ctx *HookContext) error {
	if ctx.NewEntity == nil {
		return fmt.Errorf("NewEntity is nil for %s ownership hook", h.entityName)
	}

	v := reflect.ValueOf(ctx.NewEntity).Elem()
	field := v.FieldByName(h.config.OwnerField)
	if !field.IsValid() || !field.CanSet() {
		return nil
	}
	if field.Kind() != reflect.String {
		return fmt.Errorf("ownership field %s on %s is not a string type", h.config.OwnerField, h.entityName)
	}

	// Admin bypass: an admin (or the system) may create for another user, but an
	// unnamed owner defaults to the caller, which the system leaves empty
	if h.bypasses(ctx) && field.String() != "" {
		return nil
	}

	// Force the ownership field to the authenticated user's ID
	field.SetString(ctx.UserID)

	return nil
}

func (h *ownershipHook) handleBeforeUpdate(ctx *HookContext) error {
	return h.verifyOwnership(ctx)
}

func (h *ownershipHook) handleBeforeDelete(ctx *HookContext) error {
	return h.verifyOwnership(ctx)
}

// verifyOwnership checks that the authenticated user owns the entity.
// Used by both handleBeforeUpdate and handleBeforeDelete.
func (h *ownershipHook) verifyOwnership(ctx *HookContext) error {
	if h.bypasses(ctx) {
		return nil
	}
	// Fail-closed: an unauthenticated / unknown actor (empty UserID) must never pass
	// an ownership check. Without this guard, an entity whose owner column is also ""
	// would match the empty actor below ("" == "") and be silently allowed.
	if ctx.UserID == "" {
		return entityErrors.NewForbiddenError(fmt.Sprintf("permission denied: unknown actor cannot modify %s", h.entityName))
	}
	if ctx.EntityID == nil {
		return fmt.Errorf("entity ID is empty for %s ownership check", h.entityName)
	}
	// The SQL-validated loader rejects unsafe identifiers and fails closed on a
	// missing row (GetOwnerField returns an error when no row matches).
	ownerValue, err := h.entityLoader.GetOwnerField(h.entityName, fmt.Sprintf("%v", ctx.EntityID), h.config.OwnerField)
	if err != nil {
		return err
	}
	if ownerValue != ctx.UserID {
		return entityErrors.NewForbiddenError(fmt.Sprintf("permission denied: you do not own this %s", h.entityName))
	}
	return nil
}

// bypasses reports whether the caller skips the ownership check: an
// administrator, or the system caller, which passes as one.
func (h *ownershipHook) bypasses(ctx *HookContext) bool {
	return h.config.AdminBypass && (ctx.IsAdmin() || ctx.System)
}

// operationsToHookTypes converts operation strings to HookType values.
func operationsToHookTypes(operations []string) []HookType {
	var types []HookType
	for _, op := range operations {
		switch strings.ToLower(op) {
		case "create":
			types = append(types, BeforeCreate)
		case "update":
			types = append(types, BeforeUpdate)
		case "delete":
			types = append(types, BeforeDelete)
		}
	}
	return types
}
