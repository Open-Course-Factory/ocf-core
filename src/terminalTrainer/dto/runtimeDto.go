package dto

import "soli/formations/src/terminalTrainer/models"

// RuntimeCapabilities is what the front reads of what a run's runtime can do
// (models.Capabilities), so it never decides from the runtime's name.
type RuntimeCapabilities struct {
	Supervision    bool `json:"supervision"`
	CommandHistory bool `json:"command_history"`
	ExposedPorts   bool `json:"exposed_ports"`
	// Rewiring is whether the runtime can cut and restore cables at all; a
	// lab run's RewiringSupported says whether its server can.
	Rewiring       bool `json:"rewiring"`
	PacketCapture  bool `json:"packet_capture"`
	Persistence    bool `json:"persistence"`
	NeedsDeviceFit bool `json:"needs_device_fit"`
}

// RuntimeCapabilitiesOf is the front's part of capabilities.
func RuntimeCapabilitiesOf(capabilities models.Capabilities) RuntimeCapabilities {
	return RuntimeCapabilities{
		Supervision:    capabilities.Supervision,
		CommandHistory: capabilities.CommandHistory,
		ExposedPorts:   capabilities.ExposedPorts,
		Rewiring:       capabilities.Rewiring,
		PacketCapture:  capabilities.PacketCapture,
		Persistence:    capabilities.Persistence,
		NeedsDeviceFit: capabilities.NeedsDeviceFit,
	}
}

// ConsoleRoute is how the learner's page reaches a machine's console: through
// core's console proxy at URL, or in the page that runs the machine.
type ConsoleRoute struct {
	Kind models.ConsoleKind `json:"kind"`
	URL  string             `json:"url,omitempty"`
}

// ConsoleRouteOf is the console route of the machine of sessionID; nil for a
// machine with no terminal ("").
func ConsoleRouteOf(sessionID string) *ConsoleRoute {
	if sessionID == "" {
		return nil
	}
	route := ConsoleRoute{Kind: models.SessionCapabilities(sessionID).Console}
	if route.Kind == models.ConsoleProxied {
		route.URL = "/api/v1/terminals/" + sessionID + "/console"
	}
	return &route
}

// DesktopRouteOf is the console route of the desktop workstation of
// sessionID: nil for a machine with no terminal, or on a runtime that shows
// no desktop.
func DesktopRouteOf(sessionID string) *ConsoleRoute {
	kind := models.SessionCapabilities(sessionID).DesktopConsole
	if sessionID == "" || kind == "" {
		return nil
	}
	return &ConsoleRoute{Kind: kind}
}
