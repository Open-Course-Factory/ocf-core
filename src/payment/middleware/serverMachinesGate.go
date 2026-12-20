package middleware

import (
	"net/http"

	"soli/formations/src/payment/models"

	"github.com/gin-gonic/gin"
)

// GateServerMachines refuses a blank machine of the learner's choosing on the
// servers (a composed session) to a plan that gives none
// (SubscriptionPlan.GivesServerMachines), with RefuseNeedsPaidPlan. It reads
// the plan InjectEffectivePlan resolved, and returns true when it refused —
// callers must return immediately. Lab runs do not go through it: their
// machine decision has its own rule, which lets the showcase lab through; a
// machine template's start has the template's, which lets the showcase
// template through.
func GateServerMachines(ctx *gin.Context) bool {
	plan, _ := ctx.Value("subscription_plan").(*models.SubscriptionPlan)
	if plan == nil || plan.GivesServerMachines() {
		return false
	}
	RefuseNeedsPaidPlan(ctx)
	return true
}

// RefuseNeedsPaidPlan answers a machine on the servers the learner's plan does
// not include: 422, reason needs_paid_plan.
func RefuseNeedsPaidPlan(ctx *gin.Context) {
	ctx.AbortWithStatusJSON(http.StatusUnprocessableEntity, gin.H{
		"error_code":    http.StatusUnprocessableEntity,
		"error_message": "Machines on our servers are not included in your plan",
		"reason":        models.ReasonNeedsPaidPlan,
	})
}
