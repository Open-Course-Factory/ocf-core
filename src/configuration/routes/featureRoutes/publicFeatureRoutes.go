package featureRoutes

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"soli/formations/src/configuration/repositories"
)

func PublicFeatureRoutes(router *gin.RouterGroup, db *gorm.DB) {
	MountPublicFeatureRoutes(router, NewPublicFeatureController(repositories.NewFeatureRepository(db)))
}

// MountPublicFeatureRoutes mounts without AuthManagement: the public help
// reads the flags before anyone signs in. Not /features/public, which would
// sit next to the generic /features/:id.
func MountPublicFeatureRoutes(router *gin.RouterGroup, controller *PublicFeatureController) {
	router.GET("/public-features", controller.GetPublicFeatures)
}
