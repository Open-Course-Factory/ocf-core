// Package challengeMailRoutes serves the Challenge entity's mail actions. Its
// own package: the registration that mounts them cannot import scenarioController,
// which imports the registration.
package challengeMailRoutes

import (
	stderrors "errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"soli/formations/src/auth/errors"
	emailServices "soli/formations/src/email/services"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/services"
)

type controller struct {
	subscriptions *services.ChallengeSubscriptions
}

func newController(db *gorm.DB) *controller {
	return &controller{subscriptions: services.NewChallengeSubscriptions(db, emailServices.NewEmailServiceWithDB(db))}
}

// PreviewHandler serves GET /challenges/:id/weekly-mail-preview.
func PreviewHandler(db *gorm.DB) gin.HandlerFunc { return newController(db).Preview }

// Preview godoc
// @Summary Preview a challenge's weekly mail
// @Description The weekly mail of this challenge as a subscriber in lang gets it; its personal links carry a placeholder token. Admin only.
// @Tags challenges
// @Produce json
// @Security BearerAuth
// @Param id path string true "Challenge ID"
// @Param lang query string true "fr or en"
// @Success 200 {object} dto.ChallengeMailPreviewOutput
// @Failure 400 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /challenges/{id}/weekly-mail-preview [get]
func (c *controller) Preview(ctx *gin.Context) {
	id, ok := challengeID(ctx)
	if !ok {
		return
	}
	subject, html, err := c.subscriptions.WeeklyMailPreview(id, ctx.Query("lang"))
	if respondMailError(ctx, err) {
		return
	}
	ctx.JSON(http.StatusOK, dto.ChallengeMailPreviewOutput{Subject: subject, HTML: html})
}

func challengeID(ctx *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid challenge ID")
		return uuid.Nil, false
	}
	return id, true
}

// respondMailError answers err, if any, and reports whether it did.
func respondMailError(ctx *gin.Context, err error) bool {
	switch {
	case err == nil:
		return false
	case stderrors.Is(err, services.ErrUnknownMailLang):
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
	case stderrors.Is(err, gorm.ErrRecordNotFound):
		errors.Respond(ctx, http.StatusNotFound, "Challenge not found")
	default:
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to render the weekly mail")
	}
	return true
}
