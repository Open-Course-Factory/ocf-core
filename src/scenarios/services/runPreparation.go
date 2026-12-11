package services

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// usualBuildRuns is how many of a lab's latest builds give its usual time.
const usualBuildRuns = 20

// RunPreparationOf is what the platform is doing on each machine of session's
// run while it is launched or rebuilt, and once its launch has failed; nil at
// any other time, a later step's own preparation included.
func RunPreparationOf(db *gorm.DB, session *models.ScenarioSession) (*dto.RunPreparation, error) {
	building := session.BuildSeconds == nil || session.RebuildFromTerminalID != nil
	if session.TerminalSessionID == nil || !building || (session.Status != statusProvisioning && session.Status != statusSetupFailed) {
		return nil, nil
	}
	sessionIDs, err := terminalModels.RunSessionIDs(db, *session.TerminalSessionID)
	if err != nil {
		return nil, err
	}
	var terminals []terminalModels.Terminal
	if err := db.Select("session_id", "lab_machine", "build_state", "created_at").
		Where("session_id IN ?", sessionIDs).Order("lab_machine").Find(&terminals).Error; err != nil {
		return nil, err
	}
	// The main machine, the run's own terminal, first.
	slices.SortStableFunc(terminals, func(a, b terminalModels.Terminal) int {
		switch *session.TerminalSessionID {
		case a.SessionID:
			return -1
		case b.SessionID:
			return 1
		}
		return 0
	})
	preparation := &dto.RunPreparation{Machines: make([]dto.PreparedMachine, 0, len(terminals))}
	for _, terminal := range terminals {
		preparation.Machines = append(preparation.Machines, dto.PreparedMachine{
			Name: terminal.LabMachine, TerminalSessionID: terminal.SessionID, State: terminal.BuildState})
	}
	if len(terminals) > 0 {
		preparation.ElapsedSeconds = max(0, int(time.Since(terminals[0].CreatedAt).Seconds()))
	}
	usual, err := usualBuildSeconds(db, []uuid.UUID{session.ScenarioID})
	preparation.UsualSeconds = usual[labRuntime{session.ScenarioID, session.Machine}]
	return preparation, err
}

// LaunchPreparations reads the usual times of labs once, and returns what says
// what a launch of one of them on a runtime would prepare: its machines, its
// switches and that time. The labs' machines and switches must be loaded.
func LaunchPreparations(db *gorm.DB, labs []models.Scenario) (func(lab models.Scenario, runtime string) *dto.RunPreparation, error) {
	labIDs := make([]uuid.UUID, 0, len(labs))
	for _, lab := range labs {
		labIDs = append(labIDs, lab.ID)
	}
	usual, err := usualBuildSeconds(db, labIDs)
	return func(lab models.Scenario, runtime string) *dto.RunPreparation {
		showsDesktops := terminalModels.RuntimeCapabilities(runtime, IsLabRun(&lab)).DesktopConsole != ""
		preparation := &dto.RunPreparation{UsualSeconds: usual[labRuntime{lab.ID, runtime}]}
		machines := slices.Clone(lab.Machines)
		slices.SortFunc(machines, func(a, b models.ScenarioMachine) int { return a.Order - b.Order })
		for _, machine := range machines {
			prepared := dto.PreparedMachine{Name: machine.Name, Order: machine.Order,
				Desktop: showsDesktops && machine.MachineTemplate != nil && machine.MachineTemplate.NeedsDesktop()}
			if !IsLabRun(&lab) {
				prepared.Name = RunHostname(&lab)
			}
			preparation.Machines = append(preparation.Machines, prepared)
		}
		for _, sw := range lab.Switches {
			if sw.Kind != models.SwitchKindInternet {
				preparation.Switches = append(preparation.Switches, sw.Name)
			}
		}
		return preparation
	}, err
}

// labRuntime is a lab on one runtime: a build takes another time elsewhere.
type labRuntime struct {
	labID   uuid.UUID
	runtime string
}

// usualBuildSeconds is the median time of the latest builds of each of labIDs,
// on each runtime it ran on; a lab without any has none.
func usualBuildSeconds(db *gorm.DB, labIDs []uuid.UUID) (map[labRuntime]*int, error) {
	latest := db.Model(&models.ScenarioSession{}).
		Select("scenario_id, machine, build_seconds, ROW_NUMBER() OVER (PARTITION BY scenario_id, machine ORDER BY created_at DESC) AS latest").
		Where("scenario_id IN ? AND build_seconds > 0", labIDs)
	var builds []struct {
		ScenarioID   uuid.UUID
		Machine      string
		BuildSeconds int
	}
	if err := db.Table("(?) AS builds", latest).Where("latest <= ?", usualBuildRuns).
		Order("build_seconds").Find(&builds).Error; err != nil {
		return nil, fmt.Errorf("read the labs' build times: %w", err)
	}
	seconds := map[labRuntime][]int{}
	for _, build := range builds {
		key := labRuntime{build.ScenarioID, build.Machine}
		seconds[key] = append(seconds[key], build.BuildSeconds)
	}
	usual := make(map[labRuntime]*int, len(seconds))
	for key, sorted := range seconds {
		usual[key] = &sorted[len(sorted)/2]
	}
	return usual, nil
}

// buildSeconds is how long the run on terminalID has been built, its
// machines' creation included: on a server, that is most of it.
func (s *ScenarioSessionService) buildSeconds(terminalID string, started time.Time) int {
	var terminal terminalModels.Terminal
	if err := s.db.Select("created_at").Where("session_id = ?", terminalID).First(&terminal).Error; err == nil {
		started = terminal.CreatedAt
	}
	return int(time.Since(started).Seconds())
}

// reportMachine records what the build is doing on terminalID's machine, for
// the learner who waits. Best effort: the build goes on without it.
func (s *ScenarioSessionService) reportMachine(terminalID, state string) {
	if err := s.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", terminalID).
		UpdateColumn("build_state", state).Error; err != nil {
		slog.Warn("could not record a machine's build state", "terminal_session_id", terminalID, "state", state, "err", err)
	}
}

// reportMachineBuilt records that nothing is left to do on terminalID's
// machine, and whether a template build brought it.
func (s *ScenarioSessionService) reportMachineBuilt(terminalID string) {
	state := terminalModels.BuildStateReady
	if s.templateBuildCopiedInto(terminalID) != "" {
		state = terminalModels.BuildStateCopied
	}
	s.reportMachine(terminalID, state)
}

// reportMachineFailed records that a script failed on terminalID's machine. A
// machine whose tab went away is not one: it comes back, and is built again
// (buildWorldOnMachine).
func (s *ScenarioSessionService) reportMachineFailed(terminalID string, err error) {
	if !errors.Is(err, ErrNoMachineAgent) {
		s.reportMachine(terminalID, terminalModels.BuildStateFailed)
	}
}

// stepScriptsRunOn says whether job runs a step's script on terminalID's
// machine, after the machines' setups.
func (s *ScenarioSessionService) stepScriptsRunOn(job buildJob, terminalID string) bool {
	return slices.ContainsFunc(job.scenario.Steps, func(step models.ScenarioStep) bool {
		if step.Order > job.throughOrder || step.BackgroundScript == "" {
			return false
		}
		runsOn, err := s.stepTerminal(job.terminalID, &step)
		return err == nil && runsOn == terminalID
	})
}
