package scenarioHooks

import (
	"errors"
	"fmt"
	"log/slog"

	access "soli/formations/src/auth/access"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	groupModels "soli/formations/src/groups/models"
	groupServices "soli/formations/src/groups/services"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/scenarios/models"
	scenarioServices "soli/formations/src/scenarios/services"
	ttServices "soli/formations/src/terminalTrainer/services"
	"soli/formations/src/utils"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScenarioAssignmentAuthorizationHook verifies group/org authorization before
// creating, updating, or deleting an assignment.
type ScenarioAssignmentAuthorizationHook struct {
	db             *gorm.DB
	groupService   groupServices.GroupService
	deleteTerminal scenarioServices.TerminalDeleteFunc
	hooks.BaseHook
}

func NewScenarioAssignmentAuthorizationHook(db *gorm.DB) hooks.Hook {
	return &ScenarioAssignmentAuthorizationHook{
		db:             db,
		groupService:   groupServices.NewGroupService(db),
		deleteTerminal: ttServices.NewTerminalTrainerService(db).DeleteSession,
		BaseHook: hooks.BaseHook{
			Name:       "scenario_assignment_authorization",
			EntityName: "ScenarioAssignment",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate, hooks.BeforeDelete, hooks.AfterDelete},
			Enabled:    true,
			Priority:   10,
		},
	}
}

func (h *ScenarioAssignmentAuthorizationHook) Execute(ctx *hooks.HookContext) error {
	switch ctx.HookType {
	case hooks.BeforeCreate:
		return h.handleBeforeCreate(ctx)
	case hooks.BeforeUpdate:
		return h.handleBeforeUpdate(ctx)
	case hooks.BeforeDelete:
		return h.handleBeforeDelete(ctx)
	case hooks.AfterDelete:
		return h.handleAfterDelete(ctx)
	}
	return nil
}

func (h *ScenarioAssignmentAuthorizationHook) handleBeforeCreate(ctx *hooks.HookContext) error {
	if assignment, ok := ctx.NewEntity.(*models.ScenarioAssignment); ok {
		if err := validateAssignmentScope(assignment); err != nil {
			return err
		}
	}
	// Admin bypasses all authorization checks
	if ctx.IsAdmin() {
		assignment, ok := ctx.NewEntity.(*models.ScenarioAssignment)
		if !ok {
			return nil
		}
		if ctx.UserID != "" {
			assignment.CreatedByID = ctx.UserID
		}
		scenario, err := loadScenarioByID(h.db, assignment.ScenarioID)
		if err != nil {
			return err
		}
		return refuseCrossOrgAssignment(h.db, scenario, assignment)
	}

	assignment, ok := ctx.NewEntity.(*models.ScenarioAssignment)
	if !ok {
		return fmt.Errorf("expected *models.ScenarioAssignment, got %T", ctx.NewEntity)
	}

	// Set CreatedByID from the authenticated user
	if ctx.UserID != "" {
		assignment.CreatedByID = ctx.UserID
	}

	if err := h.deny(assignment, ctx.UserID, "assign scenarios to"); err != nil {
		return err
	}
	return h.refuseInvisibleScenario(assignment, ctx.UserID)
}

// validateAssignmentScope keeps the scope and the ids saying the same thing,
// since access grants from the scope column: a class assignment names its
// class (and may name the class's organization), an organization one names
// its organization and no class. Scope and ids are not patchable.
func validateAssignmentScope(a *models.ScenarioAssignment) error {
	switch {
	case a.Scope == "group" && a.GroupID != nil:
		return nil
	case a.Scope == "org" && a.OrganizationID != nil && a.GroupID == nil:
		return nil
	}
	return entityErrors.NewValidationError("scope",
		"scope must be \"group\" with a group_id, or \"org\" with an organization_id and no group_id")
}

