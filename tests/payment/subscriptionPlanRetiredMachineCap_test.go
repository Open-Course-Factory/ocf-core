package payment_tests

// No plan caps a lab's machines any more, but a plan form that still sends
// max_machines_per_lab must keep saving the rest of the plan.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	controller "soli/formations/src/entityManagement/routes"
	"soli/formations/src/payment/models"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubscriptionPlan_PatchStillCarryingTheRetiredMachineCap_SavesTheRest(t *testing.T) {
	db := freshTestDB(t)
	registerSubscriptionPlanForScoping(t)
	withPaymentHooksRegistered(t)
	planID := seedEditablePlan(t, db)
	r := subscriptionPlanEditRouter(db, "admin-1", []string{"administrator"})
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/subscription-plans/"+planID.String(),
		strings.NewReader(`{"max_machines_per_lab":1,"max_cpu":3000}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var reloaded models.SubscriptionPlan
	require.NoError(t, db.First(&reloaded, "id = ?", planID).Error)
	assert.Equal(t, 3000, reloaded.MaxCPU)
}

func TestSubscriptionPlan_CreateStillCarryingTheRetiredMachineCap_Created(t *testing.T) {
	db := freshTestDB(t)
	registerSubscriptionPlanForScoping(t)
	withPaymentHooksRegistered(t)
	gin.SetMode(gin.TestMode)
	gc := controller.NewGenericController(db, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userId", "admin-1")
		c.Set("userRoles", []string{"administrator"})
		c.Next()
	})
	r.POST("/api/v1/subscription-plans", func(c *gin.Context) { gc.AddEntity(c) })
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subscription-plans", strings.NewReader(
		`{"name":"Form Plan","price_amount":1000,"currency":"eur","billing_interval":"month","max_cpu":2000,"max_memory_mb":2048,"max_machines_per_lab":1}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created models.SubscriptionPlan
	require.NoError(t, db.First(&created, "name = ?", "Form Plan").Error)
	assert.Equal(t, 2000, created.MaxCPU)
}
