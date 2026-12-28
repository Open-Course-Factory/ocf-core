package scenarioHooks

import (
	"errors"
	"fmt"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	groupServices "soli/formations/src/groups/services"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/utils"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// CanManageScenario is the one owner of "may this user edit this scenario"
// (the scenario itself, its steps, questions, translations, lexicon). The
// user is allowed if both of these hold:
//
//   - they are the scenario creator (CreatedByID), or a manager or owner of
//     the scenario's organisation (managesScenarioByRole);
//   - the plan that applies to them in the scenario's organisation includes
//     writing labs (paymentServices.CanAuthorLabs, #710). A free account's own
//     labs stay runnable and readable — CanRunScenario falls back on teaching —
//     but no longer editable.
//
// Teaching in the organisation is not enough: one teacher never rewrites,
// archives or deletes another's lab. They run it instead — see CanRunScenario.
//
// A scenario never leaves its organisation: being assigned to a class in
// another organisation grants nothing (and can no longer happen). A platform
// scenario (no org) is the catalogue: its creator and platform admins edit
// it, everyone else copies it into their organisation and edits the copy —
// see CanSeeScenario for who may look at it. Admin bypass is handled by
// callers via ctx.IsAdmin() (hooks) or access.IsAdmin(roles) (controllers).
func CanManageScenario(db *gorm.DB, groupSvc groupServices.GroupService, scenario *models.Scenario, userID string) (bool, error) {
	return CanManageScenarioUsing(db, scenario, userID, nil)
}

// CanManageScenarioUsing is CanManageScenario reading the plan half through
// plans, which a page shares across its rows.
func CanManageScenarioUsing(db *gorm.DB, scenario *models.Scenario, userID string, plans LabAuthoringByOrg) (bool, error) {
	verdict, err := manageVerdict(db, scenario, userID, plans)
	return verdict == managesIt, err
}

// LabAuthoringByOrg remembers paymentServices.CanAuthorLabs per organization
// (uuid.Nil for none) for ONE user, so a page resolves the plan once per
// organization rather than once per row. Keep one per request: a plan change
// shows on the next. A nil one remembers nothing.
type LabAuthoringByOrg map[uuid.UUID]bool

func (plans LabAuthoringByOrg) canAuthorLabs(db *gorm.DB, userID string, orgID *uuid.UUID) bool {
	if plans == nil {
		return paymentServices.CanAuthorLabs(db, userID, nil, orgID)
	}
	key := uuid.Nil
	if orgID != nil {
		key = *orgID
	}
	if known, ok := plans[key]; ok {
		return known
	}
	plans[key] = paymentServices.CanAuthorLabs(db, userID, nil, orgID)
	return plans[key]
}

// refuseUnlessManagesScenario is CanManageScenario as a write hook answers it:
// nil when the user may edit the scenario, notManager when their role does
// not let them, and a 403 with reason plan_lacks_lab_authoring when only
// their plan stands in the way, so the front can offer the plans page.
func refuseUnlessManagesScenario(db *gorm.DB, scenario *models.Scenario, userID string, notManager error) error {
	verdict, err := manageVerdict(db, scenario, userID, nil)
	if err != nil {
		return fmt.Errorf("permission check failed: %w", err)
	}
	switch verdict {
	case notByRole:
		return notManager
	case notByPlan:
		return entityErrors.NewForbiddenError("Your plan does not include writing labs").
			WithDetails("reason", paymentServices.LabAuthoringDeniedReason)
	}
	return nil
}

// RefusedForThePlan says CanManageScenario refuses the user only because of
// their plan: a route answering the refusal itself names the plan with it.
func RefusedForThePlan(db *gorm.DB, scenario *models.Scenario, userID string) bool {
	verdict, err := manageVerdict(db, scenario, userID, nil)
	return err == nil && verdict == notByPlan
}

// scenarioManageVerdict says whether a user may edit a scenario, and which
// half of the rule refuses when they may not.
type scenarioManageVerdict int

const (
	managesIt scenarioManageVerdict = iota
	notByRole
	notByPlan
)

func manageVerdict(db *gorm.DB, scenario *models.Scenario, userID string, plans LabAuthoringByOrg) (scenarioManageVerdict, error) {
	byRole, err := managesScenarioByRole(db, scenario, userID)
	if err != nil || !byRole {
		return notByRole, err
	}
	// Asked last: resolving the plan costs several queries, and list pages
	// ask this of every scenario.
	if !plans.canAuthorLabs(db, userID, scenario.OrganizationID) {
		return notByPlan, nil
	}
	return managesIt, nil
}

// managesScenarioByRole is the role half of CanManageScenario: the creator,
// or a manager or owner of the scenario's organisation.
func managesScenarioByRole(db *gorm.DB, scenario *models.Scenario, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	if scenario.CreatedByID == userID {
		return true, nil
	}
	if scenario.OrganizationID == nil {
		return false, nil
	}

	canManage, err := CanUserManageOrg(db, *scenario.OrganizationID, userID)
	if err != nil {
		return false, fmt.Errorf("load org member: %w", err)
	}
	return canManage, nil
}

// CanRunScenario is the one owner of "may this user run this scenario with a
// class": read its full content (answers included), preview, export and copy
// it. The user wrote it or manages its organisation (the role half of
// CanManageScenario, whatever their plan: running a lab never depends on
// writing labs), or it belongs to an organisation the user teaches in
// (CanTeachInOrg) — a teacher runs every lab of their school, not only the
// ones they wrote.
func CanRunScenario(db *gorm.DB, groupSvc groupServices.GroupService, scenario *models.Scenario, userID string) (bool, error) {
	if ok, err := managesScenarioByRole(db, scenario, userID); ok || err != nil {
		return ok, err
	}
	if scenario.OrganizationID == nil || userID == "" {
		return false, nil
	}
	return CanTeachInOrg(db, *scenario.OrganizationID, userID)
}

// CanAssignScenario is what putting a scenario in front of a class requires:
// it is in the public catalogue, or the user may run it.
func CanAssignScenario(db *gorm.DB, groupSvc groupServices.GroupService, scenario *models.Scenario, userID string) (bool, error) {
	if scenario.InPublicCatalogue() {
		return true, nil
	}
	return CanRunScenario(db, groupSvc, scenario, userID)
}

// CanAssignScenarios is CanAssignScenario for a page of scenarios, keyed by
// scenario ID.
func CanAssignScenarios(db *gorm.DB, groupSvc groupServices.GroupService, scenarios []models.Scenario, userID string) (map[uuid.UUID]bool, error) {
	assignable, err := CanRunScenarios(db, groupSvc, scenarios, userID)
	if err != nil {
		return nil, err
	}
	for i := range scenarios {
		if scenarios[i].InPublicCatalogue() {
			assignable[scenarios[i].ID] = true
		}
	}
	return assignable, nil
}

// CanCopyScenarioInto is what duplicating a scenario into an organisation
// requires: the user can see the source (CanSeeScenario), and the copy stays
// in the source's organisation. A scenario never leaves its organisation, not
// even with its author, so only a platform scenario — public, or assigned to a
// class the user manages — may be copied into another one. targetOrgID nil
// means the platform.
func CanCopyScenarioInto(db *gorm.DB, groupSvc groupServices.GroupService, source *models.Scenario, targetOrgID *uuid.UUID, userID string) (bool, error) {
	if source.OrganizationID != nil && (targetOrgID == nil || *source.OrganizationID != *targetOrgID) {
		return false, nil
	}
	return CanSeeScenario(db, groupSvc, source, userID)
}

// CanManageScenarios is CanManageScenario for a page of scenarios, keyed by
// scenario ID.
func CanManageScenarios(db *gorm.DB, groupSvc groupServices.GroupService, scenarios []models.Scenario, userID string) (map[uuid.UUID]bool, error) {
	// The author's own labs skip verdictsPerOrganisation's sharing; the plan
	// is shared across them here.
	plans := LabAuthoringByOrg{}
	return verdictsPerOrganisation(db, groupSvc, scenarios, userID,
		func(db *gorm.DB, _ groupServices.GroupService, scenario *models.Scenario, userID string) (bool, error) {
			return CanManageScenarioUsing(db, scenario, userID, plans)
		})
}

// CanRunScenarios is CanRunScenario for a page of scenarios, keyed by
// scenario ID.
func CanRunScenarios(db *gorm.DB, groupSvc groupServices.GroupService, scenarios []models.Scenario, userID string) (map[uuid.UUID]bool, error) {
	return verdictsPerOrganisation(db, groupSvc, scenarios, userID, CanRunScenario)
}

// verdictsPerOrganisation asks rule once per distinct organisation rather than
// once per scenario: beyond authorship, CanManageScenario and CanRunScenario
// depend only on the scenario's organisation, so a catalogue page costs a
// query or two instead of two per card.
func verdictsPerOrganisation(db *gorm.DB, groupSvc groupServices.GroupService, scenarios []models.Scenario, userID string,
	rule func(*gorm.DB, groupServices.GroupService, *models.Scenario, string) (bool, error)) (map[uuid.UUID]bool, error) {
	verdicts := make(map[uuid.UUID]bool, len(scenarios))
	byOrg := map[uuid.UUID]bool{}
	for i := range scenarios {
		scenario := &scenarios[i]
		decidedByOrg := scenario.OrganizationID != nil && scenario.CreatedByID != userID
		if decidedByOrg {
			if verdict, known := byOrg[*scenario.OrganizationID]; known {
				verdicts[scenario.ID] = verdict
				continue
			}
		}
		verdict, err := rule(db, groupSvc, scenario, userID)
		if err != nil {
			return nil, err
		}
		verdicts[scenario.ID] = verdict
		if decidedByOrg {
			byOrg[*scenario.OrganizationID] = verdict
		}
	}
	return verdicts, nil
}

// managesAnAssignedClass reports whether the user manages a class the
// scenario is assigned to. Only consulted for platform scenarios, and only
// for seeing them: a private catalogue scenario assigned to a class is shown
// to that class's managers so they can copy it.
func managesAnAssignedClass(db *gorm.DB, groupSvc groupServices.GroupService, scenarioID uuid.UUID, userID string) (bool, error) {
	var groupIDs []uuid.UUID
	// Table() bypasses the soft-delete scope: without the filter, assignments of
	// a deleted class are walked and the group lookup below fails on them.
	if err := db.Table("scenario_assignments").
		Where("scenario_id = ? AND scope = ? AND group_id IS NOT NULL AND deleted_at IS NULL", scenarioID, "group").
		Pluck("group_id", &groupIDs).Error; err != nil {
		return false, fmt.Errorf("load scenario group assignments: %w", err)
	}
	for _, gid := range groupIDs {
		canManage, err := groupSvc.CanUserManageGroup(gid, userID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue // the group is gone; nobody manages the scenario through it
		}
		if err != nil {
			return false, fmt.Errorf("check group manage permission: %w", err)
		}
		if canManage {
			return true, nil
		}
	}
	return false, nil
}

// CanSeeScenario is what the editor lists (ListableScenarioIDs applies it to
// the whole table) and what copying a scenario requires; assigning one
// requires CanAssignScenario. The user may assign the scenario, or it is a
// platform scenario assigned to a class the user manages (read-only, to be
// copied).
func CanSeeScenario(db *gorm.DB, groupSvc groupServices.GroupService, scenario *models.Scenario, userID string) (bool, error) {
	if ok, err := CanAssignScenario(db, groupSvc, scenario, userID); ok || err != nil {
		return ok, err
	}
	if scenario.OrganizationID == nil && userID != "" {
		return managesAnAssignedClass(db, groupSvc, scenario.ID, userID)
	}
	return false, nil
}

// ListableScenarioIDs is the list-side twin of CanManageScenario: every
// scenario the caller may manage, plus the public ones (already visible in the
// learner catalogue). GET /scenarios and the write hooks share one predicate
// so they can never disagree on who sees what (issue #294).
//
// ponytail: one CanManageScenario call per non-public scenario, a handful of
// queries each. Fine at hundreds of scenarios; resolve the caller's managed
// org/group ids once and match in memory if the table grows past that.
func ListableScenarioIDs(db *gorm.DB, groupSvc groupServices.GroupService, userID string) ([]string, error) {
	var scenarios []models.Scenario
	if err := db.Select("id", "created_by_id", "organization_id", "is_public", "archived_at", "kind").Find(&scenarios).Error; err != nil {
		return nil, fmt.Errorf("load scenarios for scoping: %w", err)
	}
	ids := make([]string, 0, len(scenarios))
	for i := range scenarios {
		listable, err := CanSeeScenario(db, groupSvc, &scenarios[i], userID)
		if err != nil {
			return nil, err
		}
		if listable {
			ids = append(ids, scenarios[i].ID.String())
		}
	}
	return ids, nil
}

// loadScenarioByID fetches a scenario by its ID. Returns a friendly error
// if the scenario does not exist.
func loadScenarioByID(db *gorm.DB, scenarioID uuid.UUID) (*models.Scenario, error) {
	var scenario models.Scenario
	if err := db.Where("id = ?", scenarioID).First(&scenario).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("scenario %s not found", scenarioID)
		}
		return nil, fmt.Errorf("load scenario: %w", err)
	}
	return &scenario, nil
}

