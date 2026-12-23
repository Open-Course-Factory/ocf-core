package scenarioController

import (
	stderrors "errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/errors"
	config "soli/formations/src/configuration"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// challengeController serves the public challenges: anyone reads the published
// ones, and a visitor without an account starts a run of one on a machine in
// their browser, under a guest token naming that run.
type challengeController struct {
	db     *gorm.DB
	launch *scenarioLaunchController
	starts *startsPerAddress
	events *startsPerAddress
	avail  availabilityMemo
	// pictures are the preview pictures drawn lately, by what they show.
	pictures pictureCache
}

func newChallengeController(db *gorm.DB, launch *scenarioLaunchController) *challengeController {
	return &challengeController{db: db, launch: launch, starts: &startsPerAddress{starts: map[string][]time.Time{}},
		events: &startsPerAddress{starts: map[string][]time.Time{}}}
}

// guestRetryAfterSeconds is what a full or closed platform tells a visitor to wait.
const guestRetryAfterSeconds = 60

// eventsPerAddressPer10Min is generous: a visitor reports a handful of events
// per challenge, the limit only stops a script from filling the table.
const eventsPerAddressPer10Min = 60

// guestPlan is the plan of every guest run: a machine in the browser, nothing else.
var guestPlan = paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesByAccountDefault}

// publicSiteOrigins may read the public GETs: the marketing site lists the
// challenges. Not added to the platform's CORS origins, which would also let
// it open the platform's WebSockets.
var publicSiteOrigins = []string{"https://www.labinux.com", "https://labinux.com"}

func allowPublicSiteOrigins(ctx *gin.Context) {
	if origin := ctx.GetHeader("Origin"); slices.Contains(publicSiteOrigins, origin) {
		ctx.Header("Access-Control-Allow-Origin", origin)
		ctx.Header("Vary", "Origin")
	}
	ctx.Next()
}

// ListChallenges godoc
// @Summary List the published challenges
// @Description Published challenges, newest first, and when the next one is published (null when none is scheduled). No sign-in needed.
// @Tags public
// @Produce json
// @Success 200 {object} dto.PublicChallengeListOutput
// @Router /public/challenges [get]
func (c *challengeController) ListChallenges(ctx *gin.Context) {
	now := time.Now()
	var challenges []models.Challenge
	if err := c.db.Omit("card_background").Scopes(services.PublishedChallenges(now)).Order("publish_at DESC").Find(&challenges).Error; err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to list the challenges")
		return
	}
	levels, err := c.levelFacts(challenges)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to list the challenges")
		return
	}
	solved, err := services.SolvedCounts(c.db)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to list the challenges")
		return
	}
	out := dto.PublicChallengeListOutput{Challenges: make([]dto.PublicChallengeOutput, 0, len(challenges))}
	for i := range challenges {
		challenge := publicChallenge(&challenges[i], levels)
		challenge.SolvedCount = solved[challenges[i].Number]
		out.Challenges = append(out.Challenges, challenge)
	}
	var next models.Challenge
	if err := c.db.Scopes(services.ScheduledChallenges(now)).Order("publish_at ASC").Limit(1).Find(&next).Error; err == nil && next.ID != uuid.Nil {
		out.NextPublishAt = &next.PublishAt
	}
	ctx.Header("Cache-Control", "public, max-age=60")
	ctx.JSON(http.StatusOK, out)
}

// GetChallenge godoc
// @Summary Get a published challenge
// @Description A published challenge by its number, with its levels (discovery, then expert when it has one). No sign-in needed; a platform administrator also reads one not out yet, its preview.
// @Tags public
// @Produce json
// @Param number path int true "Challenge number"
// @Param r query string false "A shared result (result_share): returned as shared_result when its signature holds"
// @Success 200 {object} dto.PublicChallengeOutput
// @Failure 404 {object} errors.APIError
// @Router /public/challenges/{number} [get]
func (c *challengeController) GetChallenge(ctx *gin.Context) {
	challenge, ok := c.previewableChallenge(ctx)
	if !ok {
		return
	}
	levels, err := c.levelFacts([]models.Challenge{*challenge})
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the challenge")
		return
	}
	out := publicChallenge(challenge, levels)
	if result, ok := services.VerifiedChallengeResult(challenge, ctx.Query("r")); ok {
		out.SharedResult = &dto.SharedChallengeResult{Seconds: result.Seconds, Hints: result.Hints, Level: result.Level}
	}
	cacheControl := "public, max-age=60"
	if !services.ChallengePublished(challenge, time.Now()) {
		// A preview: a shared cache must not hand it to visitors.
		cacheControl = "private, no-store"
	}
	ctx.Header("Cache-Control", cacheControl)
	ctx.JSON(http.StatusOK, out)
}

