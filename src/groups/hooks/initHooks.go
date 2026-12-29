package groupHooks

import (
	"log"
	authServices "soli/formations/src/auth/services"
	"soli/formations/src/entityManagement/hooks"

	"gorm.io/gorm"
)

// InitGroupHooks registers all group-related hooks
func InitGroupHooks(db *gorm.DB, accounts authServices.AccountsByEmail) {
	log.Println("🔗 Initializing group hooks...")

	// Hook validating that a group may live in the organization it names.
	// Registered first because it gates the write.
	placementHook := NewGroupPlacementValidationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(placementHook); err != nil {
		log.Printf("❌ Failed to register group placement validation hook: %v", err)
	} else {
		log.Println("✅ Group placement validation hook registered")
	}

	// Hook keeping classes and their groups two levels deep, in one
	// organization (#701). It gates the write too.
	if err := hooks.GlobalHookRegistry.RegisterHook(NewGroupNestingValidationHook(db)); err != nil {
		log.Printf("❌ Failed to register group nesting validation hook: %v", err)
	}
	if err := hooks.GlobalHookRegistry.RegisterHook(NewClassArchiveCascadeHook(db)); err != nil {
		log.Printf("❌ Failed to register class archive cascade hook: %v", err)
	}

	// Hook deciding who may modify or delete an existing group. Registered
	// alongside the placement hook because both gate the write.
	writeAuthHook := NewGroupWriteAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(NewGroupCourseDaysValidationHook()); err != nil {
		log.Printf("❌ Failed to register group course days validation hook: %v", err)
	}
	if err := hooks.GlobalHookRegistry.RegisterHook(writeAuthHook); err != nil {
		log.Printf("❌ Failed to register group write authorization hook: %v", err)
	} else {
		log.Println("✅ Group write authorization hook registered")
	}

	// Hook refusing a new scenario assignment on an archived class (#491),
	// registered here, on the class side, because the rule is the class's.
	// A new member is refused by group_member_validation, after it has
	// checked the caller may manage the class (#722).
	if err := hooks.GlobalHookRegistry.RegisterHook(NewGroupArchivedHook(db, "ScenarioAssignment")); err != nil {
		log.Printf("❌ Failed to register archived class hook for ScenarioAssignment: %v", err)
	} else {
		log.Println("✅ Archived class hook registered for ScenarioAssignment")
	}

	// Hook for setting up group owner and creating owner member
	ownerSetupHook := NewGroupOwnerSetupHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(ownerSetupHook); err != nil {
		log.Printf("❌ Failed to register group owner setup hook: %v", err)
	} else {
		log.Println("✅ Group owner setup hook registered")
	}

	// Hook for cleaning up permissions when a group is deleted
	cleanupHook := NewGroupCleanupHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(cleanupHook); err != nil {
		log.Printf("❌ Failed to register group cleanup hook: %v", err)
	} else {
		log.Println("✅ Group cleanup hook registered")
	}

	// Hook for validating group member addition
	memberValidationHook := NewGroupMemberValidationHook(db, accounts)
	if err := hooks.GlobalHookRegistry.RegisterHook(memberValidationHook); err != nil {
		log.Printf("❌ Failed to register group member validation hook: %v", err)
	} else {
		log.Println("✅ Group member validation hook registered")
	}

	// Hook for granting permissions when a member is added
	memberRoleChangeHook := NewGroupMemberRoleChangeHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(memberRoleChangeHook); err != nil {
		log.Printf("❌ Failed to register group member role change hook: %v", err)
	} else {
		log.Println("✅ Group member role change hook registered")
	}

	memberPermissionHook := NewGroupMemberPermissionHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(memberPermissionHook); err != nil {
		log.Printf("❌ Failed to register group member permission hook: %v", err)
	} else {
		log.Println("✅ Group member permission hook registered")
	}

	// Hook for revoking permissions when a member is removed
	memberCleanupHook := NewGroupMemberCleanupHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(memberCleanupHook); err != nil {
		log.Printf("❌ Failed to register group member cleanup hook: %v", err)
	} else {
		log.Println("✅ Group member cleanup hook registered")
	}

	// Hook for auto-assigning a license when a member is added to a group with a linked batch
	autoLicenseHook := NewGroupMemberAutoLicenseHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(autoLicenseHook); err != nil {
		log.Printf("❌ Failed to register group member auto-license hook: %v", err)
	} else {
		log.Println("✅ Group member auto-license hook registered")
	}

	log.Println("🔗 Group hooks initialization complete")
}
