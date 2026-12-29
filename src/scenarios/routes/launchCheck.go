package scenarioController

import (
	stderrors "errors"
	"fmt"
	"log/slog"
	"net/http"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/errors"
	entityManagementModels "soli/formations/src/entityManagement/models"
	groupModels "soli/formations/src/groups/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
	lab, manageable, managed, ok := sc.checkableLab(ctx)
	if !ok {
		return
	}
	orgID, mayCheck, err := sc.checkedLearnerOrganization(ctx.GetString("userId"), access.IsAdmin(ctx.GetStringSlice("userRoles")), lab, managed, learnerID)
	if err != nil {
		slog.Error("failed to check who may check a learner's launch", "scenario_id", lab.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Internal error")
		return
	}
	if !mayCheck && !managed {
		sc.respondManageRefused(ctx, manageable, "Access denied")
		return
	}
	if !mayCheck {
		// One answer for a learner who is not the caller's and for no learner
		// at all: the check must not tell who exists.
		errors.Respond(ctx, http.StatusForbidden, "You do not teach this learner")
		return
	}
	output, err := sc.checkLaunchFor(learnerID, lab, orgID)
	if err == nil {
		var lock *scenarioHooks.PathLock
		lock, err = scenarioHooks.PathLockOf(sc.db, learnerID, nil, lab.ID)
		output.PathLock = pathLockOutput(lock)
	}
	if stderrors.Is(err, errLaunchCheckUnavailable) {
		errors.Respond(ctx, http.StatusServiceUnavailable, "Terminal service unavailable")
		return
	}
	if err != nil {
		slog.Error("failed to check a learner's launch", "scenario_id", lab.ID, "learner", learnerID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check the launch")
		return
	}
	ctx.JSON(http.StatusOK, output)
}

// checkableLab is the lab of the request, with what a launch reads of it,
// and whether the caller manages it (canManageScenarioByID, its row as that
// check read it). On failure it has answered the request.
func (sc *scenarioLaunchController) checkableLab(ctx *gin.Context) (*models.Scenario, *models.Scenario, bool, bool) {
	scenarioID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return nil, nil, false, false
	}
	manageable, managed, err := sc.canManageScenarioByID(ctx, scenarioID)
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
		return nil, nil, false, false
	}
	if err != nil {
		slog.Error("failed to check scenario manage permission", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Internal error")
		return nil, nil, false, false
	}
	var lab models.Scenario
	if err := services.LabTopologyPreload(sc.db).Preload("Steps").First(&lab, scenarioID).Error; err != nil {
		slog.Error("failed to load the lab to check", "scenario_id", scenarioID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Internal error")
		return nil, nil, false, false
	}
	return &lab, manageable, managed, true
}

// checkedLearnerOrganization is the organization learnerID's run of lab would
// be launched in, when caller may check that learner: caller manages a class
// learnerID is in (learnersClass) and either manages the lab or that class has
// it assigned, the start a trainer makes from the class's live page; or
// caller manages the lab and its organization, which learnerID is a member
// of. Platform administrators check anyone.
func (sc *scenarioLaunchController) checkedLearnerOrganization(caller string, admin bool, lab *models.Scenario, managesLab bool, learnerID string) (*uuid.UUID, bool, error) {
	class, found, assignsLab, err := sc.learnersClass(caller, admin, lab, learnerID)
	if err != nil {
		return nil, false, err
	}
	if found && (managesLab || assignsLab) {
		return services.ClassRunOrganization(class, lab), true, nil
	}
	if !managesLab || lab.OrganizationID == nil {
		return nil, admin, nil
	}
	managesOrg, err := scenarioHooks.CanUserManageOrg(sc.db, *lab.OrganizationID, caller)
	if err != nil {
		return nil, false, err
	}
	return lab.OrganizationID, (admin || managesOrg) && sc.isActiveOrgMember(learnerID, *lab.OrganizationID), nil
}

// learnersClass finds an open class learnerID is an active member of that
// caller manages (groupModels.ManagedByScope; any class for an
// administrator), in the lab's organization when it has one or assigned the
// lab, and answers the class's organization and whether the class has the lab
// assigned. A class an active assignment of the lab reaches wins, then the
// oldest: the learner runs the lab where it was assigned to them.
func (sc *scenarioLaunchController) learnersClass(caller string, admin bool, lab *models.Scenario, learnerID string) (*uuid.UUID, bool, bool, error) {
	classes := sc.db.Model(&groupModels.ClassGroup{}).
		Joins("JOIN group_members gm ON gm.group_id = class_groups.id AND gm.user_id = ? AND gm.is_active = ? AND gm.deleted_at IS NULL", learnerID, true).
		Scopes(entityManagementModels.NotArchived("class_groups"))
	if !admin {
		classes = classes.Scopes(groupModels.ManagedByScope(caller))
	}
	assignsTheLab := sc.db.Model(&models.ScenarioAssignment{}).Select("1").
		Where("scenario_assignments.group_id = class_groups.id AND scenario_assignments.scenario_id = ? AND scenario_assignments.is_active = ?", lab.ID, true)
	if lab.OrganizationID != nil {
		classes = classes.Where("class_groups.organization_id = ? OR EXISTS (?)", *lab.OrganizationID, assignsTheLab)
	}
	var found []struct {
		OrganizationID *uuid.UUID
		AssignsLab     bool
	}
	if err := classes.Select("class_groups.organization_id, EXISTS (?) AS assigns_lab", assignsTheLab).
		Clauses(clause.OrderBy{Expression: clause.Expr{
			SQL:                "CASE WHEN EXISTS (?) THEN 0 ELSE 1 END, class_groups.created_at",
			Vars:               []any{assignsTheLab},
			WithoutParentheses: true,
		}}).
		Limit(1).Scan(&found).Error; err != nil {
		return nil, false, false, err
	}
	if len(found) == 0 {
		return nil, false, false, nil
	}
	return found[0].OrganizationID, true, found[0].AssignsLab, nil
}

// errLaunchCheckUnavailable: the terminal service could not be asked, so
// the check cannot tell whether the learner can launch.
var errLaunchCheckUnavailable = stderrors.New("the terminal service is unavailable")

// checkLaunchFor judges learnerID's launch of lab in orgID on their plan
// there, as their own launch would: once on an idle account, then, when the
// lab fits that, as it would go right now.
func (sc *scenarioLaunchController) checkLaunchFor(learnerID string, lab *models.Scenario, orgID *uuid.UUID) (dto.LaunchCheckOutput, error) {
	output := dto.LaunchCheckOutput{UserID: learnerID, ScenarioID: lab.ID, OrganizationID: orgID}
	plan := sc.learnerPlan(learnerID, orgID)
	if plan != nil {
		output.Plan = &dto.LaunchCheckPlan{Name: plan.Plan.Name, MaxCPU: plan.Plan.MaxCPU, MaxMemoryMB: plan.Plan.MaxMemoryMB}
	}
	req := launchRequest{UserID: learnerID, Scenario: lab, OrgID: orgID, Plan: plan, Horizon: launchOnIdleAccount, ByTrainer: true}
	refusal, needs, err := sc.launchVerdict(req)
	if err != nil {
		return output, err
	}
	if refusal != nil && refusal.Reason == blockReasonOffline {
		return output, errLaunchCheckUnavailable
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
// they are sized. A machine in the browser reserves nothing; machines whose
// size the catalog cannot weigh are left to the start, as on the catalogue
// card.
func (sc *scenarioLaunchController) launchVerdict(req launchRequest) (*launchRefusal, *dto.LaunchFootprint, error) {
	placement, refusal, err := sc.judgeLaunch(req)
	if refusal != nil || err != nil {
		return refusal, nil, err
	}
	return sc.budgetVerdict(req, placement)
}

// budgetVerdict is the budget half of launchVerdict, for a launch judgeLaunch
// accepted with placement.
func (sc *scenarioLaunchController) budgetVerdict(req launchRequest, placement launchPlacement) (*launchRefusal, *dto.LaunchFootprint, error) {
	if !placement.Provisioning.Capabilities().ServerBudget || placement.Provisioning.Size == "" {
		return nil, nil, nil
	}
	footprint, err := sc.footprintOf(req.Scenario, placement.Provisioning, req.OrgID, req.Plan.Plan)
	if err != nil {
		slog.Warn("could not weigh a lab's machines for a launch check", "scenario", req.Scenario.Name, "err", err)
		return nil, nil, nil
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

// pathLockOutput is the account of a path lock the launch checks and the
// learner's cards give, nil for none.
func pathLockOutput(lock *scenarioHooks.PathLock) *dto.LaunchCheckPathLock {
	if lock == nil {
		return nil
	}
	return &dto.LaunchCheckPathLock{LearningPathID: lock.PathID, PreviousScenarioID: lock.PreviousLab.ID,
		PreviousScenarioTitle: lock.PreviousLab.Title, Source: lock.Source}
}
