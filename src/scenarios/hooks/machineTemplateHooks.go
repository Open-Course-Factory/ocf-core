package scenarioHooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"soli/formations/src/auth/access"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"
	scenarioServices "soli/formations/src/scenarios/services"
	ttServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// NewMachineTemplateHooks are the hooks guarding writes to machine templates,
// in the order they run: who may write, then what is written, then its audit
// row.
func NewMachineTemplateHooks(db *gorm.DB) []hooks.Hook {
	return []hooks.Hook{
		&machineTemplateAuthorizationHook{db: db, BaseHook: hooks.BaseHook{
			Name: "machine_template_authorization", EntityName: "MachineTemplate", Enabled: true, Priority: 5, // before the rule hook: it answers 404 and says why
			HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate, hooks.BeforeDelete},
		}},
		&machineTemplateCategoryRefHook{db: db, BaseHook: hooks.BaseHook{
			Name: "machine_template_category_ref", EntityName: "MachineTemplate", Enabled: true, Priority: 15, // before the shape hook reads the edit
			HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
		}},
		&machineTemplateShapeHook{BaseHook: hooks.BaseHook{
			Name: "machine_template_shape", EntityName: "MachineTemplate", Enabled: true, Priority: 20,
			HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
		}},
		&machineTemplateSaveHook{db: db, BaseHook: hooks.BaseHook{
			Name: "machine_template_save", EntityName: "MachineTemplate", Enabled: true, Priority: 1000, // it writes, so after every check
			HookTypes: []hooks.HookType{hooks.BeforeUpdate},
		}},
		&machineTemplateAuditHook{db: db, BaseHook: hooks.BaseHook{
			Name: "machine_template_audit", EntityName: "MachineTemplate", Enabled: true, Priority: 10,
			HookTypes: []hooks.HookType{hooks.AfterCreate, hooks.AfterDelete},
		}},
		&machineTemplateBuildHook{db: db, BaseHook: hooks.BaseHook{
			Name: "machine_template_build", EntityName: "MachineTemplate", Enabled: true, Priority: 10,
			HookTypes: []hooks.HookType{hooks.AfterCreate, hooks.AfterUpdate},
		}},
	}
}

// machineTemplateBuildHook asks the backends to build a template saved with
// Prebuild on, when its saver may manage it (CanManageMachineTemplate, which
// also needs the platform switch). The requests go on in the background: a
// slow or absent terminal server never holds a save back. Asking again for a
// recipe already built is free: tt-backend answers it is ready.
type machineTemplateBuildHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *machineTemplateBuildHook) Execute(ctx *hooks.HookContext) error {
	saved, ok := ctx.NewEntity.(*models.MachineTemplate)
	if !ok {
		return fmt.Errorf("machine template build: unexpected %T", ctx.NewEntity)
	}
	var template models.MachineTemplate
	if err := h.db.Preload("CompatibleInstanceTypes").First(&template, "id = ?", saved.ID).Error; err != nil {
		return err
	}
	if !template.Prebuild || !CanManageMachineTemplate(h.db, ctx.UserID, ctx.UserRoles, &template) {
		return nil
	}
	go scenarioServices.NewTemplateBuildService(h.db).RequestBuilds(template)
	return nil
}

var errMayNotAuthorTemplate = entityErrors.NewForbiddenError(
	"You may not author machine templates in this organization: it takes a teacher role and a plan that includes machine templates")

var errTemplatesSwitchedOff = entityErrors.NewForbiddenError("Machine templates are switched off on this platform")

var errPublicTemplateIsAdmins = entityErrors.NewForbiddenError(
	"Only a platform administrator changes a public machine template: copy it into your organization to change it")

var errAnotherLabsMachine = entityErrors.NewForbiddenError(
	"This machine template is another lab's own machine: only its lab's author or a manager of the organization changes it")

var errOnlyAdminsPublish = entityErrors.NewForbiddenError("Only a platform administrator publishes or withdraws a machine template")

