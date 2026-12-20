package services

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	ttDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

// ErrRunMachineMissing is a step naming a machine its run does not have.
var ErrRunMachineMissing = errors.New("the run has no such machine")

// RunMachineTerminal is the terminal a run's script for machine runs on: the
// run's own terminal (the main machine's) for "" or the main machine's name,
// and in a lab run the terminal of the machine of that name. A run that is no
// lab run has only its main machine. machine is a name in the lab's CURRENT
// design, as RunLabOf reads it.
func RunMachineTerminal(db *gorm.DB, runTerminalID, machine string) (string, error) {
	if machine == "" {
		return runTerminalID, nil
	}
	terminals, err := RunMachineTerminals(db, runTerminalID)
	if err != nil {
		return "", err
	}
	if _, lone := terminals[""]; lone {
		return runTerminalID, nil
	}
	terminal, ok := terminals[machine]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrRunMachineMissing, machine)
	}
	return terminal, nil
}

// MachineHasInternet says whether machine of the run may reach the internet:
// its plan grants it, and no trainer has cut it.
func MachineHasInternet(db *gorm.DB, runTerminalID, machine string) (bool, error) {
	sessionID, err := RunMachineTerminal(db, runTerminalID, machine)
	if err != nil {
		return false, err
	}
	var terminal terminalModels.Terminal
	if err := db.Select("composed_features", "network_disabled").Where("session_id = ?", sessionID).First(&terminal).Error; err != nil {
		return false, fmt.Errorf("load the machine's terminal: %w", err)
	}
	return terminal.HasNetwork(), nil
}

// RunMachineTerminals are the terminals of every machine of the run, by
// machine name, the main one included; a run that is no lab run has its one
// terminal, under "".
func RunMachineTerminals(db *gorm.DB, runTerminalID string) (map[string]string, error) {
	var main terminalModels.Terminal
	if err := db.Select("lab_run_id", "lab_machine").Where("session_id = ?", runTerminalID).First(&main).Error; err != nil {
		return nil, fmt.Errorf("load the run's terminal: %w", err)
	}
	if main.LabRunID == "" {
		return map[string]string{"": runTerminalID}, nil
	}
	var machines []terminalModels.Terminal
	if err := db.Select("session_id", "lab_machine").Where("lab_run_id = ?", main.LabRunID).Find(&machines).Error; err != nil {
		return nil, fmt.Errorf("load the run's machines: %w", err)
	}
	terminals := make(map[string]string, len(machines))
	for _, machine := range machines {
		terminals[machine.LabMachine] = machine.SessionID
	}
	return terminals, nil
}

// LabPortCable says whether the lab lets its learners rewire, and the kind of
// the switch the cable on that port of that machine plugs into: "" when the
// port has no cable.
func LabPortCable(db *gorm.DB, labID uuid.UUID, machine, port string) (rewiring bool, switchKind string, err error) {
	var lab models.Scenario
	if err := db.Select("id", "allow_rewiring").First(&lab, "id = ?", labID).Error; err != nil {
		return false, "", err
	}
	var kinds []string
	err = db.Model(&models.ScenarioCable{}).
		Joins("JOIN scenario_machines ON scenario_machines.id = scenario_cables.machine_id AND scenario_machines.deleted_at IS NULL").
		Joins("JOIN scenario_switches ON scenario_switches.id = scenario_cables.switch_id AND scenario_switches.deleted_at IS NULL").
		Where("scenario_cables.scenario_id = ? AND scenario_machines.name = ? AND scenario_cables.port = ?", labID, machine, port).
		Pluck("scenario_switches.kind", &kinds).Error
	if err != nil || len(kinds) == 0 {
		return lab.AllowRewiring, "", err
	}
	return lab.AllowRewiring, kinds[0], nil
}

