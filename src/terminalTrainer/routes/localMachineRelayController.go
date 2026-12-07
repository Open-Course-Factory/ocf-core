package terminalController

import (
	"net/http"

	auth "soli/formations/src/auth"
	"soli/formations/src/auth/errors"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// LocalMachineRelayController serves what the relays of local machines need
// from the platform: the key their tokens are signed with.
type LocalMachineRelayController struct {
	db *gorm.DB
}

func NewLocalMachineRelayController(db *gorm.DB) *LocalMachineRelayController {
	return &LocalMachineRelayController{db: db}
}

// LocalMachineRelayRoutes mounts the relay routes next to the generic
// /local-machine-relays entity routes.
func LocalMachineRelayRoutes(router *gin.RouterGroup, db *gorm.DB) {
	controller := NewLocalMachineRelayController(db)
	routes := router.Group("/local-machine-relays")
	routes.GET("/public-key", auth.NewAuthMiddleware(db).AuthManagement(), controller.PublicKey)
}

// PublicKey godoc
//
//	@Summary		Relay token public key
//	@Description	The Ed25519 public key, base64, that local machine relays verify their tokens with (their RELAY_CORE_PUBLIC_KEY). 404 when the platform has no signing key: relays are off. Platform operators only.
//	@Tags			local-machine-relays
//	@Produce		json
//	@Success		200	{object}	map[string]string
//	@Failure		404	{object}	errors.APIError
//	@Router			/local-machine-relays/public-key [get]
//	@Security		BearerAuth
func (c *LocalMachineRelayController) PublicKey(ctx *gin.Context) {
	key, ok := terminalServices.LocalMachineRelayPublicKey()
	if !ok {
		errors.Respond(ctx, http.StatusNotFound, "No relay signing key is configured: local machines have no internet")
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"public_key": key})
}
