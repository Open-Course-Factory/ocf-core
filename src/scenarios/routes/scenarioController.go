package scenarioController

import (
	"cmp"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"soli/formations/src/auth/errors"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScenarioController defines the handler methods for platform-wide scenario CRUD
// and session-read endpoints. Group-scoped and org-scoped scenario management
// lives on scenarioManagementController.
type ScenarioController interface {
	ImportScenario(ctx *gin.Context)
	SeedScenario(ctx *gin.Context)
	UploadScenario(ctx *gin.Context)
	GetSessionByTerminal(ctx *gin.Context)
	GetSessionInfo(ctx *gin.Context)
	ExportScenario(ctx *gin.Context)
	ExportScenarios(ctx *gin.Context)
	ImportJSON(ctx *gin.Context)
	DuplicateScenario(ctx *gin.Context)
	GetTranslationCoverage(ctx *gin.Context)
	GetScenarioHealth(ctx *gin.Context)
	GetLocalMachineApps(ctx *gin.Context)
	GetOneScenarioHealth(ctx *gin.Context)
	GetLexicon(ctx *gin.Context)
	ReplaceLexicon(ctx *gin.Context)
	GetReadOnlySteps(ctx *gin.Context)
	CopySteps(ctx *gin.Context)
}

type scenarioController struct {
	scenarioControllerBase
	sessionService *services.ScenarioSessionService
	labPorts       labPortReader
}

// labPortReader reads whether each port of a lab run is connected.
type labPortReader interface {
	LabState(sessionID string) (*terminalDto.LabState, error)
}

// NewScenarioController creates a new scenario controller with its service dependencies
func NewScenarioController(db *gorm.DB) ScenarioController {
	return &scenarioController{
		scenarioControllerBase: newScenarioControllerBase(db),
		sessionService:         services.NewScenarioSessionService(db, services.NewFlagService(), services.PlatformRunMachines()),
		labPorts:               terminalServices.NewTerminalTrainerService(db),
	}
}

// ImportScenario godoc
// @Summary Import a scenario from git
// @Description Import a KillerCoda-compatible scenario from a git repository (not yet implemented)
// @Tags scenarios
// @Accept json
// @Produce json
// @Param body body dto.ImportScenarioInput true "Import request"
// @Success 201 {object} models.Scenario
// @Failure 400 {object} errors.APIError
// @Failure 501 {object} errors.APIError
// @Router /scenarios/import [post]
// @Security BearerAuth
func (sc *scenarioController) ImportScenario(ctx *gin.Context) {
	var input dto.ImportScenarioInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	errors.Respond(ctx, http.StatusNotImplemented, "Git import not yet implemented. Use directory import via admin API.")
}

// GetSessionByTerminal godoc
// @Summary Get scenario session by terminal
// @Description Find the most recent scenario session linked to a terminal session
// @Tags scenario-sessions
// @Produce json
// @Param terminalId path string true "Terminal session ID"
// @Success 200 {object} dto.ScenarioSessionOutput
// @Failure 400 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /scenario-sessions/by-terminal/{terminalId} [get]
// @Security BearerAuth
func (sc *scenarioController) GetSessionByTerminal(ctx *gin.Context) {
	terminalID := ctx.Param("terminalId")
	if terminalID == "" {
		errors.Respond(ctx, http.StatusBadRequest, "Terminal session ID is required")
		return
	}

	session, err := sc.sessionService.FindSessionByTerminal(terminalID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "No scenario session for this terminal")
		return
	}

	userID := ctx.GetString("userId")
	if session.UserID != userID {
		errors.Respond(ctx, http.StatusForbidden, "You do not own this session")
		return
	}

	sc.respondSession(ctx, session)
}

