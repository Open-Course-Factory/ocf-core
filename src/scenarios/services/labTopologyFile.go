package services

import (
	"errors"
	"fmt"
	"slices"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The topology block of a lab file (dto.SeedTopologyInput): reading it into a
// lab, and writing a lab's network into it. The rules are those of the lab
// topology hooks, read from the models and the owner functions they use.

// ErrLabTopologyRefused is a file whose network the platform switch or the
// importer's plan does not allow. Nothing of the file is written.
var ErrLabTopologyRefused = errors.New("lab network refused")

// placeBuiltMainMachine names and places a built lab's main machine as the
// file's topology block says, when it says.
func placeBuiltMainMachine(lab *models.Scenario, topology *dto.SeedTopologyInput) {
	entry, main := mainMachineEntry(topology), lab.MainMachine()
	if entry != nil && main != nil {
		main.Name, main.X, main.Y = entry.Name, entry.X, entry.Y
	}
}

func mainMachineEntry(topology *dto.SeedTopologyInput) *dto.SeedLabMachineInput {
	if topology == nil {
		return nil
	}
	for i := range topology.Machines {
		if topology.Machines[i].Order == models.MainMachineOrder {
			return &topology.Machines[i]
		}
	}
	return nil
}

// fileMainMachineName is the name the file gives its main machine: the
// topology block's, else the one its hostname makes.
func fileMainMachineName(topology *dto.SeedTopologyInput, hostname string) string {
	if main := mainMachineEntry(topology); main != nil {
		return main.Name
	}
	return models.MainMachineName(hostname)
}

// labMachineCount is how many machines the file's lab has, the main one included.
func labMachineCount(topology *dto.SeedTopologyInput) int {
	if topology == nil {
		return 1
	}
	count := 1
	for _, machine := range topology.Machines {
		if machine.Order != models.MainMachineOrder {
			count++
		}
	}
	return count
}

// requireTopologyAllowed asks the owners of the multi_machine_labs switch and
// of the plan cap (MayHaveLabMachines) about the file's network, for the
// importer in the organization the lab goes to.
func requireTopologyAllowed(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID, topology *dto.SeedTopologyInput) error {
	count := labMachineCount(topology)
	hasNetwork := topology != nil && (len(topology.Switches) > 0 || len(topology.Cables) > 0)
	if (count > 1 || hasNetwork) && !terminalServices.MultiMachineLabsEnabled(db) {
		return fmt.Errorf("%w: labs with several machines, switches or cables are not available on this platform", ErrLabTopologyRefused)
	}
	if !terminalServices.MayHaveLabMachines(db, userID, roles, orgID, count) {
		return fmt.Errorf("%w: a lab may not have %d machines on your plan", ErrLabTopologyRefused, count)
	}
	return nil
}

// topologyContentProblems checks the topology block and the machines the
// steps name, in the file's own terms. Ports are checked once the machines'
// templates are known (applyLabTopology).
func topologyContentProblems(topology *dto.SeedTopologyInput, hostname string, steps []models.ScenarioStep) []string {
	machines := map[string]bool{fileMainMachineName(topology, hostname): true}
	var problems []string
	if topology != nil {
		problems = append(problems, machineEntryProblems(topology.Machines, machines)...)
		problems = append(problems, switchEntryProblems(topology)...)
		problems = append(problems, cableEntryProblems(topology, machines)...)
	}
	for i, step := range steps {
		if step.Machine != "" && !machines[step.Machine] {
			problems = append(problems, fmt.Sprintf("step %d (%s): the lab has no machine %q", i+1, step.Title, step.Machine))
		}
	}
	return problems
}

// machineEntryProblems checks each machine entry and adds its name to names.
func machineEntryProblems(entries []dto.SeedLabMachineInput, names map[string]bool) []string {
	var problems []string
	orders := map[int]bool{}
	for _, m := range entries {
		where := fmt.Sprintf("topology machine %q", m.Name)
		if problem := models.LabMachineNameProblem(m.Name); problem != "" {
			problems = append(problems, where+": "+problem)
		}
		if m.Order < models.MainMachineOrder || orders[m.Order] {
			problems = append(problems, fmt.Sprintf("%s: order %d is negative or taken", where, m.Order))
		}
		if m.Order != models.MainMachineOrder && names[m.Name] {
			problems = append(problems, where+": another machine has this name")
		}
		inline, byName := m.Machine != nil, m.Template != ""
		switch {
		case m.Order == models.MainMachineOrder && (inline || byName):
			problems = append(problems, where+": the main machine is the scenario's own fields, it takes no template or machine")
		case m.Order != models.MainMachineOrder && inline == byName:
			problems = append(problems, where+": give either template (a public template's name) or machine (inline)")
		}
		orders[m.Order], names[m.Name] = true, true
	}
	return problems
}

func switchEntryProblems(topology *dto.SeedTopologyInput) []string {
	var problems []string
	if len(topology.Switches) > terminalServices.LabSwitchesCeiling {
		problems = append(problems, fmt.Sprintf("topology: a lab has %d switches at most", terminalServices.LabSwitchesCeiling))
	}
	names := map[string]bool{}
	internet := 0
	for _, entry := range topology.Switches {
		sw := switchOf(entry)
		where := fmt.Sprintf("topology switch %q", sw.Name)
		if problem := sw.ShapeProblem(); problem != "" {
			problems = append(problems, where+": "+problem)
		}
		if names[sw.Name] {
			problems = append(problems, where+": another switch has this name")
		}
		if sw.Kind == models.SwitchKindInternet {
			internet++
		}
		names[sw.Name] = true
	}
	if internet > 1 {
		problems = append(problems, "topology: a lab has one internet switch at most")
	}
	return problems
}

func cableEntryProblems(topology *dto.SeedTopologyInput, machines map[string]bool) []string {
	switches := map[string]bool{}
	for _, sw := range topology.Switches {
		switches[sw.Name] = true
	}
	var problems []string
	plugged := map[string]bool{}
	for _, c := range topology.Cables {
		where := fmt.Sprintf("topology cable %s:%s", c.Machine, c.Port)
		if !machines[c.Machine] {
			problems = append(problems, where+": the lab has no such machine")
		}
		if !switches[c.Switch] {
			problems = append(problems, fmt.Sprintf("%s: the lab has no switch %q", where, c.Switch))
		}
		if problem := (models.ScenarioCable{Vlan: c.Vlan, TaggedVlans: c.TaggedVlans}).VlanProblem(); problem != "" {
			problems = append(problems, where+": "+problem)
		}
		if plugged[c.Machine+":"+c.Port] {
			problems = append(problems, where+": this port already has a cable")
		}
		plugged[c.Machine+":"+c.Port] = true
	}
	return problems
}

func switchOf(entry dto.SeedLabSwitchInput) models.ScenarioSwitch {
	kind := entry.Kind
	if kind == "" {
		kind = models.SwitchKindLab
	}
	return models.ScenarioSwitch{Name: entry.Name, Kind: kind, X: entry.X, Y: entry.Y}
}

// applyFileTopology applies the file's topology block; absent keeps the
// lab's network (a new lab has its main machine alone).
func applyFileTopology(tx *gorm.DB, lab *models.Scenario, topology *dto.SeedTopologyInput) error {
	if topology == nil {
		return nil
	}
	return applyLabTopology(tx, lab, topology)
}

// applyLabTopology makes the file's network the lab's: it replaces the lab's
// other machines, its switches and its cables, and names and places its main
// machine. The main machine and its template stay.
func applyLabTopology(tx *gorm.DB, lab *models.Scenario, topology *dto.SeedTopologyInput) error {
	if err := removeLabNetwork(tx, lab.ID); err != nil {
		return err
	}
	machines, err := placeMainMachine(tx, lab.ID, mainMachineEntry(topology))
	if err != nil {
		return err
	}
	for _, entry := range topology.Machines {
		if entry.Order == models.MainMachineOrder {
			continue
		}
		machine, err := createLabMachine(tx, lab, entry)
		if err != nil {
			return err
		}
		machines[machine.Name] = machine
	}
	switches, err := createLabSwitches(tx, lab.ID, topology.Switches)
	if err != nil {
		return err
	}
	return createLabCables(tx, lab.ID, topology.Cables, machines, switches)
}

// removeLabNetwork deletes the lab's machines but the main one, its switches
// and its cables, and retires the templates of its own those machines leave
// unused.
func removeLabNetwork(tx *gorm.DB, labID uuid.UUID) error {
	var templateIDs []uuid.UUID
	if err := tx.Model(&models.ScenarioMachine{}).Where("scenario_id = ? AND \"order\" <> ?", labID, models.MainMachineOrder).
		Distinct().Pluck("machine_template_id", &templateIDs).Error; err != nil {
		return fmt.Errorf("load the lab's machines: %w", err)
	}
	if err := tx.Where("scenario_id = ?", labID).Delete(&models.ScenarioCable{}).Error; err != nil {
		return fmt.Errorf("remove the lab's cables: %w", err)
	}
	if err := tx.Where("scenario_id = ?", labID).Delete(&models.ScenarioSwitch{}).Error; err != nil {
		return fmt.Errorf("remove the lab's switches: %w", err)
	}
	err := tx.Where("scenario_id = ? AND \"order\" <> ?", labID, models.MainMachineOrder).Delete(&models.ScenarioMachine{}).Error
	if err != nil {
		return fmt.Errorf("remove the lab's machines: %w", err)
	}
	for _, templateID := range templateIDs {
		if err := retireUnusedLabTemplate(tx, templateID, uuid.Nil); err != nil {
			return fmt.Errorf("retire a removed machine's template: %w", err)
		}
	}
	return nil
}

// placeMainMachine names and places the main machine as the entry says
// (nil leaves it), and returns it, with its template, by name.
func placeMainMachine(tx *gorm.DB, labID uuid.UUID, entry *dto.SeedLabMachineInput) (map[string]models.ScenarioMachine, error) {
	var main models.ScenarioMachine
	if err := tx.Preload("MachineTemplate").Where(map[string]any{"scenario_id": labID, "order": models.MainMachineOrder}).
		First(&main).Error; err != nil {
		return nil, fmt.Errorf("load the lab's main machine: %w", err)
	}
	if entry != nil {
		main.Name, main.X, main.Y = entry.Name, entry.X, entry.Y
		if err := tx.Model(&main).Select("name", "x", "y").Updates(&main).Error; err != nil {
			return nil, fmt.Errorf("place the main machine: %w", err)
		}
	}
	return map[string]models.ScenarioMachine{main.Name: main}, nil
}

// createLabMachine adds a machine on the public template the entry names, or
// on a template of its own built from its inline machine.
func createLabMachine(tx *gorm.DB, lab *models.Scenario, entry dto.SeedLabMachineInput) (models.ScenarioMachine, error) {
	machine := models.ScenarioMachine{ScenarioID: lab.ID, Name: entry.Name, Order: entry.Order, X: entry.X, Y: entry.Y}
	var err error
	if entry.Template != "" {
		machine.MachineTemplate, err = publicTemplateNamed(tx, entry.Template)
	} else {
		machine.MachineTemplate, err = inlineLabTemplate(lab, entry)
	}
	if err != nil {
		return machine, err
	}
	if err := tx.Create(&machine).Error; err != nil {
		return machine, fmt.Errorf("create machine %s: %w", entry.Name, err)
	}
	return machine, nil
}

// publicTemplateNamed is the public, not frozen, template of that name: the
// only kind a file may reference, since it reads the same on every platform.
func publicTemplateNamed(tx *gorm.DB, name string) (*models.MachineTemplate, error) {
	var template models.MachineTemplate
	err := tx.Where("name = ? AND is_public = ? AND frozen_at IS NULL", name, true).First(&template).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, &ScenarioContentError{Problems: []string{fmt.Sprintf("topology: no public machine template is named %q", name)}}
	}
	return &template, err
}