// loadStepByID fetches a scenario step by its ID.
func loadStepByID(db *gorm.DB, stepID uuid.UUID) (*models.ScenarioStep, error) {
	var step models.ScenarioStep
	if err := db.Where("id = ?", stepID).First(&step).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("scenario step %s not found", stepID)
		}
		return nil, fmt.Errorf("load step: %w", err)
	}
	return &step, nil
}

// =============================================================================
// ScenarioStepAuthorizationHook
// =============================================================================

// ScenarioStepAuthorizationHook gates create/update/delete on ScenarioStep
// to users who can manage the parent scenario.
type ScenarioStepAuthorizationHook struct {
	db           *gorm.DB
	groupService groupServices.GroupService
	hooks.BaseHook
}

// NewScenarioStepAuthorizationHook builds a new step authorization hook.
func NewScenarioStepAuthorizationHook(db *gorm.DB) hooks.Hook {
	return &ScenarioStepAuthorizationHook{
		db:           db,
		groupService: groupServices.NewGroupService(db),
		BaseHook: hooks.BaseHook{
			Name:       "scenario_step_authorization",
			EntityName: "ScenarioStep",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate, hooks.BeforeDelete},
			Enabled:    true,
			Priority:   10,
		},
	}
}

func (h *ScenarioStepAuthorizationHook) Execute(ctx *hooks.HookContext) error {
	// Admin bypasses all checks.
	if ctx.IsAdmin() {
		return nil
	}

	switch ctx.HookType {
	case hooks.BeforeCreate:
		return h.checkCreate(ctx)
	case hooks.BeforeUpdate:
		return h.checkUpdateOrDelete(ctx, ctx.OldEntity, "update", "scenario step")
	case hooks.BeforeDelete:
		return h.checkUpdateOrDelete(ctx, ctx.NewEntity, "delete", "scenario step")
	}
	return nil
}