// sessionResponse describes a session the same way wherever it is asked for.
//
// Two handlers answer with a session — one found by its id, one by its terminal
// — and the player uses both. Built in two places, a field added for one is
// simply absent from the other, which is how the briefing came to be resolved
// on one path and not the other.
//
// It fails when the session's scenario has no machine template: the player
// would open the console with no hostname, user or display. readerID is who
// reads it: only the run's learner gets relay tokens (LocalMachineRelayFor).
func (sc *scenarioController) sessionResponse(session *models.ScenarioSession, readerID string) (dto.SessionResponse, error) {
	terminalSessionID := ""
	if session.TerminalSessionID != nil {
		terminalSessionID = *session.TerminalSessionID
	}

	response := dto.SessionResponse{
		ID:                         session.ID.String(),
		ScenarioID:                 session.ScenarioID.String(),
		UserID:                     session.UserID,
		TrainerID:                  session.TrainerID,
		TerminalSessionID:          terminalSessionID,
		CurrentStep:                session.CurrentStep,
		Status:                     session.Status,
		IsPreview:                  session.IsPreview,
		ProvisioningPhase:          session.ProvisioningPhase,
		ProvisioningTimeoutSeconds: sc.sessionService.CurrentStepProvisioningTimeout(session),
		Grade:                      session.Grade,
		StartedAt:                  session.StartedAt,
		ReadyAt:                    session.ReadyAt,
		ServerTime:                 time.Now(),
		ClockStartsOnOpen:          session.ClockStartsOnOpen,
	}
	response.DurationSeconds, response.Plausible = services.ChallengeTiming(sc.db, session)
	response.PenaltySeconds = services.ChallengePenaltySeconds(sc.db, session)
	if _, level, err := services.ChallengeOfScenario(sc.db, session.ScenarioID); err == nil {
		response.ChallengeLevel = level
	}
	response.HintsUsed = services.HintsUsed(sc.db, session.ID)
	// A preview's result is the author's, not a time to share.
	if response.Plausible != nil && *response.Plausible && !session.IsPreview {
		response.ResultShare = services.SignChallengeResult(session.ScenarioID, *response.DurationSeconds, response.HintsUsed)
	}
	// The page reads without it: a failed lookup only loses the chip.
	if assignment, err := services.RunAssignmentOf(sc.db, session); err != nil {
		slog.Warn("could not read the run's assignment", "session_id", session.ID, "err", err)
	} else if assignment != nil {
		response.GroupName, response.ParentGroupName = assignment.GroupName, assignment.ParentGroupName
		response.OrganizationName, response.DueAt = assignment.OrganizationName, assignment.DueAt
	}
	if services.GradeWithheldForLearner(sc.db, session) {
		response.Grade = nil
		response.GradeWithheld = true
	}
	if session.TerminalSessionID != nil {
		lab, err := services.RunLabOf(sc.db, session.ScenarioID, *session.TerminalSessionID)
		if err != nil {
			slog.Warn("could not read the run's lab", "session_id", session.ID, "err", err)
		}
		if lab != nil {
			sc.drawCableStates(lab, *session.TerminalSessionID)
			services.DescribeMachineNetworks(sc.db, lab, readerID)
		}
		response.Lab = lab
	}
	// Without it the page still shows that the run is being prepared.
	preparation, err := services.RunPreparationOf(sc.db, session)
	if err != nil {
		slog.Warn("could not read the run's preparation", "session_id", session.ID, "err", err)
	}
	response.Preparation = preparation
	if response.Lab == nil {
		response.Layers, response.TemplateLayer = services.LoneMachineLayers(sc.db, terminalSessionID, session.ScenarioID)
	}
	response.Runtime = cmp.Or(session.Machine, terminalModels.RuntimeServer)
	response.Capabilities = terminalDto.RuntimeCapabilitiesOf(terminalModels.RuntimeCapabilities(response.Runtime, services.IsLabRunTerminal(sc.db, terminalSessionID)))
	response.Console = terminalDto.ConsoleRouteOf(terminalSessionID)

	// The scenario's prose in the language this session was started in. The
	// steps have always resolved this way; the briefing was read straight off
	// the scenario, so a French session opened with an English welcome.
	var scenario models.Scenario
	if err := sc.db.Preload("Machines.MachineTemplate").First(&scenario, "id = ?", session.ScenarioID).Error; err == nil {
		machine, err := scenario.Template()
		if err != nil {
			return dto.SessionResponse{}, err
		}
		response.ResumeMode = string(sc.sessionService.ResumeModeGiven(session, scenario.CrashTraps))
		response.SessionUser = machine.SessionUser
		response.Hostname = services.RunHostname(&scenario)
		// Unparseable reads as none: the hooks refuse it on save.
		response.MachineApps, _ = machine.GetMachineApps()
		desktops := services.ReadMachineSwitches(sc.db).ShownDesktops(scenario.Machines, response.Runtime)
		response.MachineDisplay = services.MachineDisplayOf(machine, desktops[models.MainMachineOrder])
		response.MachineMemoryMiB = services.LocalMachineMemoryMiB(scenario)
		response.MachineCPUs = services.LocalMachineCPUs(scenario)
		boot := services.LocalMachineBootFor(sc.db, scenario)
		response.MachineBoot = &boot
		response.CanContinueOnServers = services.MayContinueOnServers(session, &scenario)
		if scenario.MachineNetwork && terminalModels.RuntimeCapabilities(session.Machine, false).InternetRelay {
			response.Relay = terminalServices.LocalMachineRelayFor(sc.db, terminalSessionID, readerID)
		}
		prose := services.ResolveScenarioText(sc.db, scenario, session.Locale)
		response.ScenarioText = &dto.SessionScenarioText{
			Title:       prose.Title,
			Description: prose.Description,
			IntroText:   prose.Intro,
			FinishText:  prose.Finish,
		}
	}
	return response, nil
}

