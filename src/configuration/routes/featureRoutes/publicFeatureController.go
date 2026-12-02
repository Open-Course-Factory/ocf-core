package featureRoutes

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"soli/formations/src/configuration/dto"
	"soli/formations/src/configuration/repositories"
)

type PublicFeatureController struct {
	features repositories.FeatureRepository
}

func NewPublicFeatureController(features repositories.FeatureRepository) *PublicFeatureController {
	return &PublicFeatureController{features: features}
}

// GetPublicFeatures godoc
// @Summary Get the feature flags as a visitor who is not signed in sees them
// @Description Every flag, on only when an administrator enabled it and opened it to the public.
// @Tags features
// @Produce json
// @Success 200 {array} dto.PublicFeatureOutput
// @Failure 500 {object} map[string]string
// @Router /api/v1/public-features [get]
func (c *PublicFeatureController) GetPublicFeatures(ctx *gin.Context) {
	features, err := c.features.GetAllFeatures()
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "Unable to load features"})
		return
	}
	out := make([]dto.PublicFeatureOutput, 0, len(features))
	for _, f := range features {
		out = append(out, dto.PublicFeatureOutput{Key: f.Key, Enabled: f.Enabled && f.Public})
	}
	ctx.JSON(http.StatusOK, out)
}
