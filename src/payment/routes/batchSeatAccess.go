package paymentController

import (
	"net/http"

	access "soli/formations/src/auth/access"
	"soli/formations/src/payment/models"
	"soli/formations/src/payment/services"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// BatchSeatManager is the Layer 2 rule of the routes that show, assign and
// revoke a batch's seats (:id is the batch). It asks services.CanManageBatchSeats,
// the rule the service applies again, so the two layers cannot disagree on who
// runs a batch's seats.
const BatchSeatManager access.AccessRuleType = "batch_seat_manager"

// registerBatchSeatEnforcer wires BatchSeatManager to the database. Called
// where the batch routes are mounted, as the terminal module wires its own.
func registerBatchSeatEnforcer(db *gorm.DB) {
	access.RegisterAccessEnforcer(BatchSeatManager, func(ctx *gin.Context, _ access.AccessRule, userID string, _ []string) bool {
		if managesBatchSeats(db, ctx.Param("id"), userID) {
			return true
		}
		ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error":  "Access denied",
			"detail": "Only the purchaser or a manager of the batch's organization can manage its seats",
		})
		return false
	})
}

// managesBatchSeats loads the batch named by batchID; an unknown or malformed
// id is refused like a batch the caller does not run.
func managesBatchSeats(db *gorm.DB, batchID, userID string) bool {
	var batch models.SubscriptionBatch
	if err := db.First(&batch, "id = ?", batchID).Error; err != nil {
		return false
	}
	allowed, err := services.CanManageBatchSeats(db, &batch, userID)
	return err == nil && allowed
}
