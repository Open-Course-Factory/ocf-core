// tests/payment/userSubscriptionPaidDirectlyPatch_test.go
//
// #700: an admin marks an existing subscription as paid directly to Labinux,
// outside the platform, by PATCHing it. Only admins may PATCH user
// subscriptions (UserSubscriptionRegistration's Roles).
package payment_tests

import (
	"testing"

	ems "soli/formations/src/entityManagement/entityManagementService"
	controller "soli/formations/src/entityManagement/routes"
	registration "soli/formations/src/payment/entityRegistration"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserSubscriptionPatch_PaidDirectly_IsWritten(t *testing.T) {
	service := ems.NewEntityRegistrationService()
	registration.RegisterUserSubscription(service)
	ops, ok := service.GetEntityOps("UserSubscription")
	require.True(t, ok)

	updates, err := controller.BuildUpdateMap(ops, map[string]any{"paid_directly": true})
	require.NoError(t, err)

	require.Len(t, updates, 1)
	paid, isBoolPtr := updates["paid_directly"].(*bool)
	require.True(t, isBoolPtr)
	assert.True(t, *paid)
}
