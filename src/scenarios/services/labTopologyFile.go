package services

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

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

var errMayNotPickTemplates = fmt.Errorf("%w: a lab's machines on machine templates take the right to author them in the lab's organization: a teacher role and a plan that includes machine templates", ErrLabTopologyRefused)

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

// labMachineCount is how many machines the file's lab has, the main one included.
func labMachineCount(topology *dto.SeedTopologyInput) int {
	count := 1
	for _, machine := range topology.Machines {
		if machine.Order != models.MainMachineOrder {
			count++
		}
	}
	return count
}

// mainIsOnATemplate says the file puts the main machine on a public template.
func mainIsOnATemplate(topology *dto.SeedTopologyInput) bool {
	main := mainMachineEntry(topology)
	return main != nil && main.Template != ""
}

// requireTopologyAllowed asks requireNetworkAllowed about the file's network,
// and the same authoring right for a main machine on a picked template.
func requireTopologyAllowed(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID, topology *dto.SeedTopologyInput) error {
	if topology == nil {
		return requireNetworkAllowed(db, userID, roles, orgID, 1, 0, 0)
	}
	if mainIsOnATemplate(topology) && !terminalServices.CanAuthorMachineTemplates(db, userID, roles, orgID) {
		return errMayNotPickTemplates
	}
	return requireNetworkAllowed(db, userID, roles, orgID, labMachineCount(topology), len(topology.Switches), len(topology.Cables))
}

// requireNetworkAllowed asks the owners of the multi_machine_labs switch, of
// the machine template authoring right (CanAuthorMachineTemplates: every
// machine but the main one is a picked template) and of the machine count
// (MayHaveLabMachines) about a lab of that many machines, switches and
// cables, for the user in the organization the lab goes to: an import or a
// copy. A single machine on no switch only meets the cap.
func requireNetworkAllowed(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID, machines, switches, cables int) error {
	isNetwork := machines > 1 || switches > 0 || cables > 0
	if isNetwork && !terminalServices.MultiMachineLabsEnabled(db) {
		return fmt.Errorf("%w: labs with several machines, switches or cables are not available on this platform", ErrLabTopologyRefused)
	}
	if isNetwork && !terminalServices.CanAuthorMachineTemplates(db, userID, roles, orgID) {
		return errMayNotPickTemplates
	}
	if !terminalServices.MayHaveLabMachines(db, machines) {
		return fmt.Errorf("%w: a lab may not have %d machines", ErrLabTopologyRefused, machines)
	}
	return nil
}

// topologyContentProblems checks what only the file's own terms show: how
// each machine entry names its template, own being the machine the scenario's
// own fields describe. The network and the machines the steps name are checked
// as the lab will hold them (applyFileTopology).
func topologyContentProblems(own *models.MachineTemplate, topology *dto.SeedTopologyInput) []string {
	if topology == nil {
		return nil
	}
	problems := machineEntryProblems(topology.Machines)
	if !mainIsOnATemplate(topology) {
		return problems
	}
	main := mainMachineEntry(topology)
	if fields := templateFieldsGiven(own); len(fields) > 0 {
		problems = append(problems, fmt.Sprintf("topology machine %q runs on the template %q, which says its %s: remove it from the scenario", main.Name, main.Template, strings.Join(fields, ", ")))
	}
	if main.SetupScript != "" && own.SetupScript != "" {
		problems = append(problems, fmt.Sprintf("topology machine %q: give what the lab adds to it once, in its setup_script or the scenario's", main.Name))
	}
	return problems
}

// templateFieldsGiven are the scenario's own machine fields, read into own,
// that a template says in their place. Not its size, which is in every file
// (an archive's backend.imageid), nor its setup script, which has a meaning
// beside a template (putMainOnItsTemplate).
func templateFieldsGiven(own *models.MachineTemplate) []string {
	var given []string
	for _, field := range []struct {
		name  string
		given bool
	}{
		{"hostname", own.Hostname != ""},
		{"shell_prompt", own.ShellPrompt != ""},
		{"os_type", own.OsType != ""},
		{"session_user", own.SessionUser != nil},
		{"compatible_instance_types", len(own.CompatibleInstanceTypes) > 0},
		{"required_features", own.RequiredFeatures != ""},
		{"build_features", own.BuildFeatures != ""},
		{"ports", len(own.Ports) > 0},
		{"machine_display", own.MachineDisplay != models.ScenarioMachineDisplayTerminal}, // the default of every file
		{"machine_apps", own.MachineApps != ""},
		{"machine_boot", own.MachineBoot != ""},
	} {
		if field.given {
			given = append(given, field.name)
		}
	}
	return given
}

