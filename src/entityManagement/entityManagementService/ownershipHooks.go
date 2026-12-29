package services

import (
	"fmt"

	"soli/formations/src/entityManagement/hooks"
	appUtils "soli/formations/src/utils"

	"gorm.io/gorm"
)

// RegisterOwnershipHooks wires the write-side ownership hooks for every entity
// that declared an OwnershipConfig at registration time. It is the single pass
// that turns the declarative OwnershipConfig (OwnerField + Operations) into the
// BeforeCreate/BeforeUpdate/BeforeDelete hooks that force the owner on create and
// verify ownership on update/delete.
//
// A read-only config (Operations: ["read"]) yields no write hook — request-time
// read scoping in the generic GET handlers covers that case separately.
//
// It also wires the write hooks of every entity that declares Access
// (hooks.NewRuleHook), so the one boot call covers both declarations.
//
// Called once at startup from main.go, AFTER all entities are registered (so
// their configs are stored in GlobalEntityRegistrationService) and AFTER the DB
// is ready (the update/delete hooks load the persisted owner through a *gorm.DB).
func RegisterOwnershipHooks(db *gorm.DB) {
	appUtils.Info("🔗 Initializing ownership hooks from registered OwnershipConfigs...")

	for entityName, config := range GlobalEntityRegistrationService.GetAllOwnershipConfigs() {
		if err := registerWriteHook(hooks.NewOwnershipHook(db, entityName, *config)); err != nil {
			// Without its ownership hook, any member writes any row of the entity.
			panic(err)
		}
	}
	for entityName, declared := range GlobalEntityRegistrationService.GetAllDeclaredAccess() {
		if err := registerWriteHook(hooks.NewRuleHook(entityName, *declared)); err != nil {
			// Without its rule hook, an entity's narrowed writes are open.
			panic(err)
		}
	}

	appUtils.Info("🔗 Ownership hooks initialization complete")
}

// registerWriteHook registers a generated write hook, unless it guards no
// operation (a read-only ownership config, or rules that narrow no write).
func registerWriteHook(hook hooks.Hook) error {
	if len(hook.GetHookTypes()) == 0 {
		return nil
	}
	if err := hooks.GlobalHookRegistry.RegisterHook(hook); err != nil {
		return fmt.Errorf("failed to register %s: %w", hook.GetName(), err)
	}
	appUtils.Info("✅ %s registered", hook.GetName())
	return nil
}