var errOnlyAdminsChooseTheServerTrial = entityErrors.NewForbiddenError("Only a platform administrator makes a machine template the server trial (server_trial) or takes it off")

var errMayNotApplyToAllLabs = entityErrors.NewForbiddenError(
	"Only a manager of this organization changes a machine template under every lab running on it: keep the current version for them (mode freeze) or save a new template")

type machineTemplateAuthorizationHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *machineTemplateAuthorizationHook) Execute(ctx *hooks.HookContext) error {
	switch ctx.HookType {
	case hooks.BeforeCreate:
		template, ok := ctx.NewEntity.(*models.MachineTemplate)
		if !ok {
			return fmt.Errorf("machine template create: unexpected %T", ctx.NewEntity)
		}
		return h.authorizeCreate(ctx, template)
	case hooks.BeforeUpdate:
		old, ok := ctx.OldEntity.(*models.MachineTemplate)
		updates, isMap := ctx.NewEntity.(map[string]any)
		if !ok || !isMap {
			return fmt.Errorf("machine template edit: unexpected %T, %T", ctx.OldEntity, ctx.NewEntity)
		}
		return h.authorizeEdit(ctx, old, updates)
	case hooks.BeforeDelete:
		template, ok := ctx.NewEntity.(*models.MachineTemplate)
		if !ok {
			return fmt.Errorf("machine template delete: unexpected %T", ctx.NewEntity)
		}
		return h.authorizeDelete(ctx, template)
	}
	return nil
}

// authorizeCreate makes the caller the template's author. Who may create is
// the create rule's (MachineTemplateCreators), the platform switch included.
// The create input has no author, frozen date or lab's own mark to send.
func (h *machineTemplateAuthorizationHook) authorizeCreate(ctx *hooks.HookContext, template *models.MachineTemplate) error {
	template.CreatedByID = ctx.UserID
	return nil
}

func (h *machineTemplateAuthorizationHook) authorizeEdit(ctx *hooks.HookContext, old *models.MachineTemplate, updates map[string]any) error {
	if err := h.requireManageable(ctx, old); err != nil {
		return err
	}
	if old.FrozenAt != nil {
		return entityErrors.NewConflictError("This machine template is frozen: labs that ran on an older version keep it. Copy it to change it.")
	}
	if public, sent := updates["is_public"].(bool); sent && public != old.IsPublic && !ctx.IsAdmin() {
		return errOnlyAdminsPublish
	}
	if trial, sent := updates["server_trial"].(bool); sent && trial != old.ServerTrial && !ctx.IsAdmin() {
		return errOnlyAdminsChooseTheServerTrial
	}
	return nil
}

// requireManageable answers a template the caller cannot read as a missing
// one, and one they may not manage (CanManageMachineTemplate) with a 403.
func (h *machineTemplateAuthorizationHook) requireManageable(ctx *hooks.HookContext, template *models.MachineTemplate) error {
	readable, err := CanReadMachineTemplate(h.db, ctx.UserID, ctx.UserRoles, template.ID)
	if err != nil {
		return err
	}
	if !readable {
		return entityErrors.NewEntityNotFound("MachineTemplate", template.ID)
	}
	if CanManageMachineTemplate(h.db, ctx.UserID, ctx.UserRoles, template) {
		return nil
	}
	return refusalToManage(h.db, ctx, template)
}

// refusalToManage says why CanManageMachineTemplate refused: the switch,
// which refuses everyone, administrators included; a public template, which
// is administrators' only; the author's role and plan; or, for one who has
// those, a lab's own template whose lab they may not edit.
func refusalToManage(db *gorm.DB, ctx *hooks.HookContext, template *models.MachineTemplate) error {
	if !ttServices.MachineTemplatesEnabled(db) {
		return errTemplatesSwitchedOff
	}
	if template.IsPublic && !ctx.IsAdmin() {
		return errPublicTemplateIsAdmins
	}
	if template.LabOwned && ttServices.CanAuthorMachineTemplates(db, ctx.UserID, ctx.UserRoles, template.OrganizationID) {
		return errAnotherLabsMachine
	}
	return errMayNotAuthorTemplate
}

