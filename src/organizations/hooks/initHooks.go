package organizationHooks

import (
	"log"
	authServices "soli/formations/src/auth/services"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/organizations/services"

	"gorm.io/gorm"
)

// Accounts is what the member hooks need of the identity provider: lifting an
// offboarding block, and finding the account a new member's email names.
type Accounts interface {
	services.AccountForbidder
	authServices.AccountsByEmail
}

// InitOrganizationHooks registers all organization-related hooks. accounts
// lifts an offboarding block when a membership is created.
func InitOrganizationHooks(db *gorm.DB, accounts Accounts) {
	log.Println("🔗 Initializing organization hooks...")

	// Hook that strips subscription_plan_id from non-admin create/update payloads
	creationEntitlementHook := NewOrganizationCreationEntitlementHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(creationEntitlementHook); err != nil {
		log.Printf("❌ Failed to register organization creation entitlement hook: %v", err)
	} else {
		log.Println("✅ Organization creation entitlement hook registered")
	}

	adminOnlyFieldsHook := NewOrganizationAdminOnlyFieldsHook()
	if err := hooks.GlobalHookRegistry.RegisterHook(adminOnlyFieldsHook); err != nil {
		log.Printf("❌ Failed to register organization admin-only fields hook: %v", err)
	} else {
		log.Println("✅ Organization admin-only fields hook registered")
	}

	retentionHook := NewOrganizationRetentionAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(retentionHook); err != nil {
		log.Printf("❌ Failed to register organization retention authorization hook: %v", err)
	} else {
		log.Println("✅ Organization retention authorization hook registered")
	}

	updateAuthHook := NewOrganizationUpdateAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(updateAuthHook); err != nil {
		log.Printf("❌ Failed to register organization update authorization hook: %v", err)
	} else {
		log.Println("✅ Organization update authorization hook registered")
	}

	// Hook for setting up organization owner and creating owner member
	ownerSetupHook := NewOrganizationOwnerSetupHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(ownerSetupHook); err != nil {
		log.Printf("❌ Failed to register organization owner setup hook: %v", err)
	} else {
		log.Println("✅ Organization owner setup hook registered")
	}

	deleteAuthHook := NewOrganizationDeleteAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(deleteAuthHook); err != nil {
		log.Printf("❌ Failed to register organization delete authorization hook: %v", err)
	} else {
		log.Println("✅ Organization delete authorization hook registered")
	}

	// Hook for cleaning up permissions when an organization is deleted
	cleanupHook := NewOrganizationCleanupHook(db, accounts)
	if err := hooks.GlobalHookRegistry.RegisterHook(cleanupHook); err != nil {
		log.Printf("❌ Failed to register organization cleanup hook: %v", err)
	} else {
		log.Println("✅ Organization cleanup hook registered")
	}

	// Hook for validating organization member addition
	memberValidationHook := NewOrganizationMemberValidationHook(db, accounts)
	if err := hooks.GlobalHookRegistry.RegisterHook(memberValidationHook); err != nil {
		log.Printf("❌ Failed to register organization member validation hook: %v", err)
	} else {
		log.Println("✅ Organization member validation hook registered")
	}

	// Hook for authorizing organization member role/status updates
	memberUpdateAuthHook := NewOrganizationMemberUpdateAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(memberUpdateAuthHook); err != nil {
		log.Printf("❌ Failed to register organization member update authorization hook: %v", err)
	} else {
		log.Println("✅ Organization member update authorization hook registered")
	}

	// Hook for syncing casbin groupings on member create and role change
	memberPermissionHook := NewOrganizationMemberPermissionHook(db, accounts)
	if err := hooks.GlobalHookRegistry.RegisterHook(memberPermissionHook); err != nil {
		log.Printf("❌ Failed to register organization member permission hook: %v", err)
	} else {
		log.Println("✅ Organization member permission hook registered")
	}

	// Hook for validating organization member deletion
	memberDeletionHook := NewOrganizationMemberDeletionHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(memberDeletionHook); err != nil {
		log.Printf("❌ Failed to register organization member deletion hook: %v", err)
	} else {
		log.Println("✅ Organization member deletion hook registered")
	}

	log.Println("🔗 Organization hooks initialization complete")
}