// inlineLabTemplate is the template of a machine written inline: the lab's
// own, named after the lab and the machine.
func inlineLabTemplate(lab *models.Scenario, entry dto.SeedLabMachineInput) (*models.MachineTemplate, error) {
	template, err := buildSeedMachineTemplate(*entry.Machine)
	if err != nil {
		return nil, err
	}
	template.LabOwned = true
	template.Name = lab.Name + "-" + entry.Name
	template.Title = lab.Title + " (" + entry.Name + ")"
	template.OrganizationID = lab.OrganizationID
	template.CreatedByID = lab.CreatedByID
	for i := range template.CompatibleInstanceTypes {
		template.CompatibleInstanceTypes[i].ScenarioID = lab.ID
	}
	return template, nil
}

func createLabSwitches(tx *gorm.DB, labID uuid.UUID, entries []dto.SeedLabSwitchInput) (map[string]uuid.UUID, error) {
	ids := make(map[string]uuid.UUID, len(entries))
	for _, entry := range entries {
		sw := switchOf(entry)
		sw.ScenarioID = labID
		if err := tx.Create(&sw).Error; err != nil {
			return nil, fmt.Errorf("create switch %s: %w", sw.Name, err)
		}
		ids[sw.Name] = sw.ID
	}
	return ids, nil
}