// authorizeDelete refuses while a lab runs on the template, administrators
// included: the lab would lose its machine. Who may then delete it is
// MachineTemplateDeleters: for a lab's own template no lab runs on any more,
// the organization's managers, as its author may still edit or promote it.
func (h *machineTemplateAuthorizationHook) authorizeDelete(ctx *hooks.HookContext, template *models.MachineTemplate) error {
	if err := h.requireManageable(ctx, template); err != nil {
		return err
	}
	var labs int64
	if err := models.LabsRunningOn(h.db, template.ID).Count(&labs).Error; err != nil {
		return err
	}
	if labs > 0 {
		return entityErrors.NewConflictError(fmt.Sprintf("%d labs run on this machine template: point them at another one first", labs))
	}
	deletable, err := access.AdmitsIn(h.db, MachineTemplateDeleters, access.Caller{UserID: ctx.UserID, Roles: ctx.UserRoles}, []any{template})
	if err != nil {
		return err
	}
	if !deletable[0] {
		return errOnlyManagersDeleteLabTemplates
	}
	return nil
}

var errOnlyManagersDeleteLabTemplates = entityErrors.NewForbiddenError(
	"Only a manager of the organization deletes a lab's machine template: keep it or move it into the library")

type machineTemplateShapeHook struct {
	hooks.BaseHook
}

// Execute checks the template as it will be saved: on an edit, the stored
// template with the edit applied, so a disk is weighed against the instance
// kind whichever of the two the edit changes.
func (h *machineTemplateShapeHook) Execute(ctx *hooks.HookContext) error {
	var template models.MachineTemplate
	switch entity := ctx.NewEntity.(type) {
	case *models.MachineTemplate:
		template = *entity
	case map[string]any:
		old, ok := ctx.OldEntity.(*models.MachineTemplate)
		if !ok {
			return fmt.Errorf("machine template edit: unexpected %T", ctx.OldEntity)
		}
		edited, err := old.WithEdit(entity)
		if err != nil {
			return entityErrors.NewValidationError("body", err.Error())
		}
		template = edited
	default:
		return fmt.Errorf("machine template: unexpected %T", ctx.NewEntity)
	}
	problems := append(template.ShapeProblems(), template.MachineProblems()...)
	if len(problems) > 0 {
		return entityErrors.NewValidationError(problems[0].Field, problems[0].Problem)
	}
	return nil
}

