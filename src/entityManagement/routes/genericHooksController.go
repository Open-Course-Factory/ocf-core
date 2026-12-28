package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type GenericHooksController struct{}

func NewGenericHooksController() *GenericHooksController {
	return &GenericHooksController{}
}

// List Hooks godoc
//
//	@Summary		Lister tous les hooks
//	@Description	Retourne la liste de tous les hooks enregistrés (admin seulement)
//	@Tags			hooks
//	@Accept			json
//	@Produce		json
//	@Security		Bearer
//	@Success		200	{object}	map[string]any
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Router			/hooks [get]
func (hc *GenericHooksController) ListHooks(ctx *gin.Context) {
	// Pour l'instant, retourner des infos basiques
	// Dans une vraie implémentation, on ajouterait une méthode GetAllHooks au registre
	hooksInfo := map[string]any{
		"registered_hooks": []map[string]any{
			{
				"name":        "stripe_subscription_plan_sync",
				"entity":      "SubscriptionPlan",
				"types":       []string{"after_create", "after_update", "after_delete"},
				"enabled":     true,
				"description": "Synchronizes SubscriptionPlan with Stripe",
			},
			{
				"name":        "usage_metrics_notifications",
				"entity":      "UsageMetrics",
				"types":       []string{"after_create", "after_update"},
				"enabled":     true,
				"description": "Sends notifications when usage limits are reached",
			},
		},
		"total_hooks": 2,
	}

	ctx.JSON(http.StatusOK, hooksInfo)
}
