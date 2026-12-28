package scenarioHooks

import (
	"fmt"
	"slices"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	groupServices "soli/formations/src/groups/services"
	"soli/formations/src/scenarios/models"
	ttModels "soli/formations/src/terminalTrainer/models"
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
		&labMachinePolicyHook{guard, hooks.BaseHook{Name: "lab_machine_policy", EntityName: "Scenario", Enabled: true,
			Priority: 20, HookTypes: []hooks.HookType{hooks.BeforeUpdate}}},
		&labNeedsDesktopHook{db: db, BaseHook: hooks.BaseHook{Name: "lab_needs_desktop", EntityName: "Scenario", Enabled: true,
			Priority: 20, HookTypes: []hooks.HookType{hooks.BeforeUpdate}}},
		&labMachineAuditHook{db: db, BaseHook: hooks.BaseHook{Name: "lab_machine_audit", EntityName: "ScenarioMachine", Enabled: true,
			Priority: 10, HookTypes: []hooks.HookType{hooks.AfterCreate, hooks.AfterUpdate, hooks.AfterDelete}}},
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
	return g.authorizeManager(ctx, labID)
}

// authorizeManager is authorize for a write every lab may have, whatever the
// switch says.
func (g labPartGuard) authorizeManager(ctx *hooks.HookContext, labID uuid.UUID) (*models.Scenario, error) {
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

// refuseLocalLabRun refuses a lab that runs in the browser (machine policy)
// with the network it would have. The details carry the reason's key, and the
// browser's limits when they are the matter, for the page to say it in the
// author's language.
func refuseLocalLabRun(machine string, network models.LabNetwork) error {
	reasonKey, problem := models.LocalLabRunProblem(machine, network)
	if problem == "" {
		return nil
	}
	refusal := entityErrors.NewValidationError("machine", problem).WithDetails("reason_key", reasonKey)
	if reasonKey == models.LocalLabRunOverLimits {
		browser := ttModels.BrowserCapabilities()
		refusal = refusal.WithDetails("limits", map[string]int{
			"machines": browser.MaxMachines, "switches": browser.MaxSwitches, "cables_per_machine": browser.MaxPortsPerMachine,
		})
	}
	return refusal
}

// labMachinePolicyHook refuses setting a lab to run in the browser (Local or
// By account) when the browser cannot run its network.
type labMachinePolicyHook struct {
	labPartGuard
	hooks.BaseHook
}

func (h *labMachinePolicyHook) Execute(ctx *hooks.HookContext) error {
	updates, ok := ctx.NewEntity.(map[string]any)
	if !ok {
		return nil
	}
	machine, _ := updates["machine"].(string)
	if !models.MachineMayRunLocally(machine) {
		return nil
	}
	lab, ok := ctx.OldEntity.(*models.Scenario)
	if !ok {
		return fmt.Errorf("lab machine policy: expected the lab before the update, got %T", ctx.OldEntity)
	}
	network, err := models.LoadLabNetwork(h.db, lab.ID)
	if err != nil {
		return err
	}
	return refuseLocalLabRun(machine, network)
}

// labNeedsDesktopHook refuses an edit of a lab that leaves it needing a
// desktop none of its machines has. An edit of anything else goes through,
// even when its machine's template lost its desktop since.
type labNeedsDesktopHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *labNeedsDesktopHook) Execute(ctx *hooks.HookContext) error {
	updates, ok := ctx.NewEntity.(map[string]any)
	if !ok {
		return nil
	}
	_, setsDisplay := updates["machine_display"]
	_, setsTemplate := updates[mainMachineTemplateKey]
	needs, setsNeed := updates["needs_desktop"].(bool)
	if !setsNeed && !setsDisplay && !setsTemplate {
		return nil
	}
	lab, ok := ctx.OldEntity.(*models.Scenario)
	if !ok {
		return fmt.Errorf("lab needs desktop: expected the lab before the update, got %T", ctx.OldEntity)
	}
	if !setsNeed {
		needs = lab.NeedsDesktop
	}
	if !needs {
		return nil
	}
	network, err := h.networkAfter(lab.ID, updates)
	if err != nil {
		return err
	}
	if problem := models.NeedsDesktopProblem(needs, network.Machines); problem != "" {
		return entityErrors.NewValidationError("needs_desktop", problem)
	}
	return nil
}