// refuseInvisibleScenario keeps an assignment to scenarios the caller may
// assign and inside the scenario's organisation: a scenario id is not a
// permission, and an org scenario never reaches another org's class.
func (h *ScenarioAssignmentAuthorizationHook) refuseInvisibleScenario(assignment *models.ScenarioAssignment, userID string) error {
	scenario, err := loadScenarioByID(h.db, assignment.ScenarioID)
	if err != nil {
		return err
	}
	// Seeing is not enough: a private catalogue scenario is assigned by
	// admins only, so a class it was assigned to cannot pass it on to another.
	allowed, err := CanAssignScenario(h.db, h.groupService, scenario, userID)
	if err != nil {
		return fmt.Errorf("permission check failed: %w", err)
	}
	if !allowed {
		return utils.PermissionDeniedError("assign", "scenario")
	}
	return refuseCrossOrgAssignment(h.db, scenario, assignment)
}

func (h *ScenarioAssignmentAuthorizationHook) handleBeforeUpdate(ctx *hooks.HookContext) error {
	// Admin bypasses all authorization checks
	if ctx.IsAdmin() {
		return nil
	}

	// OldEntity contains the existing assignment loaded by the service
	assignment, ok := ctx.OldEntity.(*models.ScenarioAssignment)
	if !ok {
		return fmt.Errorf("expected *models.ScenarioAssignment in OldEntity, got %T", ctx.OldEntity)
	}

	return h.deny(assignment, ctx.UserID, "update scenario assignments for")
}

func (h *ScenarioAssignmentAuthorizationHook) handleBeforeDelete(ctx *hooks.HookContext) error {
	// Admin bypasses all authorization checks
	if ctx.IsAdmin() {
		return nil
	}

	assignment, ok := ctx.NewEntity.(*models.ScenarioAssignment)
	if !ok {
		return fmt.Errorf("expected *models.ScenarioAssignment, got %T", ctx.NewEntity)
	}

	return h.deny(assignment, ctx.UserID, "remove scenario assignments from")
}

// deny turns CanManageAssignment into the hook's verdict for one action.
func (h *ScenarioAssignmentAuthorizationHook) deny(assignment *models.ScenarioAssignment, userID, action string) error {
	allowed, err := CanManageAssignment(h.db, h.groupService, assignment, userID)
	if err != nil {
		return fmt.Errorf("permission check failed: %w", err)
	}
	if !allowed {
		return utils.PermissionDeniedError(action, "group or organization")
	}
	return nil
}

