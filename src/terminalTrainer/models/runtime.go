package models

import (
	"strings"

	"gorm.io/gorm"
)

// The runtimes a run's machines run on, by the name a run stores
// (ScenarioSession.Machine): tt-backend's servers, or the learner's browser.
const (
	RuntimeServer  = "incus"
	RuntimeBrowser = "local"
)

// Runtimes are all of them.
var Runtimes = []string{RuntimeServer, RuntimeBrowser}

// ByRuntime holds one T per runtime and answers the one a run runs on, so its
// callers ask it rather than test a runtime by name.
type ByRuntime[T any] struct {
	Server, Browser T
}

// For answers the T of runtime; a run that stored none ("") predates the
// browser and runs on the server.
func (r ByRuntime[T]) For(runtime string) T {
	if runtime == RuntimeBrowser {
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
// format (LocalSessionIDPrefix): a terminal row stores no runtime of its own.
func RuntimeOfSession(sessionID string) string {
	if IsLocalSessionID(sessionID) {
		return RuntimeBrowser
	}
	return RuntimeServer
}

// RuntimeOfBackend is the runtime whose machines backend holds: the browser's
// is LocalBackend, or LocalBackend/<stack> for its template builds.
func RuntimeOfBackend(backend string) string {
	if backend == LocalBackend || strings.HasPrefix(backend, LocalBackend+"/") {
		return RuntimeBrowser
	}
	return RuntimeServer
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
	// whether a given run's backend can is the run's port states'
	// RewiringSupported.
	Rewiring       bool
	VLANs          bool
	Internet       bool
	InternetRelay  bool // the internet goes through core's relays
	PacketCapture  bool
	Supervision    bool
	CommandHistory bool
	ExposedPorts   bool
	TemplateBuilds bool // a run's machine may start from its template's build
	// ConfirmsBuilds is whether a machine is only offered its template's
	// build and may start without it: it is asked before its setup script
	// is skipped.
	ConfirmsBuilds bool
	// TemplateLayersURL is where the page fetches template builds that are
	// image layers; "" when builds stay with the runtime.
	TemplateLayersURL string
	// BuildFeatures is whether a machine gets features only while it is
	// built, which build-complete takes back.
	BuildFeatures bool
	ServerBudget  bool // counts against the plan's CPU and RAM budget and its catalog
	// ServerRecord is whether tt-backend knows the session: its state, its
	// host's health and its list are asked there.
	ServerRecord bool
	// StartsAhead is whether a run can be started before its learner opens
	// it: a class's bulk start, a prepared run.
	StartsAhead bool
	// HostnameAtCreate is whether the runtime names the machine when it
	// creates it; otherwise the engine names it at each build.
	HostnameAtCreate bool
	// OneLiveRunPerLearner is whether a learner may have one live run only,
	// so a finished one is ended to make room for the next.
	OneLiveRunPerLearner bool
	NeedsDeviceFit       bool // the learner's device must have room for it
	// LearnerOwnsMachine is whether the learner owns the machine a run's
	// checks run on, so could fake any of them: its results are their own
	// word. The reason an exam or a crash-trap lab never runs there
	// (services.ErrExamNeedsServer, services.ErrScenarioNeedsContainer).
	LearnerOwnsMachine bool
	// ImageLayers is whether a machine boots a base image plus the layers
	// it needs, named for the page (the network layer for a cabled machine).
	ImageLayers bool
	// Console is how the learner's page reaches a machine's console, and
	// DesktopConsole a desktop workstation's ("" where none is shown).
	Console, DesktopConsole ConsoleKind
	// MaxDesktopsPerRun is how many machines of a run may show a desktop;
	// the platform's desktop switch gates them all.
	MaxDesktopsPerRun int
	// Images are the distributions the runtime boots; none means the
	// backend's own catalogue decides, as for tt-backend's servers.
	Images []RuntimeImage
}

// RuntimeImage is a distribution a runtime boots: its catalogue name and its
// package family (deb, apk, ...).
type RuntimeImage struct {
	Name, OsType string
}

// ConsoleKind is how the learner's page reaches a machine's console: through
// core's console proxy, or in the page that runs the machine.
type ConsoleKind string

const (
	ConsoleProxied       ConsoleKind = "proxied"
	ConsoleInPage        ConsoleKind = "in_page"
	ConsoleInPageDesktop ConsoleKind = "in_page_desktop"
)

// Holds is whether a lab of machines and switches, with at most
// portsPerMachine cables on one machine, fits one run.
func (c Capabilities) Holds(machines, switches, portsPerMachine int) bool {
	return machines <= c.MaxMachines && switches <= c.MaxSwitches && portsPerMachine <= c.MaxPortsPerMachine
}

// RunsLabRuns is whether the runtime runs labs of several machines or with a
// switch.
func (c Capabilities) RunsLabRuns() bool {
	return c.MaxMachines > 1 || c.MaxSwitches > 0
}

// The most machines, switches and ports per machine tt-backend runs in one
// lab.
const (
	MaxLabMachines  = 16
	MaxLabSwitches  = 8
	MaxMachinePorts = 8
)

// ServerCapabilities is what tt-backend's servers do for a run, lab run or
// lone machine.
func ServerCapabilities(labRun bool) Capabilities {
	return Capabilities{
		MaxMachines:        MaxLabMachines,
		MaxSwitches:        MaxLabSwitches,
		MaxPortsPerMachine: MaxMachinePorts,
		VMs:                true,
		ExtraDisks:         true,
		BlockDisks:         true,
		Persistence:        keepsDiskAcrossStop(labRun),
		Rewiring:           true,
		VLANs:              true,
		Internet:           true,
		Supervision:        true,
		CommandHistory:     true,
		ExposedPorts:       true,
		TemplateBuilds:     true,
		BuildFeatures:      true,
		ServerBudget:       true,
		ServerRecord:       true,
		StartsAhead:        true,
		HostnameAtCreate:   true,
		Console:            ConsoleProxied,
	}
}

// keepsDiskAcrossStop is whether a persistent machine of a run of this shape
// is kept by a stop: the stop's own rule (Terminal.StateAfterStop), which
// leaves a lab run's machines ephemeral.
func keepsDiskAcrossStop(labRun bool) bool {
	probe := Terminal{PersistenceMode: PersistenceModePersistent}
	if labRun {
		probe.LabRunID = "lab-run"
	}
	return probe.StateAfterStop() == StateStopped
}

// BrowserCapabilities is what the learner's browser does for a run: a few
// machines on the page's own switch, which cuts cables, carries VLANs and sees
// every frame; kept nowhere, the internet through the relays; it must fit the
// learner's device, and the tab holds one run at a time.
func BrowserCapabilities() Capabilities {
	builds := BrowserBuildsFromEnv()
	return Capabilities{
		MaxMachines:          4,
		MaxSwitches:          8,
		MaxPortsPerMachine:   4,
		Rewiring:             true,
		VLANs:                true,
		PacketCapture:        true,
		Internet:             true,
		InternetRelay:        true,
		OneLiveRunPerLearner: true,
		NeedsDeviceFit:       true,
		LearnerOwnsMachine:   true,
		ImageLayers:          true,
		TemplateBuilds:       builds.Enabled(),
		TemplateLayersURL:    builds.LayersURL,
		ConfirmsBuilds:       true,
		Console:              ConsoleInPage,
		DesktopConsole:       ConsoleInPageDesktop,
		MaxDesktopsPerRun:    1,
		Images:               []RuntimeImage{{Name: "debian", OsType: "deb"}},
	}
}

// RuntimeCapabilities is what runtime does for a run of this shape.
func RuntimeCapabilities(runtime string, labRun bool) Capabilities {
	return ByRuntime[func(bool) Capabilities]{
		Server:  ServerCapabilities,
		Browser: func(bool) Capabilities { return BrowserCapabilities() },
	}.For(runtime)(labRun)
}

// SessionCapabilities is what the runtime of sessionID does for a lone
// machine: for a caller that holds only the id and reads none of the
// capabilities a lab run changes (Persistence).
func SessionCapabilities(sessionID string) Capabilities {
	return RuntimeCapabilities(RuntimeOfSession(sessionID), false)
}

// TerminalCapabilities is what the runtime of terminal does for the run it is
// a machine of.
func TerminalCapabilities(terminal *Terminal) Capabilities {
	return RuntimeCapabilities(RuntimeOfSession(terminal.SessionID), terminal.LabRunID != "")
}

func chargesServerBudget(c Capabilities) bool { return c.ServerBudget }

// OnRuntimesWith keeps the terminals whose runtime has has: the query form of
// SessionCapabilities. A session id names its runtime by its prefix only
// (RuntimeOfSession), so the query reads that prefix.
func OnRuntimesWith(has func(Capabilities) bool) func(*gorm.DB) *gorm.DB {
	browserSession := "COALESCE(terminals.session_id, '') LIKE ?"
	return func(tx *gorm.DB) *gorm.DB {
		if !has(BrowserCapabilities()) {
			// COALESCE: a NULL id would make NOT LIKE NULL and drop the row.
			tx = tx.Where("NOT ("+browserSession+")", LocalSessionIDPrefix+"%")
		}
		if !has(ServerCapabilities(false)) {
			tx = tx.Where(browserSession, LocalSessionIDPrefix+"%")
		}
		return tx
	}
}