// networkAfter is the lab's network once updates gave its main machine another
// template or another display. ScenarioMachineTemplateHook refuses both at
// once, and a template the lab may not run on.
func (h *labNeedsDesktopHook) networkAfter(labID uuid.UUID, updates map[string]any) (models.LabNetwork, error) {
	network, err := models.LoadLabNetwork(h.db, labID)
	if err != nil {
		return network, err
	}
	if display, ok := updates["machine_display"].(string); ok {
		return network.WithMainMachineOn(&models.MachineTemplate{MachineDisplay: display}), nil
	}
	if templateID, ok := updates[mainMachineTemplateKey].(uuid.UUID); ok {
		var template models.MachineTemplate
		err := h.db.Limit(1).Find(&template, "id = ?", templateID).Error
		return network.WithMainMachineOn(&template), err
	}
	return network, nil
}

// requireDesktopAfter refuses a change of a lab's machines that takes away the
// desktop it needs.
func requireDesktopAfter(lab *models.Scenario, machines []models.ScenarioMachine) error {
	if problem := models.NeedsDesktopProblem(lab.NeedsDesktop, machines); problem != "" {
		return entityErrors.NewConflictError(problem)
	}
	return nil
}

// edited is the part the write is about (as sent on a create, as stored
// otherwise), and the part as the write leaves it: the stored one with the
// edit applied on an update, the same part on a create or a delete.
func edited[T any](ctx *hooks.HookContext) (subject, result *T, err error) {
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

// requireSoundNetwork refuses a write that leaves the lab's network with a
// problem (models.NetworkProblems), editedID being the part written.
func requireSoundNetwork(network models.LabNetwork, editedID uuid.UUID) error {
	problems := network.Problems()
	if len(problems) == 0 {
		return nil
	}
	return networkEditError(problemAbout(problems, editedID), editedID)
}

// problemAbout is the first problem about the edited part, else the first.
func problemAbout(problems []models.NetworkProblem, editedID uuid.UUID) models.NetworkProblem {
	for _, problem := range problems {
		if problem.Part == editedID {
			return problem
		}
	}
	return problems[0]
}

// networkEditError is how a network problem refuses the write: a wrong value
// of the written part is the request's (400); a clash, or a problem a stored
// part now has, is a conflict with what the lab holds (409); more parts than
// a lab has is a limit (403).
func networkEditError(problem models.NetworkProblem, editedID uuid.UUID) error {
	if problem.Kind == models.NetworkOverLimit {
		return entityErrors.NewForbiddenError(problem.Problem)
	}
	if problem.Kind == models.NetworkInvalid && problem.Part == editedID {
		return entityErrors.NewValidationError(problem.Field, problem.Problem)
	}
	return entityErrors.NewConflictError(problem.Problem)
}

// RequireLabNetworksSoundAfter refuses a change the labs' networks would not
// survive: a machine moved to a template, or a template edited, without the
// ports their cables plug into (models.NetworkProblems, 409), or into one a
// browser run of the lab (Local or By account) cannot hold
// (RequireBrowserRunsLabsAfter). The rule
// of a machine's own template change, for the lab PATCH and the template edit.
// Each lab is judged under its Machine policy as given: a lab PATCH passes the
// one it sets.
func RequireLabNetworksSoundAfter(db *gorm.DB, labs []models.Scenario, change func(models.LabNetwork) models.LabNetwork) error {
	return eachLabAfter(db, labs, change, func(machine string, network models.LabNetwork) error {
		if problems := network.Problems(); len(problems) > 0 {
			return entityErrors.NewConflictError(problems[0].Problem)
		}
		return refuseLocalLabRun(machine, network)
	})
}

// RequireBrowserRunsLabsAfter refuses a change after which a browser run of a
// lab (Local or By account) could not hold its network (refuseLocalLabRun): an edit of a
// template that keeps its ports.
func RequireBrowserRunsLabsAfter(db *gorm.DB, labs []models.Scenario, change func(models.LabNetwork) models.LabNetwork) error {
	return eachLabAfter(db, labs, change, refuseLocalLabRun)
}

// eachLabAfter runs check on each lab's machine policy and its network as
// change leaves it, and stops at the first refusal.
func eachLabAfter(db *gorm.DB, labs []models.Scenario, change func(models.LabNetwork) models.LabNetwork, check func(machine string, network models.LabNetwork) error) error {
	for _, lab := range labs {
		network, err := models.LoadLabNetwork(db, lab.ID)
		if err != nil {
			return err
		}
		if err := check(lab.Machine, change(network)); err != nil {
			return err
		}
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
	subject, machine, err := edited[models.ScenarioMachine](ctx)
	if err != nil {
		return err
	}
	authorize := h.authorize
	if ctx.HookType == hooks.BeforeUpdate && subject.Order == models.MainMachineOrder {
		authorize = h.authorizeManager // a lab of one machine has it too
	}
	lab, err := authorize(ctx, subject.ScenarioID)
	if err != nil {
		return err
	}
	switch ctx.HookType {
	case hooks.BeforeCreate:
		return h.validateNewMachine(ctx, lab, machine)
	case hooks.BeforeUpdate:
		if err := h.validateMachineEdit(ctx, lab, subject, machine); err != nil {
			return err
		}
		return h.renameStepsMachine(subject, machine.Name)
	case hooks.BeforeDelete:
		if err := h.refuseRemovingAMachineInUse(subject); err != nil {
			return err
		}
		network, err := models.LoadLabNetwork(h.db, lab.ID)
		if err != nil {
			return err
		}
		left := slices.DeleteFunc(network.Machines, func(m models.ScenarioMachine) bool { return m.ID == subject.ID })
		if err := requireDesktopAfter(lab, left); err != nil {
			return err
		}
		return h.deleteCables("machine_id", subject.ID)
	}
	return nil
}

// validateNewMachine requires room for one machine more, a
// template the lab may run on, and a sound network with the machine added.
func (h *labMachineHook) validateNewMachine(ctx *hooks.HookContext, lab *models.Scenario, machine *models.ScenarioMachine) error {
	network, err := models.LoadLabNetwork(h.db, lab.ID)
	if err != nil {
		return err
	}
	if err := h.refuseLocalLabRunWith(lab, network, *machine); err != nil {
		return err
	}
	if err := h.requireRoomForMachines(len(network.Machines) + 1); err != nil {
		return err
	}
	if err := h.takeTemplateTheLabMayRunOn(ctx, lab, machine); err != nil {
		return err
	}
	return requireSoundNetwork(network.WithMachine(*machine), machine.ID)
}

// validateMachineEdit keeps the main machine first, requires a template the
// lab may run on when the edit changes it, and a sound network after the edit:
// a new template must still have the ports the machine's cables plug into.
func (h *labMachineHook) validateMachineEdit(ctx *hooks.HookContext, lab *models.Scenario, stored, machine *models.ScenarioMachine) error {
	if (stored.Order == models.MainMachineOrder) != (machine.Order == models.MainMachineOrder) {
		return entityErrors.NewValidationError("order", "the main machine stays the main machine (order 0)")
	}
	network, err := models.LoadLabNetwork(h.db, lab.ID)
	if err != nil {
		return err
	}
	if stored.MachineTemplateID == machine.MachineTemplateID {
		machine.MachineTemplate = network.MachineTemplateOf(machine.ID)
	} else if err := h.takeTemplateTheLabMayRunOn(ctx, lab, machine); err != nil {
		return err
	} else if err := h.refuseLocalLabRunWith(lab, network, *machine); err != nil {
		return err
	} else if err := requireDesktopAfter(lab, network.WithMachine(*machine).Machines); err != nil {
		return err
	}
	return requireSoundNetwork(network.WithMachine(*machine), machine.ID)
}

// refuseLocalLabRunWith refuses machine, added or moved to the template it
// names, in a Local lab whose browser run could not hold it
// (refuseLocalLabRun). A template that does not exist is left to
// takeTemplateTheLabMayRunOn.
func (h *labMachineHook) refuseLocalLabRunWith(lab *models.Scenario, network models.LabNetwork, machine models.ScenarioMachine) error {
	var template models.MachineTemplate
	if err := h.db.Preload("CompatibleInstanceTypes").First(&template, "id = ?", machine.MachineTemplateID).Error; err == nil {
		machine.MachineTemplate = &template
	}
	return refuseLocalLabRun(lab.Machine, network.WithMachine(machine))
}

// takeTemplateTheLabMayRunOn requires a template the lab may run on, the rule
// of the lab PATCH (RequireTemplateTheLabMayRunOn), and loads it into machine.
func (h *labMachineHook) takeTemplateTheLabMayRunOn(ctx *hooks.HookContext, lab *models.Scenario, machine *models.ScenarioMachine) error {
	var template models.MachineTemplate
	if err := h.db.First(&template, "id = ?", machine.MachineTemplateID).Error; err != nil {
		return entityErrors.NewValidationError("machine_template_id", "no such machine template")
	}
	if err := RequireTemplateTheLabMayRunOn(h.db, ctx, lab, template.ID); err != nil {
		return err
	}
	machine.MachineTemplate = &template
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

// requireRoomForMachines asks the one owner of the count (MayHaveLabMachines)
// for a lab of count machines.
func (h *labMachineHook) requireRoomForMachines(count int) error {
	if !ttServices.MayHaveLabMachines(h.db, count) {
		return entityErrors.NewForbiddenError(fmt.Sprintf("A lab may not have %d machines", count))
	}
	return nil
}

type labSwitchHook struct {
	labPartGuard
	hooks.BaseHook
}

func (h *labSwitchHook) Execute(ctx *hooks.HookContext) error {
	subject, sw, err := edited[models.ScenarioSwitch](ctx)
	if err != nil {
		return err
	}
	lab, err := h.authorize(ctx, subject.ScenarioID)
	if err != nil {
		return err
	}
	if ctx.HookType == hooks.BeforeDelete {
		return h.deleteCables("switch_id", subject.ID)
	}
	network, err := models.LoadLabNetwork(h.db, sw.ScenarioID)
	if err != nil {
		return err
	}
	if err := refuseLocalLabRun(lab.Machine, network.WithSwitch(*sw)); err != nil {
		return err
	}
	return requireSoundNetwork(network.WithSwitch(*sw), sw.ID)
}

type labCableHook struct {
	labPartGuard
	hooks.BaseHook
}

func (h *labCableHook) Execute(ctx *hooks.HookContext) error {
	subject, cable, err := edited[models.ScenarioCable](ctx)
	if err != nil {
		return err
	}
	lab, err := h.authorize(ctx, subject.ScenarioID)
	if err != nil {
		return err
	}
	if ctx.HookType == hooks.BeforeDelete {
		return nil
	}
	network, err := models.LoadLabNetwork(h.db, cable.ScenarioID)
	if err != nil {
		return err
	}
	if err := refuseLocalLabRun(lab.Machine, network.WithCable(*cable)); err != nil {
		return err
	}
	return requireSoundNetwork(network.WithCable(*cable), cable.ID)
}
