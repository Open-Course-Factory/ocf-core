package scenarioController

import (
	stderrors "errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"soli/formations/src/auth/errors"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ScenarioProgressController defines the handler methods for learner-facing
// scenario progress tracking (steps, verification, flags, quizzes, hints,
// abandon).
type ScenarioProgressController interface {
	GetCurrentStep(ctx *gin.Context)
	GetStepByOrder(ctx *gin.Context)
	VerifyStep(ctx *gin.Context)
	ContinueAfterGate(ctx *gin.Context)
	TestVerifyScript(ctx *gin.Context)
	SubmitFlag(ctx *gin.Context)
	SubmitQuiz(ctx *gin.Context)
	RevealHint(ctx *gin.Context)
	AbandonSession(ctx *gin.Context)
	ReprovisionStep(ctx *gin.Context)
	SkipToStep(ctx *gin.Context)
	GetSessionFlags(ctx *gin.Context)
	SetLabPort(ctx *gin.Context)
}

type scenarioProgressController struct {
	scenarioControllerBase
	sessionService  *services.ScenarioSessionService
	terminalService terminalServices.TerminalTrainerService
}

// NewScenarioProgressController creates a controller for scenario progress
// tracking with its service dependencies.
func NewScenarioProgressController(db *gorm.DB) ScenarioProgressController {
	return NewScenarioProgressControllerWithTerminalService(db, terminalServices.NewTerminalTrainerService(db))
}

// NewScenarioProgressControllerWithTerminalService builds the same controller
// against a caller-supplied terminal service, so a test can observe what a
// learner action does to the container without reaching tt-backend.
func NewScenarioProgressControllerWithTerminalService(db *gorm.DB, terminalService terminalServices.TerminalTrainerService) ScenarioProgressController {
	flagService := services.NewFlagService()
	verificationService := services.PlatformRunMachines()
	sessionService := services.NewScenarioSessionService(db, flagService, verificationService)

	// Stop-on-failure and close-the-build-window, wired in one place so no
	// constructor can ship with half the pair (see WireTerminalCallbacks).
	services.WireTerminalCallbacks(sessionService, terminalService)

	return &scenarioProgressController{
		scenarioControllerBase: newScenarioControllerBase(db),
		sessionService:         sessionService,
		terminalService:        terminalService,
	}
}

// abortIfSessionNotActive answers 409 when a learner action was rejected
// because of the session's state rather than its content. The distinction
// matters to the client: a step whose setup is still running is worth
// retrying in a moment, an abandoned session never is.
func (pc *scenarioProgressController) abortIfSessionNotActive(ctx *gin.Context, err error) bool {
	if !stderrors.Is(err, services.ErrSessionNotActive) {
		return false
	}
	errors.Respond(ctx, http.StatusConflict, err.Error())
	return true
}

// GetCurrentStep godoc
// @Summary Get current step
// @Description Get the current step content for a scenario session
// @Tags scenario-sessions
// @Produce json
// @Param id path string true "Session ID"
// @Success 200 {object} dto.CurrentStepResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /scenario-sessions/{id}/current-step [get]
// @Security BearerAuth
func (pc *scenarioProgressController) GetCurrentStep(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}

	step, err := pc.sessionService.GetCurrentStep(session.ID)
	if err != nil {
		slog.Error("failed to get current step", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get current step")
		return
	}

	ctx.JSON(http.StatusOK, step)
}

// GetStepByOrder godoc
// @Summary Get step by order
// @Description Get the content of a specific step by its order for a scenario session. Only completed or active steps can be viewed.
// @Tags scenario-sessions
// @Produce json
// @Param id path string true "Session ID"
// @Param stepOrder path int true "Step order (0-based)"
// @Success 200 {object} dto.CurrentStepResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /scenario-sessions/{id}/step/{stepOrder} [get]
// @Security BearerAuth
func (pc *scenarioProgressController) GetStepByOrder(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}

	stepOrder, err := strconv.Atoi(ctx.Param("stepOrder"))
	if err != nil || stepOrder < 0 {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid step order")
		return
	}

	step, err := pc.sessionService.GetStepByOrder(session.ID, stepOrder)
	if err != nil {
		if err.Error() == "step is locked" {
			errors.Respond(ctx, http.StatusForbidden, "Step is locked")
			return
		}
		slog.Error("failed to get step by order", "err", err)
		errors.Respond(ctx, http.StatusNotFound, "Step not found")
		return
	}

	ctx.JSON(http.StatusOK, step)
}