// CanManageAssignment is the one owner of "may this user touch this
// assignment": manager of the assigned group, and of the assigned
// organization when the assignment names one. Shared by the write hooks and
// by the GET /scenario-assignments scope, so they cannot drift.
func CanManageAssignment(db *gorm.DB, groupSvc groupServices.GroupService, a *models.ScenarioAssignment, userID string) (bool, error) {
	if userID == "" || (a.GroupID == nil && a.OrganizationID == nil) {
		return false, nil
	}
	if a.GroupID != nil {
		ok, err := groupSvc.CanUserManageGroup(*a.GroupID, userID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil // a deleted class keeps its assignments; nobody manages them through it
		}
		if err != nil || !ok {
			return false, err
		}
	}
	if a.OrganizationID != nil {
		ok, err := CanUserManageOrg(db, *a.OrganizationID, userID)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// ListableAssignmentIDs scopes GET /scenario-assignments: the caller manages
// the assignment's group / organization, or the assigned scenario itself
// (a scenario's author sees where it is deployed, whatever their plan: this is
// reading, the role half of CanManageScenario). Same per-row cost profile
// as ListableScenarioIDs; the scenario verdict is memoised per scenario.
func ListableAssignmentIDs(db *gorm.DB, groupSvc groupServices.GroupService, userID string) ([]string, error) {
	var assignments []models.ScenarioAssignment
	if err := db.Select("id", "scenario_id", "group_id", "organization_id").Find(&assignments).Error; err != nil {
		return nil, fmt.Errorf("load assignments for scoping: %w", err)
	}
	scenarioVerdicts := map[uuid.UUID]bool{}
	ids := make([]string, 0, len(assignments))
	for i := range assignments {
		a := &assignments[i]
		ok, err := CanManageAssignment(db, groupSvc, a, userID)
		if err != nil {
			return nil, err
		}
		if !ok {
			if ok, err = managesScenarioByRoleByID(db, a.ScenarioID, userID, scenarioVerdicts); err != nil {
				return nil, err
			}
		}
		if ok {
			ids = append(ids, a.ID.String())
		}
	}
	return ids, nil
}

func managesScenarioByRoleByID(db *gorm.DB, scenarioID uuid.UUID, userID string, memo map[uuid.UUID]bool) (bool, error) {
	if verdict, seen := memo[scenarioID]; seen {
		return verdict, nil
	}
	var scenario models.Scenario
	err := db.Select("id", "created_by_id", "organization_id").Where("id = ?", scenarioID).First(&scenario).Error
	if err == gorm.ErrRecordNotFound {
		memo[scenarioID] = false
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load scenario %s: %w", scenarioID, err)
	}
	verdict, err := managesScenarioByRole(db, &scenario, userID)
	if err != nil {
		return false, err
	}
	memo[scenarioID] = verdict
	return verdict, nil
}

func (h *ScenarioAssignmentAuthorizationHook) handleAfterDelete(ctx *hooks.HookContext) error {
	assignment, ok := ctx.NewEntity.(*models.ScenarioAssignment)
	if !ok {
		slog.Warn("AfterDelete: expected *models.ScenarioAssignment", "got", fmt.Sprintf("%T", ctx.NewEntity))
		return nil
	}

	// Learners only, as ResetGroupScenarioSessions: a staff member's own run
	// was not given by this assignment. Which learners follows the scope
	// column, as CheckScenarioAccess grants from it.
	var learners *gorm.DB
	switch {
	case assignment.Scope == "group" && assignment.GroupID != nil:
		learners = h.db.Model(&groupModels.GroupMember{}).
			Where("group_id = ? AND is_active = ?", *assignment.GroupID, true).
			Scopes(groupModels.LearnerRoleScope("group_members"))
	case assignment.Scope == "org" && assignment.OrganizationID != nil:
		learners = h.db.Model(&orgModels.OrganizationMember{}).
			Where("organization_id = ? AND is_active = ?", *assignment.OrganizationID, true).
			Scopes(groupModels.OrgLearnerRoleScope("organization_members"))
	default:
		return nil
	}
	var learnerIDs []string
	if err := learners.Pluck("user_id", &learnerIDs).Error; err != nil {
		slog.Warn("AfterDelete: failed to load the assignment's learners",
			"assignment_id", assignment.ID,
			"error", err)
		return nil
	}

	// A learner the scenario still reaches (another assignment, the public
	// catalogue) keeps their run: the same answer a launch would get.
	var memberUserIDs []string
	for _, userID := range learnerIDs {
		stillReached, err := scenarioServices.CheckScenarioAccess(h.db, userID, assignment.ScenarioID)
		if err != nil {
			slog.Warn("AfterDelete: failed to check scenario access", "user_id", userID, "error", err)
			continue // keep the run rather than abandon it on a guess
		}
		if !stillReached {
			memberUserIDs = append(memberUserIDs, userID)
		}
	}

	if len(memberUserIDs) == 0 {
		return nil
	}

	// Abandon every session these users could still resume on this scenario,
	// previews aside (an author's own test run, not given by the assignment).
	// The status list is models.OpenSessionStatuses; leaving any of
	// them behind hands the learner a session for a scenario they are no
	// longer assigned to, and for 'provisioning' the unique partial index
	// then blocks a fresh start as well.
	runs, err := scenarioServices.AbandonOpenRuns(h.db, "user_id IN ? AND scenario_id = ? AND is_preview = ?",
		memberUserIDs, assignment.ScenarioID, false)
	if err != nil {
		slog.Warn("AfterDelete: failed to abandon sessions",
			"assignment_id", assignment.ID,
			"scenario_id", assignment.ScenarioID,
			"error", err)
		return nil
	}
	scenarioServices.ReleaseTerminals(h.db, h.deleteTerminal, runs)

	if len(runs) > 0 {
		slog.Info("AfterDelete: abandoned active sessions after assignment removal",
			"assignment_id", assignment.ID,
			"scenario_id", assignment.ScenarioID,
			"sessions_abandoned", len(runs))
	}

	return nil
}

// CanUserManageOrg reports whether the user is an active manager or owner of
// the organization: the one owner of that predicate for scenario management.
func CanUserManageOrg(db *gorm.DB, orgID uuid.UUID, userID string) (bool, error) {
	var orgMember orgModels.OrganizationMember
	err := db.Where("organization_id = ? AND user_id = ? AND is_active = ?", orgID, userID, true).First(&orgMember).Error
	if err == gorm.ErrRecordNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return orgMember.IsManager(), nil
}

// CanTeachInOrg reports whether the user runs classes in the organization:
// they hold at least the classroom rank there (access.RoleMinimumForClassrooms),
// or they manage one of its classes. The one owner of that predicate for
// scenario authoring and running, built on teachingOrganizationQueries as
// TeachingOrganizations is.
func CanTeachInOrg(db *gorm.DB, orgID uuid.UUID, userID string) (bool, error) {
	ranked, managed := teachingOrganizationQueries(db, userID)
	var count int64
	if err := ranked.Where("om.organization_id = ?", orgID).Count(&count).Error; err != nil || count > 0 {
		return count > 0, err
	}
	if err := managed.Where("class_groups.organization_id = ?", orgID).Count(&count).Error; err != nil {
		return false, fmt.Errorf("count managed classes in org: %w", err)
	}
	return count > 0, nil
}

// TeachingOrganizations are the organizations where CanTeachInOrg holds for
// the user.
func TeachingOrganizations(db *gorm.DB, userID string) ([]uuid.UUID, error) {
	ranked, managed := teachingOrganizationQueries(db, userID)
	var rankedIDs, managedIDs []uuid.UUID
	if err := ranked.Pluck("om.organization_id", &rankedIDs).Error; err != nil {
		return nil, fmt.Errorf("list ranked orgs: %w", err)
	}
	if err := managed.Distinct().Pluck("class_groups.organization_id", &managedIDs).Error; err != nil {
		return nil, fmt.Errorf("list orgs of managed classes: %w", err)
	}
	return append(rankedIDs, managedIDs...), nil
}

// teachingOrganizationQueries are the two halves of CanTeachInOrg, as queries
// selecting organization ids: where the user holds the classroom rank, and the
// organizations of the classes they manage. db must carry no conditions.
func teachingOrganizationQueries(db *gorm.DB, userID string) (ranked, managed *gorm.DB) {
	ranked = access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleMinimumForClassrooms)
	managed = db.Model(&groupModels.ClassGroup{}).
		Scopes(groupModels.ManagedByScope(userID)).
		Where("class_groups.organization_id IS NOT NULL").
		Select("class_groups.organization_id")
	return ranked, managed
}

// refuseCrossOrgAssignment: an org scenario is assignable only to that org's
// classes (or to the org itself); a class of no organization takes its
// owner's personal organization's (scenarioServices.ClassPathOrganization).
// Platform scenarios go anywhere. Applies to admins too — there is no
// legitimate cross-org assignment.
func refuseCrossOrgAssignment(db *gorm.DB, scenario *models.Scenario, assignment *models.ScenarioAssignment) error {
	if scenario.OrganizationID == nil {
		return nil
	}
	targetOrg := assignment.OrganizationID
	if assignment.GroupID != nil {
		// The organization a class's labs and paths belong to: its own, or its
		// owner's personal one for a class of none, as the path sync reads it.
		classOrg, err := scenarioServices.ClassPathOrganization(db, *assignment.GroupID)
		if err != nil {
			return fmt.Errorf("load group: %w", err)
		}
		targetOrg = classOrg
	}
	if !models.LabMayGoToOrganization(scenario, targetOrg) {
		return utils.PermissionDeniedError("assign outside its organisation", "scenario")
	}
	return nil
}
