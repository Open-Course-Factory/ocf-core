package scenarioController

import (
	stderrors "errors"
	"fmt"
	"log/slog"
	"net/http"

	"soli/formations/src/auth/errors"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// LaunchCheck godoc
// @Summary Check whether a learner can launch a lab
// @Description Judges the learner's launch with the launch's own gate, in the organization their run would go to and on their plan there: whether the lab fits them when they run nothing else (can_launch), and whether a launch would go through right now (fits_now), with the refusal code of each. Builds nothing. For someone who manages the lab and teaches the learner.
// @Tags scenarios
// @Produce json
// @Param id path string true "Scenario ID"
// @Param user_id query string true "The learner's user ID"
// @Success 200 {object} dto.LaunchCheckOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /scenarios/{id}/launch-check [get]
// @Security BearerAuth
func (sc *scenarioLaunchController) LaunchCheck(ctx *gin.Context) {
	learnerID := ctx.Query("user_id")
	if learnerID == "" {
		errors.Respond(ctx, http.StatusBadRequest, "user_id is required")
		return
	}
	lab, ok := sc.checkableLab(ctx)
	if !ok {
		return
	}
	orgID := lab.OrganizationID
	output, err := sc.checkLaunchFor(learnerID, lab, orgID)
	if err != nil {
		slog.Error("failed to check a learner's launch", "scenario_id", lab.ID, "learner", learnerID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check the launch")
		return
	}
	ctx.JSON(http.StatusOK, output)
}

// checkableLab is the lab of the request, with what a launch reads of it,
// when the caller manages it. On failure it has answered the request.
func (sc *scenarioLaunchController) checkableLab(ctx *gin.Context) (*models.Scenario, bool) {
	scenarioID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return nil, false
	}
	_, allowed, err := sc.canManageScenarioByID(ctx, scenarioID)
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
		return nil, false
	}
	if err != nil {
		slog.Error("failed to check scenario manage permission", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Internal error")
		return nil, false
	}
	if !allowed {
		errors.Respond(ctx, http.StatusForbidden, "Access denied")
		return nil, false
	}
	var lab models.Scenario
	if err := services.LabTopologyPreload(sc.db).Preload("Steps").First(&lab, scenarioID).Error; err != nil {
		slog.Error("failed to load the lab to check", "scenario_id", scenarioID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Internal error")
		return nil, false
	}
	return &lab, true
}

// checkLaunchFor judges learnerID's launch of lab in orgID on their plan
// there, as their own launch would: once on an idle account, then, when the
// lab fits that, as it would go right now.
func (sc *scenarioLaunchController) checkLaunchFor(learnerID string, lab *models.Scenario, orgID *uuid.UUID) (dto.LaunchCheckOutput, error) {
	output := dto.LaunchCheckOutput{UserID: learnerID, ScenarioID: lab.ID, OrganizationID: orgID}
	plan := sc.learnerPlan(learnerID, orgID)
	if plan != nil {
		output.Plan = &dto.LaunchCheckPlan{Name: plan.Plan.Name, MaxCPU: plan.Plan.MaxCPU, MaxMemoryMB: plan.Plan.MaxMemoryMB}
	}
	req := launchRequest{UserID: learnerID, Scenario: lab, OrgID: orgID, Plan: plan, Horizon: launchOnIdleAccount}
	refusal, needs, err := sc.launchVerdict(req)
	if err != nil {
		return output, err
	}
	output.Needs = needs
	if refusal != nil {
		output.Reason, output.Message = refusal.Reason, refusal.Message
		output.NowReason, output.NowMessage = refusal.Reason, refusal.Message
		return output, nil
	}
	output.CanLaunch = true
	req.Horizon = launchNow
	if refusal, _, err = sc.launchVerdict(req); err != nil {
		return output, err
	}
	if refusal != nil {
		output.NowReason, output.NowMessage = refusal.Reason, refusal.Message
		return output, nil
	}
	output.FitsNow = true
	return output, nil
}

// learnerPlan is learnerID's effective plan in orgID, the one their launch
// would be paid by (InjectEffectivePlan resolves the same); nil without one.
// The learner is no administrator: the administrator's fallback to the
// organization's plan does not apply.
func (sc *scenarioLaunchController) learnerPlan(learnerID string, orgID *uuid.UUID) *paymentServices.EffectivePlanResult {
	result, err := paymentServices.NewEffectivePlanService(sc.db).GetUserEffectivePlan(learnerID, orgID)
	if err != nil || result == nil || result.Plan == nil {
		return nil
	}
	return result
}

// launchVerdict is judgeLaunch completed by the budget the launch's own
// start weighs: the run's machines together, against the plan or what
// remains of it (budgetMissReason). It answers what the machines need once
// they are sized.
func (sc *scenarioLaunchController) launchVerdict(req launchRequest) (*launchRefusal, *dto.LaunchFootprint, error) {
	placement, refusal, err := sc.judgeLaunch(req)
	if refusal != nil || err != nil || placement.Provisioning.IsLocal() {
		return refusal, nil, err
	}
	footprint, err := sc.footprintOf(req.Scenario, placement.Provisioning, req.OrgID, req.Plan.Plan)
	if err != nil {
		return nil, nil, err
	}
	reason, err := budgetMissReason(sc.quotaService(), req.UserID, req.Plan.Plan, footprint, req.Horizon)
	if err != nil || reason == "" {
		return nil, &footprint, err
	}
	return refuse(http.StatusForbidden, reason, budgetMissMessage(reason, footprint, req.Plan.Plan.MaxCPU, req.Plan.Plan.MaxMemoryMB)), &footprint, nil
}

// budgetMissMessage says a budgetMissReason to a person.
func budgetMissMessage(reason string, needs dto.LaunchFootprint, maxCPU, maxMemoryMB int) string {
	if reason == blockReasonSizeOverPlan {
		return fmt.Sprintf("The lab's %d machines need %d mCPU and %d MiB together; the plan holds %d mCPU and %d MiB.",
			needs.Machines, needs.CPU, needs.MemoryMB, maxCPU, maxMemoryMB)
	}
	return "The sessions the learner is running leave too little of their budget for this lab right now."
}