// respondSession answers with sessionResponse, or a 500 when it fails.
func (sc *scenarioController) respondSession(ctx *gin.Context, session *models.ScenarioSession) {
	response, err := sc.sessionResponse(session, ctx.GetString("userId"))
	if err != nil {
		slog.Error("cannot describe the scenario session", "session_id", session.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to load the scenario session")
		return
	}
	ctx.JSON(http.StatusOK, response)
}

// GetSessionInfo godoc
// @Summary Get session info
// @Description Get session info for the authenticated user (ownership check; platform administrators may read any session)
// @Tags scenario-sessions
// @Produce json
// @Param id path string true "Session ID"
// @Success 200 {object} dto.SessionResponse
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /scenario-sessions/{id}/info [get]
// @Security BearerAuth
func (sc *scenarioController) GetSessionInfo(ctx *gin.Context) {
	session, err := sc.getSessionIfReadable(ctx)
	if err != nil {
		return
	}

	sc.respondSession(ctx, session)
}

// SeedScenario godoc
// @Summary Seed a scenario with steps
// @Description Create a scenario with all steps from a single JSON payload (admin/testing)
// @Tags scenarios
// @Accept json
// @Produce json
// @Param body body dto.SeedScenarioInput true "Seed request"
// @Success 201 {object} models.Scenario
// @Failure 400 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenarios/seed [post]
// @Security BearerAuth
func (sc *scenarioController) SeedScenario(ctx *gin.Context) {
	sc.importScenarioJSON(ctx, nil, nil)
}

// UploadScenario godoc
// @Summary Upload a scenario archive
// @Description Upload a .zip or .tar.gz archive containing a KillerCoda-compatible scenario directory and import it
// @Tags scenarios
// @Accept multipart/form-data
// @Produce json
// @Param file formData file true "Scenario archive (.zip, .tar.gz, or .tgz)"
// @Success 200 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenarios/upload [post]
// @Security BearerAuth
func (sc *scenarioController) UploadScenario(ctx *gin.Context) {
	sc.importUploadedArchive(ctx, nil, nil)
}

// ExportScenario godoc
// @Summary Export a scenario
// @Description Export a scenario as JSON or KillerCoda archive
// @Tags scenarios
// @Produce json
// @Produce application/zip
// @Param id path string true "Scenario ID"
// @Param format query string false "Export format: json (default) or killerkoda"
// @Success 200 {object} dto.SeedScenarioInput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /scenarios/{id}/export [get]
// @Security BearerAuth
func (sc *scenarioController) ExportScenario(ctx *gin.Context) {
	scenarioID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return
	}

	// Exporting is running, not editing — see canRunScenarioByID.
	_, allowed, err := sc.canRunScenarioByID(ctx, scenarioID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
			return
		}
		slog.Error("failed to check scenario run permission for export", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Internal error")
		return
	}
	if !allowed {
		errors.Respond(ctx, http.StatusForbidden, "Access denied")
		return
	}

	sc.writeScenarioExport(ctx, scenarioID)
}

