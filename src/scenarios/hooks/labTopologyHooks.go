package scenarioHooks

import (
	"fmt"
	"slices"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	groupServices "soli/formations/src/groups/services"
	"soli/formations/src/scenarios/models"
	ttServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// NewLabTopologyHooks guards every write to a lab's machines, switches and
// cables: the lab's managers only, the multi_machine_labs switch on (for
// administrators too), the author's plan cap on machines, and a network shape
// tt-backend can run. Binding tags are inert on entity routes, so the shape
// is checked here.
func NewLabTopologyHooks(db *gorm.DB) []hooks.Hook {
	guard := labPartGuard{db: db, groupService: groupServices.NewGroupService(db)}
	return []hooks.Hook{
		&labMachineHook{guard, labPartBaseHook("lab_machine_write", "ScenarioMachine")},
		&labSwitchHook{guard, labPartBaseHook("lab_switch_write", "ScenarioSwitch")},
		&labCableHook{guard, labPartBaseHook("lab_cable_write", "ScenarioCable")},
	}
}

func labPartBaseHook(name, entity string) hooks.BaseHook {
	return hooks.BaseHook{
		Name: name, EntityName: entity, Enabled: true, Priority: 10,
		HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate, hooks.BeforeDelete},
	}
}

var errMultiMachineLabsOff = entityErrors.NewForbiddenError("Labs with several machines are not available on this platform")

type labPartGuard struct {
	db           *gorm.DB
	groupService groupServices.GroupService
}

// authorize lets the write through when the multi_machine_labs switch is on
// and the caller manages the lab (administrators always do), and returns the lab.
func (g labPartGuard) authorize(ctx *hooks.HookContext, labID uuid.UUID) (*models.Scenario, error) {
	if !ttServices.MultiMachineLabsEnabled(g.db) {
		return nil, errMultiMachineLabsOff
	}
	lab, err := loadScenarioByID(g.db, labID)
	if err != nil {
		return nil, entityErrors.NewValidationError("scenario_id", err.Error())
	}
	if ctx.IsAdmin() {
		return lab, nil
	}
	allowed, err := CanManageScenario(g.db, g.groupService, lab, ctx.UserID)
	if err != nil {
		return nil, fmt.Errorf("permission check failed: %w", err)
	}
	if !allowed {
		return nil, entityErrors.NewForbiddenError("Only the lab's authors change its network")
	}
	return lab, nil
}

// edited is the part as the write leaves it: the new one on a create, the
// stored one with the edit applied on an update, the stored one on a delete.
func edited[T any](ctx *hooks.HookContext) (old, result *T, err error) {
	switch ctx.HookType {
	case hooks.BeforeCreate, hooks.BeforeDelete:
		part, ok := ctx.NewEntity.(*T)
		if !ok {
			return nil, nil, fmt.Errorf("lab topology: expected %T, got %T", part, ctx.NewEntity)
		}
		return part, part, nil
	}
	stored, ok := ctx.OldEntity.(*T)
	updates, isMap := ctx.NewEntity.(map[string]any)
	if !ok || !isMap {
		return nil, nil, fmt.Errorf("lab topology update: unexpected %T / %T", ctx.OldEntity, ctx.NewEntity)
	}
	applied, err := models.ApplyEdit(*stored, updates)
	if err != nil {
		return nil, nil, entityErrors.NewValidationError("body", err.Error())
	}
	return stored, &applied, nil
}

// countLive counts the lab's live rows of model, leaving out the row
// excludeID, matching the condition when one is given.
func (g labPartGuard) countLive(model any, labID, excludeID uuid.UUID, condition ...any) (int64, error) {
	query := g.db.Model(model).Where("scenario_id = ? AND id <> ?", labID, excludeID)
	if len(condition) > 0 {
		query = query.Where(condition[0], condition[1:]...)
	}
	var n int64
	err := query.Count(&n).Error
	return n, err
}

// refuseTaken answers a conflict when another live row of the lab already
// holds the value.
func (g labPartGuard) refuseTaken(model any, labID, selfID uuid.UUID, field string, value any, message string) error {
	taken, err := g.countLive(model, labID, selfID, map[string]any{field: value})
	if err != nil {
		return err
	}
	if taken > 0 {
		return entityErrors.NewConflictError(message)
	}
	return nil
}

// deleteCables removes the cables plugged into a machine or a switch going away.
func (g labPartGuard) deleteCables(column string, partID uuid.UUID) error {
	return g.db.Where(column+" = ?", partID).Delete(&models.ScenarioCable{}).Error
}

