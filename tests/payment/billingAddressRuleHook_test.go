package payment_tests

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	registration "soli/formations/src/payment/entityRegistration"
	"soli/formations/src/payment/models"
)

// The real BillingAddress registration, wired the way main.go does: a member's
// create is stamped with the member as owner, whoever the row names.
func TestBillingAddressCreate_RowNamingAnotherUser_IsStampedWithTheCaller(t *testing.T) {
	prevRegistry := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry.ClearAllHooks()
	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService = prevRegistry
		hooks.GlobalHookRegistry.ClearAllHooks()
	})
	registration.RegisterBillingAddress(ems.GlobalEntityRegistrationService)
	ems.RegisterOwnershipHooks(sharedTestDB)

	address := &models.BillingAddress{UserID: "user-B", Line1: "1 rue Exemple"}
	err := hooks.GlobalHookRegistry.ExecuteHooks(&hooks.HookContext{
		EntityName: "BillingAddress",
		HookType:   hooks.BeforeCreate,
		NewEntity:  address,
		UserID:     "user-A",
		UserRoles:  []string{"member"},
		Context:    context.Background(),
	})

	require.NoError(t, err)
	assert.Equal(t, "user-A", address.UserID)
}