// machineTemplateSaveHook writes what an edit changes besides the template's
// columns, in one transaction. An edit that changes nothing saves nothing:
// it never freezes and never asks. Otherwise, on a template labs run on, the
// mode decides: "all" edits it under them, "freeze" first keeps the current
// version, with its images, for them (FreezeForItsLabs), and no mode gets a
// 409 naming the labs, which is what the front's warning shows. A copy is
// not an edit: it is a create with copy_of.
// New images replace the template's last, after a freeze kept the old ones.
//
// The template's columns are saved in the same transaction, so a freeze, the
// new images and the edit land together or not at all.
type machineTemplateSaveHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *machineTemplateSaveHook) Execute(ctx *hooks.HookContext) error {
	updates, isMap := ctx.NewEntity.(map[string]any)
	old, ok := ctx.OldEntity.(*models.MachineTemplate)
	if !isMap || !ok {
		return fmt.Errorf("machine template edit: unexpected %T, %T", ctx.OldEntity, ctx.NewEntity)
	}
	mode, _ := updates[models.MachineTemplateEditModeKey].(string)
	delete(updates, models.MachineTemplateEditModeKey)
	newImages, err := takeImages(updates)
	if err != nil {
		return err
	}
	changes, err := h.editChanges(old, updates, newImages)
	if err != nil {
		return err
	}
	if !changes {
		clear(updates)
		return nil
	}
	freeze, err := h.freezeIfLabsSeeIt(ctx, old, mode, updates, newImages)
	if err != nil {
		return err
	}
	if !freeze {
		if err := h.requireLabsStillRun(old, updates, newImages); err != nil {
			return err
		}
	}
	err = h.db.Transaction(func(tx *gorm.DB) error {
		// Read before a freeze moves the labs to the frozen copy.
		audit, err := labsReachedBy(tx, old.ID)
		if err != nil {
			return err
		}
		if freeze {
			frozenID, err := models.FreezeForItsLabs(tx, old, time.Now())
			if err != nil {
				return err
			}
			audit.FrozenTemplateID = &frozenID
		}
		if newImages != nil {
			if err := models.ReplaceTemplateImages(tx, old.ID, uuid.Nil, *newImages); err != nil {
				return err
			}
		}
		if len(updates) > 0 {
			if err := tx.Model(&models.MachineTemplate{}).Where("id = ?", old.ID).Updates(updates).Error; err != nil {
				return err
			}
		}
		if err := auditTemplateChange(tx, templateEditEvent(audit), ctx.UserID, old, old.OrganizationID, audit); err != nil {
			return err
		}
		return models.RefreshRecipeHash(tx, old.ID)
	})
	// Saved here, with the freeze, the images and the audit row: the generic
	// UPDATE that follows the hooks has nothing left to write.
	clear(updates)
	if errors.Is(err, models.ErrNoLabToFreezeFor) {
		return entityErrors.NewConflictError("Someone saved this machine template meanwhile: reload it and save again")
	}
	return err
}

// requireLabsStillRun refuses an edit the labs that run on the template would
// not survive: a port one of their cables plugs into dropped
// (RequireLabNetworksSoundAfter, only when the ports change), or a machine a
// Local lab's browser cannot run any more (RequireBrowserRunsLabsAfter).
func (h *machineTemplateSaveHook) requireLabsStillRun(old *models.MachineTemplate, updates map[string]any, newImages *[]models.ScenarioInstanceType) error {
	edited, err := old.WithEdit(updates)
	if err != nil {
		return err
	}
	if newImages != nil {
		edited.CompatibleInstanceTypes = *newImages
	} else if err := h.db.Where("machine_template_id = ?", old.ID).Find(&edited.CompatibleInstanceTypes).Error; err != nil {
		return err
	}
	var labs []models.Scenario
	if err := models.LabsRunningOn(h.db, old.ID).Select("scenarios.id", "scenarios.machine").Find(&labs).Error; err != nil {
		return err
	}
	runsEdited := func(network models.LabNetwork) models.LabNetwork { return network.RunningTemplate(&edited) }
	if slices.Equal(old.PortNames(), edited.PortNames()) {
		return RequireBrowserRunsLabsAfter(h.db, labs, runsEdited)
	}
	return RequireLabNetworksSoundAfter(h.db, labs, runsEdited)
}

// freezeIfLabsSeeIt is freezeFirst for an edit a lab would run differently.
// Prebuild is not such a change: a build is the same machine, ready sooner,
// so turning it on or off asks no mode and freezes nothing. Nor is the
// category, which only files the template in the library.
func (h *machineTemplateSaveHook) freezeIfLabsSeeIt(ctx *hooks.HookContext, old *models.MachineTemplate, mode string, updates map[string]any, newImages *[]models.ScenarioInstanceType) (bool, error) {
	machineEdit := maps.Clone(updates)
	delete(machineEdit, "prebuild")
	delete(machineEdit, "category_id")
	labsSeeIt, err := h.editChanges(old, machineEdit, newImages)
	if err != nil || !labsSeeIt {
		return false, err
	}
	return h.freezeFirst(ctx, old, mode)
}

