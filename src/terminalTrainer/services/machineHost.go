package services

import (
	"time"

	scenarioModels "soli/formations/src/scenarios/models"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"
	"soli/formations/src/terminalTrainer/repositories"

	"gorm.io/gorm"
)

// The runtimes a run's machines run on, by the name a run stores
// (ScenarioSession.Machine): tt-backend's servers, or the learner's browser.
const (
	ServerRuntime  = scenarioModels.ScenarioMachineIncus
	BrowserRuntime = scenarioModels.ScenarioMachineLocal
)

// ByRuntime holds one T per runtime and answers the one a run runs on, so its
// callers ask it rather than test a runtime by name.
type ByRuntime[T any] struct {
	Server, Browser T
}

// For answers the T of runtime; a run that stored none ("") predates the
// browser and runs on the server.
func (r ByRuntime[T]) For(runtime string) T {
	if runtime == BrowserRuntime {
		return r.Browser
	}
	return r.Server
}

// ForSession answers the T of the runtime that created sessionID
// (RuntimeOfSession), for a caller that holds only the session id.
func (r ByRuntime[T]) ForSession(sessionID string) T {
	return r.For(RuntimeOfSession(sessionID))
}

// RuntimeOfSession is the runtime that created sessionID, read from the id's
// format (models.LocalSessionIDPrefix): a terminal row stores no runtime of
// its own. The registry reads it only here; the other readers of the format
// are capability checks still to convert.
func RuntimeOfSession(sessionID string) string {
	if models.IsLocalSessionID(sessionID) {
		return BrowserRuntime
	}
	return ServerRuntime
}

// RunRef names a run to its runtime: the session of a machine and, for a
// machine of a lab run, the run it belongs to, with the key the learner's
// calls go out with.
type RunRef struct {
	SessionID, LabRunID, UserAPIKey string
}

// RunRefOf is the run terminal is a machine of.
func RunRefOf(terminal *models.Terminal) RunRef {
	return RunRef{SessionID: terminal.SessionID, LabRunID: terminal.LabRunID, UserAPIKey: terminal.UserTerminalKey.APIKey}
}

// MachineHost is the part of a runtime the terminal's lifecycle drives: it
// stops, resumes and deletes a run, restarts its clock, closes its build
// window and wires its ports. The callers keep every decision around those
// calls (budget, expiry, the state of the rows); the host only does what it
// is asked, and says up front what it can do (Capabilities).
type MachineHost interface {
	// Name is the runtime's name, as a run stores it.
	Name() string
	// Capabilities is what the runtime can do for a run, a lab run (several
	// machines or a switch) or a lone machine.
	Capabilities(labRun bool) Capabilities
	// Console is how the learner's page reaches a machine's console.
	Console() ConsoleKind
	// StopRun stops a lone machine: returns the time until which a persistent
	// one keeps its disk, nil for an ephemeral one, which is gone.
	StopRun(run RunRef) (*time.Time, error)
	// ResumeRun starts a stopped machine again for expirySeconds (0: the
	// runtime's default) and returns its new expiry in unix seconds, 0 if
	// unknown. An error wrapping ErrContainerGone means there is nothing left
	// to start.
	ResumeRun(run RunRef, expirySeconds int) (int64, error)
	// DeleteRun destroys a run, every machine of a lab run, and their disks.
	DeleteRun(run RunRef) error
	// ExtendExpiry gives a machine expirySeconds from now and returns its new
	// expiry in unix seconds, 0 if unknown.
	ExtendExpiry(run RunRef, expirySeconds int) (int64, error)
	// BuildComplete tells the runtime a machine's setup is done, so the
	// features it had only to be built come off.
	BuildComplete(run RunRef) error
	// SetPort plugs or unplugs port of machine in a lab run.
	SetPort(run RunRef, machine, port string, connected bool) error
	// PortStates is whether each port of each machine of a lab run is
	// connected, and whether the run's backend lets the learner rewire them.
	PortStates(run RunRef) (*dto.LabState, error)
}

// Capabilities is what a runtime can do. A difference between runtimes is
// one of these, read by the caller, never a test of which runtime it is.
type Capabilities struct {
	MaxMachines, MaxSwitches, MaxPortsPerMachine int
	VMs                                          bool
	ExtraDisks                                   bool
	BlockDisks                                   bool // on a VM only
	Persistence                                  bool // stop and resume
	// Rewiring is whether the runtime can cut and restore a cable at all;
	// whether a given run's backend can is PortStates' RewiringSupported.
	Rewiring       bool
	VLANs          bool
	Internet       bool
	PacketCapture  bool
	Supervision    bool
	CommandHistory bool
	ExposedPorts   bool
	TemplateBuilds bool
	// BuildFeatures is whether a machine gets features only while it is
	// built, which BuildComplete takes back.
	BuildFeatures  bool
	ServerBudget   bool // counts against the plan's CPU and RAM budget
	NeedsDeviceFit bool // the learner's device must have room for it
}

// ConsoleKind is how the learner's page reaches a machine's console: through
// core's console proxy, or in the page that runs the machine.
type ConsoleKind string

const (
	ConsoleProxied ConsoleKind = "proxied"
	ConsoleInPage  ConsoleKind = "in_page"
)

// newMachineHosts is the host of each runtime, the server's calls going out
// through proxy.
func newMachineHosts(proxy *terminalProxyClient) ByRuntime[MachineHost] {
	return ByRuntime[MachineHost]{Server: serverHost{proxy: proxy}, Browser: browserHost{}}
}

// NewMachineHosts is the host of each runtime for a caller outside the
// terminal service, the scenario engine's runtimes.
func NewMachineHosts(db *gorm.DB) ByRuntime[MachineHost] {
	return newMachineHosts(newTerminalProxyClient(repositories.NewTerminalRepository(db)))
}

var (
	_ MachineHost = serverHost{}
	_ MachineHost = browserHost{}
)