// ExportScenarios godoc
// @Summary Export multiple scenarios
// @Description Export multiple scenarios as JSON array
// @Tags scenarios
// @Accept json
// @Produce json
// @Param body body dto.ExportScenariosInput true "Scenario IDs to export"
// @Success 200 {array} dto.SeedScenarioInput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Router /scenarios/export [post]
// @Security BearerAuth
func (sc *scenarioController) ExportScenarios(ctx *gin.Context) {
	var input dto.ExportScenariosInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	// Authorization: admin always allowed; otherwise every scenario in the
	// list must be runnable by the caller. If ANY id is unauthorized the
	// whole request is rejected — avoids partial exports leaking data.
	for _, id := range input.IDs {
		_, allowed, err := sc.canRunScenarioByID(ctx, id)
		if err != nil && err != gorm.ErrRecordNotFound {
			slog.Error("failed to check scenario run permission for bulk export", "err", err)
			errors.Respond(ctx, http.StatusInternalServerError, "Internal error")
			return
		}
		// A missing id answers 403, not 404: this endpoint takes a caller-supplied
		// list, so distinguishing "does not exist" from "not yours" would turn it
		// into a probe for which scenario ids exist.
		if err == gorm.ErrRecordNotFound || !allowed {
			errors.Respond(ctx, http.StatusForbidden, "Access denied: not authorized to export one or more scenarios")
			return
		}
	}

	exports, err := sc.exportService.ExportMultipleAsJSON(input.IDs)
	if err != nil {
		slog.Error("failed to export scenarios", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to export scenarios")
		return
	}

	ctx.JSON(http.StatusOK, exports)
}

// ImportJSON godoc
// @Summary Import a scenario from JSON
// @Description Create or update a scenario from a JSON payload (admin)
// @Tags scenarios
// @Accept json
// @Produce json
// @Param body body dto.SeedScenarioInput true "Scenario data"
// @Success 201 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenarios/import-json [post]
// @Security BearerAuth
func (sc *scenarioController) ImportJSON(ctx *gin.Context) {
	sc.importScenarioJSON(ctx, nil, nil)
}

// DuplicateScenario godoc
// @Summary Duplicate a scenario
// @Description Create a deep copy of a scenario including steps, hints, instance types, and project files
// @Tags scenarios
// @Produce json
// @Param id path string true "Source Scenario ID"
// @Success 201 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenarios/{id}/duplicate [post]
// @Security BearerAuth
func (sc *scenarioController) DuplicateScenario(ctx *gin.Context) {
	scenarioID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return
	}

	userID := ctx.GetString("userId")

	newScenario, err := sc.duplicateService.DuplicateScenario(scenarioID, userID, ctx.GetStringSlice("userRoles"), nil)
	if respondNetworkRefused(ctx, err) {
		return
	}
	if err != nil {
		slog.Error("failed to duplicate scenario", "err", err)
		if strings.Contains(err.Error(), "not found") {
			errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
		} else {
			errors.Respond(ctx, http.StatusInternalServerError, "Failed to duplicate scenario")
		}
		return
	}

	respondScenario(ctx, http.StatusCreated, newScenario)
}