// RunLabOf is the network of the lab run whose terminal is runTerminalID, as
// the learner page draws it; nil for a run that is no lab run, or whose
// terminal row is gone.
//
// The run's machines are those it was started with, but the network drawn is
// the lab's CURRENT design: an author's edit since the launch shows at once,
// and a machine or step it renamed no longer finds its run's machine
// (RunMachineTerminal answers ErrRunMachineMissing). A rebuild starts the
// run on the current design.
func RunLabOf(db *gorm.DB, labID uuid.UUID, runTerminalID string) (*dto.RunLab, error) {
	terminals, err := RunMachineTerminals(db, runTerminalID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil || terminals[""] != "" {
		return nil, err
	}
	var lab models.Scenario
	if err := LabTopologyPreload(db).First(&lab, "id = ?", labID).Error; err != nil {
		return nil, err
	}
	machineNames := map[uuid.UUID]string{}
	switchNames := map[uuid.UUID]string{}
	out := &dto.RunLab{AllowRewiring: lab.AllowRewiring, Machines: []dto.RunLabMachine{}, Switches: []dto.RunLabSwitch{}, Cables: []dto.RunLabCable{}}
	equipment, err := runMachineEquipment(db, terminals)
	if err != nil {
		return nil, err
	}
	machines := slices.Clone(lab.Machines)
	slices.SortFunc(machines, func(a, b models.ScenarioMachine) int { return a.Order - b.Order })
	desktops := ReadMachineSwitches(db).ShownDesktops(machines, MachineOfTerminal(runTerminalID))
	for _, m := range machines {
		machineNames[m.ID] = m.Name
		kind := ""
		var sessionUser *int
		if m.MachineTemplate != nil {
			kind, sessionUser = m.MachineTemplate.Kind, m.MachineTemplate.SessionUser
		}
		machine := dto.RunLabMachine{Name: m.Name, Order: m.Order, Kind: kind, X: m.X, Y: m.Y, Color: m.Color,
			TerminalSessionID: terminals[m.Name], Console: ttDto.ConsoleRouteOf(terminals[m.Name]), NICs: []dto.RunLabNIC{},
			SessionUser: sessionUser}
		showMachine(&machine, m.MachineTemplate, desktops[m.Order])
		if m.MachineTemplate != nil {
			// Unparseable reads as none: the hooks refuse it on save.
			machine.MachineLayers, _ = m.MachineTemplate.GetMachineLayers()
		}
		if terminalModels.SessionCapabilities(terminals[m.Name]).NeedsDeviceFit {
			machine.MemoryMiB = LocalMachineMemoryMiB(labMachineView(&lab, m))
		}
		if row, ok := equipment[terminals[m.Name]]; ok {
			machine.Distribution, machine.Size = row.ComposedDistribution, row.MachineSize
			machine.VCPU, machine.MemoryMB = float64(row.SizeCPU)/1000, row.SizeMemoryMB
			machine.Offline = !row.HasNetwork()
			machine.TemplateLayer = templateLayerToBoot(db, row)
		}
		out.Machines = append(out.Machines, machine)
	}
	for _, sw := range lab.Switches {
		switchNames[sw.ID] = sw.Name
		out.Switches = append(out.Switches, dto.RunLabSwitch{Name: sw.Name, Kind: sw.Kind, X: sw.X, Y: sw.Y})
	}
	for _, c := range lab.Cables {
		out.Cables = append(out.Cables, dto.RunLabCable{Machine: machineNames[c.MachineID], Port: c.Port,
			Switch: switchNames[c.SwitchID], Vlan: c.Vlan, TaggedVlans: c.TaggedVlans, MachineSide: c.MachineSide, SwitchSide: c.SwitchSide})
	}
	return out, nil
}

// runMachineEquipment are the terminal rows of the run's machines, by session
// id: what each machine was started with.
func runMachineEquipment(db *gorm.DB, terminals map[string]string) (map[string]terminalModels.Terminal, error) {
	var rows []terminalModels.Terminal
	if err := db.Select("session_id", "composed_distribution", "machine_size", "size_cpu", "size_memory_mb",
		"composed_features", "network_disabled", "template_build", "backend").
		Where("session_id IN ?", slices.Collect(maps.Values(terminals))).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load the run's machines: %w", err)
	}
	bySession := make(map[string]terminalModels.Terminal, len(rows))
	for _, row := range rows {
		bySession[row.SessionID] = row
	}
	return bySession, nil
}

