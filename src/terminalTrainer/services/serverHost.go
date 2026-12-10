package services

import (
	"time"

	scenarioModels "soli/formations/src/scenarios/models"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"
	"soli/formations/src/utils"
)

// serverHost runs machines on tt-backend's servers (Incus today), through its
// API: a lone machine as a session (/1.0/sessions), the machines of a lab run
// together (/1.0/labs).
type serverHost struct {
	proxy *terminalProxyClient
}

func (serverHost) Name() string { return ServerRuntime }

func (serverHost) Capabilities(labRun bool) Capabilities {
	return Capabilities{
		MaxMachines:        LabMachinesCeiling,
		MaxSwitches:        scenarioModels.LabSwitchesCeiling,
		MaxPortsPerMachine: scenarioModels.MaxMachinePorts,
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
	}
}

// keepsDiskAcrossStop is whether a persistent machine of a run of this shape
// is kept by a stop: the stop's own rule (Terminal.StateAfterStop), which
// leaves a lab run's machines ephemeral.
func keepsDiskAcrossStop(labRun bool) bool {
	probe := models.Terminal{PersistenceMode: models.PersistenceModePersistent}
	if labRun {
		probe.LabRunID = "lab-run"
	}
	return probe.StateAfterStop() == models.StateStopped
}

func (serverHost) Console() ConsoleKind { return ConsoleProxied }

// createSession creates a lone machine and answers once it runs. A refusal
// for the key's budget comes back as a *BudgetRejection.
func (h serverHost) createSession(backend string, body map[string]any, userAPIKey string) (*dto.TerminalTrainerSessionResponse, error) {
	return h.proxy.createSession(backend, body, userAPIKey)
}

// createLab creates every machine and switch of a lab run, or none.
func (h serverHost) createLab(backend string, body map[string]any, userAPIKey string, timeout time.Duration) (*dto.TTLabResponse, error) {
	return h.proxy.createLab(backend, body, userAPIKey, timeout)
}

func (h serverHost) StopRun(run RunRef) (*time.Time, error) {
	return h.proxy.stopSession(run.SessionID, run.UserAPIKey)
}

func (h serverHost) ResumeRun(run RunRef, expirySeconds int) (int64, error) {
	return h.proxy.startSession(run.SessionID, run.UserAPIKey, expirySeconds)
}

func (h serverHost) DeleteRun(run RunRef) error {
	if run.LabRunID != "" {
		return h.proxy.deleteLab(run.LabRunID, run.UserAPIKey)
	}
	return h.proxy.deleteSession(run.SessionID, run.UserAPIKey)
}

func (h serverHost) ExtendExpiry(run RunRef, expirySeconds int) (int64, error) {
	return h.proxy.restartSessionExpiry(run.SessionID, run.UserAPIKey, expirySeconds)
}

func (h serverHost) BuildComplete(run RunRef) error {
	dropped, err := h.proxy.buildCompleteInAPI(run.SessionID, run.UserAPIKey)
	if err != nil {
		return err
	}
	utils.Debug("BuildComplete for session %s removed profiles %v", run.SessionID, dropped)
	return nil
}

func (h serverHost) SetPort(run RunRef, machine, port string, connected bool) error {
	return h.proxy.setLabPort(run.LabRunID, machine, port, connected, run.UserAPIKey)
}

func (h serverHost) PortStates(run RunRef) (*dto.LabState, error) {
	return h.proxy.labState(run.LabRunID, run.UserAPIKey)
}
