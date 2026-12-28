package scenarioController

import (
	"bytes"
	"cmp"
	"encoding/json"
	stderrors "errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"time"

	"soli/formations/src/auth/access"
	groupModels "soli/formations/src/groups/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ClassLaunchCheck godoc
// @Summary Check whether each learner of a class can launch a lab
// @Description The launch check (GET /scenarios/{id}/launch-check) for every learner of the class, in the organization the class's runs go to. Builds nothing.
// @Tags scenario-teacher
// @Produce json
// @Param groupId path string true "Group ID (UUID)"
// @Param scenarioId path string true "Scenario ID (UUID)"
// @Success 200 {array} dto.LaunchCheckOutput
// @Failure 404 {object} map[string]string
// @Failure 503 {object} map[string]string
// @Router /teacher/groups/{groupId}/scenarios/{scenarioId}/launch-check [get]
// @Security BearerAuth
func (sc *scenarioLaunchController) ClassLaunchCheck(ctx *gin.Context) {
	class, lab, ok := sc.assignedClassLab(ctx)
	if !ok {
		return
	}
	learners, err := services.ClassLearnerIDs(sc.db, class.ID)
	if err != nil {
		slog.Error("failed to read a class's learners", "group_id", class.ID, "err", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read the class"})
		return
	}
	locks, err := scenarioHooks.ClassPathLocks(sc.db, class.ID, lab.ID, learners)
	if err != nil {
		slog.Error("failed to read who a class's path holds", "group_id", class.ID, "err", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read the class"})
		return
	}
	orgID := services.ClassRunOrganization(class.OrganizationID, lab)
	checks := make([]dto.LaunchCheckOutput, 0, len(learners))
	for _, learner := range learners {
		check, err := sc.checkLaunchFor(learner, lab, orgID)
		if stderrors.Is(err, errLaunchCheckUnavailable) {
			ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "Terminal service unavailable"})
			return
		}
		if err != nil {
			slog.Error("failed to check a learner's launch", "scenario_id", lab.ID, "learner", learner, "err", err)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to check the launch"})
			return
		}
		check.PathLock = pathLockOutput(locks[learner])
		checks = append(checks, check)
	}
	ctx.JSON(http.StatusOK, checks)
}

// PrepareClassLab godoc
// @Summary Prepare a lab's runs for a whole class
// @Description Queues a run of the lab for every learner of the class who has no preparation under way, and starts them a few at a time per server (LAB_PREPARE_CONCURRENCY, 3 by default). Each run is launched as the learner's own launch would be, on their plan; the learner then resumes it. Finished preparations of the class are replaced.
// @Tags scenario-teacher
// @Produce json
// @Param groupId path string true "Group ID (UUID)"
// @Param scenarioId path string true "Scenario ID (UUID)"
// @Success 202 {array} dto.LabPreparationOutput
// @Failure 404 {object} map[string]string
// @Failure 409 {object} map[string]string
// @Router /teacher/groups/{groupId}/scenarios/{scenarioId}/prepare [post]
// @Security BearerAuth
func (sc *scenarioLaunchController) PrepareClassLab(ctx *gin.Context) {
	class, lab, ok := sc.assignedClassLab(ctx)
	if !ok {
		return
	}
	if class.IsArchived() {
		ctx.JSON(http.StatusConflict, gin.H{"error": groupModels.ErrClassArchived.Error()})
		return
	}
	trainerID := ctx.GetString("userId")
	// Dunning gate (MANDATORY on every new session-creation route).
	if gateTrainerPastDue(ctx, sc.db, trainerID, services.ClassRunOrganization(class.OrganizationID, lab)) {
		return
	}
	if err := sc.queuePreparations(class, lab, trainerID); err != nil {
		slog.Error("failed to queue a class's lab preparations", "group_id", class.ID, "scenario_id", lab.ID, "err", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to prepare the class"})
		return
	}
	sc.preparations.kick()
	auditStartPastPathLock(sc.db, trainerID, class.ID, lab.ID, nil)
	sc.respondPreparations(ctx, http.StatusAccepted, class.ID, lab.ID)
}

// ClassLabPreparation godoc
// @Summary Follow a class's lab preparation
// @Description Each learner's preparation: waiting, preparing, ready, refused or failed (with the refusal's reason, the launch check's codes), or cancelled.
// @Tags scenario-teacher
// @Produce json
// @Param groupId path string true "Group ID (UUID)"
// @Param scenarioId path string true "Scenario ID (UUID)"
// @Success 200 {array} dto.LabPreparationOutput
// @Router /teacher/groups/{groupId}/scenarios/{scenarioId}/prepare [get]
// @Security BearerAuth
func (sc *scenarioLaunchController) ClassLabPreparation(ctx *gin.Context) {
	groupID, scenarioID, ok := parseGroupScenarioParams(ctx)
	if !ok {
		return
	}
	// A queue left behind by a restart moves again once someone looks.
	sc.preparations.kick()
	sc.respondPreparations(ctx, http.StatusOK, groupID, scenarioID)
}

// CancelClassLabPreparation godoc
// @Summary Cancel a class's lab preparation
// @Description The learners still waiting are not prepared. Runs already launched go on; reset-sessions ends them.
// @Tags scenario-teacher
// @Produce json
// @Param groupId path string true "Group ID (UUID)"
// @Param scenarioId path string true "Scenario ID (UUID)"
// @Success 200 {array} dto.LabPreparationOutput
// @Router /teacher/groups/{groupId}/scenarios/{scenarioId}/prepare [delete]
// @Security BearerAuth
func (sc *scenarioLaunchController) CancelClassLabPreparation(ctx *gin.Context) {
	groupID, scenarioID, ok := parseGroupScenarioParams(ctx)
	if !ok {
		return
	}
	if err := cancelWaitingPreparations(sc.db, groupID, scenarioID); err != nil {
		slog.Error("failed to cancel a class's lab preparations", "group_id", groupID, "err", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to cancel"})
		return
	}
	sc.respondPreparations(ctx, http.StatusOK, groupID, scenarioID)
}

// StopPreparing stops the class preparation queue of this controller: it
// starts nothing more, and returns once it has stopped. For a controller
// going away while the database stays, as between tests.
func (sc *scenarioLaunchController) StopPreparing() {
	sc.preparations.stop()
}

// assignedClassLab is the class and the lab of the request, with what a
// launch reads of the lab, when the lab is assigned to the class. On failure
// it has answered the request.
func (sc *scenarioLaunchController) assignedClassLab(ctx *gin.Context) (groupModels.ClassGroup, *models.Scenario, bool) {
	var class groupModels.ClassGroup
	groupID, scenarioID, ok := parseGroupScenarioParams(ctx)
	if !ok {
		return class, nil, false
	}
	if err := sc.db.First(&class, "id = ?", groupID).Error; err != nil {
		ctx.JSON(http.StatusNotFound, gin.H{"error": "class not found"})
		return class, nil, false
	}
	assignment, err := services.ClassAssignment(sc.db, groupID, scenarioID)
	if err != nil {
		slog.Error("failed to read a class's assignment", "group_id", groupID, "err", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read the class assignment"})
		return class, nil, false
	}
	if assignment == nil {
		ctx.JSON(http.StatusNotFound, gin.H{"error": "scenario is not assigned to this group"})
		return class, nil, false
	}
	var lab models.Scenario
	if err := services.LabTopologyPreload(sc.db).Preload("Steps").First(&lab, scenarioID).Error; err != nil {
		ctx.JSON(http.StatusNotFound, gin.H{"error": "scenario not found"})
		return class, nil, false
	}
	return class, &lab, true
}

// queuePreparations replaces the class's finished preparations of the lab
// with a waiting one for each learner who has none under way.
func (sc *scenarioLaunchController) queuePreparations(class groupModels.ClassGroup, lab *models.Scenario, trainerID string) error {
	learners, err := services.ClassLearnerIDs(sc.db, class.ID)
	if err != nil {
		return err
	}
	backend, err := sc.provisioningService.ClassAssignmentBackend(class.ID, lab.ID)
	if err != nil {
		return err
	}
	orgID := services.ClassRunOrganization(class.OrganizationID, lab)
	return sc.db.Transaction(func(tx *gorm.DB) error {
		ofTheClass := tx.Where("group_id = ? AND scenario_id = ?", class.ID, lab.ID)
		if err := ofTheClass.Session(&gorm.Session{}).Where("status NOT IN ?", models.OpenLabPreparationStatuses).
			Delete(&models.LabPreparation{}).Error; err != nil {
			return err
		}
		var underWay []string
		if err := ofTheClass.Session(&gorm.Session{}).Model(&models.LabPreparation{}).
			Where("status IN ?", models.OpenLabPreparationStatuses).Pluck("user_id", &underWay).Error; err != nil {
			return err
		}
		for _, learner := range learners {
			if slices.Contains(underWay, learner) {
				continue
			}
			if err := tx.Create(&models.LabPreparation{GroupID: class.ID, ScenarioID: lab.ID, UserID: learner,
				RequestedBy: trainerID, OrganizationID: orgID, Backend: backend, Status: models.LabPreparationWaiting}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func cancelWaitingPreparations(db *gorm.DB, groupID, scenarioID uuid.UUID) error {
	return db.Model(&models.LabPreparation{}).
		Where("group_id = ? AND scenario_id = ? AND status = ?", groupID, scenarioID, models.LabPreparationWaiting).
		Updates(map[string]any{"status": models.LabPreparationCancelled, "finished_at": time.Now()}).Error
}

func (sc *scenarioLaunchController) respondPreparations(ctx *gin.Context, status int, groupID, scenarioID uuid.UUID) {
	var preparations []models.LabPreparation
	if err := sc.db.Where("group_id = ? AND scenario_id = ?", groupID, scenarioID).Order("created_at").Find(&preparations).Error; err != nil {
		slog.Error("failed to read a class's lab preparations", "group_id", groupID, "err", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read the preparation"})
		return
	}
	outputs := make([]dto.LabPreparationOutput, 0, len(preparations))
	for _, p := range preparations {
		outputs = append(outputs, scenarioRegistration.LabPreparationOutput(p))
	}
	ctx.JSON(status, outputs)
}

// launchPreparation launches one learner's prepared run: judged first as the
// launch check judges it, so a refusal carries the check's reason code, then
// launched by the learner's own launch.
func (sc *scenarioLaunchController) launchPreparation(p models.LabPreparation) launchOutcome {
	var lab models.Scenario
	if err := services.LabTopologyPreload(sc.db).Preload("Steps").First(&lab, p.ScenarioID).Error; err != nil {
		return launchOutcome{status: models.LabPreparationFailed, reason: "scenario_gone"}
	}
	plan := sc.learnerPlan(p.UserID, p.OrganizationID)
	req := launchRequest{UserID: p.UserID, Scenario: &lab, OrgID: p.OrganizationID, Plan: plan, Horizon: launchNow, ByTrainer: true}
	placement, refusal, err := sc.judgeLaunch(req)
	if err == nil && refusal == nil {
		if !placement.Provisioning.Capabilities().StartsAhead {
			// As a class start leaves it: nothing can be built ahead in a browser.
			return launchOutcome{status: models.LabPreparationRefused, reason: services.LocalMachineReason}
		}
		refusal, _, err = sc.budgetVerdict(req, placement)
	}
	if err != nil {
		slog.Error("failed to judge a prepared launch", "learner", p.UserID, "scenario_id", p.ScenarioID, "err", err)
		return launchOutcome{status: models.LabPreparationFailed, reason: "start_failed"}
	}
	if refusal != nil && refusal.Reason == blockReasonSessionExists {
		return sc.existingRunOutcome(p)
	}
	if refusal != nil {
		return preparationRefused(refusal)
	}
	outcome := launchAsLearner(sc.LaunchScenario, p, plan)
	if outcome.sessionID != nil {
		sc.db.Model(&models.ScenarioSession{}).Where("id = ?", *outcome.sessionID).
			Updates(map[string]any{"trainer_id": p.RequestedBy, "clock_starts_on_open": true})
	}
	return outcome
}

// existingRunOutcome is a preparation for a learner who already has a run of
// the lab: it follows that run until it is up, unless its machines are gone,
// which only the learner opening it rebuilds.
func (sc *scenarioLaunchController) existingRunOutcome(p models.LabPreparation) launchOutcome {
	run, mode, err := sc.sessionService.ExistingRun(p.UserID, p.ScenarioID)
	if err != nil || run == nil {
		slog.Error("failed to read a learner's run of a prepared lab", "learner", p.UserID, "scenario_id", p.ScenarioID, "err", err)
		return launchOutcome{status: models.LabPreparationFailed, reason: "start_failed"}
	}
	if mode == services.ResumeModeRebuild {
		return launchOutcome{status: models.LabPreparationRefused, reason: reasonSessionNeedsRebuild}
	}
	return launchOutcome{status: models.LabPreparationPreparing, reason: blockReasonSessionExists, sessionID: &run.ID}
}

// reasonSessionNeedsRebuild: the learner's run lost its machines; it is
// rebuilt when they open it, or the trainer resets it and prepares again.
const reasonSessionNeedsRebuild = "session_needs_rebuild"

// preparationRefused is what a refused launch means for a preparation: an
// unreachable terminal service is a failure to retry, anything else a refusal.
func preparationRefused(refusal *launchRefusal) launchOutcome {
	if refusal.Reason == blockReasonOffline {
		return launchOutcome{status: models.LabPreparationFailed, reason: refusal.Reason, message: refusal.Message}
	}
	return launchOutcome{status: models.LabPreparationRefused, reason: refusal.Reason, message: refusal.Message}
}

// launchedByTrainerKey marks, on the context launchAsLearner builds, a launch a
// trainer made for the learner: a client's request can never set it.
const launchedByTrainerKey = "launched_by_trainer"

// launchAsLearner runs the learner's own launch (LaunchScenario) for a
// preparation, as the plan chain would hand it the learner's request, and
// reads its answer. Going through the handler, rather than a copy of what it
// does, is what keeps a prepared run the same as a launched one.
func launchAsLearner(launch gin.HandlerFunc, p models.LabPreparation, plan *paymentServices.EffectivePlanResult) launchOutcome {
	body, _ := json.Marshal(dto.LaunchScenarioInput{ScenarioID: p.ScenarioID.String()})
	answer := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(answer)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/scenario-sessions/launch", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("userId", p.UserID)
	ctx.Set("userRoles", []string{access.RoleMember})
	if p.OrganizationID != nil {
		ctx.Set("org_context_id", p.OrganizationID.String())
	}
	ctx.Set("effective_plan_result", plan)
	ctx.Set(launchedByTrainerKey, true)
	launch(ctx)
	return launchAnswerOutcome(answer)
}

// launchAnswerOutcome reads a launch's answer: a run building, a retry when
// another lab of the learner's was starting, else a failure.
func launchAnswerOutcome(answer *httptest.ResponseRecorder) launchOutcome {
	if answer.Code == http.StatusOK {
		var launched dto.LaunchScenarioResponse
		_ = json.Unmarshal(answer.Body.Bytes(), &launched)
		if id, err := uuid.Parse(launched.ScenarioSessionID); err == nil {
			return launchOutcome{status: models.LabPreparationPreparing, sessionID: &id}
		}
	}
	if answer.Code == http.StatusTooManyRequests {
		return launchOutcome{status: models.LabPreparationWaiting}
	}
	var refused struct {
		Reason       string `json:"reason"`
		ErrorMessage string `json:"error_message"`
		Error        string `json:"error"`
	}
	_ = json.Unmarshal(answer.Body.Bytes(), &refused)
	return launchOutcome{status: models.LabPreparationFailed, reason: cmp.Or(refused.Reason, "start_failed"),
		message: cmp.Or(refused.ErrorMessage, refused.Error)}
}

// auditStartPastPathLock audits a trainer's start of the lab in the class for
// learners, or for the class's learners when nil, that its path still holds. A
// failure is logged: the runs are started already.
func auditStartPastPathLock(db *gorm.DB, trainerID string, classID, scenarioID uuid.UUID, learners []string) {
	if learners == nil {
		var err error
		if learners, err = services.ClassLearnerIDs(db, classID); err != nil {
			slog.Error("failed to read a class's learners for the path audit", "group_id", classID, "err", err)
			return
		}
	}
	if err := scenarioHooks.AuditTrainerStartPastPathLock(db, trainerID, classID, scenarioID, learners); err != nil {
		slog.Error("failed to audit a start past a learning path's order", "group_id", classID, "err", err)
	}
}