// putMainOnItsTemplate puts built's main machine on the public template its
// file names, if it names one, and returns the file's topology with the
// scenario's own setup script as what the lab adds to that machine.
func putMainOnItsTemplate(db *gorm.DB, built *models.Scenario, topology *dto.SeedTopologyInput) (*dto.SeedTopologyInput, error) {
	if !mainIsOnATemplate(topology) {
		return topology, nil
	}
	placed := *topology
	placed.Machines = slices.Clone(topology.Machines)
	entry := mainMachineEntry(&placed)
	template, err := publicTemplateNamed(db, entry.Template)
	if err != nil {
		return nil, err
	}
	main := built.MainMachine()
	entry.SetupScript = cmp.Or(entry.SetupScript, main.MachineTemplate.SetupScript)
	main.MachineTemplateID, main.MachineTemplate = template.ID, template
	return &placed, nil
}

// rewriteFileMain makes built's main machine lab's, on a re-import: moved to
// the template its file names (putMainOnItsTemplate), or its columns written
// to the lab's own.
func rewriteFileMain(tx *gorm.DB, lab, built *models.Scenario, columns map[string]any) error {
	main := built.MainMachine()
	if main.MachineTemplateID == uuid.Nil {
		return models.RewriteLabMachine(tx, lab, columns, main.MachineTemplate.CompatibleInstanceTypes)
	}
	return tx.Model(&models.ScenarioMachine{}).Where(map[string]any{"scenario_id": lab.ID, "order": models.MainMachineOrder}).
		Update("machine_template_id", main.MachineTemplateID).Error
}