type labMachineHook struct {
	labPartGuard
	hooks.BaseHook
}

func (h *labMachineHook) Execute(ctx *hooks.HookContext) error {
	old, machine, err := edited[models.ScenarioMachine](ctx)
	if err != nil {
		return err
	}
	lab, err := h.authorize(ctx, old.ScenarioID)
	if err != nil {
		return err
	}
	switch ctx.HookType {
	case hooks.BeforeCreate:
		if err := h.requireRoomForAMachine(ctx, lab); err != nil {
			return err
		}
		return h.validateMachine(ctx, nil, machine)
	case hooks.BeforeUpdate:
		if err := h.validateMachine(ctx, old, machine); err != nil {
			return err
		}
		return h.renameStepsMachine(old, machine.Name)
	case hooks.BeforeDelete:
		if err := h.refuseRemovingAMachineInUse(old); err != nil {
			return err
		}
		return h.deleteCables("machine_id", old.ID)
	}
	return nil
}

// renameStepsMachine carries the lab's steps along when their machine is
// renamed: a step names its machine (ScenarioStep.Machine).
func (h *labMachineHook) renameStepsMachine(old *models.ScenarioMachine, name string) error {
	if old.Name == name {
		return nil
	}
	return h.db.Model(&models.ScenarioStep{}).Where("scenario_id = ? AND machine = ?", old.ScenarioID, old.Name).
		Update("machine", name).Error
}

// refuseRemovingAMachineInUse keeps the main machine, which goes only with its
// lab, and a machine steps still run on.
func (h *labMachineHook) refuseRemovingAMachineInUse(machine *models.ScenarioMachine) error {
	if machine.Order == models.MainMachineOrder {
		return entityErrors.NewConflictError("The main machine goes only with its lab")
	}
	var steps int64
	if err := h.db.Model(&models.ScenarioStep{}).Where("scenario_id = ? AND machine = ?", machine.ScenarioID, machine.Name).
		Count(&steps).Error; err != nil {
		return err
	}
	if steps > 0 {
		return entityErrors.NewConflictError(fmt.Sprintf("%d steps run on machine %s: move them to another machine first", steps, machine.Name))
	}
	return nil
}

// requireRoomForAMachine asks the one owner of the cap (MayHaveLabMachines)
// for the lab with one machine more, on the author's plan in the lab's
// organization.
func (h *labMachineHook) requireRoomForAMachine(ctx *hooks.HookContext, lab *models.Scenario) error {
	machines, err := h.countLive(&models.ScenarioMachine{}, lab.ID, uuid.Nil)
	if err != nil {
		return err
	}
	count := int(machines) + 1
	if !ttServices.MayHaveLabMachines(h.db, ctx.UserID, ctx.UserRoles, lab.OrganizationID, count) {
		return entityErrors.NewForbiddenError(fmt.Sprintf("A lab may not have %d machines on your plan", count))
	}
	return nil
}

// validateMachine checks the machine as it will be saved; old is nil on a create.
func (h *labMachineHook) validateMachine(ctx *hooks.HookContext, old, machine *models.ScenarioMachine) error {
	if problem := models.LabMachineNameProblem(machine.Name); problem != "" {
		return entityErrors.NewValidationError("name", problem)
	}
	if machine.Order < models.MainMachineOrder {
		return entityErrors.NewValidationError("order", "must be 0 or more")
	}
	if old != nil && (old.Order == models.MainMachineOrder) != (machine.Order == models.MainMachineOrder) {
		return entityErrors.NewValidationError("order", "the main machine stays the main machine (order 0)")
	}
	if err := h.refuseTaken(&models.ScenarioMachine{}, machine.ScenarioID, machine.ID, "name", machine.Name,
		"Another machine of this lab has this name"); err != nil {
		return err
	}
	if err := h.refuseTaken(&models.ScenarioMachine{}, machine.ScenarioID, machine.ID, "order", machine.Order,
		"Another machine of this lab has this place"); err != nil {
		return err
	}
	if old != nil && old.MachineTemplateID == machine.MachineTemplateID {
		return nil
	}
	return h.validateMachineTemplate(ctx, machine)
}