// GetAvailability godoc
// @Summary Whether a visitor can start a challenge now
// @Description state is open, busy, full or closed; free and cap count guest runs. No sign-in needed.
// @Tags public
// @Produce json
// @Success 200 {object} dto.GuestAvailabilityOutput
// @Router /public/availability [get]
func (c *challengeController) GetAvailability(ctx *gin.Context) {
	ctx.Header("Cache-Control", "public, max-age=10")
	ctx.JSON(http.StatusOK, c.avail.get(time.Now(), func() dto.GuestAvailabilityOutput { return guestAvailability(c.db) }))
}

// StartChallenge godoc
// @Summary Start a challenge without an account
// @Description Starts a run of a published challenge on a machine in the visitor's browser, and returns the guest token that reaches that run only. A platform administrator may also start a challenge not out yet: a preview, which counts in no statistic and keeps no result.
// @Tags public
// @Produce json
// @Accept json
// @Param number path int true "Challenge number"
// @Param body body dto.GuestStartInput false "Device, language and level (discovery when empty)"
// @Success 201 {object} dto.GuestStartOutput
// @Failure 400 {object} errors.APIError "Unknown level, or expert on a challenge without one; not charged to the address"
// @Failure 404 {object} errors.APIError
// @Failure 409 {object} errors.APIError
// @Failure 429 {object} errors.APIError
// @Failure 503 {object} dto.GuestAvailabilityOutput
// @Router /public/challenges/{number}/start [post]
func (c *challengeController) StartChallenge(ctx *gin.Context) {
	if origin := ctx.GetHeader("Origin"); origin != "" && !config.IsOriginAllowed(origin) {
		errors.Respond(ctx, http.StatusForbidden, "Challenges start from the platform's own pages")
		return
	}
	start := startInput(ctx)
	device := services.ChallengeDevice(start.Device)
	open, settings := services.ReadGuestChallenges(c.db)
	// Charged before anything is counted: a closed or full platform's
	// refusals write an event each, so they cost the address a start too.
	address := startAddressKey(ctx.ClientIP())
	if !c.starts.allow(address, settings.PerIPPer10Min, time.Now()) {
		errors.Respond(ctx, http.StatusTooManyRequests, "Too many challenges started from this address. Try again in a few minutes.")
		return
	}
	if !open {
		c.countRefusedStart(ctx, device, start.Level)
		respondGuestsRefused(ctx, "closed")
		return
	}
	if c.startGuestRun(ctx, settings, device, start) == startNotCharged {
		c.starts.refund(address)
	}
}

// startOutcome says whether a start attempt costs the address one of its starts.
type startOutcome bool

const (
	startCharged    startOutcome = true
	startNotCharged startOutcome = false
)

// startInput is the start's optional body: no body counts as an unknown
// device and the challenge's own language.
func startInput(ctx *gin.Context) dto.GuestStartInput {
	var input dto.GuestStartInput
	limitPublicBody(ctx)
	_ = ctx.ShouldBindJSON(&input)
	return input
}

// publicBodyMaxBytes caps what a public challenge route reads: its bodies
// hold a few short words, at most an address and a guest token.
const publicBodyMaxBytes = 4096

// limitPublicBody makes a longer body fail to decode instead of filling memory.
func limitPublicBody(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, publicBodyMaxBytes)
}

// countRefusedStart counts a start refused while guests are closed, for a
// published challenge only: an unknown number is not a refused visitor. A
// level the challenge does not have is counted without one.
func (c *challengeController) countRefusedStart(ctx *gin.Context, device, level string) {
	number, err := strconv.Atoi(ctx.Param("number"))
	if err != nil {
		return
	}
	var challenge models.Challenge
	if err := c.db.Scopes(services.PublishedChallenges(time.Now())).Where("number = ?", number).First(&challenge).Error; err != nil {
		return
	}
	counted := ""
	if scenarioID, ok := challenge.LevelScenarioID(level); ok {
		counted = challenge.LevelOf(scenarioID)
	}
	services.RecordChallengeEvent(c.db, number, services.ChallengeEventFull, "", device, counted)
}