// VerifyStep godoc
// @Summary Verify current step
// @Description Run the verification script for the current step
// @Tags scenario-sessions
// @Produce json
// @Param id path string true "Session ID"
// @Success 200 {object} dto.VerifyStepResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenario-sessions/{id}/verify [post]
// @Security BearerAuth
func (pc *scenarioProgressController) VerifyStep(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}

	result, err := pc.sessionService.VerifyCurrentStep(session.ID)
	if err != nil {
		if pc.abortIfSessionNotActive(ctx, err) {
			return
		}
		if stderrors.Is(err, services.ErrVerifyFlagStep) || stderrors.Is(err, services.ErrVerifyQuizStep) {
			errors.Respond(ctx, http.StatusBadRequest, err.Error())
			return
		}
		slog.Error("failed to verify step", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to verify step")
		return
	}

	ctx.JSON(http.StatusOK, result)
}

// ContinueAfterGate godoc
// @Summary Continue past a released step gate
// @Description Moves the caller's run into its next step once the class's step gate no longer covers it. While the gate still holds it answers 200 with waiting_at_gate true and changes nothing. 409 when the current step is not completed (including a repeated call after the run moved on).
// @Tags scenario-sessions
// @Produce json
// @Param id path string true "Session ID"
// @Success 200 {object} dto.VerifyStepResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 409 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenario-sessions/{id}/continue [post]
// @Security BearerAuth
func (pc *scenarioProgressController) ContinueAfterGate(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}

	result, err := pc.sessionService.ContinueAfterGate(session.ID)
	if err != nil {
		if pc.abortIfSessionNotActive(ctx, err) {
			return
		}
		if stderrors.Is(err, services.ErrStepNotCompleted) || stderrors.Is(err, services.ErrSkipRaced) {
			errors.Respond(ctx, http.StatusConflict, err.Error())
			return
		}
		slog.Error("failed to continue after the step gate", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to continue")
		return
	}

	ctx.JSON(http.StatusOK, result)
}

// testVerifyScriptLimit caps a candidate verify script. Real ones are a few
// lines; the cap only keeps an oversized body away from tt-backend.
const testVerifyScriptLimit = 64 * 1024

// TestVerifyScript godoc
// @Summary Test a verify script on a preview
// @Description Run a candidate verify script in the caller's own preview session and return its result, without changing the session. The caller must be able to manage the scenario.
// @Tags scenario-sessions
// @Accept json
// @Produce json
// @Param id path string true "Preview session ID"
// @Param body body dto.TestVerifyScriptInput true "Candidate verify script"
// @Success 200 {object} dto.TestVerifyScriptResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 409 {object} errors.APIError
// @Failure 413 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenario-sessions/{id}/test-verify [post]
// @Security BearerAuth
func (pc *scenarioProgressController) TestVerifyScript(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}
	if pc.refuseTestVerify(ctx, session) {
		return
	}

	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 2*testVerifyScriptLimit)
	var input dto.TestVerifyScriptInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		if _, ok := stderrors.AsType[*http.MaxBytesError](err); ok {
			errors.Respond(ctx, http.StatusRequestEntityTooLarge, "Script is too large")
			return
		}
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}
	if input.Script == "" {
		errors.Respond(ctx, http.StatusBadRequest, "Script is required")
		return
	}
	if len(input.Script) > testVerifyScriptLimit {
		errors.Respond(ctx, http.StatusRequestEntityTooLarge, "Script is too large")
		return
	}

	result, err := pc.sessionService.TestVerifyScript(session, input.Script)
	if err != nil {
		if pc.abortIfSessionNotActive(ctx, err) {
			return
		}
		slog.Error("failed to test verify script", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to run the script")
		return
	}

	ctx.JSON(http.StatusOK, result)
}

