package scenarioHooks

import (
	"encoding/json"
	"fmt"
	"time"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"
	ttServices "soli/formations/src/terminalTrainer/services"

	"gorm.io/gorm"
)

// NewMachineTemplateHooks are the hooks guarding writes to machine templates,
// in the order they run: who may write, then what is written.
func NewMachineTemplateHooks(db *gorm.DB) []hooks.Hook {
	return []hooks.Hook{
		&machineTemplateAuthorizationHook{db: db, BaseHook: hooks.BaseHook{
			Name: "machine_template_authorization", EntityName: "MachineTemplate", Enabled: true, Priority: 10,
			HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate, hooks.BeforeDelete},
		}},
		&machineTemplateShapeHook{BaseHook: hooks.BaseHook{
			Name: "machine_template_shape", EntityName: "MachineTemplate", Enabled: true, Priority: 20,
			HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
		}},
		&machineTemplateInUseHook{db: db, BaseHook: hooks.BaseHook{
			Name: "machine_template_in_use", EntityName: "MachineTemplate", Enabled: true, Priority: 1000, // it writes, so after every check
			HookTypes: []hooks.HookType{hooks.BeforeUpdate},
		}},
		&machineTemplateImagesHook{db: db, BaseHook: hooks.BaseHook{
			Name: "machine_template_images", EntityName: "MachineTemplate", Enabled: true, Priority: 1001, // after a freeze kept the old images
			HookTypes: []hooks.HookType{hooks.BeforeUpdate},
		}},
	}
}

var errMayNotAuthorTemplate = entityErrors.NewForbiddenError(
	"You may not author machine templates in this organization: it takes a teacher role and a plan that includes machine templates")

var errOnlyAdminsPublish = entityErrors.NewForbiddenError("Only a platform administrator makes a machine template public")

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

// authorizeCreate also makes the caller the template's author, whatever the
// request said.
func (h *machineTemplateAuthorizationHook) authorizeCreate(ctx *hooks.HookContext, template *models.MachineTemplate) error {
	if !ttServices.CanAuthorMachineTemplates(h.db, ctx.UserID, ctx.UserRoles, template.OrganizationID) {
		return errMayNotAuthorTemplate
	}
	if template.IsPublic && !ctx.IsAdmin() {
		return errOnlyAdminsPublish
	}
	template.CreatedByID = ctx.UserID
	return nil
}

func (h *machineTemplateAuthorizationHook) authorizeEdit(ctx *hooks.HookContext, old *models.MachineTemplate, updates map[string]any) error {
	if old.FrozenAt != nil {
		return entityErrors.NewConflictError("This machine template is frozen: labs that ran on an older version keep it. Copy it to change it.")
	}
	if !ttServices.CanAuthorMachineTemplates(h.db, ctx.UserID, ctx.UserRoles, old.OrganizationID) {
		return errMayNotAuthorTemplate
	}
	if public, _ := updates["is_public"].(bool); public && !ctx.IsAdmin() {
		return errOnlyAdminsPublish
	}
	return nil
}