// validateMachineTemplate requires a template the caller may read (the rule
// of a lab's own template) whose ports still take the machine's cables.
func (h *labMachineHook) validateMachineTemplate(ctx *hooks.HookContext, machine *models.ScenarioMachine) error {
	var template models.MachineTemplate
	if err := h.db.First(&template, "id = ?", machine.MachineTemplateID).Error; err != nil {
		return entityErrors.NewValidationError("machine_template_id", "no such machine template")
	}
	readable, err := CanReadMachineTemplate(h.db, ctx.UserID, ctx.UserRoles, template.ID)
	if err != nil {
		return err
	}
	if !readable {
		return entityErrors.NewForbiddenError("This lab may only run on a machine template of its organization, or a public one")
	}
	var pluggedPorts []string
	if err := h.db.Model(&models.ScenarioCable{}).Where("machine_id = ?", machine.ID).Pluck("port", &pluggedPorts).Error; err != nil {
		return err
	}
	for _, port := range pluggedPorts {
		if !slices.Contains(template.PortNames(), port) {
			return entityErrors.NewConflictError(fmt.Sprintf("This template has no port %q: unplug its cable first", port))
		}
	}
	return nil
}

type labSwitchHook struct {
	labPartGuard
	hooks.BaseHook
}

func (h *labSwitchHook) Execute(ctx *hooks.HookContext) error {
	old, sw, err := edited[models.ScenarioSwitch](ctx)
	if err != nil {
		return err
	}
	if _, err := h.authorize(ctx, old.ScenarioID); err != nil {
		return err
	}
	switch ctx.HookType {
	case hooks.BeforeCreate:
		switches, err := h.countLive(&models.ScenarioSwitch{}, sw.ScenarioID, uuid.Nil)
		if err != nil {
			return err
		}
		if switches >= ttServices.LabSwitchesCeiling {
			return entityErrors.NewForbiddenError(fmt.Sprintf("A lab has %d switches at most", ttServices.LabSwitchesCeiling))
		}
		return h.validateSwitch(sw)
	case hooks.BeforeUpdate:
		return h.validateSwitch(sw)
	case hooks.BeforeDelete:
		return h.deleteCables("switch_id", old.ID)
	}
	return nil
}

func (h *labSwitchHook) validateSwitch(sw *models.ScenarioSwitch) error {
	if problem := sw.ShapeProblem(); problem != "" {
		return entityErrors.NewValidationError("switch", problem)
	}
	if err := h.refuseTaken(&models.ScenarioSwitch{}, sw.ScenarioID, sw.ID, "name", sw.Name,
		"Another switch of this lab has this name"); err != nil {
		return err
	}
	if sw.Kind != models.SwitchKindInternet {
		return nil
	}
	return h.refuseTaken(&models.ScenarioSwitch{}, sw.ScenarioID, sw.ID, "kind", models.SwitchKindInternet,
		"This lab already has its internet switch")
}

type labCableHook struct {
	labPartGuard
	hooks.BaseHook
}

func (h *labCableHook) Execute(ctx *hooks.HookContext) error {
	old, cable, err := edited[models.ScenarioCable](ctx)
	if err != nil {
		return err
	}
	if _, err := h.authorize(ctx, old.ScenarioID); err != nil {
		return err
	}
	if ctx.HookType == hooks.BeforeDelete {
		return nil
	}
	return h.validateCable(cable)
}

// validateCable checks the cable as it will be saved: its VLANs, both ends
// in its lab, a port of the machine's template, and that port free.
func (h *labCableHook) validateCable(cable *models.ScenarioCable) error {
	if problem := cable.VlanProblem(); problem != "" {
		return entityErrors.NewValidationError("vlan", problem)
	}
	var machine models.ScenarioMachine
	if err := h.db.Preload("MachineTemplate").First(&machine, "id = ? AND scenario_id = ?", cable.MachineID, cable.ScenarioID).Error; err != nil {
		return entityErrors.NewValidationError("machine_id", "no such machine in this lab")
	}
	var sw models.ScenarioSwitch
	if err := h.db.First(&sw, "id = ? AND scenario_id = ?", cable.SwitchID, cable.ScenarioID).Error; err != nil {
		return entityErrors.NewValidationError("switch_id", "no such switch in this lab")
	}
	if machine.MachineTemplate == nil || !slices.Contains(machine.MachineTemplate.PortNames(), cable.Port) {
		return entityErrors.NewValidationError("port", fmt.Sprintf("machine %s has no port %q", machine.Name, cable.Port))
	}
	taken, err := h.countLive(&models.ScenarioCable{}, cable.ScenarioID, cable.ID, "machine_id = ? AND port = ?", cable.MachineID, cable.Port)
	if err != nil {
		return err
	}
	if taken > 0 {
		return entityErrors.NewConflictError(fmt.Sprintf("Port %s of machine %s already has a cable", cable.Port, machine.Name))
	}
	return nil
}