// startGuestRun starts the run, or answers why it cannot. A run started, or a
// full platform's refusal (which writes an event), is charged to the address;
// any other failure is not.
func (c *challengeController) startGuestRun(ctx *gin.Context, settings services.GuestChallengeSettings, device string, start dto.GuestStartInput) startOutcome {
	challenge, ok := c.previewableChallenge(ctx)
	if !ok {
		return startNotCharged
	}
	preview := !services.ChallengePublished(challenge, time.Now())
	scenarioID, ok := challenge.LevelScenarioID(start.Level)
	if !ok {
		errors.Respond(ctx, http.StatusBadRequest, "This challenge has no such level")
		return startNotCharged
	}
	level := challenge.LevelOf(scenarioID)
	scenario, ok := c.browserScenario(ctx, scenarioID)
	if !ok {
		return startNotCharged
	}

	guestID := casdoor.GuestUserIDPrefix + uuid.NewString()
	locale := c.offeredLocale(scenario.ID, start.Locale)
	terminal, err := c.startGuestMachines(guestID, scenario, locale, settings)
	if stderrors.Is(err, terminalServices.ErrGuestMachinesFull) {
		if !preview {
			services.RecordChallengeEvent(c.db, challenge.Number, services.ChallengeEventFull, "", device, level)
		}
		respondGuestsRefused(ctx, "full")
		return startCharged
	}
	if err != nil {
		slog.Error("failed to start a guest's machines", "scenario", scenario.Name, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to start the challenge")
		return startNotCharged
	}
	session, err := c.launch.sessionService.StartScenario(guestID, scenario.ID, terminal.SessionID, locale)
	if err == nil {
		err = c.db.Model(session).Updates(guestRunMarks(challenge.Number, device, preview)).Error
	}
	if err != nil {
		slog.Error("failed to start a guest run", "scenario", scenario.Name, "err", err)
		if delErr := c.launch.terminalService.DeleteSession(terminal.SessionID); delErr != nil {
			slog.Warn("failed to end the machine of a failed guest run", "terminal_session_id", terminal.SessionID, "err", delErr)
		}
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to start the challenge")
		return startNotCharged
	}
	token, err := casdoor.IssueGuestToken(guestID, session.ID.String(), terminal.ExpiresAt)
	if err != nil {
		slog.Error("failed to sign a guest token", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to start the challenge")
		return startNotCharged
	}
	if !preview {
		services.RecordChallengeEvent(c.db, challenge.Number, services.ChallengeEventStart, "", device, level)
	}
	ctx.JSON(http.StatusCreated, dto.GuestStartOutput{SessionID: session.ID.String(), Token: token, ExpiresAt: terminal.ExpiresAt})
	return startCharged
}

// startGuestMachines starts the machines of guestID's run of scenario in
// their browser, every machine of a lab run (as browserRuntime starts a
// learner's) or its lone one, and answers its main machine.
func (c *challengeController) startGuestMachines(guestID string, scenario *models.Scenario, locale string, settings services.GuestChallengeSettings) (*terminalModels.Terminal, error) {
	ttl := time.Duration(settings.TTLMinutes) * time.Minute
	main := services.LocalProvisioning(*scenario)
	if services.IsLabRun(scenario) {
		run, err := c.launch.provisioningService.BrowserLabRunInput(scenario, main, guestID, locale, nil, nil)
		if err != nil {
			return nil, fmt.Errorf("compose the guest's lab run: %w", err)
		}
		return terminalServices.StartGuestLocalLabRun(c.db, guestID, run, ttl, settings.Cap)
	}
	input, err := main.ComposedSessionInput(c.db, guestID, scenario, "", nil, nil)
	if err != nil {
		return nil, fmt.Errorf("compose the guest's machine: %w", err)
	}
	input.Name = "challenge-" + input.Name
	input.TemplateBuild = services.BuildForRun(c.db, scenario, locale, input.Backend)
	return terminalServices.StartGuestLocalSession(c.db, guestID, input, ttl, settings.Cap)
}

// guestRunMarks mark a guest's run: a visitor's run of challenge number, its
// ready and finish then counted with device; or an administrator's preview of
// a challenge not out yet, which counts nothing and keeps no result.
func guestRunMarks(number int, device string, preview bool) map[string]any {
	if preview {
		return map[string]any{"is_preview": true}
	}
	return map[string]any{"challenge_number": number, "challenge_device": device}
}

// offeredLocale is the visitor's language when the challenge offers it in
// full, else "": the challenge's own language. A visitor never gets a refusal
// for a language, only the challenge as it was written.
func (c *challengeController) offeredLocale(scenarioID uuid.UUID, locale string) string {
	launchable, err := services.LaunchableLocales(c.db, scenarioID)
	if err != nil || !slices.Contains(launchable, locale) {
		return ""
	}
	return locale
}

// RecordEvent counts what only the visitor's browser sees: a view, a refusal,
// a share or a click on the trainers' link. Nothing about the visitor is kept.
func (c *challengeController) RecordEvent(ctx *gin.Context) {
	if !c.events.allow(startAddressKey(ctx.ClientIP()), eventsPerAddressPer10Min, time.Now()) {
		errors.Respond(ctx, http.StatusTooManyRequests, "Too many events from this address")
		return
	}
	var input dto.ChallengeEventInput
	limitPublicBody(ctx)
	if err := ctx.ShouldBindJSON(&input); err != nil || !services.IsBrowserChallengeEvent(input.Event, input.Detail, input.Device) {
		errors.Respond(ctx, http.StatusBadRequest, "Unknown event, detail or device")
		return
	}
	challenge, ok := c.publishedChallenge(ctx)
	if !ok {
		return
	}
	services.RecordChallengeEvent(c.db, challenge.Number, input.Event, input.Detail, input.Device, "")
	ctx.Status(http.StatusNoContent)
}

// GetStats godoc
// @Summary Every public challenge's anonymous counts
// @Description Per device, per view source, refusal reason and share channel, and per level (start, ready, finish). Admin only.
// @Tags challenges
// @Produce json
// @Security BearerAuth
// @Success 200 {object} dto.ChallengeStatsOutput
// @Failure 403 {object} errors.APIError
// @Router /challenge-stats [get]
func (c *challengeController) GetStats(ctx *gin.Context) {
	stats, err := services.ReadChallengeStats(c.db)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the challenge statistics")
		return
	}
	ctx.JSON(http.StatusOK, stats)
}

// GetMailingStatus godoc
// @Summary Whether the challenges' weekly mails can leave
// @Description links_enabled is false while CHALLENGE_LINK_KEY is unset: no mail leaves. interval_minutes is how often the mail job runs, so a challenge's mail leaves within that much of its publish_at. Admin only.
// @Tags challenges
// @Produce json
// @Security BearerAuth
// @Success 200 {object} dto.ChallengeMailingStatusOutput
// @Failure 403 {object} errors.APIError
// @Router /challenges/mailing-status [get]
func (c *challengeController) GetMailingStatus(ctx *gin.Context) {
	ctx.JSON(http.StatusOK, dto.ChallengeMailingStatusOutput{
		LinksEnabled:    services.ChallengeLinksEnabled(),
		IntervalMinutes: int(services.ChallengeWeeklyMailInterval / time.Minute),
	})
}

// GetOpenGraph godoc
// @Summary Open Graph tags of a public page
// @Description The <title> and <meta> tags the front's nginx includes in a shared page: a published challenge's for /challenges/{number}, the platform's for any other path.
// @Tags public
// @Produce html
// @Param path query string true "Page path, e.g. /challenges/6"
// @Param r query string false "A shared result (result_share)"
// @Param lang query string false "The sharer's language: en, else French"
// @Success 200 {string} string
// @Router /public/og [get]
func (c *challengeController) GetOpenGraph(ctx *gin.Context) {
	preview := openGraphPreview{
		title: "Labinux", description: "Des labs Linux et DevOps qui tournent dans votre navigateur.",
		pageURL: services.FrontendBaseURL() + ctx.Query("path"),
	}
	words := services.ShareWordsFor(ctx.Query("lang"))
	if challenge := c.challengeOfPage(ctx.Query("path")); challenge != nil {
		preview = challengePreview(challenge, ctx.Query("r"), words)
	} else if strings.TrimSuffix(ctx.Query("path"), "/") == "/challenges" {
		preview = c.listPreview(words)
	}
	ctx.Header("Cache-Control", "public, max-age=60")
	ctx.Data(http.StatusOK, "text/html; charset=utf-8", []byte(openGraphTags(preview)))
}

type openGraphPreview struct {
	title, description, image, pageURL string
}

// challengeOfPage is the published challenge a /challenges/{number} page shows, nil
// for any other page.
func (c *challengeController) challengeOfPage(page string) *models.Challenge {
	rest, ok := strings.CutPrefix(page, "/challenges/")
	number, err := strconv.Atoi(rest)
	if !ok || err != nil {
		return nil
	}
	var challenge models.Challenge
	if c.db.Omit("card_background").Scopes(services.PublishedChallenges(time.Now())).Where("number = ?", number).First(&challenge).Error != nil {
		return nil
	}
	return &challenge
}

// listPreview is the challenges' list page: the weekly challenge's words, and
// the latest published challenge's picture. With none published, no picture.
func (c *challengeController) listPreview(words services.ShareWords) openGraphPreview {
	query := ""
	if words.Lang != "fr" {
		query = "?lang=" + words.Lang
	}
	preview := openGraphPreview{
		title: words.ListTitle(), description: words.ListHook(),
		pageURL: services.FrontendBaseURL() + "/challenges" + query,
	}
	var latest models.Challenge
	if c.db.Omit("card_background").Scopes(services.PublishedChallenges(time.Now())).Order("number DESC").First(&latest).Error == nil {
		preview.image = challengePreview(&latest, "", words).image
	}
	return preview
}

// challengePreview is the challenge's own card, or the result share carries
// when it is signed, in the sharer's language: a crawler re-reading og:url
// must keep that result and language.
func challengePreview(challenge *models.Challenge, share string, words services.ShareWords) openGraphPreview {
	page := services.FrontendBaseURL() + fmt.Sprintf("/challenges/%d", challenge.Number)
	result, signed := services.VerifiedChallengeResult(challenge, share)
	var params []string
	if signed {
		params = append(params, "r="+url.QueryEscape(share))
	}
	if words.Lang != "fr" {
		params = append(params, "lang="+words.Lang)
	}
	query := ""
	if len(params) > 0 {
		query = "?" + strings.Join(params, "&")
	}
	preview := openGraphPreview{
		title:       fmt.Sprintf("%s · %s · Labinux", words.Kicker(challenge.Number), words.Title(challenge)),
		description: words.Hook(challenge), image: challenge.OgImageURL, pageURL: page + query,
	}
	if preview.image == "" {
		preview.image = page + "/card.png" + query
	}
	if signed {
		preview.title = challengeResultTitle(challenge, result, words)
		preview.image = page + "/result.png" + query
	}
	return preview
}

// GetResultCard godoc
// @Summary Picture of a shared challenge result
// @Description The 1200x630 PNG a shared result's link previews (og:image). Only for a result its run signed; the same link always gives the same picture.
// @Tags public
// @Produce png
// @Param number path int true "Challenge number"
// @Param r query string true "The result, as its run signed it (result_share)"
// @Success 200 {file} binary
// @Failure 404 {object} errors.APIError "Unknown challenge, or a result not signed"
// @Router /public/challenges/{number}/result.png [get]
func (c *challengeController) GetResultCard(ctx *gin.Context) {
	challenge, ok := c.publishedChallenge(ctx)
	if !ok {
		return
	}
	result, ok := services.VerifiedChallengeResult(challenge, ctx.Query("r"))
	if !ok {
		errors.Respond(ctx, http.StatusNotFound, "No such result")
		return
	}
	words := services.ShareWordsFor(ctx.Query("lang"))
	card, err := c.pictures.get(fmt.Sprintf("result:%s:%d:%s:%s", challenge.ID, challenge.UpdatedAt.UnixNano(), words.Lang, ctx.Query("r")), func() ([]byte, error) {
		return services.DrawChallengeResultCard(c.withBackground(challenge), result, words)
	})
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to draw the result")
		return
	}
	ctx.Header("Cache-Control", "public, max-age=86400")
	ctx.Data(http.StatusOK, "image/png", card)
}

