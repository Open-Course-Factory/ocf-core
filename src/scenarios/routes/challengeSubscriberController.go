package scenarioController

import (
	stderrors "errors"
	"log/slog"
	"net/http"
	"time"

	"soli/formations/src/auth/errors"
	emailServices "soli/formations/src/email/services"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/services"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// challengeSubscriberController serves the public challenges' mailing list.
// Its routes are public: the link token mailed to an address is the only
// credential, and the sign-up answers the same whatever the address.
type challengeSubscriberController struct {
	db            *gorm.DB
	subscriptions *services.ChallengeSubscriptions
	signUps       *startsPerAddress
}

func newChallengeSubscriberController(db *gorm.DB) *challengeSubscriberController {
	return &challengeSubscriberController{
		db:            db,
		subscriptions: services.NewChallengeSubscriptions(db, emailServices.NewEmailServiceWithDB(db)),
		signUps:       &startsPerAddress{starts: map[string][]time.Time{}},
	}
}

// Subscribe godoc
// @Summary Sign up to the public challenges' mailing list
// @Description Mails a confirmation link (double opt-in). With run_token, the guest token of a completed run, the confirmation also keeps that run's time. Answers 202 pending whatever the address, so it tells nothing about who is signed up.
// @Tags public
// @Accept json
// @Produce json
// @Param body body dto.ChallengeSubscribeInput true "Sign-up"
// @Success 202 {object} dto.ChallengeSubscribeOutput
// @Failure 400 {object} errors.APIError
// @Failure 429 {object} errors.APIError
// @Failure 503 {object} errors.APIError
// @Router /public/challenge-subscribers [post]
func (c *challengeSubscriberController) Subscribe(ctx *gin.Context) {
	if !services.ChallengeLinksEnabled() {
		errors.Respond(ctx, http.StatusServiceUnavailable, "Sign-ups are closed")
		return
	}
	var input dto.ChallengeSubscribeInput
	limitPublicBody(ctx)
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "A valid email and lang fr or en are required")
		return
	}
	_, settings := services.ReadGuestChallenges(c.db)
	if !c.signUps.allow(startAddressKey(ctx.ClientIP()), settings.SubscribesPerIPPer10Min, time.Now()) {
		errors.Respond(ctx, http.StatusTooManyRequests, "Too many sign-ups from this address. Try again in a few minutes.")
		return
	}
	err := c.subscriptions.Subscribe(input.Email, input.Lang, input.RunToken)
	switch {
	case stderrors.Is(err, services.ErrInvalidSubscription), stderrors.Is(err, services.ErrInvalidRunToken):
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
	case err != nil:
		slog.Error("challenge sign-up failed", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to sign up")
	default:
		ctx.JSON(http.StatusAccepted, dto.ChallengeSubscribeOutput{Status: "pending"})
	}
}

// ConfirmSubscriber godoc
// @Summary Confirm a mailing-list address
// @Description Confirms the address the mailed token names, and keeps the time of the run waiting on it. result_kept names that challenge, null when none.
// @Tags public
// @Accept json
// @Produce json
// @Param body body dto.ChallengeSubscriberTokenInput true "Link token"
// @Success 200 {object} dto.ChallengeSubscriberConfirmOutput
// @Failure 404 {object} errors.APIError
// @Router /public/challenge-subscribers/confirm [post]
func (c *challengeSubscriberController) ConfirmSubscriber(ctx *gin.Context) {
	var input dto.ChallengeSubscriberTokenInput
	limitPublicBody(ctx)
	_ = ctx.ShouldBindJSON(&input)
	out, err := c.subscriptions.Confirm(input.Token)
	if c.respondSubscriberError(ctx, err) {
		return
	}
	ctx.JSON(http.StatusOK, out)
}

// UnsubscribeSubscriber godoc
// @Summary Leave the mailing list
// @Description Deletes the address the mailed token names, and every time it kept.
// @Tags public
// @Accept json
// @Produce json
// @Param body body dto.ChallengeSubscriberTokenInput true "Link token"
// @Success 200 {object} dto.ChallengeSubscribeOutput
// @Failure 404 {object} errors.APIError
// @Router /public/challenge-subscribers/unsubscribe [post]
func (c *challengeSubscriberController) UnsubscribeSubscriber(ctx *gin.Context) {
	var input dto.ChallengeSubscriberTokenInput
	limitPublicBody(ctx)
	_ = ctx.ShouldBindJSON(&input)
	if c.respondSubscriberError(ctx, c.subscriptions.Unsubscribe(input.Token)) {
		return
	}
	ctx.JSON(http.StatusOK, dto.ChallengeSubscribeOutput{Status: "unsubscribed"})
}

// OneClickUnsubscribe godoc
// @Summary Leave the mailing list in one click (RFC 8058)
// @Description What a mail client posts to the List-Unsubscribe link: the token in the query, a form body it ignores. Answers 200 whether or not the address was still there.
// @Tags public
// @Accept x-www-form-urlencoded
// @Param t query string true "Link token"
// @Success 200
// @Router /public/challenge-subscribers/one-click [post]
func (c *challengeSubscriberController) OneClickUnsubscribe(ctx *gin.Context) {
	err := c.subscriptions.Unsubscribe(ctx.Query("t"))
	if err != nil && !stderrors.Is(err, services.ErrSubscriberNotFound) {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to unsubscribe")
		return
	}
	ctx.Status(http.StatusOK)
}

// ListSubscriberResults godoc
// @Summary The times a subscriber kept
// @Description The kept results of the address the mailed token names, newest first. A POST, because the global middleware strips ?token= from every URL.
// @Tags public
// @Accept json
// @Produce json
// @Param body body dto.ChallengeSubscriberTokenInput true "Link token"
// @Success 200 {object} dto.ChallengeSubscriberResultsOutput
// @Failure 404 {object} errors.APIError
// @Router /public/challenge-subscribers/results [post]
func (c *challengeSubscriberController) ListSubscriberResults(ctx *gin.Context) {
	var input dto.ChallengeSubscriberTokenInput
	limitPublicBody(ctx)
	_ = ctx.ShouldBindJSON(&input)
	out, err := c.subscriptions.Results(input.Token)
	if c.respondSubscriberError(ctx, err) {
		return
	}
	ctx.Header("Cache-Control", "no-store")
	ctx.JSON(http.StatusOK, out)
}

// respondSubscriberError answers a failed token route, and reports whether it did.
func (c *challengeSubscriberController) respondSubscriberError(ctx *gin.Context, err error) bool {
	switch {
	case err == nil:
		return false
	case stderrors.Is(err, services.ErrSubscriberNotFound):
		errors.Respond(ctx, http.StatusNotFound, "This link no longer works")
	default:
		slog.Error("challenge subscriber request failed", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Request failed")
	}
	return true
}