// machineEntryProblems checks that the file has one main machine entry at
// most, not inline (without a template, the scenario's own fields are its
// machine), and that every other one names either a public template or an
// inline machine.
func machineEntryProblems(entries []dto.SeedLabMachineInput) []string {
	var problems []string
	mains := 0
	for _, m := range entries {
		where := fmt.Sprintf("topology machine %q", m.Name)
		if m.Order == models.MainMachineOrder {
			if mains++; mains > 1 {
				problems = append(problems, where+": the lab already has its main machine (order 0)")
			}
		}
		inline, byName := m.Machine != nil, m.Template != ""
		if m.Order == models.MainMachineOrder && inline {
			problems = append(problems, where+": the main machine is a public template or the scenario's own fields, not an inline machine")
		}
		if m.Order != models.MainMachineOrder && inline == byName {
			problems = append(problems, where+": give either template (a public template's name) or machine (inline)")
		}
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
// lab's network (a new lab has its main machine alone), which must still hold
// with the file's main machine (its ports).
func applyFileTopology(tx *gorm.DB, lab *models.Scenario, topology *dto.SeedTopologyInput) error {
	if err := applyOrCheckLabNetwork(tx, lab, topology); err != nil {
		return err
	}
	if err := requireDesktopTheLabNeeds(tx, lab.ID); err != nil {
		return err
	}
	if err := requireBrowserRunsTheLab(tx, lab.ID); err != nil {
		return err
	}
	return requireStepsOnLabMachines(tx, lab.ID)
}

// requireBrowserRunsTheLab refuses the file when the lab, as written, runs in
// the browser with a network the browser cannot run (models.LocalLabRunProblem).
func requireBrowserRunsTheLab(tx *gorm.DB, labID uuid.UUID) error {
	var machine string
	if err := tx.Model(&models.Scenario{}).Where("id = ?", labID).Pluck("machine", &machine).Error; err != nil {
		return fmt.Errorf("load the lab as written: %w", err)
	}
	network, err := models.LoadLabNetwork(tx, labID)
	if err != nil {
		return err
	}
	if _, problem := models.LocalLabRunProblem(machine, network); problem != "" {
		return contentErrorOrNil([]string{"topology: " + problem})
	}
	return nil
}

// requireDesktopTheLabNeeds refuses the file when the lab, as written, needs a
// desktop none of its machines has (models.NeedsDesktopProblem).
func requireDesktopTheLabNeeds(tx *gorm.DB, labID uuid.UUID) error {
	var lab models.Scenario
	if err := tx.Preload("Machines.MachineTemplate").First(&lab, "id = ?", labID).Error; err != nil {
		return fmt.Errorf("load the lab as written: %w", err)
	}
	if problem := models.NeedsDesktopProblem(lab.NeedsDesktop, lab.Machines); problem != "" {
		return contentErrorOrNil([]string{problem})
	}
	return nil
}

// applyOrCheckLabNetwork applies the topology block, or checks the kept
// network when the file has none. With the multi_machine_labs switch off, the
// block can only name and place the main machine (requireTopologyAllowed),
// and the stored network, made while it was on, is kept: never wiped.
func applyOrCheckLabNetwork(tx *gorm.DB, lab *models.Scenario, topology *dto.SeedTopologyInput) error {
	if topology != nil && terminalServices.MultiMachineLabsEnabled(tx) {
		return applyLabTopology(tx, lab, topology)
	}
	if err := placeMainMachine(tx, lab.ID, mainMachineEntry(topology)); err != nil {
		return err
	}
	network, err := models.LoadLabNetwork(tx, lab.ID)
	if err != nil {
		return err
	}
	return networkContentError(network.Problems())
}

// placeMainMachine names and places the main machine, with what the lab adds
// to it, as the entry says; nil leaves it.
func placeMainMachine(tx *gorm.DB, labID uuid.UUID, entry *dto.SeedLabMachineInput) error {
	if entry == nil {
		return nil
	}
	err := tx.Model(&models.ScenarioMachine{}).Where(map[string]any{"scenario_id": labID, "order": models.MainMachineOrder}).
		Updates(map[string]any{"name": entry.Name, "x": entry.X, "y": entry.Y, "color": entry.Color, "setup_script": entry.SetupScript}).Error
	if err != nil {
		return fmt.Errorf("place the main machine: %w", err)
	}
	return nil
}

// requireStepsOnLabMachines refuses the file when one of the lab's steps, as
// written, names a machine the lab, as written, lacks (models.LabMachineNames).
func requireStepsOnLabMachines(tx *gorm.DB, labID uuid.UUID) error {
	names, err := models.LabMachineNames(tx, labID)
	if err != nil {
		return err
	}
	var steps []models.ScenarioStep
	if err := tx.Select("order", "title", "machine").Where("scenario_id = ?", labID).Order("\"order\" ASC").Find(&steps).Error; err != nil {
		return fmt.Errorf("load the lab's steps: %w", err)
	}
	var problems []string
	for _, step := range steps {
		if !names[step.Machine] {
			problems = append(problems, fmt.Sprintf("step %d (%s): the lab has no machine %q", step.Order+1, step.Title, step.Machine))
		}
	}
	return contentErrorOrNil(problems)
}

// applyLabTopology makes the file's network the lab's: it replaces the lab's
// other machines, its switches and its cables, and names and places its main
// machine. The main machine and its template stay. The network is checked as
// the lab will hold it (models.NetworkProblems) before anything of it is written.
func applyLabTopology(tx *gorm.DB, lab *models.Scenario, topology *dto.SeedTopologyInput) error {
	if err := removeLabNetwork(tx, lab.ID); err != nil {
		return err
	}
	network, err := fileNetwork(tx, lab, topology)
	if err != nil {
		return err
	}
	if err := networkContentError(network.Problems()); err != nil {
		return err
	}
	return saveFileNetwork(tx, network)
}

// networkContentError is the file's network problems as its content error,
// nil when there are none.
func networkContentError(problems []models.NetworkProblem) error {
	texts := make([]string, len(problems))
	for i, problem := range problems {
		texts[i] = "topology: " + problem.Problem
	}
	return contentErrorOrNil(texts)
}

// removeLabNetwork deletes the lab's machines but the main one, its switches
// and its cables. The templates of its own those machines ran on stay,
// unused: a template is never deleted with a lab's machine.
func removeLabNetwork(tx *gorm.DB, labID uuid.UUID) error {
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
	return nil
}

// fileNetwork is the file's network as the lab will hold it, not written
// yet: the stored main machine, named and placed as the file says, the other
// machines on their templates, the switches, and the cables between them by
// name (a name the lab lacks plugs into nothing, which NetworkProblems reports).
func fileNetwork(tx *gorm.DB, lab *models.Scenario, topology *dto.SeedTopologyInput) (models.LabNetwork, error) {
	var main models.ScenarioMachine
	if err := tx.Preload("MachineTemplate").Where(map[string]any{"scenario_id": lab.ID, "order": models.MainMachineOrder}).
		First(&main).Error; err != nil {
		return models.LabNetwork{}, fmt.Errorf("load the lab's main machine: %w", err)
	}
	if entry := mainMachineEntry(topology); entry != nil {
		main.Name, main.X, main.Y, main.Color, main.SetupScript = entry.Name, entry.X, entry.Y, entry.Color, entry.SetupScript
	}
	network := models.LabNetwork{Machines: []models.ScenarioMachine{main}}
	for _, entry := range topology.Machines {
		if entry.Order == models.MainMachineOrder {
			continue
		}
		machine, err := fileMachine(tx, lab, entry)
		if err != nil {
			return network, err
		}
		network.Machines = append(network.Machines, machine)
	}
	machineIDs := map[string]uuid.UUID{}
	for _, machine := range network.Machines {
		machineIDs[machine.Name] = machine.ID
	}
	switchIDs := map[string]uuid.UUID{}
	for _, entry := range topology.Switches {
		sw := switchOf(entry)
		sw.ID, sw.ScenarioID = newLabPartID(), lab.ID
		network.Switches = append(network.Switches, sw)
		switchIDs[sw.Name] = sw.ID
	}
	for _, entry := range topology.Cables {
		cable := models.ScenarioCable{ScenarioID: lab.ID, MachineID: machineIDs[entry.Machine], Port: entry.Port,
			SwitchID: switchIDs[entry.Switch], Vlan: entry.Vlan, TaggedVlans: entry.TaggedVlans, MachineSide: entry.MachineSide, SwitchSide: entry.SwitchSide}
		cable.ID = newLabPartID()
		network.Cables = append(network.Cables, cable)
	}
	return network, nil
}

// newLabPartID is the id a machine, switch or cable of a file gets before it
// is written, so that cables can name their ends: time-ordered, as
// BaseModel's own.
func newLabPartID() uuid.UUID {
	return uuid.Must(uuid.NewV7())
}

// saveFileNetwork writes fileNetwork's result: the main machine's name and
// place, the other machines (an inline one with its template), the switches
// and the cables.
func saveFileNetwork(tx *gorm.DB, network models.LabNetwork) error {
	main := network.Machines[0]
	if err := tx.Model(&main).Select("name", "x", "y", "color", "setup_script").Updates(&main).Error; err != nil {
		return fmt.Errorf("place the main machine: %w", err)
	}
	for _, machine := range network.Machines[1:] {
		if err := tx.Create(&machine).Error; err != nil {
			return fmt.Errorf("create machine %s: %w", machine.Name, err)
		}
	}
	if len(network.Switches) > 0 {
		if err := tx.Create(&network.Switches).Error; err != nil {
			return fmt.Errorf("create the switches: %w", err)
		}
	}
	if len(network.Cables) > 0 {
		if err := tx.Create(&network.Cables).Error; err != nil {
			return fmt.Errorf("create the cables: %w", err)
		}
	}
	return nil
}

// fileMachine is a machine of the file on the public template the entry
// names, or on a template of its own built from its inline machine.
func fileMachine(tx *gorm.DB, lab *models.Scenario, entry dto.SeedLabMachineInput) (models.ScenarioMachine, error) {
	machine := models.ScenarioMachine{ScenarioID: lab.ID, Name: entry.Name, Order: entry.Order, X: entry.X, Y: entry.Y, Color: entry.Color, SetupScript: entry.SetupScript}
	machine.ID = newLabPartID()
	var err error
	if entry.Template != "" {
		machine.MachineTemplate, err = publicTemplateNamed(tx, entry.Template)
	} else {
		machine.MachineTemplate, err = inlineLabTemplate(lab, entry)
	}
	if err != nil {
		return machine, err
	}
	machine.MachineTemplateID = machine.MachineTemplate.ID
	return machine, nil
}

// publicTemplateNamed is the one public, not frozen, template of that name:
// the only kind a file may reference, since it reads the same on every
// platform. Two of that name make the file ambiguous, which it is told.
func publicTemplateNamed(tx *gorm.DB, name string) (*models.MachineTemplate, error) {
	var templates []models.MachineTemplate
	if err := tx.Where("name = ? AND is_public = ? AND frozen_at IS NULL", name, true).Limit(2).Find(&templates).Error; err != nil {
		return nil, err
	}
	switch len(templates) {
	case 0:
		return nil, &ScenarioContentError{Problems: []string{fmt.Sprintf("topology: no public machine template is named %q", name)}}
	case 1:
		return &templates[0], nil
	default:
		return nil, &ScenarioContentError{Problems: []string{fmt.Sprintf("topology: several public machine templates are named %q: an administrator must rename one", name)}}
	}
}

// inlineLabTemplate is the template of a machine written inline: the lab's
// own, named after the lab and the machine, held to the template routes'
// rules (a problem is the file's, so nothing of it is written).
func inlineLabTemplate(lab *models.Scenario, entry dto.SeedLabMachineInput) (*models.MachineTemplate, error) {
	template, err := buildSeedMachineTemplate(*entry.Machine)
	if err != nil {
		return nil, err
	}
	template.TakeLabMachineIdentity(lab, entry.Name)
	template.DefaultKinds()
	if problems := append(template.ShapeProblems(), template.MachineProblems()...); len(problems) > 0 {
		return nil, &ScenarioContentError{Problems: []string{fmt.Sprintf("topology machine %q: %s", entry.Name, problems[0].Problem)}}
	}
	for i := range template.CompatibleInstanceTypes {
		template.CompatibleInstanceTypes[i].ScenarioID = lab.ID
	}
	return template, nil
}

// exportLabTopology is the lab's network in the file's terms, nil for a lab
// whose main machine is alone on no switch, as created (mainMachineAsCreated):
// its file stays as it was before topologies.
// Machines, switches and cables must be loaded, the machines' templates too.
func exportLabTopology(lab *models.Scenario) (*dto.SeedTopologyInput, error) {
	if len(lab.Machines) <= 1 && len(lab.Switches) == 0 && mainMachineAsCreated(lab.MainMachine()) {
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
			Switch: switches[cable.SwitchID], Vlan: cable.Vlan, TaggedVlans: cable.TaggedVlans, MachineSide: cable.MachineSide, SwitchSide: cable.SwitchSide})
	}
	// The same lab always exports the same file, whatever order rows load in.
	slices.SortFunc(topology.Switches, func(a, b dto.SeedLabSwitchInput) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(topology.Cables, func(a, b dto.SeedLabCableInput) int {
		return cmp.Or(strings.Compare(a.Machine, b.Machine), strings.Compare(a.Port, b.Port))
	})
	return topology, nil
}

// mainMachineAsCreated says the main machine is on no shared template, still
// has the name its template's hostname gave it, no place nor colour on the
// drawing and nothing the lab adds: the file's scenario fields say all of it. A missing
// one says nothing more either.
func mainMachineAsCreated(main *models.ScenarioMachine) bool {
	if main == nil || main.MachineTemplate == nil {
		return true
	}
	return main.Name == models.MainMachineName(main.MachineTemplate.Hostname) && main.X == 0 && main.Y == 0 && main.Color == "" &&
		main.SetupScript == "" && !onPublicLibraryTemplate(main)
}

// onPublicLibraryTemplate says the main machine runs on a public template of
// the library, which a file names. One of the lab's own that was published
// stays written in the file: it goes with its lab.
func onPublicLibraryTemplate(main *models.ScenarioMachine) bool {
	template := main.MachineTemplate
	return template.IsPublic && template.FrozenAt == nil && !template.LabOwned
}

// exportedMainTemplate is the machine the file's scenario fields describe: the
// main machine's, or only its size when the file names its template.
func exportedMainTemplate(lab *models.Scenario) (*models.MachineTemplate, error) {
	template, err := lab.Template()
	if err != nil || !onPublicLibraryTemplate(lab.MainMachine()) {
		return template, err
	}
	return &models.MachineTemplate{InstanceType: template.InstanceType}, nil
}

// exportLabMachine writes a machine by its public template's name when it has
// one (the name reads the same on every platform), else inline.
func exportLabMachine(machine models.ScenarioMachine) (dto.SeedLabMachineInput, error) {
	entry := dto.SeedLabMachineInput{Name: machine.Name, Order: machine.Order, X: machine.X, Y: machine.Y, Color: machine.Color, SetupScript: machine.SetupScript}
	template := machine.MachineTemplate
	switch {
	case machine.Order == models.MainMachineOrder:
		if template != nil && onPublicLibraryTemplate(&machine) {
			entry.Template = template.Name
		}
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
