package terminalController

import (
	stderrors "errors"
	"net/http"
	"strconv"

	auth "soli/formations/src/auth"
	"soli/formations/src/auth/errors"
	"soli/formations/src/terminalTrainer/dto"
	terminalServices "soli/formations/src/terminalTrainer/services"
	"soli/formations/src/utils"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// LocalMachineRelayController serves what the relays of local machines need
// from the platform: the key their tokens are signed with, and the intake of
// their connection logs.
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
	// Pushed by the relays, which hold no user token: the handler checks the
	// relay's own key.
	routes.POST("/logs", controller.PushLogs)
	routes.POST("/:id/key", auth.NewAuthMiddleware(db).AuthManagement(), controller.RotateKey)
}

// RotateKey godoc
//
//	@Summary		Rotate a relay's key
//	@Description	Gives the relay a new key, shown only in this answer. The old key stops working at once: the relay must be restarted with the new one. Platform operators only.
//	@Tags			local-machine-relays
//	@Produce		json
//	@Param			id	path		string	true	"Relay ID"
//	@Success		200	{object}	map[string]string
//	@Failure		404	{object}	errors.APIError
//	@Router			/local-machine-relays/{id}/key [post]
//	@Security		BearerAuth
func (c *LocalMachineRelayController) RotateKey(ctx *gin.Context) {
	relayID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Unknown relay")
		return
	}
	key, err := terminalServices.RotateLocalMachineRelayKey(c.db, relayID)
	if stderrors.Is(err, terminalServices.ErrUnknownLocalMachineRelay) {
		errors.Respond(ctx, http.StatusNotFound, "Unknown relay")
		return
	}
	if err != nil {
		utils.Error("relay key rotation: %v", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Could not rotate the relay key")
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"key": key})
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

// maxRelayLogPushBytes bounds a push body: a thousand records of a few hundred
// bytes each, with room to spare.
const maxRelayLogPushBytes = 4 << 20

// PushLogs godoc
//
//	@Summary		Push relay connection logs
//	@Description	A local machine relay pushes the connections it closed or refused, authenticated by its own key (X-Relay-Key), at most 1000 records at a time. The answer lists the active terminals the relay must close: ended, unknown, or with their network cut. A push without records is the relay's check at a connection: 503 when core cannot read the terminals, and the relay refuses the connection.
//	@Tags			local-machine-relays
//	@Accept			json
//	@Produce		json
//	@Param			X-Relay-Key	header		string							true	"The relay's key, shown once when it was created"
//	@Param			body		body		dto.LocalMachineRelayLogPush	true	"Connection records and the relay's active terminals"
//	@Success		200			{object}	dto.LocalMachineRelayLogAnswer
//	@Failure		400			{object}	errors.APIError
//	@Failure		401			{object}	errors.APIError
//	@Failure		413			{object}	errors.APIError
//	@Failure		503			{object}	errors.APIError
//	@Router			/local-machine-relays/logs [post]
func (c *LocalMachineRelayController) PushLogs(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxRelayLogPushBytes)
	var push dto.LocalMachineRelayLogPush
	if err := ctx.ShouldBindJSON(&push); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid log push: "+err.Error())
		return
	}
	if len(push.Records) > terminalServices.MaxLocalMachineRelayLogRecords {
		errors.Respond(ctx, http.StatusRequestEntityTooLarge, "At most "+strconv.Itoa(terminalServices.MaxLocalMachineRelayLogRecords)+" records per push")
		return
	}
	relay, err := terminalServices.LocalMachineRelayByKey(c.db, ctx.GetHeader("X-Relay-Key"))
	if err != nil {
		errors.Respond(ctx, http.StatusUnauthorized, "Unknown relay key")
		return
	}
	if err := terminalServices.RecordLocalMachineRelayConnections(c.db, relay, push); err != nil {
		utils.Error("relay log push: %v", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Could not store the connection records")
		return
	}
	ended, err := terminalServices.EndedLocalMachines(c.db, push.ActiveTerminals)
	// A push with records closes nothing on a failed read: they are stored,
	// and an error would make the relay push them again; the next push asks
	// again. A push without any is the relay's check at a connection, which
	// it refuses unless core answers.
	if err != nil && len(push.Records) == 0 {
		utils.Error("relay connection check: %v", err)
		errors.Respond(ctx, http.StatusServiceUnavailable, "Cannot tell which machines may use the relay right now")
		return
	}
	if err != nil {
		utils.Error("relay log push: %v", err)
	}
	ctx.JSON(http.StatusOK, dto.LocalMachineRelayLogAnswer{EndedTerminals: ended})
}
