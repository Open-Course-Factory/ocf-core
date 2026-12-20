package payment_tests

// A browser-only plan's trial distributions (the machines it still starts on
// the servers) are an administrator's plan setting like any other: the plan
// routes create, edit and return them.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	entityServices "soli/formations/src/entityManagement/services"
	"soli/formations/src/payment/dto"
	"soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubscriptionPlan_TrialDistributionsCreatedPatchedAndReturned(t *testing.T) {
	db := freshTestDB(t)
	registerSubscriptionPlanForScoping(t)
	withPaymentHooksRegistered(t)

	_, err := entityServices.NewGenericService(sharedTestDB, nil).CreateEntityWithUser(dto.CreateSubscriptionPlanInput{
		Name: "Free", PriceAmount: 0, Currency: "eur", BillingInterval: "month", MaxCPU: 500, MaxMemoryMB: 256,
		LocalMachines: models.LocalMachinesBrowserOnly, TrialDistributions: []string{"alpine"},
	}, "SubscriptionPlan", "admin-1")
	require.NoError(t, err)
	var created models.SubscriptionPlan
	require.NoError(t, db.First(&created, "name = ?", "Free").Error)
	assert.Equal(t, []string{"alpine"}, created.TrialDistributions)

	r := subscriptionPlanEditRouter(db, "admin-1", []string{"administrator"})
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/subscription-plans/"+created.ID.String(),
		strings.NewReader(`{"trial_distributions":["alpine","debian"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code, "body=%s", w.Body.String())

	var patched models.SubscriptionPlan
	require.NoError(t, db.First(&patched, "id = ?", created.ID).Error)
	assert.Equal(t, []string{"alpine", "debian"}, patched.TrialDistributions)
	assert.Equal(t, []string{"alpine", "debian"}, paymentServices.SubscriptionPlanToOutput(&patched).TrialDistributions)
}
