package terminalTrainer

import (
	configInterfaces "soli/formations/src/configuration/interfaces"
	"soli/formations/src/configuration/models"
	"soli/formations/src/terminalTrainer/services"
)

// TerminalTrainerModuleConfig implements the ModuleConfig interface
type TerminalTrainerModuleConfig struct{}

// NewTerminalTrainerModuleConfig creates a new terminal trainer module configuration
func NewTerminalTrainerModuleConfig() configInterfaces.ModuleConfig {
	return &TerminalTrainerModuleConfig{}
}

func (t *TerminalTrainerModuleConfig) GetModuleName() string {
	return "terminals"
}

func (t *TerminalTrainerModuleConfig) GetFeatures() []models.FeatureDefinition {
	return []models.FeatureDefinition{
		{
			Key:         "terminals",
			Name:        "Terminal Trainer",
			Description: "Enable/disable interactive terminal training sessions with sharing and collaboration features",
			Enabled:     true,
			Category:    "modules",
			Module:      "terminals",
		},
		{
			Key:         services.PortExposureFeatureKey,
			Name:        "Public port exposure",
			Description: "Let learners publish a port of their terminal session at a public URL, on plans that allow it. Off until the operator's Traefik and overlay are in place; switching it off stops every published route within one poll.",
			Enabled:     false,
			Category:    "modules",
			Module:      "terminals",
		},
		{
			Key:         services.LocalMachinesFeatureKey,
			Name:        "Local machines",
			Description: "Let scenarios run on a machine inside the learner's browser tab instead of a container, for plans and scenarios that allow it. Off: every new run goes to a container; runs in progress finish where they started.",
			Enabled:     false,
			Category:    "modules",
			Module:      "terminals",
		},
		{
			Key:         services.MachineTemplatesFeatureKey,
			Name:        "Machine templates",
			Description: "Let teachers whose plan allows it create machine templates in their organization, test-boot them and share them between labs. Off: nobody creates, edits or test-boots a template; labs keep running on theirs.",
			Enabled:     false,
			Category:    "modules",
			Module:      "terminals",
		},
		{
			Key:         services.MultiMachineLabsFeatureKey,
			Name:        "Multi-machine labs",
			Description: "Let authors whose plan allows it give a lab more than one machine, with switches and cables between them. Needs Machine templates on too. Off: labs keep their one machine and nobody adds machines, switches or cables.",
			Enabled:     false,
			Category:    "modules",
			Module:      "terminals",
		},
		{
			Key:         services.LocalMachineDesktopFeatureKey,
			Name:        "Local machines: desktop",
			Description: "Let scenarios show a desktop, not only a terminal, on a machine inside the learner's browser tab. Needs Local machines on too. Off: their machines open a terminal, runs in progress included; labs that need their desktop are hidden from learners and cannot be launched, and authors still edit them.",
			Enabled:     false,
			Category:    "modules",
			Module:      "terminals",
		},
		{
			// Not a toggle: the value carries the curation. tt-backend answers
			// with every image it can run, including scenario base images that
			// were never meant to be offered when starting a terminal.
			//
			// Seeded empty on purpose. Which images to withhold differs per
			// deployment and the names belong to tt-backend's catalog and to
			// scenario content, so a built-in list would couple this module to
			// data it does not own. An administrator sets it in Platform
			// Settings.
			// A retention period, set by the administrator in Platform
			// Settings. Empty or unreadable means the built-in default.
			Key:         services.ExposedPortRetentionDaysKey,
			Name:        "Exposed ports: row retention (days)",
			Description: "How many days an exposed-port record is kept after its expiry before it is deleted. The audit trail keeps who/what/when under its own retention. Blank means 30.",
			Enabled:     true,
			Category:    "settings",
			Module:      "terminals",
			Value:       "30",
		},
		{
			Key:         services.LocalMachineRelayStreamsKey,
			Name:        "Local machines: relay connections per machine",
			Description: "How many connections a machine in a learner's browser may hold open at once through a relay. Blank means 64.",
			Enabled:     true,
			Category:    "settings",
			Module:      "terminals",
			Value:       "64",
		},
		{
			Key:         services.LocalMachineRelayKbpsKey,
			Name:        "Local machines: relay bandwidth per machine (kbit/s)",
			Description: "The bandwidth a relay gives one machine in a learner's browser. Blank means 20000.",
			Enabled:     true,
			Category:    "settings",
			Module:      "terminals",
			Value:       "20000",
		},
		{
			Key:         services.LocalMachineRelayIdleKey,
			Name:        "Local machines: relay idle timeout (seconds)",
			Description: "How long a relay keeps a silent connection of a machine in a learner's browser open. Blank means 600.",
			Enabled:     true,
			Category:    "settings",
			Module:      "terminals",
			Value:       "600",
		},
		{
			Key:         services.LocalMachineRelayLogRetentionDaysKey,
			Name:        "Local machines: relay connection log retention (days)",
			Description: "How many days the connections relays carried for machines in learners' browsers are kept, to answer an abuse complaint about a relay's address. Blank means 365.",
			Enabled:     true,
			Category:    "settings",
			Module:      "terminals",
			Value:       "365",
		},
		{
			Key:         services.UnlistedDistributionsKey,
			Name:        "Distributions hidden from the picker",
			Description: "Comma-separated distribution names to withhold from the terminal launcher, e.g. scenario base images. They stay launchable by name, so scenarios are unaffected. Empty withholds nothing.",
			Enabled:     true,
			Category:    "settings",
			Module:      "terminals",
			Value:       "",
		},
	}
}
