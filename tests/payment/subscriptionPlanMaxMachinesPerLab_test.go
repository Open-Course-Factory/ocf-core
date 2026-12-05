// tests/payment/subscriptionPlanMaxMachinesPerLab_test.go
//
// A plan caps how many machines one lab may have. One, the default, is a
// single-machine lab: what every lab is today.
package payment_tests

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"soli/formations/src/entityManagement/hooks"
	entityServices "soli/formations/src/entityManagement/services"
	"soli/formations/src/payment/dto"
	"soli/formations/src/payment/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubscriptionPlan_MaxMachinesPerLabDefaultsToOne(t *testing.T) {
	_ = freshTestDB(t)
	registerSubscriptionPlanForScoping(t)
	withPaymentHooksRegistered(t)

	svc := entityServices.NewGenericService(sharedTestDB, nil)
	for name, value := range map[string]int{"Network Plan": 4, "Plain Plan": 0} {
		_, err := svc.CreateEntityWithUser(dto.CreateSubscriptionPlanInput{
			Name: name, PriceAmount: 1000, Currency: "eur", BillingInterval: "month",
			MaxCPU: 1000, MaxMemoryMB: 1024, MaxMachinesPerLab: value,
		}, "SubscriptionPlan", "admin-1")
		require.NoError(t, err)
	}

	var network, plain models.SubscriptionPlan
	require.NoError(t, sharedTestDB.First(&network, "name = ?", "Network Plan").Error)
	require.NoError(t, sharedTestDB.First(&plain, "name = ?", "Plain Plan").Error)
	assert.Equal(t, 4, network.MaxMachinesPerLab)
	assert.Equal(t, 1, plain.MaxMachinesPerLab, "a plan that says nothing allows single-machine labs")
}

func TestSubscriptionPlanValidation_MaxMachinesPerLabBelowOneRefused(t *testing.T) {
	plan := func(max int) *models.SubscriptionPlan {
		return &models.SubscriptionPlan{Name: "Plan", MaxCPU: 1000, MaxMemoryMB: 1024, MaxMachinesPerLab: max}
	}
	require.NoError(t, execPlanValidation(hooks.BeforeCreate, plan(0)), "0 on create is unset: the column default, 1, applies")
	require.NoError(t, execPlanValidation(hooks.BeforeCreate, plan(3)))
	require.Error(t, execPlanValidation(hooks.BeforeCreate, plan(-1)))

	zero, two := 0, 2
	require.Error(t, execPlanValidation(hooks.BeforeUpdate, map[string]any{"max_machines_per_lab": &zero}),
		"a plan whose labs may have no machine cannot run any lab")
	require.NoError(t, execPlanValidation(hooks.BeforeUpdate, map[string]any{"max_machines_per_lab": &two}))
	require.NoError(t, execPlanValidation(hooks.BeforeUpdate, map[string]any{"name": "Renamed"}))
}

func TestSubscriptionPlan_MaxMachinesPerLabPatchedEndToEnd(t *testing.T) {
	db := freshTestDB(t)
	registerSubscriptionPlanForScoping(t)
	withPaymentHooksRegistered(t)
	planID := seedEditablePlan(t, db)

	patch := func(body string) *httptest.ResponseRecorder {
		r := subscriptionPlanEditRouter(db, "admin-1", []string{"administrator"})
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/subscription-plans/"+planID.String(), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	require.Equal(t, http.StatusNoContent, patch(`{"max_machines_per_lab":6}`).Code)
	var reloaded models.SubscriptionPlan
	require.NoError(t, db.First(&reloaded, "id = ?", planID).Error)
	assert.Equal(t, 6, reloaded.MaxMachinesPerLab)

	require.Equal(t, http.StatusBadRequest, patch(`{"max_machines_per_lab":0}`).Code)
	require.NoError(t, db.First(&reloaded, "id = ?", planID).Error)
	assert.Equal(t, 6, reloaded.MaxMachinesPerLab, "a refused value must not be stored")
}
