package models

import (
	"fmt"
	"slices"
	"strings"

	terminalModels "soli/formations/src/terminalTrainer/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// LabSwitchesCeiling is the most switches tt-backend runs in one lab.
const LabSwitchesCeiling = terminalModels.MaxLabSwitches

// LabNetwork is a lab's machines, each with its template (its ports), its
// switches and its cables: what NetworkProblems checks as a whole.
type LabNetwork struct {
	Machines []ScenarioMachine
	Switches []ScenarioSwitch
	Cables   []ScenarioCable
}

// LoadLabNetwork is the lab's stored network, the machines' templates loaded.
func LoadLabNetwork(db *gorm.DB, labID uuid.UUID) (LabNetwork, error) {
	var network LabNetwork
	if err := db.Preload("MachineTemplate.CompatibleInstanceTypes").Where("scenario_id = ?", labID).Find(&network.Machines).Error; err != nil {
		return network, fmt.Errorf("load the lab's machines: %w", err)
	}
	if err := db.Where("scenario_id = ?", labID).Find(&network.Switches).Error; err != nil {
		return network, fmt.Errorf("load the lab's switches: %w", err)
	}
	if err := db.Where("scenario_id = ?", labID).Find(&network.Cables).Error; err != nil {
		return network, fmt.Errorf("load the lab's cables: %w", err)
	}
	return network, nil
}

// MostCablesOnAMachine is the most cables plugged into one machine.
func (n LabNetwork) MostCablesOnAMachine() int {
	cables := map[uuid.UUID]int{}
	most := 0
	for _, cable := range n.Cables {
		cables[cable.MachineID]++
		most = max(most, cables[cable.MachineID])
	}
	return most
}

// FitsIn is whether the network fits one run of a runtime that can do capabilities.
func (n LabNetwork) FitsIn(capabilities terminalModels.Capabilities) bool {
	return capabilities.Holds(len(n.Machines), len(n.Switches), n.MostCablesOnAMachine())
}

// BootsOn is whether every machine of the network runs on one of images
// (MachineTemplate.RunsOnImage); a runtime with no images of its own leaves
// that to its backend's catalogue. A machine whose template is not loaded is
// not judged.
func (n LabNetwork) BootsOn(images []terminalModels.RuntimeImage) bool {
	if len(images) == 0 {
		return true
	}
	return !slices.ContainsFunc(n.Machines, func(m ScenarioMachine) bool {
		return m.MachineTemplate != nil && !slices.ContainsFunc(images, m.MachineTemplate.RunsOnImage)
	})
}

// RefusedBy is why a runtime that can do c cannot run the network, one of the
// LocalLabRun* keys; "" when it can. The one rule of "can the browser run this
// lab", read by authoring, the launch, the start and the template builds.
func (n LabNetwork) RefusedBy(c terminalModels.Capabilities) string {
	if !n.FitsIn(c) {
		return LocalLabRunOverLimits
	}
	if slices.ContainsFunc(n.Machines, func(m ScenarioMachine) bool {
		return m.MachineTemplate != nil && !m.MachineTemplate.BuildsOn(c)
	}) {
		return LocalLabRunNeedsServer
	}
	if !n.BootsOn(c.Images) {
		return LocalLabRunNoImage
	}
	return ""
}

// Problems are the network's problems (NetworkProblems).
func (n LabNetwork) Problems() []NetworkProblem {
	return NetworkProblems(n.Machines, n.Switches, n.Cables)
}

// MachineTemplateOf is the template the network's machine of that id runs
// on, nil when the network has no such machine.
func (n LabNetwork) MachineTemplateOf(machineID uuid.UUID) *MachineTemplate {
	for _, machine := range n.Machines {
		if machine.ID == machineID {
			return machine.MachineTemplate
		}
	}
	return nil
}

// WithMachine is the network with machine in place of the one of its id, or
// added when it has none there.
func (n LabNetwork) WithMachine(machine ScenarioMachine) LabNetwork {
	n.Machines = withPart(n.Machines, machine)
	return n
}

// WithSwitch is the network with sw in place of the one of its id, or added.
func (n LabNetwork) WithSwitch(sw ScenarioSwitch) LabNetwork {
	n.Switches = withPart(n.Switches, sw)
	return n
}

// WithCable is the network with cable in place of the one of its id, or added.
func (n LabNetwork) WithCable(cable ScenarioCable) LabNetwork {
	n.Cables = withPart(n.Cables, cable)
	return n
}

// RunningTemplate is the network with every machine on template's id running
// template as given: an edit of the template, seen from the lab.
func (n LabNetwork) RunningTemplate(template *MachineTemplate) LabNetwork {
	machines := slices.Clone(n.Machines)
	for i := range machines {
		if machines[i].MachineTemplateID == template.ID {
			machines[i].MachineTemplate = template
		}
	}
	n.Machines = machines
	return n
}

// WithMainMachineOn is the network with its main machine moved to template.
func (n LabNetwork) WithMainMachineOn(template *MachineTemplate) LabNetwork {
	machines := slices.Clone(n.Machines)
	for i := range machines {
		if machines[i].Order == MainMachineOrder {
			machines[i].MachineTemplateID, machines[i].MachineTemplate = template.ID, template
		}
	}
	n.Machines = machines
	return n
}

func withPart[T interface{ GetID() uuid.UUID }](parts []T, part T) []T {
	parts = slices.Clone(parts)
	for i := range parts {
		if parts[i].GetID() == part.GetID() {
			parts[i] = part
			return parts
		}
	}
	return append(parts, part)
}

// NetworkProblemKind says how a network problem refuses an edit.
type NetworkProblemKind int

const (
	// NetworkInvalid is a part whose own value is wrong.
	NetworkInvalid NetworkProblemKind = iota
	// NetworkTaken is a part that clashes with another: a name, a place, a port.
	NetworkTaken
	// NetworkOverLimit is more parts than a lab has.
	NetworkOverLimit
)

// NetworkProblem is one broken rule of a lab's network, about one part (a
// machine, switch or cable; uuid.Nil for the lab as a whole).
type NetworkProblem struct {
	Part    uuid.UUID
	Field   string
	Kind    NetworkProblemKind
	Problem string
}

// NetworkProblems checks a lab's network as a whole: the one home of its
// shape rules, for the topology routes (the lab's stored network with the
// edit applied) and for a lab file (the file's network). Machines must carry
// their template. None when the network is sound.
func NetworkProblems(machines []ScenarioMachine, switches []ScenarioSwitch, cables []ScenarioCable) []NetworkProblem {
	problems := machineNetworkProblems(machines)
	problems = append(problems, switchNetworkProblems(switches)...)
	return append(problems, cableNetworkProblems(cables, machines, switches)...)
}

// machineNetworkProblems: valid and unique names, unique places (orders),
// known colours, and one main machine.
func machineNetworkProblems(machines []ScenarioMachine) []NetworkProblem {
	var problems []NetworkProblem
	names, orders := map[string]bool{}, map[int]bool{}
	for _, m := range machines {
		if problem := LabMachineNameProblem(m.Name); problem != "" {
			problems = append(problems, NetworkProblem{m.ID, "name", NetworkInvalid, problem})
		}
		if m.Order < MainMachineOrder {
			problems = append(problems, NetworkProblem{m.ID, "order", NetworkInvalid, fmt.Sprintf("machine %s: order must be 0 or more", m.Name)})
		}
		if m.Color != "" && !slices.Contains(LabMachineColors, m.Color) {
			problems = append(problems, NetworkProblem{m.ID, "color", NetworkInvalid,
				fmt.Sprintf("machine %s: color %q is not one of %s", m.Name, m.Color, strings.Join(LabMachineColors, ", "))})
		}
		if names[m.Name] {
			problems = append(problems, NetworkProblem{m.ID, "name", NetworkTaken, fmt.Sprintf("Another machine of this lab is named %s", m.Name)})
		}
		if orders[m.Order] {
			problems = append(problems, NetworkProblem{m.ID, "order", NetworkTaken, fmt.Sprintf("Another machine of this lab has place %d", m.Order)})
		}
		names[m.Name], orders[m.Order] = true, true
	}
	if !orders[MainMachineOrder] {
		problems = append(problems, NetworkProblem{uuid.Nil, "order", NetworkInvalid, "The lab has no main machine (order 0)"})
	}
	return problems
}

// switchNetworkProblems: valid kinds and names, unique names, one internet
// switch at most, LabSwitchesCeiling switches at most.
func switchNetworkProblems(switches []ScenarioSwitch) []NetworkProblem {
	var problems []NetworkProblem
	names, internet := map[string]bool{}, false
	for i, sw := range switches {
		if field, problem := sw.ShapeProblem(); problem != "" {
			problems = append(problems, NetworkProblem{sw.ID, field, NetworkInvalid, problem})
		}
		if names[sw.Name] {
			problems = append(problems, NetworkProblem{sw.ID, "name", NetworkTaken, fmt.Sprintf("Another switch of this lab is named %s", sw.Name)})
		}
		if sw.Kind == SwitchKindInternet && internet {
			problems = append(problems, NetworkProblem{sw.ID, "kind", NetworkTaken, "This lab already has its internet switch"})
		}
		if i == LabSwitchesCeiling {
			problems = append(problems, NetworkProblem{sw.ID, "scenario_id", NetworkOverLimit, fmt.Sprintf("A lab has %d switches at most", LabSwitchesCeiling)})
		}
		names[sw.Name], internet = true, internet || sw.Kind == SwitchKindInternet
	}
	return problems
}

// cableNetworkProblems: valid VLANs, known sides, both ends in the lab, a port the
// machine's template has, one cable per port, and the internet switch's rules
// (internetCableProblems).
func cableNetworkProblems(cables []ScenarioCable, machines []ScenarioMachine, switches []ScenarioSwitch) []NetworkProblem {
	machineByID := map[uuid.UUID]ScenarioMachine{}
	for _, m := range machines {
		machineByID[m.ID] = m
	}
	switchKinds := map[uuid.UUID]string{}
	for _, sw := range switches {
		switchKinds[sw.ID] = sw.Kind
	}
	var problems []NetworkProblem
	plugged := map[string]bool{}
	for _, c := range cables {
		if problem := c.VlanProblem(); problem != "" {
			problems = append(problems, NetworkProblem{c.ID, "vlan", NetworkInvalid, problem})
		}
		if problem := sideProblem(c.MachineSide); problem != "" {
			problems = append(problems, NetworkProblem{c.ID, "machine_side", NetworkInvalid, fmt.Sprintf("The cable on port %s: %s", c.Port, problem)})
		}
		if problem := sideProblem(c.SwitchSide); problem != "" {
			problems = append(problems, NetworkProblem{c.ID, "switch_side", NetworkInvalid, fmt.Sprintf("The cable on port %s: %s", c.Port, problem)})
		}
		if _, inLab := switchKinds[c.SwitchID]; !inLab {
			problems = append(problems, NetworkProblem{c.ID, "switch_id", NetworkInvalid, fmt.Sprintf("The cable on port %s goes to no switch of this lab", c.Port)})
		}
		machine, inLab := machineByID[c.MachineID]
		if !inLab {
			problems = append(problems, NetworkProblem{c.ID, "machine_id", NetworkInvalid, fmt.Sprintf("The cable on port %s comes from no machine of this lab", c.Port)})
			continue
		}
		if !machine.HasPort(c.Port) {
			problems = append(problems, NetworkProblem{c.ID, "port", NetworkInvalid, fmt.Sprintf("Machine %s has no port %q", machine.Name, c.Port)})
		}
		key := c.MachineID.String() + ":" + c.Port
		if plugged[key] {
			problems = append(problems, NetworkProblem{c.ID, "port", NetworkTaken, fmt.Sprintf("Port %s of machine %s already has a cable", c.Port, machine.Name)})
		}
		plugged[key] = true
	}
	return append(problems, internetCableProblems(cables, machineByID, switchKinds)...)
}

// internetPortName is the name the port on the internet switch takes inside
// its machine, whatever the port is called: images configure DHCP on eth0
// only (tt-backend backend/lab_runs.go labMachineNICs).
const internetPortName = "eth0"

// internetCableProblems holds the cables on the internet switch to
// tt-backend's lab runs (backend/lab_runs.go validateLabNIC, line 205, and
// validateLabInternetPort, lines 174-191): no VLAN, one port of a machine at
// most, and no other cabled port of that machine named eth0, which the
// internet port is inside.
func internetCableProblems(cables []ScenarioCable, machineByID map[uuid.UUID]ScenarioMachine, switchKinds map[uuid.UUID]string) []NetworkProblem {
	var problems []NetworkProblem
	internetPort := map[uuid.UUID]string{}
	for _, c := range cables {
		if switchKinds[c.SwitchID] != SwitchKindInternet {
			continue
		}
		if c.Vlan != 0 || len(c.TaggedVlans) > 0 {
			problems = append(problems, NetworkProblem{c.ID, "vlan", NetworkInvalid, "The internet switch carries no VLAN"})
		}
		if _, taken := internetPort[c.MachineID]; taken {
			problems = append(problems, NetworkProblem{c.ID, "port", NetworkTaken,
				fmt.Sprintf("Machine %s already has a port on the internet switch", machineByID[c.MachineID].Name)})
			continue
		}
		internetPort[c.MachineID] = c.Port
	}
	for _, c := range cables {
		port, online := internetPort[c.MachineID]
		if online && port != internetPortName && c.Port == internetPortName {
			problems = append(problems, NetworkProblem{c.ID, "port", NetworkTaken,
				fmt.Sprintf("Port %s of machine %s is eth0 inside it, on the internet switch: no other port may be eth0", port, machineByID[c.MachineID].Name)})
		}
	}
	return problems
}

// HasPort says the machine's template has the port; a machine whose template
// is not loaded has none.
func (m ScenarioMachine) HasPort(port string) bool {
	return m.MachineTemplate != nil && slices.Contains(m.MachineTemplate.PortNames(), port)
}