// loadManageableScenario loads the scenario named by the :id parameter and
// checks the caller may manage it — the same rule that guards PATCH and DELETE
// (creator, org manager, or platform admin). It
// answers the request and returns nil when the caller may not.
func (sc *scenarioController) loadManageableScenario(ctx *gin.Context) *models.Scenario {
	scenarioID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return nil
	}

	scenario, allowed, err := sc.canManageScenarioByID(ctx, scenarioID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
			return nil
		}
		slog.Error("failed to check scenario manage permission", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Internal error")
		return nil
	}
	if !allowed {
		errors.Respond(ctx, http.StatusForbidden, "Access denied")
		return nil
	}

	return scenario
}

// GetTranslationCoverage godoc
// @Summary Report how completely each locale covers a scenario
// @Description Per declared locale: how many steps are translated, how many are
// @Description stale against the source they were written from, and whether the
// @Description locale is complete enough to be offered to a learner.
// @Tags scenarios
// @Produce json
// @Param id path string true "Scenario ID"
// @Success 200 {array} services.LocaleCoverage
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenarios/{id}/translation-coverage [get]
// @Security BearerAuth
func (sc *scenarioController) GetTranslationCoverage(ctx *gin.Context) {
	scenario := sc.loadManageableScenario(ctx)
	if scenario == nil {
		return
	}

	coverage, err := services.TranslationCoverage(sc.db, scenario.ID)
	if err != nil {
		slog.Error("failed to compute translation coverage", "scenario_id", scenario.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to compute translation coverage")
		return
	}

	// A scenario declaring no locales has nothing to report. Answer with an
	// empty array rather than null, so a client can render it without a
	// special case.
	if coverage == nil {
		coverage = []services.LocaleCoverage{}
	}
	ctx.JSON(http.StatusOK, coverage)
}

// GetLexicon godoc
// @Summary Read a scenario's vocabulary
// @Description Every object the scenario's world is built from, what each
// @Description language calls it, and anything wrong with the set.
// @Tags scenarios
// @Produce json
// @Param id path string true "Scenario ID"
// @Success 200 {object} dto.LexiconDocumentOutput
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /scenarios/{id}/lexicon [get]
// @Security BearerAuth
func (sc *scenarioController) GetLexicon(ctx *gin.Context) {
	scenario := sc.loadManageableScenario(ctx)
	if scenario == nil {
		return
	}

	document, err := services.LoadLexiconDocument(sc.db, scenario.ID)
	if err != nil {
		slog.Error("failed to load lexicon", "scenario_id", scenario.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to load the scenario's vocabulary")
		return
	}
	ctx.JSON(http.StatusOK, document)
}

// ReplaceLexicon godoc
// @Summary Replace a scenario's vocabulary
// @Description Stores the whole vocabulary at once. A lexicon that is merely
// @Description unfinished is stored and its gaps reported; one that cannot
// @Description resolve — an unknown parent, a room inside itself, a key used
// @Description twice — is refused and nothing is changed.
// @Tags scenarios
// @Accept json
// @Produce json
// @Param id path string true "Scenario ID"
// @Param lexicon body dto.ReplaceLexiconInput true "The whole vocabulary"
// @Success 200 {object} dto.LexiconDocumentOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Router /scenarios/{id}/lexicon [put]
// @Security BearerAuth
func (sc *scenarioController) ReplaceLexicon(ctx *gin.Context) {
	scenario := sc.loadManageableScenario(ctx)
	if scenario == nil {
		return
	}

	var input dto.ReplaceLexiconInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid vocabulary: " + err.Error())
		return
	}

	if err := services.ReplaceLexicon(sc.db, scenario.ID, input.Entries); err != nil {
		// A vocabulary that cannot resolve is the caller's mistake, and the
		// message names which entry — an editor has to be able to point at it.
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	document, err := services.LoadLexiconDocument(sc.db, scenario.ID)
	if err != nil {
		slog.Error("failed to reload lexicon after save", "scenario_id", scenario.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Saved, but the vocabulary could not be read back")
		return
	}
	ctx.JSON(http.StatusOK, document)
}

// GetScenarioHealth godoc
// @Summary Report what every scenario claims but cannot deliver
// @Description One entry per scenario with something wrong: a language declared
// @Description and not offered, a vocabulary a language cannot build a world
// @Description from, a step with no way to pass it. Scenarios with nothing wrong
// @Description are absent — the report is a list of things to fix.
// @Tags scenarios
// @Produce json
// @Success 200 {array} services.ScenarioHealth
// @Failure 403 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenarios/health [get]
// @Security BearerAuth
func (sc *scenarioController) GetScenarioHealth(ctx *gin.Context) {
	var scenarios []models.Scenario
	if err := sc.db.Order("name ASC").Find(&scenarios).Error; err != nil {
		slog.Error("failed to list scenarios for the health report", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the scenarios")
		return
	}

	report := []services.ScenarioHealth{}
	for _, scenario := range scenarios {
		health, err := services.CheckScenarioHealth(sc.db, scenario)
		if err != nil {
			// One unreadable scenario must not hide the faults in every other
			// one: the report says so and carries on. A page that fails whole
			// is a page nobody opens twice.
			slog.Warn("could not check a scenario's health", "scenario", scenario.Name, "err", err)
			continue
		}
		if len(health.Findings) > 0 {
			report = append(report, health)
		}
	}

	ctx.JSON(http.StatusOK, report)
}

// GetOneScenarioHealth godoc
// @Summary Report what one scenario claims but cannot deliver
// @Description The health check of the operators' report, for a single scenario
// @Description and for anyone who may manage it. A healthy scenario answers with
// @Description an empty findings list.
// @Tags scenarios
// @Produce json
// @Param id path string true "Scenario ID"
// @Success 200 {object} services.ScenarioHealth
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenarios/{id}/health [get]
// @Security BearerAuth
func (sc *scenarioController) GetOneScenarioHealth(ctx *gin.Context) {
	scenario := sc.loadManageableScenario(ctx)
	if scenario == nil {
		return
	}

	health, err := services.CheckScenarioHealth(sc.db, *scenario)
	if err != nil {
		slog.Error("failed to check a scenario's health", "scenario_id", scenario.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check the scenario's health")
		return
	}
	ctx.JSON(http.StatusOK, health)
}

// GetLocalMachineApps godoc
// @Summary List the apps a scenario may offer on a machine in the browser
// @Description The scenario editor's choices for machine_apps. Any other id is refused on save.
// @Tags scenarios
// @Produce json
// @Success 200 {object} map[string][]string
// @Router /scenarios/local-machine-apps [get]
// @Security BearerAuth
func (sc *scenarioController) GetLocalMachineApps(ctx *gin.Context) {
	ctx.JSON(http.StatusOK, gin.H{"apps": models.LocalMachineApps})
}

// drawCableStates says on each cable of lab whether it is connected, as
// tt-backend reads it, and on the lab whether its backend can cut them. When
// tt-backend cannot tell, the lab says nothing rather than a guess.
func (sc *scenarioController) drawCableStates(lab *dto.RunLab, runTerminalID string) {
	state, err := sc.labPorts.LabState(runTerminalID)
	if err != nil {
		slog.Warn("could not read the lab run's port states", "terminal_session_id", runTerminalID, "err", err)
		return
	}
	lab.RewiringSupported = state.RewiringSupported
	connected := make(map[string]bool, len(state.Ports))
	for _, port := range state.Ports {
		connected[port.Machine+"/"+port.Port] = port.Connected
	}
	for i, cable := range lab.Cables {
		if state, known := connected[cable.Machine+"/"+cable.Port]; known {
			lab.Cables[i].Connected = &state
		}
	}
}