// takeImages takes the new images out of the edit: nil when it names none,
// an empty list when it removes them all.
func takeImages(updates map[string]any) (*[]models.ScenarioInstanceType, error) {
	if _, named := updates[models.MachineTemplateImagesKey]; !named {
		return nil, nil
	}
	// The edit's []dto.MachineImageInput, as rows: the JSON field names match.
	encoded, err := json.Marshal(updates[models.MachineTemplateImagesKey])
	delete(updates, models.MachineTemplateImagesKey)
	images := []models.ScenarioInstanceType{}
	if err == nil {
		err = json.Unmarshal(encoded, &images)
	}
	if err != nil {
		return nil, entityErrors.NewValidationError(models.MachineTemplateImagesKey, err.Error())
	}
	if problem := models.ImagesProblem(images); problem != "" {
		return nil, entityErrors.NewValidationError(models.MachineTemplateImagesKey, problem)
	}
	return &images, nil
}

// editChanges says the edit would save something the template does not
// already hold.
func (h *machineTemplateSaveHook) editChanges(old *models.MachineTemplate, updates map[string]any, newImages *[]models.ScenarioInstanceType) (bool, error) {
	edited, err := old.WithEdit(updates)
	if err != nil || !old.SameAs(edited) {
		return true, err
	}
	if newImages == nil {
		return false, nil
	}
	var stored []models.ScenarioInstanceType
	if err := h.db.Where("machine_template_id = ?", old.ID).Find(&stored).Error; err != nil {
		return false, err
	}
	return !models.SameImages(stored, *newImages), nil
}

// freezeFirst says, from the edit's mode, whether the labs running on the
// template keep its current version; it refuses an edit of a template in use
// without a mode.
func (h *machineTemplateSaveHook) freezeFirst(ctx *hooks.HookContext, old *models.MachineTemplate, mode string) (bool, error) {
	var labs int64
	if err := models.LabsRunningOn(h.db, old.ID).Count(&labs).Error; err != nil || labs == 0 {
		return false, err
	}
	switch mode {
	case models.MachineTemplateEditModeAll:
		if !CanApplyEditToAllLabs(h.db, ctx.UserID, ctx.UserRoles, old) {
			return false, errMayNotApplyToAllLabs
		}
		return false, nil
	case models.MachineTemplateEditModeFreeze:
		return true, nil
	case "":
		usage, err := MachineTemplateUsageFor(h.db, old.ID, ctx.UserID, ctx.UserRoles)
		if err != nil {
			return false, err
		}
		return false, machineTemplateInUseConflict(usage)
	default:
		return false, entityErrors.NewValidationError(models.MachineTemplateEditModeKey,
			fmt.Sprintf("%q is not freeze or all", mode))
	}
}

// machineTemplateInUseConflict is the 409 of an edit without a mode; its
// details are the usage, the same shape GET /machine-templates/:id/usage
// answers.
func machineTemplateInUseConflict(usage MachineTemplateUsage) error {
	err := entityErrors.NewConflictError("Labs run on this machine template: say whether the edit applies to them (mode all) or only to the labs to come (mode freeze)")
	err.Code = "template_in_use" // the front's warning dialog answers this one, not the other 409s
	err.Details = map[string]any{"labs": usage.Labs, "other_count": usage.OtherCount}
	return err
}

// NewScenarioImageRecipeHook keeps a template's recipe hash current when its
// images change through the administrators' image routes
// (/scenario-instance-types), which write the image rows directly.
func NewScenarioImageRecipeHook(db *gorm.DB) hooks.Hook {
	return &scenarioImageRecipeHook{db: db, BaseHook: hooks.BaseHook{
		Name: "scenario_image_recipe", EntityName: "ScenarioInstanceType", Enabled: true, Priority: 10,
		HookTypes: []hooks.HookType{hooks.AfterCreate, hooks.AfterUpdate, hooks.AfterDelete},
	}}
}

type scenarioImageRecipeHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *scenarioImageRecipeHook) Execute(ctx *hooks.HookContext) error {
	image, ok := ctx.NewEntity.(*models.ScenarioInstanceType)
	if !ok || image.MachineTemplateID == nil {
		return nil
	}
	return models.RefreshRecipeHash(h.db, *image.MachineTemplateID)
}