// refuseTestVerify answers the request and reports true unless the session is
// a preview and the caller may manage its scenario. A preview keeps the
// author's work away from any learner's container; managing is required
// because a teacher who may only run the scenario has no script to author.
func (pc *scenarioProgressController) refuseTestVerify(ctx *gin.Context, session *models.ScenarioSession) bool {
	if !session.IsPreview {
		errors.Respond(ctx, http.StatusForbidden, "Scripts can only be tested on a preview session")
		return true
	}
	scenario, allowed, err := pc.canManageScenarioByID(ctx, session.ScenarioID)
	if err != nil {
		slog.Error("failed to check scenario manage access", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check scenario access")
		return true
	}
	if !allowed {
		pc.respondManageRefused(ctx, scenario, "not authorized to edit this scenario")
		return true
	}
	return false
}

// SubmitFlag godoc
// @Summary Submit a flag
// @Description Submit a CTF flag answer for the current step
// @Tags scenario-sessions
// @Accept json
// @Produce json
// @Param id path string true "Session ID"
// @Param body body dto.SubmitFlagInput true "Flag submission"
// @Success 200 {object} dto.SubmitFlagResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenario-sessions/{id}/submit-flag [post]
// @Security BearerAuth
func (pc *scenarioProgressController) SubmitFlag(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}

	var input dto.SubmitFlagInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	result, err := pc.sessionService.SubmitFlag(session.ID, input.Flag)
	if err != nil {
		if pc.abortIfSessionNotActive(ctx, err) {
			return
		}
		slog.Error("failed to submit flag", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to submit flag")
		return
	}

	ctx.JSON(http.StatusOK, result)
}

// submitQuizBodyLimit caps a submit-quiz request body.
const submitQuizBodyLimit = 64 << 10

// SubmitQuiz godoc
// @Summary Submit quiz or survey answers
// @Description Submit the answers for the current quiz or survey step. A quiz answer is scored against the canonical correct_answer; in learning mode or a preview the response includes per-question correctness and an aggregate score. A survey is never scored: every question is optional (answers may be empty) and the response carries only the question count and the next step.
// @Tags scenario-sessions
// @Accept json
// @Produce json
// @Param id path string true "Session ID"
// @Param body body dto.SubmitQuizInput true "Quiz answers"
// @Success 200 {object} dto.SubmitQuizResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 413 {object} errors.APIError
// @Failure 422 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenario-sessions/{id}/submit-quiz [post]
// @Security BearerAuth
func (pc *scenarioProgressController) SubmitQuiz(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}

	// Capped before parsing: a quiz or survey answer set is a few KiB at most
	// (a free-text survey answer is limited to 4000 characters).
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, submitQuizBodyLimit)
	var input dto.SubmitQuizInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		if _, ok := stderrors.AsType[*http.MaxBytesError](err); ok {
			errors.Respond(ctx, http.StatusRequestEntityTooLarge, "Answers are too large")
			return
		}
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	result, err := pc.sessionService.SubmitQuiz(session.ID, input)
	if err != nil {
		if pc.abortIfSessionNotActive(ctx, err) {
			return
		}
		// Service rejects with a domain error for invalid step type / unknown
		// question IDs / empty answers — surface as 422 so the frontend can
		// distinguish from a 500.
		slog.Warn("failed to submit quiz", "err", err)
		errors.Respond(ctx, http.StatusUnprocessableEntity, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, result)
}

// RevealHint godoc
// @Summary Reveal a progressive hint
// @Description Reveal a progressive hint for a specific step in a scenario session. Hints must be revealed sequentially.
// @Tags scenario-sessions
// @Produce json
// @Param id path string true "Session ID"
// @Param stepOrder path int true "Step order (0-based)"
// @Param level path int true "Hint level (1-based)"
// @Success 200 {object} dto.RevealHintResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenario-sessions/{id}/steps/{stepOrder}/hints/{level}/reveal [post]
// @Security BearerAuth
func (pc *scenarioProgressController) RevealHint(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}

	stepOrder, err := strconv.Atoi(ctx.Param("stepOrder"))
	if err != nil || stepOrder < 0 {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid step order")
		return
	}

	level, err := strconv.Atoi(ctx.Param("level"))
	if err != nil || level < 1 {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid hint level")
		return
	}

	result, err := pc.sessionService.RevealHint(session.ID, stepOrder, level)
	if err != nil {
		if pc.abortIfSessionNotActive(ctx, err) {
			return
		}
		slog.Error("failed to reveal hint", "err", err)
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, result)
}

