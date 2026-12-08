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
	userController "soli/formations/src/auth/routes/usersRoutes"
	emailServices "soli/formations/src/email/services"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/services"
)

// NewChallengeMailer is the mailer the actions send with; tests replace it.
var NewChallengeMailer = func(db *gorm.DB) services.ChallengeMailer { return emailServices.NewEmailServiceWithDB(db) }

type controller struct {
	db *gorm.DB
}

// subscriptions is built per request, so that the mailer is the one of the moment.
func (c *controller) subscriptions() *services.ChallengeSubscriptions {
	return services.NewChallengeSubscriptions(c.db, NewChallengeMailer(c.db))
}

// PreviewHandler serves GET /challenges/:id/weekly-mail-preview.
func PreviewHandler(db *gorm.DB) gin.HandlerFunc { return (&controller{db: db}).Preview }

// TestHandler serves POST /challenges/:id/weekly-mail-test.
func TestHandler(db *gorm.DB) gin.HandlerFunc { return (&controller{db: db}).Test }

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
	subject, html, err := c.subscriptions().WeeklyMailPreview(id, ctx.Query("lang"))
	if respondMailError(ctx, err) {
		return
	}
	ctx.JSON(http.StatusOK, dto.ChallengeMailPreviewOutput{Subject: subject, HTML: html})
}

// Test godoc
// @Summary Mail a challenge's weekly mail to myself
// @Description Sends the weekly mail preview in lang to the calling administrator's own address. Nothing is recorded; the mailing list is untouched. Admin only.
// @Tags challenges
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Challenge ID"
// @Param body body dto.ChallengeMailTestInput true "fr or en"
// @Success 200 {object} dto.ChallengeMailTestOutput
// @Failure 400 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 409 {object} errors.APIError "The caller's account has no e-mail address"
// @Router /challenges/{id}/weekly-mail-test [post]
func (c *controller) Test(ctx *gin.Context) {
	id, ok := challengeID(ctx)
	if !ok {
		return
	}
	var input dto.ChallengeMailTestInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, services.ErrUnknownMailLang.Error())
		return
	}
	to, ok := callerEmail(ctx)
	if !ok {
		return
	}
	if respondMailError(ctx, c.subscriptions().MailWeeklyMailPreview(id, input.Lang, to)) {
		return
	}
	ctx.JSON(http.StatusOK, dto.ChallengeMailTestOutput{SentTo: to})
}

// callerEmail is the authenticated caller's address, from Casdoor. On failure
// it has answered the request, and reports false.
func callerEmail(ctx *gin.Context) (string, bool) {
	user, err := userController.LookupCasdoorUser(ctx.GetString("userId"))
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read your account")
		return "", false
	}
	if user == nil || user.Email == "" {
		errors.Respond(ctx, http.StatusConflict, "Your account has no e-mail address")
		return "", false
	}
	return user.Email, true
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
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to render or send the weekly mail")
	}
	return true
}
