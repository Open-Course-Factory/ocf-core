package scenarioController

import (
	stderrors "errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	entityManagementModels "soli/formations/src/entityManagement/models"
	"strings"
	"time"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/errors"
	authModels "soli/formations/src/auth/models"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/payment/catalog"
	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalDto "soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/httperrors"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
	"soli/formations/src/utils"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// scenarioLaunchController handles the scenario launch / session-start
// endpoints: the composed-session launch flow (LaunchScenario), the launch
// preview (PreviewScenario), listing launchable scenarios
// (GetAvailableScenarios), and the learner's own session list (GetMySessions).
// A scenario always provisions a fresh machine sized for it; attaching a
// scenario to a terminal already running was retired in #507. It embeds
// scenarioControllerBase to reach the shared db handle and helpers
// (rejectIfArchived).
type scenarioLaunchController struct {
	scenarioControllerBase
	sessionService      *services.ScenarioSessionService
	terminalService     terminalServices.TerminalTrainerService
	provisioningService *services.ScenarioProvisioningService
	runtimes            terminalServices.ByRuntime[services.MachineRuntime]
	preparations        *labPreparationQueue
}

// NewScenarioLaunchController creates a launch controller with its service
// dependencies wired to the given database handle.
func NewScenarioLaunchController(db *gorm.DB) *scenarioLaunchController {
	flagService := services.NewFlagService()
	verificationService := services.PlatformRunMachines()
	sessionService := services.NewScenarioSessionService(db, flagService, verificationService)
	terminalService := terminalServices.NewTerminalTrainerService(db)

	// Stop-on-failure and close-the-build-window, wired in one place so no
	// constructor can ship with half the pair (see WireTerminalCallbacks).
	services.WireTerminalCallbacks(sessionService, terminalService)

	// Subscribe to SIGKILLed console shells so a crash trap can end the run.
	// terminalTrainer publishes the event rather than calling us directly: it
	// is the lower layer (scenarios imports it, not the reverse), so this is
	// the mirror image of the terminal-stop callback above.
	terminalServices.SetConsoleShellKilledObserver(sessionService.EndCrashTrapRun)
	// Same inversion for the learner's console attach, which is when a
	// foreground script left pending by a build can finally be typed, when the
	// run's ReadyAt is recorded, and when a prepared run's clock starts.
	terminalServices.SetConsoleAttachedObserver(sessionService.LearnerConsoleAttached)

	provisioningService := services.NewScenarioProvisioningService(db, terminalService)
	controller := &scenarioLaunchController{
		scenarioControllerBase: newScenarioControllerBase(db),
		provisioningService:    provisioningService,
		runtimes:               services.NewMachineRuntimes(db, terminalService, provisioningService, verificationService),
		sessionService:         sessionService,
		terminalService:        terminalService,
	}
	controller.preparations = newLabPreparationQueue(db, controller.launchPreparation)
	return controller
}

// GetMySessions godoc
// @Summary Get my scenario sessions
// @Description Get all scenario sessions for the authenticated user
// @Tags scenario-sessions
// @Produce json
// @Success 200 {array} dto.MySessionResponse
// @Failure 401 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /scenario-sessions/my [get]
// @Security BearerAuth
func (sc *scenarioLaunchController) GetMySessions(ctx *gin.Context) {
	userID := ctx.GetString("userId")
	if userID == "" {
		errors.Respond(ctx, http.StatusUnauthorized, "Unauthorized")
		return
	}

	sessions, err := sc.sessionService.GetMySessions(userID)
	if err != nil {
		slog.Error("failed to get my sessions", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get sessions")
		return
	}

	ctx.JSON(http.StatusOK, sessions)
}

// @Summary Get available scenarios
// @Description Get scenarios assigned to the current user's groups or organizations. Admins see all scenarios.
// @Tags scenarios
// @Produce json
// @Param Accept-Language header string false "The language of each lab's title and description (its first entry, e.g. fr); a lab not translated into it keeps its own wording"
// @Success 200 {array} dto.AvailableScenarioOutput
// @Failure 500 {object} errors.APIError
// @Router /scenario-sessions/available [get]
// @Security BearerAuth
func (sc *scenarioLaunchController) GetAvailableScenarios(ctx *gin.Context) {
	userID := ctx.GetString("userId")

	orgID := paymentMiddleware.OrgContextID(ctx)

	var scenarios []models.Scenario

	if access.IsAdmin(ctx.GetStringSlice("userRoles")) {
		if err := services.LabTopologyPreload(sc.db).Scopes(models.NotArchived).Find(&scenarios).Error; err != nil {
			slog.Error("failed to fetch all scenarios", "err", err)
			errors.Respond(ctx, http.StatusInternalServerError, "Failed to fetch scenarios")
			return
		}
	} else {
		// Scope the list to the current org context: contextAssignments.
		assignments, err := sc.contextAssignments(userID, orgID)
		if err != nil {
			slog.Error("failed to get the user's assignments", "err", err)
		}
		if assignments != nil {
			if err := services.LabTopologyPreload(sc.db).Scopes(models.NotArchived).
				Where("scenarios.id IN (?)", assignments.Select("scenario_id")).
				Find(&scenarios).Error; err != nil {
				slog.Error("failed to fetch available scenarios", "err", err)
				errors.Respond(ctx, http.StatusInternalServerError, "Failed to fetch scenarios")
				return
			}
		}

		// Also include public scenarios
		var publicScenarios []models.Scenario
		services.LabTopologyPreload(sc.db).Scopes(models.PublicCatalogue).Find(&publicScenarios)
		// Merge, avoiding duplicates
		existingIDs := make(map[uuid.UUID]bool)
		for _, s := range scenarios {
			existingIDs[s.ID] = true
		}
		for _, s := range publicScenarios {
			if !existingIDs[s.ID] {
				scenarios = append(scenarios, s)
			}
		}
	}

	scenarios = withMachines(scenarios)
	switches := services.ReadMachineSwitches(sc.db)
	scenarios = switches.LaunchableDisplays(scenarios)

	// For admins: determine which scenarios they'd see as a regular user
	// so we can flag admin-only visibility
	assignedScenarioIDs := make(map[uuid.UUID]bool)
	isAdmin := access.IsAdmin(ctx.GetStringSlice("userRoles"))
	if isAdmin {
		groupIDs, _ := sc.openClassMembershipIDs(userID)
		var orgIDs []uuid.UUID
		sc.db.Model(&orgModels.OrganizationMember{}).
			Where("user_id = ? AND is_active = true", userID).
			Pluck("organization_id", &orgIDs)

		var assignedIDs []uuid.UUID
		now := time.Now()
		if len(groupIDs) > 0 || len(orgIDs) > 0 {
			var conditions []string
			var scopeArgs []any
			if len(groupIDs) > 0 {
				conditions = append(conditions, "(scope = 'group' AND group_id IN ?)")
				scopeArgs = append(scopeArgs, groupIDs)
			}
			if len(orgIDs) > 0 {
				conditions = append(conditions, "(scope = 'org' AND organization_id IN ?)")
				scopeArgs = append(scopeArgs, orgIDs)
			}
			combined := strings.Join(conditions, " OR ")
			sc.db.Model(&models.ScenarioAssignment{}).
				Scopes(models.OpenAssignments(now)).
				Where(combined, scopeArgs...).
				Pluck("scenario_id", &assignedIDs)
		}
		for _, id := range assignedIDs {
			assignedScenarioIDs[id] = true
		}
	}

	// The servers the assignments in this context name, for every card at once.
	assignedServers, err := sc.assignedBackends(userID, orgID)
	if err != nil {
		slog.Warn("failed to read the assigned servers", "err", err)
	}

	cardAssignments, err := sc.cardAssignments(userID, orgID)
	if err != nil {
		// Not fatal: the cards only lose their class and course.
		slog.Warn("could not read the classes of the labs", "err", err)
	}

	// Get user's effective plan so the budget gate can check remaining
	// CPU/RAM against the scenario's required size.
	effectivePlanService := paymentServices.NewEffectivePlanService(sc.db)
	var resolvedPlan *paymentModels.SubscriptionPlan
	planResult, planErr := effectivePlanService.GetUserEffectivePlan(userID, orgID)
	if planErr == nil && planResult != nil && planResult.Plan != nil {
		resolvedPlan = planResult.Plan
	}

	budgetGateActive := resolvedPlan != nil
	var quotaSvc paymentServices.QuotaService
	if budgetGateActive {
		quotaSvc = paymentServices.NewQuotaService(sc.db, effectivePlanService)
	}

	// A run the learner already has is the other thing that stops a launch, and
	// it is evaluated by the same rule the launch path applies — see
	// ScenarioSessionService.GetResumableRuns. Reported here so the card can
	// offer Resume rather than a Launch that would come back 409.
	scenarioIDs := make([]uuid.UUID, 0, len(scenarios))
	for _, s := range scenarios {
		scenarioIDs = append(scenarioIDs, s.ID)
	}
	stepCounts, stepErr := services.StepCounts(sc.db, scenarioIDs)
	if stepErr != nil {
		slog.Warn("could not count the labs' steps", "err", stepErr)
	}
	resumableRuns, resumableErr := sc.sessionService.GetResumableRuns(userID, scenarioIDs)
	if resumableErr != nil {
		// Not fatal: without this the card falls back to offering a launch, and
		// the launch itself still refuses with 409. Losing the whole listing
		// would be the worse trade.
		slog.Warn("could not load existing scenario sessions", "err", resumableErr)
	}
	examLocked, lockErr := services.ExamLockedScenarios(sc.db, userID, scenarioIDs)
	if lockErr != nil {
		// Not fatal either: the launch itself refuses a locked exam.
		slog.Warn("could not load exam attempts", "err", lockErr)
	}

	pathLocks, pathLockErr := scenarioHooks.PathLocksOf(sc.db, userID, ctx.GetStringSlice("userRoles"), scenarioIDs)
	if pathLockErr != nil {
		// Not fatal: the card only loses its lock, and the launch still refuses.
		slog.Warn("could not read the learning paths holding the labs", "err", pathLockErr)
	}

	manageable, manageErr := sc.scenarioVerdicts(ctx, scenarios, scenarioHooks.CanManageScenarios)
	if manageErr != nil {
		// Not fatal: the card only loses its Edit offer, and every edit route
		// still checks for itself.
		slog.Warn("could not decide which scenarios the caller manages", "err", manageErr)
	}
	runnable, runErr := sc.scenarioVerdicts(ctx, scenarios, scenarioHooks.CanRunScenarios)
	if runErr != nil {
		slog.Warn("could not decide which scenarios the caller runs", "err", runErr)
	}

	preparationOf, prepErr := services.LaunchPreparations(sc.db, switches, scenarios)
	if prepErr != nil {
		// Not fatal: the cards only lose the labs' usual preparation time.
		slog.Warn("could not read the labs' usual preparation times", "err", prepErr)
	}

	judge := cardJudge{sc: sc, switches: switches, quota: quotaSvc, userID: userID, orgID: orgID,
		plan: resolvedPlan, assignedServers: assignedServers}

	locale := utils.RequestLocale(ctx)
	translations, translationErr := services.LoadScenarioTranslations(sc.db, scenarioIDs, []string{locale})
	if translationErr != nil {
		// Not fatal: the cards keep the labs' own wording.
		slog.Warn("could not read the labs' translations", "locale", locale, "err", translationErr)
	}
	tags, tagsErr := services.LoadLabTagIndex(sc.db)
	if tagsErr != nil {
		// Not fatal: the cards go without their tags.
		slog.Warn("could not read the lab tags", "err", tagsErr)
	}

	// Convert to enriched output with launchability info
	output := make([]dto.AvailableScenarioOutput, 0, len(scenarios))
	for _, s := range scenarios {
		machine := s.MainTemplate()
		text := translations.Text(s, locale)
		item := dto.AvailableScenarioOutput{
			ID:                   s.ID,
			Name:                 s.Name,
			Title:                text.Title,
			Description:          text.Description,
			Difficulty:           s.Difficulty,
			Tags:                 tags.Refs(s.TagKeys, locale),
			EstimatedTimeMinutes: s.EstimatedTimeMinutes,
			InstanceType:         machine.InstanceType,
			OsType:               machine.OsType,
			IsPublic:             s.IsPublic,
			CanManage:            manageable[s.ID],
			CanRun:               runnable[s.ID],
			MachineSetting:       s.MachineSetting(),
			MachineCount:         s.MachineCount(),
			StepCount:            stepCounts[s.ID],
			Assignments:          cardAssignments[s.ID],
			PathLock:             pathLockOutput(pathLocks[s.ID]),
		}

		// A scenario offered in more than one language says so here, so the card
		// can present the choice without asking a second endpoint.
		//
		// Guarded on the declaration the row already carries: resolving coverage
		// costs a handful of queries per scenario, and this runs once per card in
		// the catalogue. Single-language scenarios — which is all of them today —
		// pay nothing.
		if s.Locales != "" {
			if locales, err := services.LaunchableLocales(sc.db, s.ID); err != nil {
				slog.Warn("failed to resolve available languages", "scenario_id", s.ID, "err", err)
			} else {
				item.AvailableLocales = locales
			}
			// The card's own words in each language, so the picker beside them
			// can change what it is describing without another request.
			if text, err := services.ScenarioTextByLocale(sc.db, s); err != nil {
				slog.Warn("failed to resolve card text", "scenario_id", s.ID, "err", err)
			} else {
				item.LocalisedText = text
			}
		}

		item.CompatibleInstanceTypes = scenarioRegistration.InstanceTypesToOutput(machine.CompatibleInstanceTypes)

		// Populate required features
		if rf, rfErr := machine.GetRequiredFeatures(); rfErr != nil {
			slog.Warn("invalid required_features for scenario", "scenario", s.Name, "err", rfErr)
		} else {
			item.RequiredFeatures = rf
		}

		provisioning, decision, blockReason := judge.provisioning(s)
		item.Launchable = blockReason == "" && provisioning.CreatesTerminal()
		item.BlockReason = blockReason
		item.Machine, item.MachineReason = decision.Machine, decision.Reason
		item.BrowserFallback = judge.browserFallback(s)
		item.Preparation = preparationOf(s, item.Machine)
		item.ResolvedDistribution = provisioning.Distribution
		item.ResolvedSize = provisioning.Size
		if provisioning.Capabilities().NeedsDeviceFit {
			item.LocalMachineMemoryMiB = services.LocalRunMemoryMiB(s)
		}

		// Budget gate: the run's machines must fit in the user's remaining
		// CPU/RAM budget together. A machine in the browser reserves none.
		if budgetGateActive && item.Launchable && provisioning.Capabilities().ServerBudget && provisioning.Size != "" {
			if reason, fitErr := judge.budgetMiss(s, provisioning); fitErr != nil {
				slog.Warn("budget fit check failed for scenario", "scenario", s.Name, "err", fitErr)
			} else if reason != "" {
				item.Launchable = false
				item.BlockReason = reason
			}
		}

		if examLocked[s.ID] {
			item.ExamLocked = true
			item.Launchable = false
			item.BlockReason = services.ExamLockReason
		}

		// After the exam lock: a run in progress is still resumed, and the
		// card needs session_exists to offer it.
		if run, ok := resumableRuns[s.ID]; ok {
			item.Launchable = false
			item.BlockReason = blockReasonSessionExists
			item.ActiveSessionID = run.Session.ID.String()
			item.ActiveSessionResumeMode = string(run.Mode)
			if run.Session.TerminalSessionID != nil {
				item.ActiveTerminalSessionID = *run.Session.TerminalSessionID
			}
		}

		// Flag scenarios visible only due to admin status. A challenge lab is
		// public for its challenge page, not for this list, so it is flagged too.
		if isAdmin && !assignedScenarioIDs[s.ID] && !s.InPublicCatalogue() {
			item.AdminOnly = true
		}

		output = append(output, item)
	}
	ctx.JSON(http.StatusOK, output)
}

// cardJudge judges every card of one catalogue request as a launch would.
type cardJudge struct {
	sc              *scenarioLaunchController
	switches        services.MachineSwitches
	quota           paymentServices.QuotaService // nil without a plan
	userID          string
	orgID           *uuid.UUID
	plan            *paymentModels.SubscriptionPlan
	assignedServers map[uuid.UUID]string
}

// provisioning is how a launch of s would build its run, judged as the launch
// judges it: where the run goes (services.RunMachine), then, for a container,
// which host and image fit, on the host the assignment names when it names
// one. The block reason says why it cannot be launched, "" when it can.
func (j cardJudge) provisioning(s models.Scenario) (services.ScenarioProvisioning, services.MachineDecision, string) {
	if services.IsLabRun(&s) {
		if reason, _ := labRunRefusal(j.sc.db, &s); reason != "" {
			return services.ScenarioProvisioning{}, services.MachineDecision{}, reason
		}
	}
	backend, assigned := j.assignedServers[s.ID]
	req := j.runRequest(s, assigned)
	if j.quota != nil {
		req.ContainerFits = j.sc.containerFits(remainingBudgetFits(j.quota, j.userID, j.plan), s, j.orgID, j.plan, backend)
	}
	decision, err := j.switches.RunMachine(j.sc.db, &s, req)
	if err != nil {
		if reason := machineBlockReason(err); reason != "" {
			return services.ScenarioProvisioning{}, services.MachineDecision{}, reason
		}
		slog.Warn("could not decide where a run of the scenario goes; judged as a container", "scenario", s.Name, "err", err)
		decision = services.MachineDecision{Machine: models.ScenarioMachineIncus}
	}
	provisioning, err := j.sc.runtimes.For(decision.Machine).Provision(s, j.orgID, j.plan, backend)
	if err != nil {
		// Separate reasons because they need different fixes: a missing
		// declared image is "install it on this backend", while
		// no_distribution is "nothing here fits this scenario at all".
		return provisioning, decision, blockReasonFor(err)
	}
	return provisioning, decision, ""
}

// browserFallback is where a launch of s goes when the learner's browser
// cannot run its machine (services.BrowserFallback). Judged apart from
// provisioning, so a card blocked for another reason still says it.
func (j cardJudge) browserFallback(s models.Scenario) string {
	_, assigned := j.assignedServers[s.ID]
	return j.switches.RunBrowserFallback(&s, j.runRequest(s, assigned))
}

// runRequest is what a launch of s from this catalogue brings to the machine
// decision.
func (j cardJudge) runRequest(s models.Scenario, assigned bool) services.RunRequest {
	return services.RunRequest{Plan: j.plan, Assigned: assigned, UserID: j.userID, OrgID: j.orgID}
}

// machineBlockReason is the block reason of a run services.RunMachine
// refuses, "" for an error that is no refusal.
func machineBlockReason(err error) string {
	if stderrors.Is(err, services.ErrScenarioNeedsContainer) {
		return blockReasonNeedsContainer
	}
	if stderrors.Is(err, services.ErrLabRunNeedsContainers) {
		return blockReasonLabTooBigForBrowser
	}
	if stderrors.Is(err, services.ErrMachineNeedsServer) {
		return blockReasonMachineNeedsServer
	}
	if stderrors.Is(err, services.ErrExamNeedsServer) {
		return blockReasonExamNeedsServer
	}
	if stderrors.Is(err, services.ErrScenarioNeedsDesktop) {
		return blockReasonDesktopUnavailable
	}
	if stderrors.Is(err, services.ErrNoBrowserImage) {
		return blockReasonNoDistribution
	}
	if stderrors.Is(err, services.ErrServerRunsRequired) {
		return blockReasonServersRequired
	}
	if stderrors.Is(err, services.ErrNeedsPaidPlan) {
		return blockReasonNeedsPaidPlan
	}
	if stderrors.Is(err, services.ErrNeedsPaidPlanOrDevice) {
		return blockReasonNeedsPaidPlanOrDevice
	}
	return ""
}

// Block reasons are a contract with the launcher, which switches its copy on
// them. Named here so the endpoint that emits one and the endpoint that refuses
// a launch for the same cause cannot drift apart in spelling.
const (
	blockReasonNoDistribution       = "no_distribution"
	blockReasonOffline              = "offline"
	blockReasonServerNotAllowed     = "server_not_allowed"
	blockReasonDeclaredImageUnavail = "declared_image_unavailable"
	blockReasonBudgetExhausted      = "budget_exhausted"
	blockReasonSizeOverPlan         = "size_over_plan"
	blockReasonSessionExists        = "session_exists"
	blockReasonNotInPlan            = "not_in_plan"

	// A Local scenario launched from a browser that cannot run its machine.
	blockReasonLocalMachineUnavailable = "local_machine_unavailable"
	// A second run in the browser while the learner has one live.
	blockReasonLocalMachineBusy = "local_machine_busy"
	// A Local crash-trap scenario: its checks need a container.
	blockReasonNeedsContainer = "needs_container"
	// A Local lab with an exam (services.ErrExamNeedsServer).
	blockReasonExamNeedsServer = "exam_needs_server"
	// A Local lab with a virtual machine or a machine with extra disks
	// (services.ErrMachineNeedsServer).
	blockReasonMachineNeedsServer = "machine_needs_server"
	// A Local lab of more machines, switches or cables than the browser runs
	// (services.ErrLabRunNeedsContainers).
	blockReasonLabTooBigForBrowser = "lab_too_big_for_browser"
	// A Local lab for a learner whose organization requires server runs
	// (services.ErrServerRunsRequired).
	blockReasonServersRequired = "servers_required"
	// A server lab for a learner whose plan runs labs in the browser only
	// (services.ErrNeedsPaidPlan).
	blockReasonNeedsPaidPlan = paymentModels.ReasonNeedsPaidPlan
	// A By account lab their browser cannot run, for the same learner: another
	// browser or a paid plan runs it (services.ErrNeedsPaidPlanOrDevice).
	blockReasonNeedsPaidPlanOrDevice = "needs_paid_plan_or_device"
	// A lab that needs its desktop, where none can be shown: on a server, or
	// while the platform's desktop switch is off.
	blockReasonDesktopUnavailable = "desktop_unavailable"
	// A lab of several machines while the platform's multi_machine_labs
	// switch is off.
	blockReasonMultiMachineLabsOff = "multi_machine_labs_off"
	// A lab of more machines than the platform runs (LabMachinesCeiling).
	blockReasonTooManyMachines = "too_many_machines"
	// Another lab run of the learner's is being created: retry once it is.
	blockReasonLabRunInProgress = "lab_run_in_progress"

	// Resume refusals.
	reasonRunOver          = "run_over"
	reasonResumeInProgress = "resume_in_progress"
	reasonResumeRetry      = "resume_retry"
)

// respondSessionExists refuses a launch because the learner already has a run
// of this scenario to resume; the launcher offers Resume on this reason.
func respondSessionExists(ctx *gin.Context) {
	ctx.JSON(http.StatusConflict, sessionExistsBody())
}

func sessionExistsBody() gin.H {
	return gin.H{
		"error_code":    http.StatusConflict,
		"error_message": "A run of this scenario is already in progress.",
		"reason":        blockReasonSessionExists,
	}
}

// respondPreviewBlocked is respondSessionExists for a preview, naming the
// author's own run that blocks it (session_id) so the editor can offer to
// abandon that run and preview again. Without the id the refusal is the same.
func (sc *scenarioLaunchController) respondPreviewBlocked(ctx *gin.Context, userID string, scenarioID uuid.UUID) {
	body := sessionExistsBody()
	runs, err := sc.sessionService.GetResumableRuns(userID, []uuid.UUID{scenarioID})
	if err != nil {
		slog.Warn("failed to find the run blocking a scenario preview", "userID", userID, "scenarioID", scenarioID, "err", err)
	} else if run, ok := runs[scenarioID]; ok {
		body["session_id"] = run.Session.ID
	}
	ctx.JSON(http.StatusConflict, body)
}

// respondExamLocked refuses a launch or an abandon because the learner's one
// exam attempt is used; the launcher hides Relaunch and Start over on it.
func respondExamLocked(ctx *gin.Context) {
	ctx.JSON(http.StatusConflict, examLockedBody())
}

func examLockedBody() gin.H {
	return gin.H{
		"error_code":    http.StatusConflict,
		"error_message": services.ErrExamAlreadySubmitted.Error(),
		"reason":        services.ExamLockReason,
	}
}

// blockReasonFor names why a scenario could not be resolved: the code a
// catalogue card shows and a launch is refused with (provisioningRefusal).
func blockReasonFor(err error) string {
	switch {
	case stderrors.Is(err, terminalServices.ErrBackendNotAllowed):
		return blockReasonServerNotAllowed
	case stderrors.Is(err, services.ErrBackendCatalogUnavailable):
		return blockReasonOffline
	case stderrors.Is(err, services.ErrDeclaredImageUnavailable):
		return blockReasonDeclaredImageUnavail
	default:
		return blockReasonNoDistribution
	}
}

// respondProvisioningFailure answers a request whose scenario could not be
// resolved (provisioningRefusal).
func respondProvisioningFailure(ctx *gin.Context, scenarioName string, err error) {
	provisioningRefusal(scenarioName, err).respond(ctx)
}

// budgetMissReason names WHY a run of footprint does not fit, "" when it
// does. A run larger than the plan itself never fits, however much the
// learner stops, so reporting it as an exhausted budget sent them hunting for
// sessions they did not have — the launcher told a learner with nothing
// running that their "budget is fully used by your current sessions". A lab's
// machines are weighed together: no plan caps their count, its budget does.
//
// The arithmetic belongs to the quota service; this only chooses which of its
// answers to name. On an idle account only the plan's size counts.
func budgetMissReason(quota paymentServices.QuotaService, userID string, plan *paymentModels.SubscriptionPlan, footprint dto.LaunchFootprint, horizon launchHorizon) (string, error) {
	if !quota.PlanHolds(plan, footprint.CPU, footprint.MemoryMB) {
		return blockReasonSizeOverPlan, nil
	}
	if horizon == launchOnIdleAccount {
		return "", nil
	}
	check, err := quota.CheckBudget(userID, nil, plan, footprint.CPU, footprint.MemoryMB)
	if err != nil {
		return "", err
	}
	if !check.Allowed {
		return blockReasonBudgetExhausted, nil
	}
	return "", nil
}

// LaunchScenario godoc
// @Summary Launch a scenario with auto-provisioned terminal
// @Description Creates a terminal session and starts a scenario session in one call
// @Tags scenario-sessions
// @Accept json
// @Produce json
// @Param input body dto.LaunchScenarioInput true "Launch input"
// @Success 200 {object} dto.LaunchScenarioResponse
// @Failure 400 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 409 {object} errors.APIError
// @Failure 503 {object} errors.APIError
// @Router /scenario-sessions/launch [post]
// @Security BearerAuth
func (sc *scenarioLaunchController) LaunchScenario(ctx *gin.Context) {
	var input dto.LaunchScenarioInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid input: "+err.Error())
		return
	}

	userID := ctx.GetString("userId")
	scenarioID, err := uuid.Parse(input.ScenarioID)
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return
	}

	// Load scenario with CompatibleInstanceTypes and Steps
	var scenario models.Scenario
	if err := services.LabTopologyPreload(sc.db).Preload("Steps").First(&scenario, scenarioID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
		return
	}

	if !validLocalMachineUnavailable(ctx, input.LocalMachineUnavailable) {
		return
	}

	// Everything that refuses a launch before a terminal exists, the dunning
	// gate included, so a refused launch leaves nothing behind. StartScenario
	// re-checks the run in progress and the exam lock in its transaction for
	// the race.
	orgID := paymentMiddleware.OrgContextID(ctx)
	planResult := launchPlanOf(ctx)
	placement, refusal, err := sc.judgeLaunch(launchRequest{
		UserID: userID, Admin: access.IsAdmin(ctx.GetStringSlice("userRoles")), Scenario: &scenario,
		OrgID: orgID, Plan: planResult, Backend: input.Backend,
		LocalUnavailable: input.LocalMachineUnavailable, Horizon: launchNow,
		ByTrainer: ctx.GetBool(launchedByTrainerKey),
	})
	if err != nil {
		slog.Error("failed to judge a scenario launch", "userID", userID, "scenarioID", scenarioID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to start scenario session. Please try again or contact support.")
		return
	}
	if refusal != nil {
		refusal.respond(ctx)
		return
	}
	plan := planResult.Plan
	decision := placement.Decision

	terminalResp, ok := sc.provisionScenarioTerminal(ctx, userID, &scenario, input.Locale, placement.Provisioning, orgID, plan)
	if !ok {
		return
	}

	// Create scenario session
	session, startErr := sc.sessionService.StartScenario(userID, scenarioID, terminalResp.SessionID, input.Locale)
	if startErr != nil {
		// The new terminal has no usable run and would only hold budget. A run
		// already bound to it is left to the resume rule: a crash-trap one is
		// over, a normal one stays rebuildable — both harmless.
		if delErr := sc.terminalService.DeleteSession(terminalResp.SessionID); delErr != nil {
			slog.Warn("failed to delete the terminal of a failed scenario launch",
				"terminal_session_id", terminalResp.SessionID, "err", delErr)
		}
		if stderrors.Is(startErr, services.ErrActiveSessionExists) {
			respondSessionExists(ctx)
			return
		}
		if stderrors.Is(startErr, services.ErrExamAlreadySubmitted) {
			respondExamLocked(ctx)
			return
		}
		slog.Error("failed to start scenario session", "userID", userID, "scenarioID", scenarioID, "err", startErr)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to start scenario session. Please try again or contact support.")
		return
	}

	sc.respondLaunched(ctx, session, decision)
}

// provisionScenarioTerminal creates the terminal a scenario run is built on:
// the machine provisioning resolved, owned by userID, paid for by plan and
// filed under orgID, started by the runtime provisioning names
// (MachineRuntime.StartRun). It is everything a launch, a preview and a
// rebuild share between knowing what to build and having a terminal to build
// it on, so the three cannot drift apart on any of it. A lab of several
// machines must be allowed as a lab run (labRunRefusal) on a runtime that runs
// lab runs; one that runs a single machine starts its main machine, as a run
// that went to the browser before its lab gained machines is rebuilt. On
// failure it has answered the request, and reports false.
func (sc *scenarioLaunchController) provisionScenarioTerminal(ctx *gin.Context, userID string, scenario *models.Scenario, locale string, provisioning services.ScenarioProvisioning, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) (*terminalDto.TerminalSessionResponse, bool) {
	if !sc.ensureTerminalKey(ctx, userID) {
		return nil, false
	}
	runtime := sc.runtimes.For(provisioning.Runtime())
	if services.IsLabRun(scenario) && runtime.Capabilities(true).RunsLabRuns() {
		if reason, message := labRunRefusal(sc.db, scenario); reason != "" {
			ctx.JSON(http.StatusForbidden, gin.H{"error_code": http.StatusForbidden, "reason": reason, "error_message": message})
			return nil, false
		}
	}
	started, err := runtime.StartRun(services.RunSpec{
		UserID: userID, Lab: scenario, Locale: locale, Main: provisioning, OrgID: orgID, Plan: plan,
	})
	if err != nil {
		respondRunStartFailure(ctx, userID, scenario.Name, err)
		return nil, false
	}
	return started, true
}

// respondRunStartFailure answers a run that did not start, by what stopped
// it: its preparation, a lab run already starting, tt-backend refusing the
// lab's network, or the start itself.
func respondRunStartFailure(ctx *gin.Context, userID, scenarioName string, err error) {
	if notPrepared, ok := stderrors.AsType[*services.RunNotPrepared](err); ok {
		respondRunNotPrepared(ctx, userID, scenarioName, notPrepared)
		return
	}
	if stderrors.Is(err, terminalServices.ErrLabRunStarting) {
		ctx.JSON(http.StatusTooManyRequests, gin.H{"error_code": http.StatusTooManyRequests,
			"error_message": err.Error(), "reason": blockReasonLabRunInProgress})
		return
	}
	if reason := machineBlockReason(err); reason != "" {
		machineRefusalWithReason(reason, err).respond(ctx)
		return
	}
	if refused, ok := stderrors.AsType[*terminalServices.LabRunRefused](err); ok {
		slog.Warn("tt-backend refused a lab run", "scenario", scenarioName, "reason", refused.Reason)
		errors.Respond(ctx, http.StatusUnprocessableEntity, "This lab's network cannot be built: "+refused.Reason)
		return
	}
	respondTerminalStartFailure(ctx, userID, scenarioName, err)
}

// respondRunNotPrepared answers a run whose preparation failed, by stage.
func respondRunNotPrepared(ctx *gin.Context, userID, scenarioName string, failure *services.RunNotPrepared) {
	switch failure.Stage {
	case services.RunStageTerms:
		slog.Error("failed to fetch terminal terms", "err", failure.Err)
		errors.Respond(ctx, http.StatusServiceUnavailable, "Terminal service unavailable")
	case services.RunStageProvisioning:
		respondProvisioningFailure(ctx, scenarioName, failure.Err)
	default:
		slog.Error("failed to compose the scenario terminal", "scenario", scenarioName, "userID", userID, "err", failure.Err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to start terminal session. Please try again or contact support.")
	}
}

// labRunRefusal is why lab may not be launched as a lab run, as a block
// reason and a message, "" when it may: the one rule the launch and the
// catalogue card apply. Whether its machines fit the learner's plan is the
// budget's question, asked when the run starts.
func labRunRefusal(db *gorm.DB, lab *models.Scenario) (string, string) {
	if !terminalServices.MultiMachineLabsEnabled(db) {
		return blockReasonMultiMachineLabsOff, "Labs with several machines are not available on this platform."
	}
	if !terminalServices.MayHaveLabMachines(db, lab.MachineCount()) {
		return blockReasonTooManyMachines, fmt.Sprintf("A lab may not have more than %d machines.", terminalServices.LabMachinesCeiling)
	}
	return "", ""
}

// decideMachine asks services.RunMachine where a new run goes (machineFor).
// On a refusal it has answered the request, and reports false.
func (sc *scenarioLaunchController) decideMachine(ctx *gin.Context, scenario *models.Scenario, req services.RunRequest) (services.MachineDecision, bool) {
	if !validLocalMachineUnavailable(ctx, req.LocalUnavailable) {
		return services.MachineDecision{}, false
	}
	decision, refusal, err := sc.machineFor(scenario, req)
	if err != nil {
		slog.Error("failed to decide where a scenario run goes", "scenario", scenario.Name, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to start the scenario run")
		return services.MachineDecision{}, false
	}
	if refusal != nil {
		refusal.respond(ctx)
		return services.MachineDecision{}, false
	}
	return decision, true
}

// validLocalMachineUnavailable answers 400 and reports false on a reason the
// launcher may not give for a browser that cannot run a machine.
func validLocalMachineUnavailable(ctx *gin.Context, reason string) bool {
	if services.ValidLocalMachineUnavailable(reason) {
		return true
	}
	errors.Respond(ctx, http.StatusBadRequest, "Invalid local_machine_unavailable: one of "+strings.Join(services.LocalMachineUnavailableReasons, ", "))
	return false
}

// containerFits says whether a container of scenario fits the budget
// sizeFits weighs, as the launch's own budget check judges it (QuotaService).
// A container that cannot be placed is not weighed: the launch then reports
// why.
func (sc *scenarioLaunchController) containerFits(sizeFits func(sizeKey string) (bool, error), scenario models.Scenario, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan, backend string) func() (bool, error) {
	return func() (bool, error) {
		provisioning, err := sc.provisioningService.Resolve(scenario, orgID, plan, backend)
		if err != nil || provisioning.Size == "" {
			return true, nil
		}
		return sizeFits(provisioning.Size)
	}
}

// budgetMiss is why the learner's budget does not take every machine of a
// run of s at once (budgetMissReason), main being its main machine's
// provisioning; "" when it does.
func (j cardJudge) budgetMiss(s models.Scenario, main services.ScenarioProvisioning) (string, error) {
	footprint, err := j.sc.footprintOf(&s, main, j.orgID, j.plan)
	if err != nil {
		return "", err
	}
	return budgetMissReason(j.quota, j.userID, j.plan, footprint, launchNow)
}

// footprintOf sums the sizes every machine of a run of s takes, main being
// its main machine's provisioning: the amount the launch's budget check
// weighs (StartLabRun sums the same sizes).
func (sc *scenarioLaunchController) footprintOf(s *models.Scenario, main services.ScenarioProvisioning, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) (dto.LaunchFootprint, error) {
	sizes, err := sc.provisioningService.RunSizes(s, main, orgID, plan)
	if err != nil {
		return dto.LaunchFootprint{}, err
	}
	footprint := dto.LaunchFootprint{Machines: len(sizes)}
	for _, key := range sizes {
		size, ok := catalog.LookupSize(key)
		if !ok {
			return dto.LaunchFootprint{}, fmt.Errorf("unknown size %q", key)
		}
		footprint.CPU, footprint.MemoryMB = footprint.CPU+size.CPU, footprint.MemoryMB+size.MemoryMB
	}
	return footprint, nil
}

// remainingBudgetFits weighs a size against what remains of userID's budget.
func remainingBudgetFits(quota paymentServices.QuotaService, userID string, plan *paymentModels.SubscriptionPlan) func(sizeKey string) (bool, error) {
	return func(sizeKey string) (bool, error) { return quota.RemainingBudgetFits(userID, nil, plan, sizeKey) }
}

// launchPlanOf is the plan the plan chain put on a launch request: the
// EffectivePlanResult InjectEffectivePlan resolved (the dunning rule reads its
// subscription), or the bare subscription_plan when only that was set; nil
// without either.
func launchPlanOf(ctx *gin.Context) *paymentServices.EffectivePlanResult {
	if result, _ := ctx.Value("effective_plan_result").(*paymentServices.EffectivePlanResult); result != nil {
		return result
	}
	if plan, _ := ctx.Value("subscription_plan").(*paymentModels.SubscriptionPlan); plan != nil {
		return &paymentServices.EffectivePlanResult{Plan: plan}
	}
	return nil
}

// quotaService is the budget engine the launch's own check uses.
func (sc *scenarioLaunchController) quotaService() paymentServices.QuotaService {
	return paymentServices.NewQuotaService(sc.db, paymentServices.NewEffectivePlanService(sc.db))
}

// withMachines drops the labs read without their machine template, logging
// each: every card reads the machine, and one broken lab must not take the
// whole catalogue down.
func withMachines(scenarios []models.Scenario) []models.Scenario {
	kept := scenarios[:0]
	for i := range scenarios {
		if _, err := scenarios[i].Template(); err != nil {
			slog.Error("scenario left out of the catalogue", "scenario_id", scenarios[i].ID, "err", err)
			continue
		}
		kept = append(kept, scenarios[i])
	}
	return kept
}

// resolveProvisioning is how the run's machine is built (provisioningFor).
// On failure it has answered the request, and reports false.
func (sc *scenarioLaunchController) resolveProvisioning(ctx *gin.Context, scenario models.Scenario, machine string, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan, backend string) (services.ScenarioProvisioning, bool) {
	provisioning, refusal, err := sc.provisioningFor(scenario, machine, orgID, plan, backend)
	if err != nil {
		slog.Error("cannot build the machine of a scenario", "scenario_id", scenario.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to load the scenario's machine")
		return services.ScenarioProvisioning{}, false
	}
	if refusal != nil {
		refusal.respond(ctx)
		return services.ScenarioProvisioning{}, false
	}
	return provisioning, true
}

// ensureTerminalKey gives userID a terminal key if they have none: every
// terminal row, a local machine's included, belongs to one. On failure it has
// answered the request, and reports false.
func (sc *scenarioLaunchController) ensureTerminalKey(ctx *gin.Context, userID string) bool {
	_, keyErr := sc.terminalService.GetUserKey(userID)
	if keyErr != nil {
		user, userErr := casdoorsdk.GetUserByUserId(userID)
		keyName := "auto-" + userID
		if userErr == nil && user != nil && user.Email != "" {
			keyName = "auto-" + user.Email
		}
		if createErr := sc.terminalService.CreateUserKey(userID, keyName); createErr != nil {
			if stderrors.Is(createErr, authModels.ErrAccountBlocked) {
				errors.Respond(ctx, http.StatusForbidden, createErr.Error())
				return false
			}
			if httperrors.WriteSessionStartBlocked(ctx, createErr) {
				return false
			}
			slog.Error("failed to create terminal key for user", "userID", userID, "err", createErr)
			errors.Respond(ctx, http.StatusInternalServerError, "Failed to provision terminal access")
			return false
		}
	}
	return true
}

// respondTerminalStartFailure answers a scenario terminal that could not be
// started, with the structured refusals the terminal creation route emits.
func respondTerminalStartFailure(ctx *gin.Context, userID, scenarioName string, err error) {
	slog.Error("failed to create terminal session for scenario", "scenario", scenarioName, "userID", userID, "err", err)
	// Budget exhaustion answers the same structured 403 the terminal
	// creation route emits — the launcher renders honest budget copy
	// from it instead of a generic failure.
	if httperrors.WriteSessionStartBlocked(ctx, err) {
		return
	}
	if httperrors.WriteBudgetRejection(ctx, err, userID) {
		return
	}
	if httperrors.WriteDiskQuotaExceeded(ctx, err) {
		return
	}
	if httperrors.WriteHostUnavailable(ctx, err) {
		return
	}
	if stderrors.Is(err, terminalServices.ErrLocalMachineBusy) {
		ctx.JSON(http.StatusConflict, gin.H{
			"error_code":    http.StatusConflict,
			"error_message": err.Error(),
			"reason":        blockReasonLocalMachineBusy,
		})
		return
	}
	// The upstream text names hosts and endpoints: the learner gets a
	// fixed answer, the log keeps the detail.
	if httperrors.IsPlanRefusal(err) {
		ctx.JSON(http.StatusForbidden, notInPlanBody())
		return
	}
	errors.Respond(ctx, http.StatusInternalServerError, "Failed to start terminal session. Please try again or contact support.")
}

// notInPlanBody refuses a machine the learner's plan does not cover.
func notInPlanBody() gin.H {
	return gin.H{
		"error_code":    http.StatusForbidden,
		"error_message": "Your plan does not cover the machine this scenario needs.",
		"reason":        blockReasonNotInPlan,
	}
}

// launchResponse is what a launch, a preview or a resume answers: the run, its
// terminal and, while it is being built, how long the client may wait.
func (sc *scenarioLaunchController) launchResponse(session *models.ScenarioSession) dto.LaunchScenarioResponse {
	resp := dto.LaunchScenarioResponse{
		ScenarioSessionID:          session.ID.String(),
		Machine:                    session.Machine,
		Status:                     session.Status,
		ProvisioningPhase:          session.ProvisioningPhase,
		ProvisioningTimeoutSeconds: sc.sessionService.CurrentStepProvisioningTimeout(session),
	}
	if session.TerminalSessionID != nil {
		resp.TerminalSessionID = *session.TerminalSessionID
	}
	return resp
}

// openClassMembershipIDs: see services.OpenClassMembershipIDs.
func (b *scenarioControllerBase) openClassMembershipIDs(userID string) ([]uuid.UUID, error) {
	return services.OpenClassMembershipIDs(b.db, userID)
}

// rejectWithoutScenarioAccess answers 403 and reports true when userID may not
// run scenarioID (accessRefusal); administrators always may.
func (sc *scenarioLaunchController) rejectWithoutScenarioAccess(ctx *gin.Context, userID string, scenarioID uuid.UUID) bool {
	refusal, err := sc.accessRefusal(userID, access.IsAdmin(ctx.GetStringSlice("userRoles")), scenarioID)
	if err != nil {
		slog.Error("failed to check scenario access", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to verify access")
		return true
	}
	if refusal != nil {
		refusal.respond(ctx)
		return true
	}
	return false
}

// checkScenarioAccess: see services.CheckScenarioAccess.
func (b *scenarioControllerBase) checkScenarioAccess(userID string, scenarioID uuid.UUID) (bool, error) {
	return services.CheckScenarioAccess(b.db, userID, scenarioID)
}

// contextAssignments scopes a query to the open assignments that reach userID
// in the organization context orgID: that organization's classes the user
// belongs to, and the organization itself; with no context, the user's classes
// outside any organization. It is the one answer to "which assignments are in
// play here": the catalogue lists their scenarios and a launch builds on the
// server they name. nil when none can reach the user.
//
// Narrower than checkScenarioAccess on purpose: access asks whether the user
// may run a scenario at all, wherever it was assigned to them.
func (b *scenarioControllerBase) contextAssignments(userID string, orgID *uuid.UUID) (*gorm.DB, error) {
	classes := b.db.Model(&groupModels.GroupMember{}).
		Joins("JOIN class_groups cg ON cg.id = group_members.group_id").
		Where("group_members.user_id = ? AND group_members.is_active = true", userID).
		Scopes(entityManagementModels.NotArchived("cg"), terminalModels.ExcludeClassBlocked,
			terminalModels.ExcludeOrgBlocked("group_members.user_id", "cg.organization_id"))
	if orgID != nil {
		classes = classes.Where("cg.organization_id = ?", *orgID)
	} else {
		classes = classes.Where("cg.organization_id IS NULL")
	}
	var groupIDs []uuid.UUID
	if err := classes.Pluck("group_members.group_id", &groupIDs).Error; err != nil {
		return nil, err
	}

	var conditions []string
	var args []any
	if len(groupIDs) > 0 {
		conditions = append(conditions, "(scope = 'group' AND group_id IN ?)")
		args = append(args, groupIDs)
	}
	if orgID != nil {
		// Not when the user is blocked in that organization.
		conditions = append(conditions, `(scope = 'org' AND organization_id = ? AND NOT EXISTS (SELECT 1 FROM session_blocks sb
			WHERE sb.user_id = ? AND sb.scope_type = ? AND sb.scope_id = scenario_assignments.organization_id))`)
		args = append(args, *orgID, userID, terminalModels.SessionBlockScopeOrg)
	}
	if len(conditions) == 0 {
		return nil, nil
	}

	return b.db.Model(&models.ScenarioAssignment{}).
		Scopes(models.OpenAssignments(time.Now())).
		Where(strings.Join(conditions, " OR "), args...), nil
}

// assignedBackends maps each scenario assigned in this context to the server
// its assignment names; "" (or no entry) lets the system place the run. A
// class assignment wins over the organization's, a newer one over an older.
func (b *scenarioControllerBase) assignedBackends(userID string, orgID *uuid.UUID) (map[uuid.UUID]string, error) {
	assignments, err := b.contextAssignments(userID, orgID)
	if err != nil || assignments == nil {
		return nil, err
	}
	var rows []struct {
		ScenarioID uuid.UUID
		Backend    string
	}
	if err := assignments.
		Select("scenario_id", "backend").
		Order("CASE WHEN scope = 'group' THEN 0 ELSE 1 END").
		Order("created_at DESC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	backends := make(map[uuid.UUID]string, len(rows))
	for _, r := range rows {
		if _, seen := backends[r.ScenarioID]; !seen {
			backends[r.ScenarioID] = r.Backend
		}
	}
	return backends, nil
}

// cardAssignments gives, for each scenario assigned in this context, the
// classes and courses it belongs to there.
func (b *scenarioControllerBase) cardAssignments(userID string, orgID *uuid.UUID) (map[uuid.UUID][]dto.CardAssignment, error) {
	assignments, err := b.contextAssignments(userID, orgID)
	if err != nil || assignments == nil {
		return nil, err
	}
	var rows []models.ScenarioAssignment
	if err := assignments.Order("created_at").Find(&rows).Error; err != nil {
		return nil, err
	}
	var classes []groupModels.ClassGroup
	groupIDs := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		if row.GroupID != nil {
			groupIDs = append(groupIDs, *row.GroupID)
		}
	}
	if err := b.db.Select("id", "display_name").Where("id IN ?", groupIDs).Find(&classes).Error; err != nil {
		return nil, err
	}
	classNames := make(map[uuid.UUID]string, len(classes))
	for _, class := range classes {
		classNames[class.ID] = class.DisplayName
	}

	var pathIDs []uuid.UUID
	for _, row := range rows {
		if row.LearningPathID != nil {
			pathIDs = append(pathIDs, *row.LearningPathID)
		}
	}
	places, err := services.LoadPathPlaces(b.db, pathIDs)
	if err != nil {
		return nil, err
	}
	byScenario := make(map[uuid.UUID][]dto.CardAssignment, len(rows))
	for _, row := range rows {
		card := dto.CardAssignment{GroupID: row.GroupID, CourseName: row.CourseName, Deadline: row.Deadline,
			PathPlace: places.Of(row.LearningPathID, row.ScenarioID)}
		if row.GroupID != nil {
			card.GroupName = classNames[*row.GroupID]
		}
		byScenario[row.ScenarioID] = append(byScenario[row.ScenarioID], card)
	}
	return byScenario, nil
}

// PreviewScenario starts the caller's preview of a scenario on a new terminal,
// from its first step or from the step named by from_step_order. Whoever may
// run the scenario (canRunScenarioByID) may preview it: teachers preview every
// lab of their organisation, which is how they choose what to assign.
func (sc *scenarioLaunchController) PreviewScenario(ctx *gin.Context) {
	scenarioID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return
	}

	userID := ctx.GetString("userId")

	// Load scenario with CompatibleInstanceTypes and Steps
	var scenario models.Scenario
	if err := services.LabTopologyPreload(sc.db).Preload("Steps").First(&scenario, scenarioID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
		return
	}

	// The body is optional: an empty one previews from the first step on the
	// default backend.
	var body struct {
		Backend        string `json:"backend"`
		FromStepOrder  *int   `json:"from_step_order"`
		OrganizationID string `json:"organization_id"`
		// See dto.LaunchScenarioInput.LocalMachineUnavailable.
		LocalMachineUnavailable string `json:"local_machine_unavailable"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil && !stderrors.Is(err, io.EOF) {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid request body")
		return
	}
	backend := ctx.Query("backend")
	if backend == "" {
		backend = body.Backend
	}

	// The organization the preview runs in — its plan pays for the terminal,
	// its backends host it, and the terminal is its. An org scenario never
	// leaves its org; a platform scenario runs in the org the caller is
	// working in, named by the query or the body.
	previewOrgID := scenario.OrganizationID
	if previewOrgID == nil {
		requestOrg := ctx.Query("organization_id")
		if requestOrg == "" {
			requestOrg = body.OrganizationID
		}
		if requestOrg != "" {
			parsed, parseErr := uuid.Parse(requestOrg)
			if parseErr != nil {
				errors.Respond(ctx, http.StatusBadRequest, "Invalid organization_id")
				return
			}
			previewOrgID = &parsed
		}
	}
	previewOrgID = sc.organizationToRunIn(ctx, previewOrgID)

	// Every refusal below comes before a terminal exists: a refused preview
	// must not leave one behind holding budget.
	if sc.refusePreview(ctx, scenarioID) {
		return
	}

	var previewOpts []services.PreviewOption

	if sc.rejectIfArchived(ctx, &scenario) {
		return
	}

	if body.FromStepOrder != nil {
		if services.FindStepByOrder(scenario.Steps, *body.FromStepOrder) == nil {
			errors.Respond(ctx, http.StatusBadRequest, fmt.Sprintf("Scenario has no step %d", *body.FromStepOrder))
			return
		}
		previewOpts = append(previewOpts, services.WithStartAtStep(*body.FromStepOrder))
	}

	// Dunning gate (MANDATORY on every new session-creation route): preview
	// provisions a real terminal. This route has no InjectEffectivePlan
	// middleware, so the plan is resolved, and gated, here — before the
	// resolution, which reads the plan's backends.
	planResult, ok := sc.resolveTerminalPlan(ctx, userID, previewOrgID)
	if !ok {
		return
	}

	// A preview builds the same machine the learners will get, so it asks the
	// same question of the same owner rather than composing one of its own.
	// The author previews as a learner launching on their own would.
	decision, ok := sc.decideMachine(ctx, &scenario, services.RunRequest{
		Plan: planResult.Plan, LocalUnavailable: body.LocalMachineUnavailable, UserID: userID, OrgID: previewOrgID,
		ContainerFits: sc.containerFits(remainingBudgetFits(sc.quotaService(), userID, planResult.Plan), scenario, previewOrgID, planResult.Plan, backend),
	})
	if !ok {
		return
	}
	provisioning, ok := sc.resolveProvisioning(ctx, scenario, decision.Machine, previewOrgID, planResult.Plan, backend)
	if !ok {
		return
	}

	// The author's previous preview makes way for this one — deleted before
	// the new terminal is created, so its budget is free for it. A real run of
	// theirs is never replaced.
	previousTerminal, replaceErr := sc.sessionService.ReplacePreviewRun(userID, scenarioID)
	if stderrors.Is(replaceErr, services.ErrActiveSessionExists) {
		sc.respondPreviewBlocked(ctx, userID, scenarioID)
		return
	}
	if replaceErr != nil {
		slog.Error("failed to replace the previous scenario preview", "userID", userID, "scenarioID", scenarioID, "err", replaceErr)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to start preview session. Please try again or contact support.")
		return
	}
	if previousTerminal != "" {
		if delErr := sc.terminalService.DeleteSession(previousTerminal); delErr != nil {
			slog.Warn("failed to delete the terminal of a replaced scenario preview",
				"terminal_session_id", previousTerminal, "err", delErr)
		}
	}

	terminalResp, provisioned := sc.provisionScenarioTerminal(ctx, userID, &scenario, "", provisioning, previewOrgID, planResult.Plan)
	if !provisioned {
		return
	}

	// Asked again now the terminal exists: the caller may have lost the right
	// while it was being created, and then the terminal is not theirs to use.
	if sc.refusePreview(ctx, scenarioID) {
		if delErr := sc.terminalService.DeleteSession(terminalResp.SessionID); delErr != nil {
			slog.Warn("failed to delete the terminal of a refused scenario preview",
				"terminal_session_id", terminalResp.SessionID, "err", delErr)
		}
		return
	}

	// Create preview session (skips assignment check, sets IsPreview)
	session, startErr := sc.sessionService.PreviewScenario(userID, scenarioID, terminalResp.SessionID, previewOpts...)
	if startErr != nil {
		// Same as a failed launch: the new terminal has no usable run and would
		// only hold budget.
		if delErr := sc.terminalService.DeleteSession(terminalResp.SessionID); delErr != nil {
			slog.Warn("failed to delete the terminal of a failed scenario preview",
				"terminal_session_id", terminalResp.SessionID, "err", delErr)
		}
		if stderrors.Is(startErr, services.ErrActiveSessionExists) {
			sc.respondPreviewBlocked(ctx, userID, scenarioID)
			return
		}
		slog.Error("failed to start preview session", "userID", userID, "scenarioID", scenarioID, "err", startErr)
		errors.Respond(ctx, http.StatusInternalServerError, startErr.Error())
		return
	}

	sc.respondLaunched(ctx, session, decision)
}

// respondLaunched answers a started run, and records on it why it went where
// it did, for the trainer who reads which learners the quota moved.
func (sc *scenarioLaunchController) respondLaunched(ctx *gin.Context, session *models.ScenarioSession, decision services.MachineDecision) {
	if decision.Reason != "" {
		if err := sc.db.Model(session).Update("machine_reason", decision.Reason).Error; err != nil {
			slog.Warn("could not record why the run went where it did", "session_id", session.ID, "err", err)
		}
	}
	resp := sc.launchResponse(session)
	resp.MachineReason = decision.Reason
	ctx.JSON(http.StatusOK, resp)
}

// refusePreview answers the request and reports true unless the caller may
// run the scenario (canRunScenarioByID), the one rule for previewing.
func (sc *scenarioLaunchController) refusePreview(ctx *gin.Context, scenarioID uuid.UUID) bool {
	_, allowed, err := sc.canRunScenarioByID(ctx, scenarioID)
	if err != nil {
		slog.Error("failed to check scenario run access", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check preview access")
		return true
	}
	if !allowed {
		errors.Respond(ctx, http.StatusForbidden, "not authorized to preview this scenario")
		return true
	}
	return false
}

// respondRunOver refuses a resume because the run cannot be returned to: it
// ended, or its container was the run (crash traps, preview) and is gone.
func respondRunOver(ctx *gin.Context) {
	ctx.JSON(http.StatusConflict, gin.H{
		"error_code":    http.StatusConflict,
		"error_message": "This run is over and cannot be resumed.",
		"reason":        reasonRunOver,
	})
}

// isActiveOrgMember reports whether userID is an active member of orgID, in
// any role.
func (sc *scenarioLaunchController) isActiveOrgMember(userID string, orgID uuid.UUID) bool {
	var count int64
	sc.db.Model(&orgModels.OrganizationMember{}).
		Where("user_id = ? AND organization_id = ? AND is_active = true", userID, orgID).
		Count(&count)
	return count > 0
}

// ResumeScenario godoc
// @Summary Resume a scenario run
// @Description Gets the learner back into their open run, whatever became of its terminal: a live terminal is returned as is, a paused one is started in place, and a normal run whose container is gone is rebuilt on a new terminal at its current step, progress untouched.
// @Tags scenario-sessions
// @Produce json
// @Param id path string true "Scenario session ID"
// @Success 200 {object} dto.LaunchScenarioResponse
// @Failure 402 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 409 {object} errors.APIError
// @Failure 503 {object} errors.APIError
// @Router /scenario-sessions/{id}/resume [post]
// @Security BearerAuth
func (sc *scenarioLaunchController) ResumeScenario(ctx *gin.Context) {
	sessionID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid session ID")
		return
	}
	var run models.ScenarioSession
	if err := sc.db.First(&run, "id = ?", sessionID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return
	}
	mode, err := sc.sessionService.ResumeModeOf(&run)
	if err != nil {
		slog.Error("failed to judge a scenario run for resume", "session_id", run.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to resume the scenario run")
		return
	}

	if mode == services.ResumeModePaused {
		if sc.resumePausedRun(ctx, &run) {
			return
		}
		// tt-backend no longer had the container, and the terminal row now
		// says so: the rule judges the run again — rebuilt if it may be, over
		// if its container was the run.
		if mode, err = sc.sessionService.ResumeModeOf(&run); err != nil {
			slog.Error("failed to judge a scenario run for resume", "session_id", run.ID, "err", err)
			errors.Respond(ctx, http.StatusInternalServerError, "Failed to resume the scenario run")
			return
		}
	}
	switch mode {
	case services.ResumeModeLive:
		ctx.JSON(http.StatusOK, sc.launchResponse(&run))
	case services.ResumeModePaused:
		// Only after a lost container whose deleted state could not be saved:
		// neither a rebuild nor the end of the run is known, so nothing is
		// created on a guess and the learner tries again.
		ctx.JSON(http.StatusServiceUnavailable, gin.H{
			"error_code":    http.StatusServiceUnavailable,
			"error_message": "Your environment could not be resumed right now. Please try again.",
			"reason":        reasonResumeRetry,
		})
	case services.ResumeModeRebuild:
		sc.rebuildRun(ctx, &run)
	default:
		respondRunOver(ctx)
	}
}

// resumePausedRun starts a paused run's terminal in place, as
// /terminals/:id/start does, and answers. It reports false, having answered
// nothing, when the container turned out to be gone.
func (sc *scenarioLaunchController) resumePausedRun(ctx *gin.Context, run *models.ScenarioSession) bool {
	// A run under way needs no open assignment to resume: only a block in the
	// class or organization it exists through keeps it paused, even past the
	// assignment's deadline.
	refusal, err := terminalModels.ScenarioBlockRefusal(sc.db, run.UserID, run.ScenarioID, false)
	if err != nil {
		slog.Error("failed to read the blocks on a scenario's assignments", "session_id", run.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to verify access")
		return true
	}
	if refusal != nil {
		httperrors.WriteSessionStartBlocked(ctx, refusal)
		return true
	}
	terminalID := *run.TerminalSessionID
	terminal, err := sc.terminalService.GetSessionInfo(terminalID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return true
	}
	// Resuming is a new-session-creation path: the dunning gate applies, as on
	// /terminals/:id/start.
	planResult, ok := sc.resolveTerminalPlan(ctx, run.UserID, terminal.OrganizationID)
	if !ok {
		return true
	}
	if terminalServices.EnforceLaunchCapacity(ctx, planResult.Plan, terminal.MachineSize, terminal.Backend, sc.terminalService) {
		return true
	}
	if err := sc.terminalService.StartSession(terminalID, planResult.Plan); err != nil {
		if stderrors.Is(err, terminalServices.ErrContainerGone) {
			return false
		}
		if httperrors.WriteSessionStartBlocked(ctx, err) {
			return true
		}
		if httperrors.WriteBudgetRejection(ctx, err, run.UserID) {
			return true
		}
		slog.Error("failed to start a paused scenario terminal", "session_id", run.ID, "terminal_session_id", terminalID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to resume the scenario run")
		return true
	}
	ctx.JSON(http.StatusOK, sc.launchResponse(run))
	return true
}

// rebuildRun rebuilds a run whose container is gone on a new terminal, with
// the gates of a launch — a rebuild is a new container — and answers.
func (sc *scenarioLaunchController) rebuildRun(ctx *gin.Context, run *models.ScenarioSession) {
	var scenario models.Scenario
	if err := services.LabTopologyPreload(sc.db).Preload("Steps").First(&scenario, run.ScenarioID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
		return
	}
	if sc.rejectIfArchived(ctx, &scenario) {
		return
	}
	if sc.rejectWithoutScenarioAccess(ctx, run.UserID, scenario.ID) {
		return
	}

	orgID := sc.runOrganization(run, &scenario)
	planResult, ok := sc.resolveTerminalPlan(ctx, run.UserID, orgID)
	if !ok {
		return
	}
	assignedServers, err := sc.assignedBackends(run.UserID, orgID)
	if err != nil {
		slog.Error("failed to read the assigned backend", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to rebuild the scenario run")
		return
	}
	// The run keeps the machine it started on (plan rule 6).
	provisioning, ok := sc.resolveProvisioning(ctx, scenario, run.Machine, orgID, planResult.Plan, assignedServers[scenario.ID])
	if !ok {
		return
	}
	sc.endRestOfLabRun(*run.TerminalSessionID)
	terminalResp, ok := sc.provisionScenarioTerminal(ctx, run.UserID, &scenario, run.Locale, provisioning, orgID, planResult.Plan)
	if !ok {
		return
	}

	rebuilding, err := sc.sessionService.ReattachRunToNewTerminal(run.ID, *run.TerminalSessionID, terminalResp.SessionID)
	if err != nil {
		// Nothing will be built on it: it would only hold budget.
		if delErr := sc.terminalService.DeleteSession(terminalResp.SessionID); delErr != nil {
			slog.Warn("failed to delete the terminal of a refused scenario rebuild",
				"terminal_session_id", terminalResp.SessionID, "err", delErr)
		}
		if stderrors.Is(err, services.ErrRunNotRebuildable) {
			sc.respondRunChangedUnderResume(ctx, run.ID)
			return
		}
		slog.Error("failed to rebuild a scenario run", "session_id", run.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to resume the scenario run")
		return
	}
	ctx.JSON(http.StatusOK, sc.launchResponse(rebuilding))
}

// ContinueOnServers godoc
// @Summary Continue a browser run on the servers
// @Description Moves the caller's open run from a runtime on their device (the browser) to the servers, in the same attempt: the lab is judged as a launch from a device that cannot run it, a new run is built on the servers through the current step, validated steps and flags are kept, and the device's machines end. A lab that runs in the browser only is refused (local_machine_unavailable), as is a run not on the device (not_on_device).
// @Tags scenario-sessions
// @Produce json
// @Param id path string true "Scenario session ID"
// @Success 200 {object} dto.LaunchScenarioResponse
// @Failure 402 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 409 {object} errors.APIError
// @Failure 422 {object} errors.APIError
// @Router /scenario-sessions/{id}/continue-on-servers [post]
// @Security BearerAuth
func (sc *scenarioLaunchController) ContinueOnServers(ctx *gin.Context) {
	run, ok := sc.ownOpenRun(ctx)
	if !ok {
		return
	}
	if !services.RunOnLearnersDevice(run) {
		ctx.JSON(http.StatusConflict, gin.H{"error_code": http.StatusConflict,
			"error_message": "This run does not run on your device: it has nowhere else to go.", "reason": reasonNotOnDevice})
		return
	}
	var scenario models.Scenario
	if err := services.LabTopologyPreload(sc.db).Preload("Steps").First(&scenario, run.ScenarioID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
		return
	}
	if !services.MayContinueOnServers(run, &scenario) {
		machineRefusalWithReason(blockReasonLocalMachineUnavailable, services.ErrLocalMachineUnavailable).respond(ctx)
		return
	}
	orgID := sc.runOrganization(run, &scenario)
	planResult, ok := sc.resolveTerminalPlan(ctx, run.UserID, orgID)
	if !ok {
		return
	}
	placement, refusal, err := sc.judgeLaunch(launchRequest{
		UserID: run.UserID, Admin: access.IsAdmin(ctx.GetStringSlice("userRoles")), Scenario: &scenario, OrgID: orgID, Plan: planResult,
		LocalUnavailable: "device", Horizon: launchMovingRun,
	})
	if err != nil {
		slog.Error("failed to judge a run going on on the servers", "session_id", run.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to continue the run on the servers")
		return
	}
	if refusal != nil {
		refusal.respond(ctx)
		return
	}
	sc.moveRun(ctx, run, &scenario, placement.Provisioning, orgID, planResult.Plan)
}

// reasonNotOnDevice refuses moving a run that does not run on the learner's
// device (Capabilities.NeedsDeviceFit).
const reasonNotOnDevice = "not_on_device"

// ownOpenRun is the caller's run named in the path, one whose world may be
// built again (services.Reprovisionable), a failed one included: it answers
// and reports false otherwise.
func (sc *scenarioLaunchController) ownOpenRun(ctx *gin.Context) (*models.ScenarioSession, bool) {
	sessionID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid session ID")
		return nil, false
	}
	var run models.ScenarioSession
	if err := sc.db.First(&run, "id = ?", sessionID).Error; err != nil || run.UserID != ctx.GetString("userId") {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return nil, false
	}
	if run.TerminalSessionID == nil || !services.Reprovisionable(run.Status) {
		respondRunOver(ctx)
		return nil, false
	}
	return &run, true
}

// moveRun builds run anew from provisioning, reattaches it there with its
// progress, and ends the machines it leaves.
func (sc *scenarioLaunchController) moveRun(ctx *gin.Context, run *models.ScenarioSession, scenario *models.Scenario,
	provisioning services.ScenarioProvisioning, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) {
	terminalResp, ok := sc.provisionScenarioTerminal(ctx, run.UserID, scenario, run.Locale, provisioning, orgID, plan)
	if !ok {
		return
	}
	left := *run.TerminalSessionID
	moved, err := sc.sessionService.ReattachRunToNewTerminal(run.ID, left, terminalResp.SessionID)
	if err != nil {
		if delErr := sc.terminalService.DeleteSession(terminalResp.SessionID); delErr != nil {
			slog.Warn("failed to delete the terminal of a refused move", "terminal_session_id", terminalResp.SessionID, "err", delErr)
		}
		if stderrors.Is(err, services.ErrRunNotRebuildable) {
			sc.respondRunChangedUnderResume(ctx, run.ID)
			return
		}
		slog.Error("failed to move a scenario run", "session_id", run.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to continue the run on the servers")
		return
	}
	if err := sc.terminalService.DeleteSession(left); err != nil {
		slog.Warn("failed to end the machines a moved run left", "terminal_session_id", left, "err", err)
	}
	ctx.JSON(http.StatusOK, sc.launchResponse(moved))
}

// endRestOfLabRun ends the machines left of the lab run whose terminal is
// gone, before a rebuild starts another: they would hold their budget for
// nothing. A lone run's terminal has nothing left to end.
func (sc *scenarioLaunchController) endRestOfLabRun(goneTerminalID string) {
	terminal, err := sc.terminalService.GetSessionInfo(goneTerminalID)
	if err != nil || terminal.LabRunID == "" {
		return
	}
	if err := sc.terminalService.DeleteSession(goneTerminalID); err != nil {
		slog.Warn("failed to end the rest of a rebuilt lab run", "terminal_session_id", goneTerminalID, "err", err)
	}
}

// respondRunChangedUnderResume answers a rebuild whose run changed between
// being judged and being reattached: it ended — the client must not wait for
// a winner — or another resume reattached it first, which the client follows.
func (sc *scenarioLaunchController) respondRunChangedUnderResume(ctx *gin.Context, runID uuid.UUID) {
	var run models.ScenarioSession
	if err := sc.db.Select("status").First(&run, "id = ?", runID).Error; err != nil ||
		slices.Contains(closedRunStatuses, run.Status) {
		respondRunOver(ctx)
		return
	}
	ctx.JSON(http.StatusConflict, gin.H{
		"error_code":    http.StatusConflict,
		"error_message": "This run is already being resumed.",
		"reason":        reasonResumeInProgress,
	})
}

// closedRunStatuses are the statuses no resume can bring a run back from.
var closedRunStatuses = []string{"abandoned", "completed", "setup_failed"}

// runOrganization is the organization the run being rebuilt lives in (see
// services.RunOrganization). Never the organization the request claims — that
// would let a learner rebuild into their personal space and drop out of
// supervision.
func (sc *scenarioLaunchController) runOrganization(run *models.ScenarioSession, scenario *models.Scenario) *uuid.UUID {
	terminal, err := sc.terminalService.GetSessionInfo(*run.TerminalSessionID)
	if err != nil {
		terminal = nil
	}
	return services.RunOrganization(terminal, scenario)
}

// resolveTerminalPlan is paymentMiddleware.ResolveTerminalPlan on this
// controller's database.
func (sc *scenarioLaunchController) resolveTerminalPlan(ctx *gin.Context, userID string, orgID *uuid.UUID) (*paymentServices.EffectivePlanResult, bool) {
	return paymentMiddleware.ResolveTerminalPlan(ctx, sc.db, userID, orgID)
}