// AbandonSession godoc
// @Summary Abandon a session
// @Description Abandon the scenario session and discard progress. A completed run is only ended: its machines stop and its result is kept.
// @Tags scenario-sessions
// @Produce json
// @Param id path string true "Session ID"
// @Success 200 {object} map[string]string
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 409 {object} errors.APIError "Session already finished or abandoned"
// @Failure 500 {object} errors.APIError
// @Router /scenario-sessions/{id}/abandon [post]
// @Security BearerAuth
func (pc *scenarioProgressController) AbandonSession(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}
	// A completed run is ended, not abandoned: its machines stop, its result
	// stays.
	if session.Status == "completed" {
		services.ReleaseTerminals(pc.db, pc.terminalService.DeleteSession, []models.ScenarioSession{*session})
		ctx.JSON(http.StatusOK, dto.MessageResponse{Message: "Lab ended; its result is kept"})
		return
	}

	err = pc.sessionService.AbandonOwnRun(session)
	if stderrors.Is(err, services.ErrExamAlreadySubmitted) {
		respondExamLocked(ctx)
		return
	}
	if stderrors.Is(err, services.ErrSessionNotAbandonable) {
		// The run is already over. That is a state the client can read — the
		// session it holds is stale — not a server failure: as a 500 it made an
		// abandon that had in fact succeeded look like one to retry.
		errors.Respond(ctx, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		slog.Error("failed to abandon session", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to abandon session")
		return
	}

	services.ReleaseTerminals(pc.db, pc.terminalService.DeleteSession, []models.ScenarioSession{*session})

	ctx.JSON(http.StatusOK, dto.MessageResponse{Message: "Session abandoned"})
}

// ReprovisionStep godoc
// @Summary Re-run the current step's setup
// @Description Re-run the current step's background script in the learner's container. Available to the session owner when the session is active or its setup failed. Step scripts are expected to be idempotent; pass force to make the script redo work it already marked as done.
// @Tags scenario-sessions
// @Accept json
// @Produce json
// @Param id path string true "Session ID"
// @Param body body dto.ReprovisionStepInput false "Reprovisioning options"
// @Success 200 {object} dto.ReprovisionStepResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenario-sessions/{id}/reprovision-step [post]
// @Security BearerAuth
func (pc *scenarioProgressController) ReprovisionStep(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}

	// The body is optional — an empty POST means "retry, without forcing".
	var input dto.ReprovisionStepInput
	if ctx.Request.ContentLength > 0 {
		if err := ctx.ShouldBindJSON(&input); err != nil {
			errors.Respond(ctx, http.StatusBadRequest, err.Error())
			return
		}
	}

	result, err := pc.sessionService.ReprovisionCurrentStep(session.ID, input.Force)
	if err != nil {
		// Every rejection here is about the session's own state or content
		// (wrong status, no script, script failed) — a 400 tells the client the
		// retry is not going to work as-is, which a 500 would not.
		slog.Warn("failed to reprovision step", "session_id", session.ID, "err", err)
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, result)
}

// SkipToStep godoc
// @Summary Skip one's own run to a later step
// @Description Moves the caller's own active session forward to the given step, as a trainer
// @Description does for a learner: the steps in between are marked skipped and only the target
// @Description step's setup runs. Only for a caller who may run the scenario with a class
// @Description (CanRunScenario), who can already preview it from any step.
// @Tags scenario-sessions
// @Accept json
// @Produce json
// @Param id path string true "Session ID"
// @Param body body dto.SkipToStepInput true "Target step"
// @Success 200 {object} dto.SkipToStepResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 409 {object} errors.APIError
// @Router /scenario-sessions/{id}/skip-to-step [post]
// @Security BearerAuth
func (pc *scenarioProgressController) SkipToStep(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}
	// A learner skipping their own graded run would defeat the grade; a teacher
	// running the lab themselves gains nothing a preview from that step would
	// not already give them.
	_, allowed, err := pc.canRunScenarioByID(ctx, session.ScenarioID)
	if err != nil {
		slog.Error("failed to check scenario run access", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check scenario access")
		return
	}
	if !allowed {
		errors.Respond(ctx, http.StatusForbidden, "Only a trainer of this scenario can skip steps")
		return
	}

	var input dto.SkipToStepInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	result, err := pc.sessionService.SkipToStep(session.ID, input.StepOrder)
	switch {
	case stderrors.Is(err, services.ErrSessionNotActive), stderrors.Is(err, services.ErrSkipRaced):
		errors.Respond(ctx, http.StatusConflict, err.Error())
		return
	case err != nil:
		slog.Warn("failed to skip to step", "session_id", session.ID, "step_order", input.StepOrder, "err", err)
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}
	ctx.JSON(http.StatusOK, result)
}