// GetChallengeCard godoc
// @Summary Picture of a published challenge
// @Description The 1200x630 PNG a challenge's link previews (og:image) when the challenge has no picture of its own.
// @Tags public
// @Produce png
// @Param number path int true "Challenge number"
// @Success 200 {file} binary
// @Failure 404 {object} errors.APIError
// @Router /public/challenges/{number}/card.png [get]
func (c *challengeController) GetChallengeCard(ctx *gin.Context) {
	challenge, ok := c.publishedChallenge(ctx)
	if !ok {
		return
	}
	words := services.ShareWordsFor(ctx.Query("lang"))
	card, err := c.pictures.get(fmt.Sprintf("card:%s:%d:%s", challenge.ID, challenge.UpdatedAt.UnixNano(), words.Lang), func() ([]byte, error) {
		return services.DrawChallengeCard(c.withBackground(challenge), words)
	})
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to draw the challenge")
		return
	}
	ctx.Header("Cache-Control", "public, max-age=3600")
	ctx.Data(http.StatusOK, "image/png", card)
}

// withBackground loads challenge's theme picture, which the other reads leave
// out. A failed read draws Labinux's billboard instead.
func (c *challengeController) withBackground(challenge *models.Challenge) *models.Challenge {
	var pictures [][]byte
	if err := c.db.Model(&models.Challenge{}).Where("id = ?", challenge.ID).Pluck("card_background", &pictures).Error; err != nil {
		slog.Warn("could not read a challenge's background", "challenge_id", challenge.ID, "err", err)
	} else if len(pictures) == 1 {
		challenge.CardBackground = pictures[0]
	}
	return challenge
}