// LabRunMachine is one machine of a lab run and its terminal.
type LabRunMachine struct {
	Name              string `json:"name"`
	TerminalSessionID string `json:"terminal_session_id"`
}

// RunMachinesOf lists, for each run terminal that is a lab run's, the run's
// machines with their terminals, the main one (the run's terminal) first and
// the others by name; in one query, for a dashboard of many runs. A terminal
// that is no lab run's is left out.
func RunMachinesOf(db *gorm.DB, runTerminalIDs []string) (map[string][]LabRunMachine, error) {
	if len(runTerminalIDs) == 0 {
		return map[string][]LabRunMachine{}, nil
	}
	labRuns := db.Model(&terminalModels.Terminal{}).Select("lab_run_id").
		Where("session_id IN ? AND lab_run_id <> ''", runTerminalIDs)
	var machines []terminalModels.Terminal
	if err := db.Select("session_id", "lab_run_id", "lab_machine").Where("lab_run_id IN (?)", labRuns).
		Order("lab_machine").Find(&machines).Error; err != nil {
		return nil, fmt.Errorf("load the runs' machines: %w", err)
	}
	byRun := map[string][]terminalModels.Terminal{}
	runOf := map[string]string{}
	for _, machine := range machines {
		byRun[machine.LabRunID] = append(byRun[machine.LabRunID], machine)
		runOf[machine.SessionID] = machine.LabRunID
	}
	out := map[string][]LabRunMachine{}
	for _, runTerminal := range runTerminalIDs {
		if labRun, ok := runOf[runTerminal]; ok {
			out[runTerminal] = mainMachineFirst(byRun[labRun], runTerminal)
		}
	}
	return out, nil
}

func mainMachineFirst(machines []terminalModels.Terminal, mainTerminal string) []LabRunMachine {
	out := make([]LabRunMachine, 0, len(machines))
	for _, m := range machines {
		entry := LabRunMachine{Name: m.LabMachine, TerminalSessionID: m.SessionID}
		if m.SessionID == mainTerminal {
			out = append([]LabRunMachine{entry}, out...)
			continue
		}
		out = append(out, entry)
	}
	return out
}

// networkLayer is the image layer a machine the page boots needs to plug its
// cables into the page's switch (the labinux-nic helper, network tools).
const networkLayer = "network"

// DescribeMachineNetworks gives each machine of lab its NICs, from the run's
// cables whose state is known (the ports the run has), whether one plugs into
// the internet and, on a runtime that reaches it through relays, its relay
// access as readerID reads the run (LocalMachineRelayFor), and, on a runtime that boots image layers, the layers it needs.
// The cables' states must be drawn first; an internet cable the run left out
// is drawn unplugged here, and gives its machine no NIC.
func DescribeMachineNetworks(db *gorm.DB, lab *dto.RunLab, readerID string) {
	internet := map[string]bool{}
	for _, sw := range lab.Switches {
		internet[sw.Name] = sw.Kind == models.SwitchKindInternet
	}
	for i := range lab.Machines {
		machine := &lab.Machines[i]
		for c, cable := range lab.Cables {
			if cable.Machine != machine.Name {
				continue
			}
			if cable.Connected == nil {
				if machine.Offline && internet[cable.Switch] {
					lab.Cables[c].Connected = new(false)
				}
				continue
			}
			machine.NICs = append(machine.NICs, dto.RunLabNIC{Port: cable.Port, Switch: cable.Switch, Vlan: cable.Vlan,
				TaggedVlans: cable.TaggedVlans, Connected: *cable.Connected})
			machine.Internet = machine.Internet || internet[cable.Switch]
		}
		capabilities := terminalModels.SessionCapabilities(machine.TerminalSessionID)
		if machine.Internet && capabilities.InternetRelay {
			machine.Relay = terminalServices.LocalMachineRelayFor(db, machine.TerminalSessionID, readerID)
		}
		// A template's layer is built over the network layer's: a machine
		// that boots it needs both, cabled or not.
		if capabilities.ImageLayers {
			machine.Layers = bootLayers(machine.MachineLayers, machine.TemplateLayer != nil || hasLabCable(machine.NICs, internet))
		}
	}
}

