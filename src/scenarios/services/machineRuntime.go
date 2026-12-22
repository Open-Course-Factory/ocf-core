package services

import (
	"github.com/google/uuid"
	"gorm.io/gorm"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	ttDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

// MachineRuntime is what runs a lab's machines, as the scenario engine drives
// it: the host the terminal's lifecycle drives (terminalServices.MachineHost),
// the machines the engine's scripts run in, and starting a run. Core decides
// everything around the calls; the runtime does what it is asked.
//
// It is split in two because the terminal service, which owns the host half,
// sits below the scenario engine and cannot reach its machine agents.
type MachineRuntime interface {
	terminalServices.MachineHost
	VerificationServiceInterface
	// Provision is how lab's main machine is built on this runtime, on
	// backend ("" lets the system place it).
	Provision(lab models.Scenario, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan, backend string) (ScenarioProvisioning, error)
	// StartRun starts spec's run and answers its main machine's session. A
	// run that could not be prepared before any machine was asked for comes
	// back as a *RunNotPrepared.
	StartRun(spec RunSpec) (*ttDto.TerminalSessionResponse, error)
}

// RunSpec is a run to start: the lab in the learner's language, its main
// machine as provisioning resolved it, and the organization and plan the run
// is launched in.
type RunSpec struct {
	UserID string
	Lab    *models.Scenario
	Locale string
	Main   ScenarioProvisioning
	OrgID  *uuid.UUID
	Plan   *paymentModels.SubscriptionPlan
}

// The preparations of a run that can fail before any machine is asked for.
const (
	RunStageTerms        = "terms"        // the terminal service's terms
	RunStageCompose      = "compose"      // the main machine's session request
	RunStageProvisioning = "provisioning" // the lab run's machines
)

// RunNotPrepared is a run whose preparation for its runtime failed at Stage.
type RunNotPrepared struct {
	Stage string
	Err   error
}

func (e *RunNotPrepared) Error() string { return "prepare the run's " + e.Stage + ": " + e.Err.Error() }
func (e *RunNotPrepared) Unwrap() error { return e.Err }

// runStarter is the part of the terminal service that starts runs.
type runStarter interface {
	composedSessionStarter
	labRunStarter
	GetTerms() (string, error)
	StartLocalSession(userID string, input ttDto.CreateComposedSessionInput, plan *paymentModels.SubscriptionPlan) (*ttDto.TerminalSessionResponse, error)
	StartLocalLabRun(userID string, run ttDto.LabRunInput, plan *paymentModels.SubscriptionPlan) (*ttDto.TerminalSessionResponse, error)
}

// NewMachineRuntimes is every runtime: its host, its machines from machines,
// and its runs started through terminals.
func NewMachineRuntimes(db *gorm.DB, terminals runStarter, provisioning *ScenarioProvisioningService, machines *RunMachines) terminalServices.ByRuntime[MachineRuntime] {
	hosts := terminalServices.NewMachineHosts(db)
	return terminalServices.ByRuntime[MachineRuntime]{
		Server:  serverRuntime{MachineHost: hosts.Server, VerificationServiceInterface: machines.machines.Server, db: db, terminals: terminals, provisioning: provisioning},
		Browser: browserRuntime{MachineHost: hosts.Browser, VerificationServiceInterface: machines.machines.Browser, db: db, terminals: terminals, provisioning: provisioning},
	}
}

// serverRuntime runs machines on tt-backend's servers. A lone machine keeps
// its own path, a session that may persist, be bulk started and copy its
// template's build; the machines of a lab run start together.
type serverRuntime struct {
	terminalServices.MachineHost
	VerificationServiceInterface
	db           *gorm.DB
	terminals    runStarter
	provisioning *ScenarioProvisioningService
}

func (r serverRuntime) Provision(lab models.Scenario, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan, backend string) (ScenarioProvisioning, error) {
	return r.provisioning.Resolve(lab, orgID, plan, backend)
}

func (r serverRuntime) StartRun(spec RunSpec) (*ttDto.TerminalSessionResponse, error) {
	if IsLabRun(spec.Lab) {
		return r.startLabRun(spec)
	}
	return r.startLoneMachine(spec)
}

func (r serverRuntime) startLoneMachine(spec RunSpec) (*ttDto.TerminalSessionResponse, error) {
	terms, err := r.terminals.GetTerms()
	if err != nil {
		return nil, &RunNotPrepared{Stage: RunStageTerms, Err: err}
	}
	input, err := spec.Main.ComposedSessionInput(r.db, spec.UserID, spec.Lab, terms, spec.OrgID, spec.Plan)
	if err != nil {
		return nil, &RunNotPrepared{Stage: RunStageCompose, Err: err}
	}
	// Budget enforcement is performed by StartComposedSession via
	// QuotaService.CheckBudget.
	return StartMachineSession(r.db, r.terminals, spec.UserID, spec.Lab, spec.Locale, input, spec.Plan)
}

// startLabRun refuses a blocked learner before every machine is resolved on
// the host, so a refusal costs no lookup per machine.
func (r serverRuntime) startLabRun(spec RunSpec) (*ttDto.TerminalSessionResponse, error) {
	if err := terminalModels.SessionStartRefusal(r.db, spec.UserID, spec.OrgID); err != nil {
		return nil, err
	}
	terms, err := r.terminals.GetTerms()
	if err != nil {
		return nil, &RunNotPrepared{Stage: RunStageTerms, Err: err}
	}
	run, err := r.provisioning.LabRunInput(spec.Lab, spec.Main, r.provisioning.onMainsServer(spec.Main, spec.OrgID, spec.Plan),
		spec.UserID, terms, spec.OrgID, spec.Plan)
	if err != nil {
		return nil, &RunNotPrepared{Stage: RunStageProvisioning, Err: err}
	}
	return StartLabRun(r.db, r.terminals, spec.UserID, spec.Lab, spec.Locale, run, spec.Plan)
}

// browserRuntime runs a run's machines in the learner's browser tab: no
// server is asked for anything, so the run needs no terms.
type browserRuntime struct {
	terminalServices.MachineHost
	VerificationServiceInterface
	db           *gorm.DB
	terminals    runStarter
	provisioning *ScenarioProvisioningService
}

func (browserRuntime) Provision(lab models.Scenario, _ *uuid.UUID, _ *paymentModels.SubscriptionPlan, _ string) (ScenarioProvisioning, error) {
	return LocalProvisioning(lab), nil
}

// StartRun refuses a lab that changed since its run was placed in the
// browser (a rebuild keeps the run's runtime) into one the browser cannot run.
func (r browserRuntime) StartRun(spec RunSpec) (*ttDto.TerminalSessionResponse, error) {
	network := models.LabNetwork{Machines: spec.Lab.Machines, Switches: spec.Lab.Switches, Cables: spec.Lab.Cables}
	if refusal := BrowserRefusalError(network.RefusedBy(r.Capabilities(IsLabRun(spec.Lab)))); refusal != nil {
		return nil, refusal
	}
	if IsLabRun(spec.Lab) {
		return r.startLabRun(spec)
	}
	input, err := spec.Main.ComposedSessionInput(r.db, spec.UserID, spec.Lab, "", spec.OrgID, spec.Plan)
	if err != nil {
		return nil, &RunNotPrepared{Stage: RunStageCompose, Err: err}
	}
	input.TemplateBuild = BuildForRun(r.db, spec.Lab, spec.Locale, input.Backend)
	return r.terminals.StartLocalSession(spec.UserID, input, spec.Plan)
}

// startLabRun starts every machine of the lab in the tab (BrowserLabRunInput).
func (r browserRuntime) startLabRun(spec RunSpec) (*ttDto.TerminalSessionResponse, error) {
	run, err := r.provisioning.BrowserLabRunInput(spec.Lab, spec.Main, spec.UserID, spec.Locale, spec.OrgID, spec.Plan)
	if err != nil {
		return nil, &RunNotPrepared{Stage: RunStageProvisioning, Err: err}
	}
	return r.terminals.StartLocalLabRun(spec.UserID, run, spec.Plan)
}

// BrowserLabRunInput is the lab run of lab in the learner's browser tab: every
// machine provisioned for the browser, with its cables and its template's
// build in locale when one is ready. A learner's run and a guest's share it.
func (s *ScenarioProvisioningService) BrowserLabRunInput(lab *models.Scenario, main ScenarioProvisioning, userID, locale string,
	orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) (ttDto.LabRunInput, error) {
	inTheTab := func(view models.Scenario) (ScenarioProvisioning, error) { return LocalProvisioning(view), nil }
	run, err := s.LabRunInput(lab, main, inTheTab, userID, "", orgID, plan)
	if err != nil {
		return run, err
	}
	copyLabMachineBuilds(s.db, lab, locale, run.Machines)
	return run, nil
}

var (
	_ MachineRuntime = serverRuntime{}
	_ MachineRuntime = browserRuntime{}
)