// PutChallengeBackground godoc
// @Summary Set a challenge's card background
// @Description The theme picture behind the challenge's preview cards and pages: a 1200x630 PNG, sent as the request body. Platform administrators only.
// @Tags challenges
// @Accept png
// @Param id path string true "Challenge ID"
// @Success 204
// @Failure 400 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /challenges/{id}/background [put]
func (c *challengeController) PutChallengeBackground(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, services.ChallengeBackgroundMaxBytes)
	picture, err := io.ReadAll(ctx.Request.Body)
	if err != nil || services.CheckChallengeBackground(picture) != nil {
		errors.Respond(ctx, http.StatusBadRequest, services.ErrInvalidChallengeBackground.Error())
		return
	}
	updated := c.db.Model(&models.Challenge{}).Where("id = ?", ctx.Param("id")).Update("card_background", picture)
	if updated.Error != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to save the background")
		return
	}
	if updated.RowsAffected == 0 {
		errors.Respond(ctx, http.StatusNotFound, "Challenge not found")
		return
	}
	ctx.Status(http.StatusNoContent)
}

// GetChallengeBackground godoc
// @Summary A published challenge's card background
// @Description The theme picture the challenge's pages may show behind them. No sign-in needed.
// @Tags public
// @Produce png
// @Param number path int true "Challenge number"
// @Success 200 {file} binary
// @Failure 404 {object} errors.APIError
// @Router /public/challenges/{number}/background.png [get]
func (c *challengeController) GetChallengeBackground(ctx *gin.Context) {
	challenge, ok := c.publishedChallenge(ctx)
	if !ok {
		return
	}
	if len(c.withBackground(challenge).CardBackground) == 0 {
		errors.Respond(ctx, http.StatusNotFound, "This challenge has no background")
		return
	}
	ctx.Header("Cache-Control", "public, max-age=3600")
	ctx.Data(http.StatusOK, "image/png", challenge.CardBackground)
}