// GetSessionFlags returns all validated (correct) flags for a session.
func (pc *scenarioProgressController) GetSessionFlags(ctx *gin.Context) {
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}

	var flags []models.ScenarioFlag
	pc.db.Where("session_id = ? AND is_correct = ?", session.ID, true).
		Order("step_order asc").Find(&flags)

	// Step orders are data-driven, so the caller cannot turn one into a level
	// number on its own — see services.StepPosition. Without this the flags
	// list labelled the first level "0".
	var steps []models.ScenarioStep
	pc.db.Where("scenario_id = ?", session.ScenarioID).Order("\"order\" asc").Find(&steps)

	type flagResponse struct {
		StepOrder int `json:"step_order"`
		// Position is the 1-based level this flag was captured on, which is
		// what the learner is shown everywhere else.
		Position    int        `json:"position"`
		Flag        string     `json:"flag"`
		SubmittedAt *time.Time `json:"submitted_at,omitempty"`
	}

	result := make([]flagResponse, 0, len(flags))
	for _, f := range flags {
		if f.SubmittedFlag != nil {
			result = append(result, flagResponse{
				StepOrder:   f.StepOrder,
				Position:    services.StepPosition(steps, f.StepOrder),
				Flag:        *f.SubmittedFlag,
				SubmittedAt: f.SubmittedAt,
			})
		}
	}

	ctx.JSON(http.StatusOK, result)
}

// SetLabPort godoc
// @Summary Unplug or plug back a cable of one's lab run
// @Description Cuts (connected=false) or restores (connected=true) the cable on a port of a machine of the caller's lab run, when the lab allows rewiring. The machine keeps its MAC; its IP comes back as the machine configures it.
// @Tags scenario-sessions
// @Accept json
// @Produce json
// @Param id path string true "Scenario session ID"
// @Param name path string true "Machine name"
// @Param port path string true "Port"
// @Param input body dto.SetLabPortInput true "connected"
// @Success 200 {object} dto.SetLabPortInput
// @Failure 403 {object} errors.APIError "The lab does not allow rewiring; reason internet_cut: the internet cable of a machine whose trainer cut the internet, or whose plan does not include it, cannot be plugged back"
// @Failure 404 {object} errors.APIError "No such cable in the lab"
// @Failure 409 {object} errors.APIError "The run is not a lab run, or not running; reason cable_cut_unsupported: the run's server needs Incus 6.21+ to cut a cable"
// @Router /scenario-sessions/{id}/machines/{name}/ports/{port} [post]
// @Security BearerAuth
func (pc *scenarioProgressController) SetLabPort(ctx *gin.Context) {
	var input dto.SetLabPortInput
	if err := ctx.ShouldBindJSON(&input); err != nil || input.Connected == nil {
		errors.Respond(ctx, http.StatusBadRequest, `body must be {"connected": true|false}`)
		return
	}
	session, err := pc.getSessionIfOwned(ctx)
	if err != nil {
		return
	}
	machine, port := ctx.Param("name"), ctx.Param("port")
	rewiring, switchKind, err := services.LabPortCable(pc.db, session.ScenarioID, machine, port)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the lab")
		return
	}
	if !rewiring {
		errors.Respond(ctx, http.StatusForbidden, "This lab does not let you rewire its cables")
		return
	}
	if switchKind == "" {
		errors.Respond(ctx, http.StatusNotFound, "This lab has no cable on that port")
		return
	}
	if session.TerminalSessionID == nil || services.RequireRunningMachines(session) != nil {
		errors.Respond(ctx, http.StatusConflict, "The run is not running")
		return
	}
	if switchKind == models.SwitchKindInternet && *input.Connected {
		granted, err := services.MachineHasInternet(pc.db, *session.TerminalSessionID, machine)
		if err != nil {
			errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the machine's internet access")
			return
		}
		if !granted {
			ctx.JSON(http.StatusForbidden, gin.H{"error_code": http.StatusForbidden, "reason": "internet_cut",
				"error_message": "Your trainer cut the internet, or your plan does not include it"})
			return
		}
	}
	err = pc.terminalService.SetLabPort(*session.TerminalSessionID, machine, port, *input.Connected)
	if unsupported, ok := stderrors.AsType[*terminalServices.RewiringUnsupported](err); ok {
		ctx.JSON(http.StatusConflict, gin.H{"error_code": http.StatusConflict, "error_message": unsupported.Message, "reason": "cable_cut_unsupported"})
		return
	}
	if stderrors.Is(err, terminalServices.ErrNotALabRun) {
		errors.Respond(ctx, http.StatusConflict, err.Error())
		return
	}
	if stderrors.Is(err, terminalServices.ErrLabGone) || stderrors.Is(err, terminalServices.ErrNoSuchLabPort) {
		errors.Respond(ctx, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		slog.Error("failed to rewire a lab port", "session_id", session.ID, "machine", machine, "port", port, "err", err)
		errors.Respond(ctx, http.StatusBadGateway, "The cable could not be changed")
		return
	}
	ctx.JSON(http.StatusOK, input)
}