// authorizeDelete refuses while a lab runs on the template, administrators
// included: the lab would lose its machine.
func (h *machineTemplateAuthorizationHook) authorizeDelete(ctx *hooks.HookContext, template *models.MachineTemplate) error {
	if !ttServices.CanAuthorMachineTemplates(h.db, ctx.UserID, ctx.UserRoles, template.OrganizationID) {
		return errMayNotAuthorTemplate
	}
	var labs int64
	if err := h.db.Model(&models.Scenario{}).Where("machine_template_id = ?", template.ID).Count(&labs).Error; err != nil {
		return err
	}
	if labs > 0 {
		return entityErrors.NewConflictError(fmt.Sprintf("%d labs run on this machine template: point them at another one first", labs))
	}
	return nil
}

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
		edited, err := withShapeUpdates(*old, entity)
		if err != nil {
			return err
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

// withShapeUpdates applies the checked columns of an edit to template. Ports
// and disks arrive JSON-encoded: the generic PATCH encodes serializer:json
// fields before the hooks run.
func withShapeUpdates(template models.MachineTemplate, updates map[string]any) (models.MachineTemplate, error) {
	for column, field := range map[string]*string{
		"kind": &template.Kind, "instance_kind": &template.InstanceKind,
		"machine_apps": &template.MachineApps, "machine_display": &template.MachineDisplay, "machine_boot": &template.MachineBoot,
	} {
		if value, ok := updates[column].(string); ok {
			*field = value
		}
	}
	if err := decodeJSONUpdate(updates, "ports", &template.Ports); err != nil {
		return template, err
	}
	return template, decodeJSONUpdate(updates, "disks", &template.Disks)
}

func decodeJSONUpdate(updates map[string]any, column string, into any) error {
	value, ok := updates[column]
	if !ok {
		return nil
	}
	raw, isString := value.(string)
	if !isString {
		encoded, err := json.Marshal(value)
		if err != nil {
			return entityErrors.NewValidationError(column, err.Error())
		}
		raw = string(encoded)
	}
	if err := json.Unmarshal([]byte(raw), into); err != nil {
		return entityErrors.NewValidationError(column, err.Error())
	}
	return nil
}

// machineTemplateInUseHook decides what an edit does to the labs running on
// the template, by the edit's mode: an edit of a template no lab runs on
// saves; otherwise the editor says "freeze" or "all", or gets a 409 naming the
// labs, which is what the front's warning shows. "copy" never reaches here:
// machineTemplateController.Edit saves it as a new template.
//
// A freeze commits before the edit is saved: an edit that then fails leaves
// the labs on a copy identical to the template, which changes nothing for
// them.
type machineTemplateInUseHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *machineTemplateInUseHook) Execute(ctx *hooks.HookContext) error {
	updates, isMap := ctx.NewEntity.(map[string]any)
	old, ok := ctx.OldEntity.(*models.MachineTemplate)
	if !isMap || !ok {
		return fmt.Errorf("machine template edit: unexpected %T, %T", ctx.OldEntity, ctx.NewEntity)
	}
	mode, _ := updates[models.MachineTemplateEditModeKey].(string)
	delete(updates, models.MachineTemplateEditModeKey)

	usage, err := MachineTemplateUsageFor(h.db, old.ID, ctx.UserID, ctx.UserRoles)
	if err != nil || !usage.InUse() {
		return err
	}
	switch mode {
	case models.MachineTemplateEditModeAll:
		return nil
	case models.MachineTemplateEditModeFreeze:
		return models.FreezeForItsLabs(h.db, old, time.Now())
	case "":
		return machineTemplateInUseConflict(usage)
	default:
		return entityErrors.NewValidationError(models.MachineTemplateEditModeKey,
			fmt.Sprintf("%q is not freeze or all", mode))
	}
}

// machineTemplateInUseConflict is the 409 of an edit without a mode; its
// details are the usage, the same shape GET /machine-templates/:id/usage
// answers.
func machineTemplateInUseConflict(usage MachineTemplateUsage) error {
	err := entityErrors.NewConflictError("Labs run on this machine template: say whether the edit applies to them (mode all), only to the labs to come (mode freeze), or goes to a new template (mode copy)")
	err.Details = map[string]any{"labs": usage.Labs, "other_count": usage.OtherCount}
	return err
}

// machineTemplateImagesHook replaces the template's images when an edit
// names them. It runs after machineTemplateInUseHook, so a freeze has copied
// the images the labs ran on before they change.
type machineTemplateImagesHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *machineTemplateImagesHook) Execute(ctx *hooks.HookContext) error {
	updates, isMap := ctx.NewEntity.(map[string]any)
	old, ok := ctx.OldEntity.(*models.MachineTemplate)
	if !isMap || !ok {
		return fmt.Errorf("machine template edit: unexpected %T, %T", ctx.OldEntity, ctx.NewEntity)
	}
	if _, named := updates[models.MachineTemplateImagesKey]; !named {
		return nil
	}
	var images []models.ScenarioInstanceType
	if err := decodeJSONUpdate(updates, models.MachineTemplateImagesKey, &images); err != nil {
		return err
	}
	delete(updates, models.MachineTemplateImagesKey)
	return models.ReplaceTemplateImages(h.db, old.ID, images)
}