// challengeResultTitle: "Défi #3 · Le disque est plein · 8 min 12, 1 indice",
// "Défi #3 · Expert · …" for the expert level.
func challengeResultTitle(challenge *models.Challenge, result services.ChallengeResult, words services.ShareWords) string {
	return words.LevelKicker(challenge.Number, result.Level) + " · " + words.Title(challenge) + " · " + result.Summary(words)
}

func openGraphTags(preview openGraphPreview) string {
	var b strings.Builder
	meta := func(attr, name, content string) {
		fmt.Fprintf(&b, "<meta %s=\"%s\" content=\"%s\">\n", attr, name, html.EscapeString(content))
	}
	fmt.Fprintf(&b, "<title>%s</title>\n", html.EscapeString(preview.title))
	meta("property", "og:title", preview.title)
	meta("property", "og:description", preview.description)
	if preview.image != "" {
		meta("property", "og:image", preview.image)
	}
	meta("property", "og:url", preview.pageURL)
	meta("property", "og:type", "website")
	meta("name", "twitter:card", "summary_large_image")
	return b.String()
}

// publishedChallenge is the challenge the :number parameter names, if it is
// published. On failure it has answered the request, and reports false.
func (c *challengeController) publishedChallenge(ctx *gin.Context) (*models.Challenge, bool) {
	return c.challengeOfNumber(ctx, services.PublishedChallenges(time.Now()))
}

// previewableChallenge is publishedChallenge, or for a platform administrator
// (IdentifyIfPresent) the challenge whatever its publish_at: the preview of a
// challenge not out yet.
func (c *challengeController) previewableChallenge(ctx *gin.Context) (*models.Challenge, bool) {
	if access.IsAdmin(ctx.GetStringSlice("userRoles")) {
		return c.challengeOfNumber(ctx)
	}
	return c.publishedChallenge(ctx)
}