func (h *ScenarioStepAuthorizationHook) checkCreate(ctx *hooks.HookContext) error {
	step, ok := ctx.NewEntity.(*models.ScenarioStep)
	if !ok {
		return fmt.Errorf("expected *models.ScenarioStep in NewEntity, got %T", ctx.NewEntity)
	}
	if step.ScenarioID == uuid.Nil {
		return fmt.Errorf("scenario_id is required to create a step")
	}
	scenario, err := loadScenarioByID(h.db, step.ScenarioID)
	if err != nil {
		return err
	}
	if err := refuseUnlessManagesScenario(h.db, scenario, ctx.UserID, utils.PermissionDeniedError("add steps to", "scenario")); err != nil {
		return err
	}
	return nil
}

func (h *ScenarioStepAuthorizationHook) checkUpdateOrDelete(ctx *hooks.HookContext, raw any, action, entityLabel string) error {
	step, ok := raw.(*models.ScenarioStep)
	if !ok {
		return fmt.Errorf("expected *models.ScenarioStep, got %T", raw)
	}
	scenario, err := loadScenarioByID(h.db, step.ScenarioID)
	if err != nil {
		return err
	}
	if err := refuseUnlessManagesScenario(h.db, scenario, ctx.UserID, utils.PermissionDeniedError(action, entityLabel)); err != nil {
		return err
	}
	return nil
}

