package services

import (
	"errors"
	"slices"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ErrScenarioNeedsContainer refuses a run that would go to the learner's
// browser (Capabilities.LearnerOwnsMachine) although its result must not
// be in the learner's hands: a crash-trap scenario, whose config file holds
// every flag of the run. A learner who owns the machine can read every file of
// it and fake every check run in it. Flag steps do run locally (decided
// 2026-11-25): one step's flag is no more exposed than to a root learner in a
// container.
var ErrScenarioNeedsContainer = errors.New("this scenario must run in a container: its checks cannot be trusted on a machine in your browser")

// ErrExamNeedsServer refuses a run in the learner's browser of a lab with an
// exam (an exam-mode quiz), for the reason of ErrScenarioNeedsContainer: the
// learner who owns the machine could read or fake its answers.
var ErrExamNeedsServer = errors.New("this lab has an exam: it runs on a server only, where its answers cannot be faked")

// ErrLabRunNeedsContainers refuses a run in the learner's browser of a lab
// larger than a browser run holds (BrowserCapabilities).
var ErrLabRunNeedsContainers = errors.New("this lab has more machines, switches or cables than your browser can run: it runs in containers only")

// ErrNoBrowserImage refuses a run in the learner's browser of a lab one of
// whose machines needs a distribution the browser does not boot.
var ErrNoBrowserImage = errors.New("this lab's machines need a distribution your browser cannot run: it runs on a server only")

// ErrMachineNeedsServer refuses a run in the learner's browser of a machine
// the browser cannot build: a virtual machine, or one with extra disks.
var ErrMachineNeedsServer = errors.New("this lab's machine is a virtual machine or has extra disks: it runs on a server only, not in your browser")

// ErrServerRunsRequired refuses a run in the learner's browser of a Local lab
// for an organization that requires its learners' runs on the servers
// (Organization.RequireServerRuns).
var ErrServerRunsRequired = errors.New("your organization requires your labs to run on its servers, and this one runs in your browser only")

// ErrScenarioNeedsDesktop refuses a new run of a lab that needs its desktop
// (Scenario.NeedsDesktop) where none can be shown: on a server, or while the
// platform's desktop switch is off.
var ErrScenarioNeedsDesktop = errors.New("this lab needs its desktop, which cannot be shown here: it shows in the learner's browser only, where the platform allows it")

// ErrNeedsPaidPlan refuses a run that would go to a server to a learner whose
// plan runs labs in the browser only (LocalMachinesBrowserOnly): an Incus lab,
// or any lab while the platform's browser switch is off.
var ErrNeedsPaidPlan = errors.New("this lab runs on our servers, which your plan does not include")

// ErrNeedsPaidPlanOrDevice refuses a By account lab the requesting browser
// cannot run (ErrLocalMachineUnavailable) to a learner whose plan runs labs in
// the browser only (LocalMachinesBrowserOnly): another browser or device may
// run it, or a paid plan on a server. A lab no browser runs gets
// ErrNeedsPaidPlan instead: no other computer would help.
var ErrNeedsPaidPlanOrDevice = errors.New("this lab runs in your browser, which cannot run it: open it on another computer, or run it on our servers with a paid plan")

// ErrLocalMachineUnavailable refuses a Local scenario launched from a browser
// that said it cannot run the machine.
var ErrLocalMachineUnavailable = errors.New("this scenario runs a machine in your browser, which this browser or device cannot run")

// LocalMachineUnavailableReasons are why a tab may say it cannot run a
// machine: an unsupported browser, too little memory, or the device.
var LocalMachineUnavailableReasons = []string{"browser", "memory", "device"}

// ValidLocalMachineUnavailable reports whether reason is one a tab may give;
// empty, the browser can run a machine, is valid.
func ValidLocalMachineUnavailable(reason string) bool {
	return reason == "" || slices.Contains(LocalMachineUnavailableReasons, reason)
}

// MachineSwitches are the platform switches where a run goes depends on,
// read once per request: the catalogue judges every card with them.
type MachineSwitches struct {
	// Local is LocalMachinesEnabled, Desktop LocalMachineDesktopEnabled.
	Local, Desktop bool
}

// ReadMachineSwitches reads the platform switches.
func ReadMachineSwitches(db *gorm.DB) MachineSwitches {
	local := terminalServices.LocalMachinesEnabled(db)
	return MachineSwitches{Local: local, Desktop: local && terminalServices.LocalMachineDesktopEnabled(db)}
}

// ShownDesktops are the machines of a lab, by order, whose desktop a run on
// runtime shows: as many as it can (MaxDesktopsPerRun), the main machine
// first, of those that prefer one (MachineTemplate.PrefersDesktop). The others
// open a terminal. The one answer to what a machine shows, for the launch, the
// run and the card.
func (sw MachineSwitches) ShownDesktops(machines []models.ScenarioMachine, runtime string) map[int]bool {
	shown := map[int]bool{}
	if !sw.Desktop {
		return shown
	}
	most := terminalModels.RuntimeCapabilities(runtime, false).MaxDesktopsPerRun
	inOrder := slices.SortedFunc(slices.Values(machines), func(a, b models.ScenarioMachine) int { return a.Order - b.Order })
	for _, machine := range inOrder {
		if len(shown) < most && machine.MachineTemplate != nil && machine.MachineTemplate.PrefersDesktop() {
			shown[machine.Order] = true
		}
	}
	return shown
}

// LaunchableDisplays drops the scenarios no one may launch because they need a
// desktop and it is switched off: the launcher never offers what RunMachine
// refuses everywhere.
func (sw MachineSwitches) LaunchableDisplays(scenarios []models.Scenario) []models.Scenario {
	if sw.Desktop {
		return scenarios
	}
	kept := scenarios[:0]
	for _, s := range scenarios {
		if !s.NeedsDesktop {
			kept = append(kept, s)
		}
	}
	return kept
}

// MachineContext is everything that decides where a run goes.
type MachineContext struct {
	// SwitchOn is the platform switch (LocalMachinesEnabled).
	SwitchOn bool
	// PlanSetting is the learner's plan's LocalMachines value.
	PlanSetting string
	// ScenarioMachine is the scenario's Machine value.
	ScenarioMachine string
	// Assigned: the run comes from a class or organization assignment.
	Assigned bool
	// What the learner could fake if they owned the machine.
	Exam, CrashTraps bool
	// ServersRequired: an organization of the run requires it on the
	// servers (serverRunsRequired).
	ServersRequired bool
	// BrowserRefusal is why the browser cannot run the lab's network
	// (LabNetwork.RefusedBy), "" when it can.
	BrowserRefusal string
	// LocalMachineUnavailable is why the learner's browser cannot run a
	// machine (LocalMachineUnavailableReasons); empty when it can.
	LocalMachineUnavailable string
	// ContainerFull: no container of the run fits the learner's CPU/RAM
	// budget. Read only where it decides (budgetDecides).
	ContainerFull bool
	// ServerTrial: the lab is the showcase a browser-only plan may run on a
	// server (models.Scenario.ServerTrial).
	ServerTrial bool
}

// MachineReasonQuota: a By account run goes to the browser because no
// container of it fits the learner's budget (plan rule 3).
const MachineReasonQuota = "quota"

// MachineDecision is where a run goes, models.ScenarioMachineIncus or
// models.ScenarioMachineLocal, and why when the plan's table alone does not
// say (MachineReasonQuota); Reason is empty otherwise.
type MachineDecision struct {
	Machine, Reason string
}

// ScenarioMachine decides where a run goes. It is the one place for the
// rule; RunMachine reads its inputs.
func ScenarioMachine(ctx MachineContext) (MachineDecision, error) {
	if !wantsLocal(ctx) {
		// Where the run would go with a paid plan, for the refusals that
		// come first (RunMachine's desktop).
		if ctx.PlanSetting == paymentModels.LocalMachinesBrowserOnly && !ctx.ServerTrial {
			return MachineDecision{Machine: models.ScenarioMachineIncus}, ErrNeedsPaidPlan
		}
		return MachineDecision{Machine: models.ScenarioMachineIncus}, nil
	}
	if refusal := localRefusal(ctx); refusal != nil {
		if ctx.ScenarioMachine == models.ScenarioMachineByAccount {
			return byAccountFallback(ctx, refusal)
		}
		return MachineDecision{}, refusal
	}
	decision := MachineDecision{Machine: models.ScenarioMachineLocal}
	if budgetDecides(ctx) {
		decision.Reason = MachineReasonQuota
	}
	return decision, nil
}

// Where a run goes when the learner's browser cannot run its machine
// (BrowserFallback): a container, or nowhere, the run is refused.
const (
	BrowserFallbackServer = "server"
	BrowserFallbackNone   = "none"
)

// BrowserFallback is where a run goes when the learner's browser cannot run
// its machine: the one rule for the decision (byAccountFallback) and the
// card, which tells the learner before they launch.
func BrowserFallback(ctx MachineContext) string {
	if ctx.ScenarioMachine == models.ScenarioMachineByAccount && ctx.PlanSetting != paymentModels.LocalMachinesBrowserOnly {
		return BrowserFallbackServer
	}
	return BrowserFallbackNone
}

// byAccountFallback is where a By account run goes when it cannot run in the
// browser (refusal). It accepts either machine, so it gets the container,
// unless the plan gives none (LocalMachinesBrowserOnly): then it is refused,
// offering what would run it. Another device or a paid plan lifts the
// requesting browser's own refusal; the organization's rule stays its own
// refusal; a paid plan, whose server runs it, lifts any other (a lab beyond
// any browser, what the learner could fake in a browser: an exam, crash
// traps), so a new refusal of that kind is covered without being named here.
func byAccountFallback(ctx MachineContext, refusal error) (MachineDecision, error) {
	if BrowserFallback(ctx) == BrowserFallbackServer {
		return MachineDecision{Machine: models.ScenarioMachineIncus}, nil
	}
	if errors.Is(refusal, ErrLocalMachineUnavailable) {
		return MachineDecision{}, ErrNeedsPaidPlanOrDevice
	}
	if errors.Is(refusal, ErrServerRunsRequired) {
		return MachineDecision{}, refusal
	}
	// With where a paid plan runs it, as ScenarioMachine's own ErrNeedsPaidPlan
	// (RunMachine's desktop check reads it).
	return MachineDecision{Machine: models.ScenarioMachineIncus}, ErrNeedsPaidPlan
}

// localRefusal says why a run that would go local cannot, nil when it can.
func localRefusal(ctx MachineContext) error {
	if ctx.BrowserRefusal != "" {
		return BrowserRefusalError(ctx.BrowserRefusal)
	}
	if ctx.Exam {
		return ErrExamNeedsServer
	}
	if ctx.CrashTraps {
		return ErrScenarioNeedsContainer
	}
	if ctx.ServersRequired {
		return ErrServerRunsRequired
	}
	if ctx.LocalMachineUnavailable != "" {
		return ErrLocalMachineUnavailable
	}
	return nil
}

// wantsLocal is the plan's table, behind the platform switch. A class or
// organization assignment keeps a By account scenario on Incus, where it can be
// supervised, unless the plan has no server to give; a Local scenario stays
// local wherever it comes from.
func wantsLocal(ctx MachineContext) bool {
	if !ctx.SwitchOn || !models.MachineMayRunLocally(ctx.ScenarioMachine) {
		return false
	}
	switch ctx.ScenarioMachine {
	case models.ScenarioMachineLocal:
		return ctx.PlanSetting == paymentModels.LocalMachinesAllowed ||
			ctx.PlanSetting == paymentModels.LocalMachinesByAccountDefault ||
			ctx.PlanSetting == paymentModels.LocalMachinesBrowserOnly
	case models.ScenarioMachineByAccount:
		return ctx.PlanSetting == paymentModels.LocalMachinesBrowserOnly ||
			(!ctx.Assigned && ctx.PlanSetting == paymentModels.LocalMachinesByAccountDefault) ||
			(budgetDecides(ctx) && ctx.ContainerFull)
	}
	return false
}

// budgetDecides: a By account run on an Allowed plan, outside any assignment,
// goes to a container while one fits the learner's budget, and to the
// browser when none does (plan rule 3, 2026-11-28).
func budgetDecides(ctx MachineContext) bool {
	return ctx.SwitchOn && ctx.ScenarioMachine == models.ScenarioMachineByAccount && !ctx.Assigned &&
		ctx.PlanSetting == paymentModels.LocalMachinesAllowed
}

// BrowserRefusalError is the launch's error for a LabNetwork.RefusedBy key.
func BrowserRefusalError(reasonKey string) error {
	switch reasonKey {
	case models.LocalLabRunOverLimits:
		return ErrLabRunNeedsContainers
	case models.LocalLabRunNeedsServer:
		return ErrMachineNeedsServer
	case models.LocalLabRunNoImage:
		return ErrNoBrowserImage
	}
	return nil
}

// RunRequest is what a new run brings to the machine decision.
type RunRequest struct {
	// Plan is the learner's plan; nil: no plan, so off.
	Plan *paymentModels.SubscriptionPlan
	// Assigned: a class or organization assignment brought the run.
	Assigned bool
	// LocalUnavailable is why the learner's browser cannot run a machine;
	// "" when it can, or when no browser asks.
	LocalUnavailable string
	// ContainerFits says whether a container of the run fits the learner's
	// budget. Asked only when that decides the machine; nil reads as fits.
	ContainerFits func() (bool, error)
	// UserID is the learner and OrgID the organization the run is launched
	// in, nil for none: an organization of theirs may require servers.
	UserID string
	OrgID  *uuid.UUID
}

// RunMachine decides where a new run of scenario goes, and refuses one that
// needs its desktop where none shows. A run keeps its machine until it ends:
// this is for new runs only.
func (sw MachineSwitches) RunMachine(db *gorm.DB, scenario *models.Scenario, req RunRequest) (MachineDecision, error) {
	if _, err := scenario.Template(); err != nil {
		return MachineDecision{}, err
	}
	ctx := sw.runContext(scenario, req)
	if budgetDecides(ctx) && req.ContainerFits != nil {
		fits, err := req.ContainerFits()
		if err != nil {
			return MachineDecision{}, err
		}
		ctx.ContainerFull = !fits
	}
	if wantsLocal(ctx) {
		exams, err := ExamScenarios(db, []uuid.UUID{scenario.ID})
		if err != nil {
			return MachineDecision{}, err
		}
		ctx.Exam = exams[scenario.ID]
		if ctx.ServersRequired, err = serverRunsRequired(db, req.UserID, req.OrgID, scenario.ID); err != nil {
			return MachineDecision{}, err
		}
	}
	decision, err := ScenarioMachine(ctx)
	// A paid plan's server would not show the desktop either: say so first.
	placed := err == nil || errors.Is(err, ErrNeedsPaidPlan)
	if placed && scenario.NeedsDesktop && len(sw.ShownDesktops(scenario.Machines, decision.Machine)) == 0 {
		return MachineDecision{}, ErrScenarioNeedsDesktop
	}
	return decision, err
}

// RunBrowserFallback is BrowserFallback for a new run of scenario, judged
// from the context RunMachine decides with: what the card shows.
func (sw MachineSwitches) RunBrowserFallback(scenario *models.Scenario, req RunRequest) string {
	return BrowserFallback(sw.runContext(scenario, req))
}

// runContext is the MachineContext of a new run of scenario, as far as the
// scenario and the request tell it; RunMachine reads the database for the rest
// only when the run would go to the browser.
func (sw MachineSwitches) runContext(scenario *models.Scenario, req RunRequest) MachineContext {
	network := models.LabNetwork{Machines: scenario.Machines, Switches: scenario.Switches, Cables: scenario.Cables}
	ctx := MachineContext{
		SwitchOn:        sw.Local,
		ScenarioMachine: scenario.Machine,
		Assigned:        req.Assigned,
		CrashTraps:      scenario.CrashTraps,
		ServerTrial:     scenario.ServerTrial,
		BrowserRefusal:  network.RefusedBy(terminalModels.BrowserCapabilities()),

		LocalMachineUnavailable: req.LocalUnavailable,
	}
	if req.Plan != nil {
		ctx.PlanSetting = req.Plan.LocalMachines
	}
	return ctx
}

// MachineOfTerminal is where a run on terminalSessionID runs: the host that
// created the session named it.
func MachineOfTerminal(terminalSessionID string) string {
	return terminalServices.RuntimeOfSession(terminalSessionID)
}

// serverRunsRequired is whether an organization that requires server runs
// (Organization.RequireServerRuns) holds userID's run of scenarioID: the one
// it is launched in (orgID), or one whose assignment of the scenario reaches
// them (AssignmentsReachingUser), org-wide or through a class of it.
func serverRunsRequired(db *gorm.DB, userID string, orgID *uuid.UUID, scenarioID uuid.UUID) (bool, error) {
	orgIDs, err := organizationsAssigningTo(db, userID, scenarioID)
	if err != nil {
		return false, err
	}
	if orgID != nil {
		orgIDs = append(orgIDs, *orgID)
	}
	if len(orgIDs) == 0 {
		return false, nil
	}
	var n int64
	err = db.Table("organizations").Where("id IN ? AND require_server_runs = ? AND deleted_at IS NULL", orgIDs, true).Count(&n).Error
	return n > 0, err
}

// organizationsAssigningTo are the organizations whose active assignment of
// scenarioID reaches userID: the class's for a class assignment.
func organizationsAssigningTo(db *gorm.DB, userID string, scenarioID uuid.UUID) ([]uuid.UUID, error) {
	reaching, err := AssignmentsReachingUser(db, userID)
	if err != nil || reaching == nil {
		return nil, err
	}
	var orgIDs []uuid.UUID
	err = db.Model(&models.ScenarioAssignment{}).
		Joins("LEFT JOIN class_groups ON class_groups.id = scenario_assignments.group_id").
		Where("scenario_assignments.scenario_id = ? AND scenario_assignments.is_active = true", scenarioID).
		Scopes(reaching).
		Pluck("COALESCE(class_groups.organization_id, scenario_assignments.organization_id)", &orgIDs).Error
	return orgIDs, err
}

// RunOnLearnersDevice is whether run's machines run on the learner's device
// (Capabilities.NeedsDeviceFit), which may not carry them.
func RunOnLearnersDevice(run *models.ScenarioSession) bool {
	return terminalModels.RuntimeCapabilities(run.Machine, false).NeedsDeviceFit
}

// MayContinueOnServers is whether run of lab may go on on the servers in the
// same attempt (continue-on-servers): its world may be built again, it runs
// on the learner's device, and the lab may run on a server. The launch's own
// refusals (access, plan, budget) still apply when it moves.
func MayContinueOnServers(run *models.ScenarioSession, lab *models.Scenario) bool {
	return Reprovisionable(run.Status) && RunOnLearnersDevice(run) && models.MachineMayRunOnServers(lab.Machine)
}
