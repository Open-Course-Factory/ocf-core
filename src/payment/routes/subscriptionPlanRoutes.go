// src/payment/routes/subscriptionPlanRoutes.go
package paymentController

import (
	"github.com/gin-gonic/gin"

	auth "soli/formations/src/auth"

	"gorm.io/gorm"
)

// SubscriptionPlanRoutes définit les routes personnalisées pour les plans d'abonnement
// Les routes CRUD standards sont gérées automatiquement par le système d'entity management
func SubscriptionPlanRoutes(router *gin.RouterGroup, db *gorm.DB) {
	subscriptionController := NewSubscriptionController(db)
	authMiddleware := auth.NewAuthMiddleware(db)

	planRoutes := router.Group("/subscription-plans")

	// Pricing preview: public, but it identifies the caller when a token is
	// present, because which plans it may price depends on who asks (#731).
	planRoutes.GET("/pricing-preview", authMiddleware.IdentifyIfPresent(), subscriptionController.GetPricingPreview)
	// Prospective ladders are an admin authoring tool, unlike the GET above which
	// prices a published plan for anyone considering it.
	planRoutes.POST("/pricing-preview", authMiddleware.AuthManagement(), subscriptionController.PreviewProspectivePricing)
	planRoutes.POST("/seat-pricing-check", authMiddleware.AuthManagement(), subscriptionController.CheckSeatPricingCoherence)

	// Plan health report (admin seulement) — déclaré avant les routes CRUD
	// génériques /:id pour que le segment statique gagne.
	planRoutes.GET("/health", authMiddleware.AuthManagement(), subscriptionController.GetPlanHealth)

	// Routes de synchronisation Stripe (admin seulement)
	planRoutes.POST("/:id/sync-stripe", authMiddleware.AuthManagement(), subscriptionController.SyncSubscriptionPlanWithStripe)
	planRoutes.POST("/sync-stripe", authMiddleware.AuthManagement(), subscriptionController.SyncAllSubscriptionPlansWithStripe)
	planRoutes.POST("/sync-stripe/mirror", authMiddleware.AuthManagement(), subscriptionController.MirrorSubscriptionPlansToStripe)
	planRoutes.POST("/import-stripe", authMiddleware.AuthManagement(), subscriptionController.ImportPlansFromStripe)
}