// =============================================================================
// ScenarioStepQuestionAuthorizationHook
// =============================================================================

// ScenarioStepQuestionAuthorizationHook gates create/update/delete on
// ScenarioStepQuestion. Authorization is transitive: load the question's
// step, then the step's parent scenario, then run the standard scenario
// management check.
type ScenarioStepQuestionAuthorizationHook struct {
	db           *gorm.DB
	groupService groupServices.GroupService
	hooks.BaseHook
}

// NewScenarioStepQuestionAuthorizationHook builds a new question authorization hook.
func NewScenarioStepQuestionAuthorizationHook(db *gorm.DB) hooks.Hook {
	return &ScenarioStepQuestionAuthorizationHook{
		db:           db,
		groupService: groupServices.NewGroupService(db),
		BaseHook: hooks.BaseHook{
			Name:       "scenario_step_question_authorization",
			EntityName: "ScenarioStepQuestion",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate, hooks.BeforeDelete},
			Enabled:    true,
			Priority:   10,
		},
	}
}

func (h *ScenarioStepQuestionAuthorizationHook) Execute(ctx *hooks.HookContext) error {
	if ctx.IsAdmin() {
		return nil
	}

	switch ctx.HookType {
	case hooks.BeforeCreate:
		return h.checkCreate(ctx)
	case hooks.BeforeUpdate:
		return h.checkExisting(ctx, ctx.OldEntity, "update", "scenario step question")
	case hooks.BeforeDelete:
		return h.checkExisting(ctx, ctx.NewEntity, "delete", "scenario step question")
	}
	return nil
}

