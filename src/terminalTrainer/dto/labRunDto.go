package dto

// LabRunInput is a lab run: switches, and machines each composed as a lone
// session would be. The first machine is the lab's main one.
type LabRunInput struct {
	Switches []LabRunSwitch
	Machines []LabRunMachine
}

// LabRunSwitch is one network of the run: kind "lab" or "internet".
type LabRunSwitch struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// LabRunMachine is one machine of the run, its session and its ports.
type LabRunMachine struct {
	Name    string
	Session CreateComposedSessionInput
	NICs    []LabRunNIC
}

// LabRunNIC plugs a port into a switch, as tt-backend's LabNIC.
type LabRunNIC struct {
	Port        string `json:"port"`
	Switch      string `json:"switch"`
	Vlan        int    `json:"vlan,omitempty"`
	TaggedVlans []int  `json:"tagged_vlans,omitempty"`
}

// LabRunResponse is a started lab run: its id and each machine's session, in
// the input's order.
type LabRunResponse struct {
	LabRunID string
	Machines []LabRunMachineSession
}

// LabRunMachineSession is one machine's session in a started run.
type LabRunMachineSession struct {
	Name      string
	SessionID string
}

// TTLabResponse is what tt-backend's POST /1.0/labs answers.
type TTLabResponse struct {
	LabID    string         `json:"lab_id"`
	Sessions []TTLabSession `json:"sessions"`
}

// TTLabSession is one machine's session in tt-backend's answer: the fields
// POST /1.0/sessions answers, and the machine's name.
type TTLabSession struct {
	TerminalTrainerSessionResponse
	Name string `json:"name"`
}