// challengeOfNumber is the challenge the :number parameter names, among the
// ones scopes keep. On failure it has answered the request, and reports false.
func (c *challengeController) challengeOfNumber(ctx *gin.Context, scopes ...func(*gorm.DB) *gorm.DB) (*models.Challenge, bool) {
	number, err := strconv.Atoi(ctx.Param("number"))
	var challenge models.Challenge
	if err == nil {
		// The theme picture, up to megabytes, only for the routes that draw
		// or serve it (withBackground).
		err = c.db.Omit("card_background").Scopes(scopes...).Where("number = ?", number).First(&challenge).Error
	}
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Challenge not found")
		return nil, false
	}
	return &challenge, true
}

// browserScenario is the challenge's scenario, if a guest's run of it goes to
// the browser. On failure it has answered the request, and reports false.
func (c *challengeController) browserScenario(ctx *gin.Context, scenarioID uuid.UUID) (*models.Scenario, bool) {
	var scenario models.Scenario
	if err := services.LabTopologyPreload(c.db).First(&scenario, "id = ?", scenarioID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Challenge not found")
		return nil, false
	}
	if services.ChallengeScenarioProblem(c.db, &scenario) != nil {
		errors.Respond(ctx, http.StatusConflict, "This challenge cannot run without an account")
		return nil, false
	}
	decision, err := services.ReadMachineSwitches(c.db).RunMachine(c.db, &scenario, services.RunRequest{Plan: &guestPlan})
	// A guest has no budget on a server; a lab run is allowed as a learner's
	// is.
	labRunRefused := ""
	if services.IsLabRun(&scenario) {
		labRunRefused, _ = labRunRefusal(c.db, &scenario)
	}
	if err != nil || terminalModels.RuntimeCapabilities(decision.Machine, false).ServerBudget || scenario.IsArchived() || labRunRefused != "" {
		errors.Respond(ctx, http.StatusConflict, "This challenge cannot run in the browser")
		return nil, false
	}
	return &scenario, true
}

// challengeLevelFacts are what the public page says of each level's
// scenario, by its id: its steps, and the lab its run starts.
type challengeLevelFacts struct {
	steps map[uuid.UUID]int
	labs  map[uuid.UUID]models.Scenario
}

// levelFacts reads the facts of every level of the challenges, in one query
// for the steps and one for the labs.
func (c *challengeController) levelFacts(challenges []models.Challenge) (challengeLevelFacts, error) {
	ids := make([]uuid.UUID, 0, len(challenges))
	for _, challenge := range challenges {
		ids = append(ids, challenge.ScenarioID)
		if challenge.ExpertScenarioID != nil {
			ids = append(ids, *challenge.ExpertScenarioID)
		}
	}
	facts := challengeLevelFacts{steps: map[uuid.UUID]int{}, labs: map[uuid.UUID]models.Scenario{}}
	if len(ids) == 0 {
		return facts, nil
	}
	var err error
	if facts.steps, err = services.StepCounts(c.db, ids); err != nil {
		return facts, err
	}
	var labs []models.Scenario
	// Without the setup scripts, tens of kilobytes per machine.
	withoutScripts := func(tx *gorm.DB) *gorm.DB { return tx.Omit("setup_script") }
	if err := services.LabTopologyPreload(c.db).Preload("Machines.MachineTemplate", withoutScripts).Find(&labs, "id IN ?", ids).Error; err != nil {
		return facts, err
	}
	for _, lab := range labs {
		facts.labs[lab.ID] = lab
	}
	return facts, nil
}

// level is the public output of level, run on scenarioID: its machines in the
// browser are LocalRunMemoryMiB's, the memory the page checks a run against.
func (f challengeLevelFacts) level(level string, scenarioID uuid.UUID, minutes int) dto.ChallengeLevelOutput {
	out := dto.ChallengeLevelOutput{Level: level, StepCount: f.steps[scenarioID], EstimatedMinutes: minutes}
	if lab, ok := f.labs[scenarioID]; ok && lab.MachineCount() > 0 {
		out.MachineCount, out.MemoryMiB = lab.MachineCount(), services.LocalRunMemoryMiB(lab)
	}
	return out
}

func publicChallenge(c *models.Challenge, levels challengeLevelFacts) dto.PublicChallengeOutput {
	out := dto.PublicChallengeOutput{
		Number: c.Number, TitleFr: c.TitleFr, TitleEn: c.TitleEn, HookFr: c.HookFr, HookEn: c.HookEn,
		EstimatedMinutes: c.EstimatedMinutes, OgImageURL: c.OgImageURL, PublishAt: c.PublishAt, StepCount: levels.steps[c.ScenarioID],
		Levels: []dto.ChallengeLevelOutput{levels.level(models.ChallengeLevelDiscovery, c.ScenarioID, c.EstimatedMinutes)},
	}
	if c.ExpertScenarioID != nil {
		out.Levels = append(out.Levels, levels.level(models.ChallengeLevelExpert, *c.ExpertScenarioID, c.ExpertEstimatedMinutes))
	}
	return out
}

