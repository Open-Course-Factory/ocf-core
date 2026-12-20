package middleware

import (
	"net/http"

	"soli/formations/src/payment/models"

	"github.com/gin-gonic/gin"
)

// GateServerMachines refuses a machine of the learner's choosing on the
// servers (a composed session, a machine template's session) to a plan that
// gives none (SubscriptionPlan.GivesServerMachines): 422, reason
// needs_paid_plan. It reads the plan InjectEffectivePlan resolved, writes the
// response and returns true when it refused — callers must return
// immediately. Lab runs do not go through it: their machine decision has its
// own rule, which lets the showcase lab through.
func GateServerMachines(ctx *gin.Context) bool {
	plan, _ := ctx.Value("subscription_plan").(*models.SubscriptionPlan)
	if plan == nil || plan.GivesServerMachines() {
		return false
	}
	ctx.AbortWithStatusJSON(http.StatusUnprocessableEntity, gin.H{
		"error_code":    http.StatusUnprocessableEntity,
		"error_message": "Machines on our servers are not included in your plan",
		"reason":        models.ReasonNeedsPaidPlan,
	})
	return true
}