// bootLayers are the image layers a machine the page boots needs: none when
// it needs neither the network layer nor layers of its own; else the network
// layer, then its template's own (MachineTemplate.MachineLayers), which run
// over it: k3s needs its systemctl stand-in.
func bootLayers(own []string, needsNetwork bool) []string {
	if !needsNetwork && len(own) == 0 {
		return nil
	}
	return append([]string{networkLayer}, own...)
}

// LoneMachineLayers are the layers the page boots the lone machine of
// terminalID, a run of lab labID, with (bootLayers): the network layer its
// template's build was built on (DescribeMachineNetworks), and the main
// machine's own layers; and the build's layer, if any. None on a runtime that
// boots no image layers.
func LoneMachineLayers(db *gorm.DB, terminalID string, labID uuid.UUID) (layers []string, template *dto.TemplateLayer) {
	if !terminalModels.SessionCapabilities(terminalID).ImageLayers {
		return nil, nil
	}
	var terminal terminalModels.Terminal
	if err := db.Select("session_id", "template_build", "backend", "lab_run_id").Where("session_id = ?", terminalID).First(&terminal).Error; err != nil || terminal.LabRunID != "" {
		return nil, nil
	}
	template = templateLayerToBoot(db, terminal)
	return bootLayers(mainMachineLayers(db, labID), template != nil), template
}

// mainMachineLayers are the own image layers of lab labID's main machine,
// none when it cannot be read.
func mainMachineLayers(db *gorm.DB, labID uuid.UUID) []string {
	templateID, err := models.MainMachineTemplateID(db, labID)
	if err != nil {
		return nil
	}
	var template models.MachineTemplate
	if err := db.Select("machine_layers").First(&template, "id = ?", templateID).Error; err != nil {
		return nil
	}
	// Unparseable reads as none: the hooks refuse it on save.
	layers, _ := template.GetMachineLayers()
	return layers
}

// templateLayerToBoot is the layer of the template build terminal's machine is
// offered; nil for one offered none, whose build is gone since, or whose
// runtime's builds are no layers (TemplateLayersURL).
func templateLayerToBoot(db *gorm.DB, terminal terminalModels.Terminal) *dto.TemplateLayer {
	layersURL := terminalModels.SessionCapabilities(terminal.SessionID).TemplateLayersURL
	if terminal.TemplateBuild == "" || layersURL == "" {
		return nil
	}
	build, err := models.ReadyTemplateBuild(db, terminal.TemplateBuild, terminal.Backend)
	if err != nil {
		slog.Warn("template builds: cannot read a machine's layer, its setup script runs", "terminal_session_id", terminal.SessionID, "err", err)
	}
	if build == nil || build.Layer.File == "" {
		return nil
	}
	return &dto.TemplateLayer{URL: layersURL + "/" + build.Layer.File, Size: build.Layer.Size, On: build.Layer.On, SHA256: build.Layer.SHA256}
}

// hasLabCable is whether one of nics plugs into a lab switch, not the internet.
func hasLabCable(nics []dto.RunLabNIC, internet map[string]bool) bool {
	return slices.ContainsFunc(nics, func(nic dto.RunLabNIC) bool { return !internet[nic.Switch] })
}

// MachineDisplayOf is what a machine on template shows in its run, desktop
// being whether the run shows its desktop (ShownDesktops).
func MachineDisplayOf(template *models.MachineTemplate, desktop bool) string {
	if template == nil || (template.PrefersDesktop() && !desktop) {
		return models.ScenarioMachineDisplayTerminal
	}
	return cmp.Or(template.MachineDisplay, models.ScenarioMachineDisplayTerminal)
}

// showMachine says how the page shows machine (MachineDisplayOf): a desktop
// with its apps and its own console route.
func showMachine(machine *dto.RunLabMachine, template *models.MachineTemplate, desktop bool) {
	machine.Display = MachineDisplayOf(template, desktop)
	if !desktop {
		return
	}
	machine.Console = ttDto.DesktopRouteOf(machine.TerminalSessionID)
	// Unparseable reads as none: the hooks refuse it on save.
	machine.Apps, _ = template.GetMachineApps()
}
