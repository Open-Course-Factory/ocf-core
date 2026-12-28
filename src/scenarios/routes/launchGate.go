package scenarioController

import (
	stderrors "errors"
	"fmt"
	"log/slog"
	"net/http"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/errors"
	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	"soli/formations/src/terminalTrainer/httperrors"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// launchHorizon says what a launch is judged against.
type launchHorizon int

const (
	// launchNow judges a launch as it would go right now: the learner's run
	// in progress and the budget their running sessions hold both count.
	launchNow launchHorizon = iota
	// launchOnIdleAccount judges it as if the learner ran nothing else:
	// whether the lab fits them at all, whatever they stop.
	launchOnIdleAccount
	// launchMovingRun judges the learner's open run going on elsewhere: as
	// launchNow, but that run is the one launched, not one in the way.
	launchMovingRun
)

// launchRequest is one learner's launch of one lab, as judgeLaunch weighs it.
// Every field describes the learner, never whoever asks: a trainer checking
// for a learner passes the learner's identity and plan.
type launchRequest struct {
	UserID string
	// Admin: a platform administrator runs any lab, assigned or not.
	Admin    bool
	Scenario *models.Scenario
	// OrgID is the organization the run is launched in; its plan pays.
	OrgID *uuid.UUID
	Plan  *paymentServices.EffectivePlanResult
	// Backend is the server the request asks for, "" for any.
	Backend string
	// LocalUnavailable: see dto.LaunchScenarioInput.LocalMachineUnavailable.
	LocalUnavailable string
	Horizon          launchHorizon
	// ByTrainer: a trainer starts or checks the lab for the learner, so a
	// learning path's order does not hold them (decision 5).
	ByTrainer bool
}

// launchPlacement is where and how an accepted launch builds its run.
type launchPlacement struct {
	Decision     services.MachineDecision
	Provisioning services.ScenarioProvisioning
}

// launchRefusal is why a launch is refused. Reason is the stable code clients
// switch on, Message says it to a person; respond answers a launch request
// with the status and body the launch has always answered.
type launchRefusal struct {
	Reason  string
	Message string
	status  int
	body    gin.H
}

func (r *launchRefusal) respond(ctx *gin.Context) {
	if r.body != nil {
		ctx.JSON(r.status, r.body)
		return
	}
	errors.Respond(ctx, r.status, r.Message)
}

func refuse(status int, reason, message string) *launchRefusal {
	return &launchRefusal{Reason: reason, Message: message, status: status}
}

// refuseWithBody is a refusal whose launch answer is a structured body; its
// message is the body's error_message.
func refuseWithBody(status int, reason string, body gin.H) *launchRefusal {
	message, _ := body["error_message"].(string)
	return &launchRefusal{Reason: reason, Message: message, status: status, body: body}
}

// Refusal codes the launch never had to name, because it answered them
// without a reason field. Named for the launch check.
const (
	refusalScenarioArchived = "scenario_archived"
	refusalNoAccess         = "no_access"
	refusalSessionBlocked   = "session_blocked"
	refusalNoPlan           = "no_plan"
	refusalServerConflict   = "server_conflict"
)

// judgeLaunch is the one owner of "may this learner launch this lab", up to
// the terminal: what a launch decides before anything exists, in the order it
// decides it. The launch asks it before building the run; the launch check
// asks it for a learner without building anything. It has no side effect.
//
// What it leaves to the terminal's own start, which only that start can
// settle: the budget held under its lock (EnforceBudgetTx, weighed here by
// the check through budgetMissReason on the same sums) and the host's room.
func (sc *scenarioLaunchController) judgeLaunch(req launchRequest) (launchPlacement, *launchRefusal, error) {
	if refusal, err := sc.learnerRefusal(req); refusal != nil || err != nil {
		return launchPlacement{}, refusal, err
	}
	if refusal := planRefusal(req.Plan); refusal != nil {
		return launchPlacement{}, refusal, nil
	}
	return sc.placeLaunch(req)
}

// learnerRefusal is what refuses this learner this lab whatever their plan:
// an archived lab, no access, a run already under way, a used exam attempt,
// a locked learning path they follow.
func (sc *scenarioLaunchController) learnerRefusal(req launchRequest) (*launchRefusal, error) {
	if req.Scenario.IsArchived() {
		return refuse(http.StatusConflict, refusalScenarioArchived, models.ErrScenarioArchived.Error()), nil
	}
	if refusal, err := sc.accessRefusal(req.UserID, req.Admin, req.Scenario.ID); refusal != nil || err != nil {
		return refusal, err
	}
	if req.Horizon == launchNow {
		exists, err := sc.sessionService.HasResumableRun(req.UserID, req.Scenario.ID)
		if err != nil {
			return nil, fmt.Errorf("check for an existing run: %w", err)
		}
		if exists {
			return refuseWithBody(http.StatusConflict, blockReasonSessionExists, sessionExistsBody()), nil
		}
	}
	err := services.RefuseIfExamLocked(sc.db, req.UserID, req.Scenario.ID)
	if stderrors.Is(err, services.ErrExamAlreadySubmitted) {
		return refuseWithBody(http.StatusConflict, services.ExamLockReason, examLockedBody()), nil
	}
	// A run going on elsewhere was launched already; a trainer's start
	// ignores the order, which the launch check reports beside its verdict.
	if err != nil || req.Horizon == launchMovingRun || req.ByTrainer {
		return nil, err
	}
	return pathLockRefusal(sc.db, req)
}

// refusalPathLocked: a locked learning path the learner follows keeps the lab
// closed until they complete the one before it (scenarioHooks.PathLockOf).
const refusalPathLocked = "path_locked"

// pathLockedMessage tells the learner the way on and, for a path they follow,
// the way out: a class's path cannot be left. Like every launch refusal it is
// English: the front words it from the reason and the source.
func pathLockedMessage(lock *scenarioHooks.PathLock) string {
	message := `This lab opens once you have finished the lab "` + lock.PreviousLab.Title + `", the one before it in your learning path.`
	if lock.Source == scenarioHooks.PathLockFromFollow {
		message += ` To do the labs in the order you choose, stop following this learning path.`
	}
	return message
}

// pathLockRefusal names the lab to complete first, so the page can link it.
func pathLockRefusal(db *gorm.DB, req launchRequest) (*launchRefusal, error) {
	var roles []string
	if req.Admin {
		roles = []string{access.RoleAdministrator}
	}
	lock, err := scenarioHooks.PathLockOf(db, req.UserID, roles, req.Scenario.ID)
	if lock == nil || err != nil {
		return nil, err
	}
	return refuseWithBody(http.StatusForbidden, refusalPathLocked, gin.H{
		"error_code":              http.StatusForbidden,
		"error_message":           pathLockedMessage(lock),
		"source":                  lock.Source,
		"reason":                  refusalPathLocked,
		"learning_path_id":        lock.PathID,
		"previous_scenario_id":    lock.PreviousLab.ID,
		"previous_scenario_title": lock.PreviousLab.Title,
	}), nil
}

// accessRefusal refuses a learner the lab was not assigned to; when a block
// is what removed the access, it says so, with its scope and reason.
func (sc *scenarioLaunchController) accessRefusal(userID string, admin bool, scenarioID uuid.UUID) (*launchRefusal, error) {
	if admin {
		return nil, nil
	}
	hasAccess, err := services.CheckScenarioAccess(sc.db, userID, scenarioID)
	if err != nil || hasAccess {
		return nil, err
	}
	block, err := terminalModels.ScenarioBlockRefusal(sc.db, userID, scenarioID, true)
	if err != nil {
		slog.Error("failed to read the blocks on a scenario's assignments", "err", err)
	}
	if block != nil {
		return blockedRefusal(block), nil
	}
	return refuse(http.StatusForbidden, refusalNoAccess, "No access to this scenario"), nil
}

// blockedRefusal is a trainer's block on the learner, answered as the
// terminal routes answer it (httperrors.WriteSessionStartBlocked).
func blockedRefusal(block *terminalModels.SessionStartBlockedError) *launchRefusal {
	return refuseWithBody(http.StatusForbidden, refusalSessionBlocked, gin.H{
		"error_code":    http.StatusForbidden,
		"error_message": block.Error(),
		"scope":         block.Scope,
		"reason":        block.Reason,
	})
}

// planRefusal refuses a learner without a plan, or whose payment is overdue
// beyond grace (the dunning rule, paymentMiddleware.PastDueBeyondGrace).
func planRefusal(plan *paymentServices.EffectivePlanResult) *launchRefusal {
	if plan == nil || plan.Plan == nil {
		return refuse(http.StatusForbidden, refusalNoPlan, "No active subscription plan")
	}
	if paymentMiddleware.PastDueBeyondGrace(plan) {
		return refuseWithBody(http.StatusPaymentRequired, paymentMiddleware.PastDueReason, paymentMiddleware.PastDueBody())
	}
	return nil
}

// placeLaunch decides where the run goes and what it is built from, on the
// server the learner's assignment names, and refuses a lab run the platform
// or a block does not allow.
func (sc *scenarioLaunchController) placeLaunch(req launchRequest) (launchPlacement, *launchRefusal, error) {
	backend, assigned, refusal, err := sc.launchBackend(req)
	if refusal != nil || err != nil {
		return launchPlacement{}, refusal, err
	}
	plan := req.Plan.Plan
	decision, refusal, err := sc.machineFor(req.Scenario, services.RunRequest{
		Plan: plan, Assigned: assigned, LocalUnavailable: req.LocalUnavailable, UserID: req.UserID, OrgID: req.OrgID,
		ContainerFits: sc.containerFits(sc.sizeFits(req), *req.Scenario, req.OrgID, plan, backend),
	})
	if refusal != nil || err != nil {
		return launchPlacement{}, refusal, err
	}
	provisioning, refusal, err := sc.provisioningFor(*req.Scenario, decision.Machine, req.OrgID, plan, backend)
	if refusal != nil || err != nil {
		return launchPlacement{}, refusal, err
	}
	if refusal, err := sc.sessionStartRefusal(req, provisioning); refusal != nil || err != nil {
		return launchPlacement{}, refusal, err
	}
	if refusal := sc.compositionRefusal(plan, provisioning); refusal != nil {
		return launchPlacement{}, refusal, nil
	}
	if refusal, err := sc.diskQuotaRefusal(req, provisioning); refusal != nil || err != nil {
		return launchPlacement{}, refusal, err
	}
	return launchPlacement{Decision: decision, Provisioning: provisioning}, nil, nil
}

// diskQuotaRefusal weighs the run's extra disks against its organization's
// quota, by the rule the run's start applies (DiskQuotaVerdict): now, against
// what the organization's runs hold; on an idle account, the lab's disks
// alone, since the other runs are not the learner's to end. A machine in the
// learner's browser has no extra disk.
func (sc *scenarioLaunchController) diskQuotaRefusal(req launchRequest, provisioning services.ScenarioProvisioning) (*launchRefusal, error) {
	requestedGB := req.Scenario.ExtraDiskGB()
	if !provisioning.Capabilities().ExtraDisks || requestedGB == 0 {
		return nil, nil
	}
	quotaGB, usedGB, err := terminalModels.ExtraDiskUsage(sc.db, req.UserID, req.OrgID)
	if err != nil {
		return nil, err
	}
	if req.Horizon == launchOnIdleAccount {
		usedGB = 0
	}
	exceeded, ok := stderrors.AsType[*terminalModels.DiskQuotaExceededError](terminalModels.DiskQuotaVerdict(quotaGB, usedGB, requestedGB))
	if !ok {
		return nil, nil
	}
	return refuseWithBody(http.StatusForbidden, terminalModels.DiskQuotaExceededReason, httperrors.DiskQuotaExceededBody(exceeded)), nil
}

// launchBackend is the server the run goes to: the one the learner's
// assignment names wins, and asking for another is refused; with none, the
// requested one ("" lets the system place it). assigned says an assignment
// brought the run.
func (sc *scenarioLaunchController) launchBackend(req launchRequest) (string, bool, *launchRefusal, error) {
	assignedServers, err := sc.assignedBackends(req.UserID, req.OrgID)
	if err != nil {
		return "", false, nil, fmt.Errorf("read the assigned backend: %w", err)
	}
	backend, assigned := assignedServers[req.Scenario.ID]
	if backend == "" {
		return req.Backend, assigned, nil, nil
	}
	if req.Backend != "" && req.Backend != backend {
		return "", false, refuse(http.StatusConflict, refusalServerConflict, "This scenario runs on server "+backend+" for your class"), nil
	}
	return backend, assigned, nil, nil
}

// sizeFits is the budget a container of the run is weighed against: what
// remains of the learner's right now, or their whole plan on an idle account.
func (sc *scenarioLaunchController) sizeFits(req launchRequest) func(sizeKey string) (bool, error) {
	quota := sc.quotaService()
	plan := req.Plan.Plan
	if req.Horizon == launchOnIdleAccount {
		return func(sizeKey string) (bool, error) { return quota.PlanAllowsSize(plan, sizeKey) }
	}
	return remainingBudgetFits(quota, req.UserID, plan)
}

// sessionStartRefusal refuses what the terminal's start would refuse before
// building anything: a lab run the platform does not allow (labRunRefusal),
// and a trainer's block in the organization (SessionStartRefusal).
func (sc *scenarioLaunchController) sessionStartRefusal(req launchRequest, provisioning services.ScenarioProvisioning) (*launchRefusal, error) {
	if services.IsLabRun(req.Scenario) && provisioning.Capabilities().RunsLabRuns() {
		if reason, message := labRunRefusal(sc.db, req.Scenario); reason != "" {
			return refuseWithBody(http.StatusForbidden, reason, gin.H{"error_code": http.StatusForbidden, "reason": reason, "error_message": message}), nil
		}
	}
	err := terminalModels.SessionStartRefusal(sc.db, req.UserID, req.OrgID)
	if block, ok := stderrors.AsType[*terminalModels.SessionStartBlockedError](err); ok {
		return blockedRefusal(block), nil
	}
	return nil, err
}

// compositionRefusal refuses a main machine whose size or features the
// learner's plan does not cover, as the session's own start would
// (CheckCompositionAllowed), with the answer that start gets. Anything else the
// start refuses there — a key the catalog lacks, options it cannot read — is
// left to the start.
func (sc *scenarioLaunchController) compositionRefusal(plan *paymentModels.SubscriptionPlan, provisioning services.ScenarioProvisioning) *launchRefusal {
	if !provisioning.Capabilities().ServerBudget {
		return nil
	}
	options, err := sc.terminalService.GetSessionOptions(plan, provisioning.Distribution, provisioning.Backend)
	if err != nil {
		slog.Warn("could not read the session options a launch is checked against", "distribution", provisioning.Distribution, "err", err)
		return nil
	}
	if err := terminalServices.CheckCompositionAllowed(options, provisioning.Size, provisioning.Features); err != nil && httperrors.IsPlanRefusal(err) {
		return refuseWithBody(http.StatusForbidden, blockReasonNotInPlan, notInPlanBody())
	}
	return nil
}

// machineFor asks services.RunMachine where a new run goes, naming its
// refusals.
func (sc *scenarioLaunchController) machineFor(scenario *models.Scenario, req services.RunRequest) (services.MachineDecision, *launchRefusal, error) {
	decision, err := services.ReadMachineSwitches(sc.db).RunMachine(sc.db, scenario, req)
	if stderrors.Is(err, services.ErrLocalMachineUnavailable) {
		return decision, machineRefusalWithReason(blockReasonLocalMachineUnavailable, err), nil
	}
	// No image for the lab is answered as the servers answer it.
	if stderrors.Is(err, services.ErrNoBrowserImage) {
		return decision, provisioningRefusal(scenario.Name, err), nil
	}
	if reason := machineBlockReason(err); reason != "" {
		return decision, machineRefusalWithReason(reason, err), nil
	}
	if err != nil {
		return decision, nil, fmt.Errorf("decide where the run goes: %w", err)
	}
	return decision, nil, nil
}

// machineRefusalWithReason refuses a run with a reason the page has a message for.
func machineRefusalWithReason(reason string, err error) *launchRefusal {
	return refuseWithBody(http.StatusUnprocessableEntity, reason, gin.H{
		"error_code":    http.StatusUnprocessableEntity,
		"error_message": err.Error(),
		"reason":        reason,
	})
}

// provisioningFor is how the run's machine is built: in the learner's
// browser, or a container Resolve places on backend, naming why it cannot be.
func (sc *scenarioLaunchController) provisioningFor(scenario models.Scenario, machine string, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan, backend string) (services.ScenarioProvisioning, *launchRefusal, error) {
	if _, err := scenario.Template(); err != nil {
		return services.ScenarioProvisioning{}, nil, fmt.Errorf("load the scenario's machine: %w", err)
	}
	provisioning, err := sc.runtimes.For(machine).Provision(scenario, orgID, plan, backend)
	if err != nil {
		return provisioning, provisioningRefusal(scenario.Name, err), nil
	}
	return provisioning, nil, nil
}

// provisioningRefusal turns a failed resolution into the right refusal. A
// catalog nobody would serve is an outage the caller can retry (503); a
// catalog that simply holds nothing suitable is a conflict no retry fixes
// (409) — before they were told apart, an unreachable tt-backend was
// reported to a learner as "no compatible environment".
func provisioningRefusal(scenarioName string, err error) *launchRefusal {
	reason := blockReasonFor(err)
	switch reason {
	case blockReasonServerNotAllowed:
		return refuse(http.StatusForbidden, reason, err.Error())
	case blockReasonOffline:
		slog.Error("backend catalog unavailable for scenario", "scenario", scenarioName, "err", err)
		return refuse(http.StatusServiceUnavailable, reason, "Terminal service unavailable")
	default:
		slog.Error("no compatible distribution for scenario", "scenario", scenarioName, "err", err)
		return refuse(http.StatusConflict, reason, "No compatible environment available for this scenario")
	}
}