func (h *ScenarioStepQuestionAuthorizationHook) checkCreate(ctx *hooks.HookContext) error {
	question, ok := ctx.NewEntity.(*models.ScenarioStepQuestion)
	if !ok {
		return fmt.Errorf("expected *models.ScenarioStepQuestion in NewEntity, got %T", ctx.NewEntity)
	}
	if question.StepID == uuid.Nil {
		return fmt.Errorf("step_id is required to create a question")
	}
	step, err := loadStepByID(h.db, question.StepID)
	if err != nil {
		return err
	}
	scenario, err := loadScenarioByID(h.db, step.ScenarioID)
	if err != nil {
		return err
	}
	if err := refuseUnlessManagesScenario(h.db, scenario, ctx.UserID, utils.PermissionDeniedError("add questions to", "scenario step")); err != nil {
		return err
	}
	return nil
}

func (h *ScenarioStepQuestionAuthorizationHook) checkExisting(ctx *hooks.HookContext, raw any, action, entityLabel string) error {
	question, ok := raw.(*models.ScenarioStepQuestion)
	if !ok {
		return fmt.Errorf("expected *models.ScenarioStepQuestion, got %T", raw)
	}
	step, err := loadStepByID(h.db, question.StepID)
	if err != nil {
		return err
	}
	scenario, err := loadScenarioByID(h.db, step.ScenarioID)
	if err != nil {
		return err
	}
	if err := refuseUnlessManagesScenario(h.db, scenario, ctx.UserID, utils.PermissionDeniedError(action, entityLabel)); err != nil {
		return err
	}
	return nil
}