// respondGuestsRefused answers a start the platform cannot take now: state is
// "full" or "closed".
func respondGuestsRefused(ctx *gin.Context, state string) {
	ctx.Header("Retry-After", strconv.Itoa(guestRetryAfterSeconds))
	ctx.JSON(http.StatusServiceUnavailable, gin.H{"state": state, "retry_after": guestRetryAfterSeconds})
}

// guestAvailability reads the live guest runs against the cap.
func guestAvailability(db *gorm.DB) dto.GuestAvailabilityOutput {
	open, settings := services.ReadGuestChallenges(db)
	out := dto.GuestAvailabilityOutput{State: "closed", Cap: settings.Cap, RetryAfter: guestRetryAfterSeconds}
	if !open {
		return out
	}
	live, err := terminalServices.CountLiveGuestRuns(db)
	if err != nil {
		slog.Error("failed to count guest runs", "err", err)
		return out
	}
	out.Free = max(settings.Cap-live, 0)
	switch {
	case out.Free == 0:
		out.State = "full"
	case float64(live) >= settings.BusyRatio*float64(settings.Cap):
		out.State, out.RetryAfter = "busy", 0
	default:
		out.State, out.RetryAfter = "open", 0
	}
	return out
}

// pictureCacheSize is how many pictures pictureCache keeps.
const pictureCacheSize = 256

// pictureCache keeps the preview pictures drawn lately: crawlers and chat
// apps ask for one link's picture again and again, and drawing costs CPU.
//
// ponytail: emptied whole once full; an LRU if one launch day ever shows
// a poor hit rate.
type pictureCache struct {
	mu       sync.Mutex
	pictures map[string][]byte
}

// get is key's picture, drawn by draw the first time it is asked for.
func (p *pictureCache) get(key string, draw func() ([]byte, error)) ([]byte, error) {
	p.mu.Lock()
	picture, ok := p.pictures[key]
	p.mu.Unlock()
	if ok {
		return picture, nil
	}
	picture, err := draw()
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pictures == nil || len(p.pictures) >= pictureCacheSize {
		p.pictures = map[string][]byte{}
	}
	p.pictures[key] = picture
	return picture, nil
}

// availabilityMemoTTL: the availability is read at most this often.
const availabilityMemoTTL = 5 * time.Second

type availabilityMemo struct {
	mu    sync.Mutex
	at    time.Time
	value dto.GuestAvailabilityOutput
}

func (m *availabilityMemo) get(now time.Time, read func() dto.GuestAvailabilityOutput) dto.GuestAvailabilityOutput {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.Sub(m.at) >= availabilityMemoTTL {
		m.value, m.at = read(), now
	}
	return m.value
}

// startAddressKey is what the start limit counts by: the address, or for
// IPv6 its /64, which one subscriber usually holds whole.
func startAddressKey(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil || parsed.To4() != nil {
		return ip
	}
	return parsed.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// startWindow is the window of the per-address start limit.
const startWindow = 10 * time.Minute

// startsPerAddress counts the challenges each address started in the window.
//
// ponytail: in memory, per ocf-core replica, so N replicas allow N times the
// limit; the guest run cap is the hard limit. Move to the database or
// Redis if one address must be limited across replicas.
type startsPerAddress struct {
	mu     sync.Mutex
	starts map[string][]time.Time
}

// allow records a start from address unless limit starts already happened in the window.
func (s *startsPerAddress) allow(address string, limit int, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := now.Add(-startWindow)
	for a, times := range s.starts {
		kept := slices.DeleteFunc(times, func(t time.Time) bool { return !t.After(cutoff) })
		if len(kept) == 0 {
			delete(s.starts, a)
		} else {
			s.starts[a] = kept
		}
	}
	if len(s.starts[address]) >= limit {
		return false
	}
	s.starts[address] = append(s.starts[address], now)
	return true
}

// refund takes back address's latest start, which did not start a run.
func (s *startsPerAddress) refund(address string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if times := s.starts[address]; len(times) > 0 {
		s.starts[address] = times[:len(times)-1]
	}
}