// createLabCables plugs each cable, into a port its machine's template has.
func createLabCables(tx *gorm.DB, labID uuid.UUID, entries []dto.SeedLabCableInput,
	machines map[string]models.ScenarioMachine, switches map[string]uuid.UUID) error {
	var problems []string
	for _, entry := range entries {
		machine := machines[entry.Machine]
		if machine.MachineTemplate == nil || !slices.Contains(machine.MachineTemplate.PortNames(), entry.Port) {
			problems = append(problems, fmt.Sprintf("topology cable %s:%s: machine %s has no port %q", entry.Machine, entry.Port, entry.Machine, entry.Port))
			continue
		}
		cable := models.ScenarioCable{ScenarioID: labID, MachineID: machine.ID, Port: entry.Port,
			SwitchID: switches[entry.Switch], Vlan: entry.Vlan, TaggedVlans: entry.TaggedVlans}
		if err := tx.Create(&cable).Error; err != nil {
			return fmt.Errorf("create cable %s:%s: %w", entry.Machine, entry.Port, err)
		}
	}
	return contentErrorOrNil(problems)
}

// exportLabTopology is the lab's network in the file's terms, nil for a lab
// of one machine on no switch: its file stays as it was before topologies.
// Machines, switches and cables must be loaded, the machines' templates too.
func exportLabTopology(lab *models.Scenario) (*dto.SeedTopologyInput, error) {
	if len(lab.Machines) <= 1 && len(lab.Switches) == 0 {
		return nil, nil
	}
	machines := slices.Clone(lab.Machines)
	slices.SortFunc(machines, func(a, b models.ScenarioMachine) int { return a.Order - b.Order })
	topology := &dto.SeedTopologyInput{}
	names := map[uuid.UUID]string{}
	for _, machine := range machines {
		entry, err := exportLabMachine(machine)
		if err != nil {
			return nil, err
		}
		topology.Machines = append(topology.Machines, entry)
		names[machine.ID] = machine.Name
	}
	switches := map[uuid.UUID]string{}
	for _, sw := range lab.Switches {
		topology.Switches = append(topology.Switches, dto.SeedLabSwitchInput{Name: sw.Name, Kind: sw.Kind, X: sw.X, Y: sw.Y})
		switches[sw.ID] = sw.Name
	}
	for _, cable := range lab.Cables {
		topology.Cables = append(topology.Cables, dto.SeedLabCableInput{Machine: names[cable.MachineID], Port: cable.Port,
			Switch: switches[cable.SwitchID], Vlan: cable.Vlan, TaggedVlans: cable.TaggedVlans})
	}
	return topology, nil
}

// exportLabMachine writes a machine by its public template's name when it has
// one (the name reads the same on every platform), else inline.
func exportLabMachine(machine models.ScenarioMachine) (dto.SeedLabMachineInput, error) {
	entry := dto.SeedLabMachineInput{Name: machine.Name, Order: machine.Order, X: machine.X, Y: machine.Y}
	template := machine.MachineTemplate
	switch {
	case machine.Order == models.MainMachineOrder:
		return entry, nil
	case template == nil:
		return entry, fmt.Errorf("machine %s: %w", machine.Name, models.ErrMachineTemplateNotLoaded)
	case template.IsPublic && template.FrozenAt == nil:
		entry.Template = template.Name
		return entry, nil
	}
	inline, err := exportMachine(template)
	entry.Machine = &inline
	return entry, err
}
