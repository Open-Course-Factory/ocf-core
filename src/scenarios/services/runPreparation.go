package services

import (
	"errors"
	"log/slog"
	"slices"
	"time"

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
	preparation.UsualSeconds, err = usualBuildSeconds(db, session)
	return preparation, err
}

// usualBuildSeconds is the median time of the latest builds of session's lab
// on the same runtime; nil without any.
func usualBuildSeconds(db *gorm.DB, session *models.ScenarioSession) (*int, error) {
	var seconds []int
	if err := db.Model(&models.ScenarioSession{}).
		Where("scenario_id = ? AND machine = ? AND build_seconds > 0", session.ScenarioID, session.Machine).
		Order("created_at DESC").Limit(usualBuildRuns).Pluck("build_seconds", &seconds).Error; err != nil || len(seconds) == 0 {
		return nil, err
	}
	slices.Sort(seconds)
	return &seconds[len(seconds)/2], nil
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
