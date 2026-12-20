package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"soli/formations/src/observability"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

// FlagServiceInterface defines what ScenarioSessionService needs from FlagService
type FlagServiceInterface interface {
	GenerateFlags(scenario *models.Scenario, sessionID uuid.UUID, userID string) []models.ScenarioFlag
	ValidateFlag(expected string, submitted string) bool
}

// VerificationServiceInterface defines what ScenarioSessionService needs from VerificationService
type VerificationServiceInterface interface {
	VerifyStep(terminalSessionID string, step *models.ScenarioStep) (passed bool, output string, err error)
	PushFile(sessionID string, targetPath string, content string, mode string) error
	// WriteToConsole types text into the learner's live shell. Distinct from
	// ExecInContainer: that runs in a separate process, this runs in the shell
	// the learner is watching, which is what a foreground script requires.
	WriteToConsole(sessionID string, text string) error
	ExecInContainer(sessionID string, command []string, env map[string]string, timeout int) (exitCode int, stdout string, stderr string, err error)
}

// defaultAllowedFlagPaths is the fallback list of allowed path prefixes for flag deployment
// when a scenario does not define its own AllowedFlagPaths.
var defaultAllowedFlagPaths = []string{"/tmp/", "/home/", "/var/", "/opt/", "/World/"}

// parseAllowedFlagPaths splits a comma-separated string of path prefixes into a slice.
// Each prefix is trimmed of whitespace. Empty entries are ignored.
func parseAllowedFlagPaths(raw string) []string {
	parts := strings.Split(raw, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return slices.DeleteFunc(parts, func(p string) bool { return p == "" })
}

// isFlagPathAllowed checks whether flagPath starts with any of the allowed prefixes.
func isFlagPathAllowed(flagPath string, allowedPrefixes []string) bool {
	return slices.ContainsFunc(allowedPrefixes, func(prefix string) bool { return strings.HasPrefix(flagPath, prefix) })
}

// FindStepByOrder returns the step whose Order matches, or nil. Step orders are
// data-driven (0- or 1-based depending on the authoring path), so every lookup
// goes through the Order field rather than through slice indexing.
func FindStepByOrder(steps []models.ScenarioStep, order int) *models.ScenarioStep {
	if i := slices.IndexFunc(steps, func(s models.ScenarioStep) bool { return s.Order == order }); i >= 0 {
		return &steps[i]
	}
	return nil
}

// findFlagByStepOrder returns the flag generated for a given step, or nil when
// the step has none.
func findFlagByStepOrder(flags []models.ScenarioFlag, order int) *models.ScenarioFlag {
	if i := slices.IndexFunc(flags, func(f models.ScenarioFlag) bool { return f.StepOrder == order }); i >= 0 {
		return &flags[i]
	}
	return nil
}

// Session status vocabulary for the provisioning lifecycle. Declared together
// because the answers to "may the learner act", "may this be reprovisioned" and
// "may setup start" were each written out by hand at their call site and had
// already drifted: one accepted a status the others rejected, and the
// difference was invisible until an action was silently refused.
//
// The wider status set ("abandoned", "expired", …) still travels as literals
// elsewhere in the package; these are the ones this engine decides on.
const (
	statusActive       = "active"
	statusInProgress   = "in_progress"
	statusProvisioning = "provisioning"
	statusSetupFailed  = "setup_failed"
	statusCompleted    = "completed"
)

// Provisioning phases the build reports while a run is "provisioning".
const (
	// provisioningPhaseStepSetup: a step's background script is running.
	provisioningPhaseStepSetup = "step_setup"
	// provisioningPhaseReplay: the run's environment is being rebuilt at its
	// current step (ResumeModeRebuild).
	provisioningPhaseReplay = "replay"
)

// reprovisionableStatuses are the states from which re-running a step's setup
// makes sense: a run in progress, or one whose setup already failed. A session
// already provisioning has a goroutine on the job; a completed or abandoned one
// has no run to repair.
var reprovisionableStatuses = []string{statusActive, statusInProgress, statusSetupFailed}

// Reprovisionable is whether a run in status may have its world built again,
// a step's or the whole of it on a new terminal (reprovisionableStatuses).
func Reprovisionable(status string) bool {
	return slices.Contains(reprovisionableStatuses, status)
}

// ErrSessionNotActive marks a learner action rejected because the session is
// not in a state that accepts it. Controllers match on it to answer 409 rather
// than a generic failure, so the frontend can retry instead of giving up.
var ErrSessionNotActive = errors.New("session is not active")

// ErrActiveSessionExists is returned when the learner already has a run of this
// scenario that is still usable. It is a conflict the caller can act on — resume
// the existing run — not a failure, so it must not reach the client as a 500:
// an opaque server error reads as "the scenario is broken" and sends the learner
// back to relaunch, which fails again for the same reason.
var ErrActiveSessionExists = errors.New("active session already exists for this scenario")

// ErrVerifyFlagStep and ErrVerifyQuizStep reject /verify on a step answered
// through its own endpoint: the caller's mistake, answered 400, not a failure.
var (
	ErrVerifyFlagStep = errors.New("this step requires flag submission via /submit-flag, not /verify")
	ErrVerifyQuizStep = errors.New("this step requires quiz submission via /submit-quiz, not /verify")
)

// sqliteActiveSessionUniqueViolation is how SQLite (the test database) reports
// models.UniqueActiveSessionIndex refusing an insert: it names the columns,
// not the index.
const sqliteActiveSessionUniqueViolation = "UNIQUE constraint failed: scenario_sessions.user_id, scenario_sessions.scenario_id"

// isActiveSessionUniqueViolation reports whether err is the unique index on
// open runs refusing a second one — a concurrent launch that won the race.
func isActiveSessionUniqueViolation(err error) bool {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		return pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == models.UniqueActiveSessionIndex
	}
	return strings.HasSuffix(err.Error(), sqliteActiveSessionUniqueViolation)
}

// pgUniqueViolation is PostgreSQL's SQLSTATE for unique_violation.
const pgUniqueViolation = "23505"

// RequireActiveSession is the single owner of "may the learner act on this
// session right now". Provisioning is the case that matters: step setup can now
// run mid-scenario, so a second browser tab could otherwise submit against a
// container being rebuilt under it.
// in_progress is accepted alongside active: it is the historical name for a
// running session and still appears on rows created before the rename, so
// rejecting it would lock those learners out of verify and submit entirely.
func RequireActiveSession(session *models.ScenarioSession) error {
	if session.Status == statusActive || session.Status == statusInProgress {
		return nil
	}
	if session.Status == statusProvisioning {
		return fmt.Errorf("%w: the environment for this step is still being prepared", ErrSessionNotActive)
	}
	return fmt.Errorf("%w: session is %s", ErrSessionNotActive, session.Status)
}

// RequireRunningMachines allows what a learner does to a run's machines
// themselves, such as rewiring a cable: on an active run, and on a completed
// one, whose machines keep running so the learner can go on experimenting.
// The steps' own actions keep RequireActiveSession.
func RequireRunningMachines(session *models.ScenarioSession) error {
	if session.Status == statusCompleted {
		return nil
	}
	return RequireActiveSession(session)
}

// TerminalStopFunc is a callback to stop a terminal session (injected from controller layer)
type TerminalStopFunc func(terminalSessionID string) error

// TerminalDeleteFunc is a callback to delete a terminal session and its
// container (injected from the controller layer).
type TerminalDeleteFunc func(terminalSessionID string) error

// TerminalBuildCompleteFunc is a callback that ends a session's provisioning
// window, removing the features it held only to be built (injected from the
// controller layer, same reason as TerminalStopFunc: no import cycle).
type TerminalBuildCompleteFunc func(terminalSessionID string) error

// TerminalClockRestartFunc gives a running terminal, and every machine of its
// lab run, its plan's whole duration again from now (injected from the
// controller layer, same reason as TerminalStopFunc).
type TerminalClockRestartFunc func(terminalSessionID string) error

// ScenarioSessionService manages the lifecycle of a student's scenario session
type ScenarioSessionService struct {
	db                  *gorm.DB
	flagService         FlagServiceInterface
	verificationService VerificationServiceInterface
	stopTerminal        TerminalStopFunc
	deleteTerminal      TerminalDeleteFunc
	buildComplete       TerminalBuildCompleteFunc
	// buildCompleteRetryDelays are the waits before each new try of a
	// buildComplete that failed (finishBuild).
	buildCompleteRetryDelays []time.Duration
	restartClock             TerminalClockRestartFunc
}

// defaultBuildCompleteRetryDelays: tt-backend answers a build-complete it
// could not finish with a 500 and expects a retry.
var defaultBuildCompleteRetryDelays = []time.Duration{time.Second, 3 * time.Second, 10 * time.Second}

// NewScenarioSessionService creates a new session service with its dependencies
func NewScenarioSessionService(db *gorm.DB, flagService FlagServiceInterface, verificationService VerificationServiceInterface) *ScenarioSessionService {
	return &ScenarioSessionService{
		db:                       db,
		flagService:              flagService,
		verificationService:      verificationService,
		buildCompleteRetryDelays: defaultBuildCompleteRetryDelays,
	}
}

// SetBuildCompleteRetryDelays sets the waits before each retry of a failed
// build-complete.
func (s *ScenarioSessionService) SetBuildCompleteRetryDelays(delays []time.Duration) {
	s.buildCompleteRetryDelays = delays
}

// SetTerminalStopFunc sets the callback used to stop terminal sessions on failure
func (s *ScenarioSessionService) SetTerminalStopFunc(fn TerminalStopFunc) {
	s.stopTerminal = fn
}

// SetTerminalDeleteFunc sets the callback used to delete a terminal when the
// run is done with it (tryDeleteTerminal).
func (s *ScenarioSessionService) SetTerminalDeleteFunc(fn TerminalDeleteFunc) {
	s.deleteTerminal = fn
}

// SetTerminalBuildCompleteFunc sets the callback that takes away the features a
// container held only while it was being provisioned.
func (s *ScenarioSessionService) SetTerminalBuildCompleteFunc(fn TerminalBuildCompleteFunc) {
	s.buildComplete = fn
}

// SetTerminalClockRestartFunc sets the callback that restarts a prepared run's
// machines' expiry when its learner opens it (StartPreparedRunClock).
func (s *ScenarioSessionService) SetTerminalClockRestartFunc(fn TerminalClockRestartFunc) {
	s.restartClock = fn
}

// finishBuild closes the provisioning window, taking back any feature the
// container was given only to be built, on every machine of the run. It
// returns the error of a window that stays open after every retry; the caller
// decides what becomes of the run (finishBuildOrFail, or a rebuild's abort).
//
// Called on every exit from setup — success, setup failure, or panic — because
// the container outlives a failed setup: the learner sees an error state and
// the row is torn down later, and until then a NIC nobody intended is still
// attached. A scenario that declared no build features costs one call that
// removes nothing.
func (s *ScenarioSessionService) finishBuild(terminalSessionID string) error {
	if s.buildComplete == nil || terminalSessionID == "" {
		return nil
	}
	for _, terminal := range s.runTerminals(terminalSessionID) {
		if err := s.closeBuildWindow(terminal); err != nil {
			return fmt.Errorf("build window of %s left open: %w", terminal, err)
		}
	}
	return nil
}

// finishBuildOrFail is finishBuild failing closed: a window that stays open
// fails the run and deletes its machine, which would otherwise keep, say, the
// internet its setup needed on a plan or in an exam that gives none. It
// reports whether the window closed.
func (s *ScenarioSessionService) finishBuildOrFail(sessionID uuid.UUID, terminalSessionID string) bool {
	err := s.finishBuild(terminalSessionID)
	if err == nil {
		return true
	}
	slog.Error("scenario build window left open: the run fails and its machine is deleted",
		"session_id", sessionID, "terminal_session_id", terminalSessionID, "err", err)
	s.failRunWithOpenBuildWindow(sessionID, terminalSessionID)
	return false
}

// closeBuildWindow calls buildComplete on terminal, again after each of the
// retry delays while it fails, unless the refusal is final
// (ErrBuildCompleteRefused); the last error when every try failed.
func (s *ScenarioSessionService) closeBuildWindow(terminal string) error {
	err := s.buildComplete(terminal)
	for _, delay := range s.buildCompleteRetryDelays {
		if err == nil || errors.Is(err, terminalServices.ErrBuildCompleteRefused) {
			return err
		}
		time.Sleep(delay)
		err = s.buildComplete(terminal)
	}
	return err
}

// failRunWithOpenBuildWindow marks the run failed, built or still building,
// and deletes its machine: a failed run is never resumed, so nothing of it is
// kept. A test boot (no run) only loses its machine.
func (s *ScenarioSessionService) failRunWithOpenBuildWindow(sessionID uuid.UUID, terminalSessionID string) {
	if sessionID != uuid.Nil {
		s.db.Model(&models.ScenarioSession{}).
			Where("id = ? AND status IN ?", sessionID, []string{statusProvisioning, statusActive}).
			Updates(map[string]any{"status": statusSetupFailed, "provisioning_phase": ""})
	}
	s.tryDeleteTerminal(terminalSessionID, sessionID)
}

// tryStopTerminal stops the linked terminal session (best-effort, logs on failure)
func (s *ScenarioSessionService) tryStopTerminal(terminalSessionID string, sessionID uuid.UUID) {
	if s.stopTerminal == nil || terminalSessionID == "" {
		return
	}
	if err := s.stopTerminal(terminalSessionID); err != nil {
		observability.Metrics.TerminalStopOnCleanupFailure.Add(1)
		slog.Error("failed to stop terminal — container may be orphaned", "terminal_session_id", terminalSessionID, "session_id", sessionID, "err", err)
	}
}

// StartScenario creates a new scenario session for a student.
// It creates the session, step progress records, generates flags, and returns session info.
// assertLocaleLaunchable refuses a locale the scenario does not fully cover.
// The empty locale — every session that predates this feature — is always
// allowed and means the scenario's own content.
func (s *ScenarioSessionService) assertLocaleLaunchable(scenarioID uuid.UUID, locale string) error {
	if locale == "" {
		return nil
	}
	launchable, err := LaunchableLocales(s.db, scenarioID)
	if err != nil {
		return fmt.Errorf("failed to resolve available languages: %w", err)
	}
	if slices.Contains(launchable, locale) {
		return nil
	}
	return fmt.Errorf("this scenario is not available in %q", locale)
}

func (s *ScenarioSessionService) StartScenario(userID string, scenarioID uuid.UUID, terminalSessionID string, locale string) (*models.ScenarioSession, error) {
	if err := RefuseIfExamLocked(s.db, userID, scenarioID); err != nil {
		return nil, err
	}
	scenario, err := s.loadScenarioWithSteps(scenarioID)
	if err != nil {
		return nil, err
	}
	// Start on the first step's actual Order, not a hardcoded 0.
	// Editor-created scenarios use 1-based ordering; legacy seeded ones may
	// use 0-based. Either way, GetCurrentStep looks up the step whose Order
	// matches CurrentStep, so seed it from data.
	return s.startRun(userID, scenario, terminalSessionID, locale, scenario.Steps[0].Order, false)
}

// loadScenarioWithSteps loads a scenario and its steps in order, refusing one
// with no step to start on.
func (s *ScenarioSessionService) loadScenarioWithSteps(scenarioID uuid.UUID) (*models.Scenario, error) {
	var scenario models.Scenario
	if err := s.db.Preload("Machines.MachineTemplate").Preload("Steps", func(db *gorm.DB) *gorm.DB {
		return db.Order("\"order\" ASC")
	}).First(&scenario, "id = ?", scenarioID).Error; err != nil {
		return nil, fmt.Errorf("scenario not found: %w", err)
	}
	if len(scenario.Steps) == 0 {
		return nil, fmt.Errorf("scenario has no steps")
	}
	if _, err := scenario.Template(); err != nil {
		return nil, err
	}
	return &scenario, nil
}

// startRun creates a run of the scenario on the step whose Order is
// startOrder: the steps before it read as completed, the ones after it as
// locked, and the container is built through it, as a learner arriving there
// would find it. A preview run is one from its first write, so nothing that
// reads the run while it builds can take it for a learner's.
func (s *ScenarioSessionService) startRun(userID string, scenario *models.Scenario, terminalSessionID string, locale string, startOrder int, isPreview bool) (*models.ScenarioSession, error) {
	scenarioID := scenario.ID

	// A language the scenario cannot actually deliver is refused rather than
	// quietly downgraded. A learner who asked for French and silently got
	// English would read correct text describing the wrong world — the failure
	// looks like a broken scenario, not like a missing translation.
	if err := s.assertLocaleLaunchable(scenarioID, locale); err != nil {
		return nil, err
	}
	if FindStepByOrder(scenario.Steps, startOrder) == nil {
		return nil, fmt.Errorf("scenario has no step %d", startOrder)
	}

	now := time.Now()
	session := &models.ScenarioSession{
		ScenarioID:        scenarioID,
		UserID:            userID,
		TerminalSessionID: &terminalSessionID,
		Machine:           MachineOfTerminal(terminalSessionID),
		SelfReported:      terminalModels.SessionCapabilities(terminalSessionID).LearnerOwnsMachine,
		CurrentStep:       startOrder,
		Status:            "active",
		StartedAt:         now,
		Locale:            locale,
		IsPreview:         isPreview,
	}

	var zombie []models.ScenarioSession
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// Check if the terminal already has any scenario bound (permanent binding)
		// Only enforce when a terminal session ID is actually provided
		if terminalSessionID != "" {
			var existingCount int64
			if err := tx.Model(&models.ScenarioSession{}).Where("terminal_session_id = ?", terminalSessionID).Count(&existingCount).Error; err != nil {
				return fmt.Errorf("failed to check terminal binding: %w", err)
			}
			if existingCount > 0 {
				return fmt.Errorf("terminal already has a scenario bound")
			}
		}

		// One rule, evaluated in the transaction so a concurrent launch cannot
		// slip past it. HasResumableRun answers the same question read-only
		// before a terminal is created.
		existingSession, mode, findErr := findExistingSession(tx, userID, scenarioID)
		if findErr != nil {
			return findErr
		}
		if existingSession != nil {
			if mode != ResumeModeNone {
				return ErrActiveSessionExists
			}
			slog.Info("auto-abandoning zombie scenario session",
				"session_id", existingSession.ID,
				"terminal_session_id", existingSession.TerminalSessionID,
				"user_id", userID,
			)
			if err := tx.Model(existingSession).Update("status", "abandoned").Error; err != nil {
				return fmt.Errorf("failed to abandon zombie session: %w", err)
			}
			zombie = []models.ScenarioSession{*existingSession}
		}

		// Create session. A concurrent launch that committed after the check
		// above is caught here by the unique index, and is the same conflict.
		if err := tx.Create(session).Error; err != nil {
			if isActiveSessionUniqueViolation(err) {
				return fmt.Errorf("%w (%v)", ErrActiveSessionExists, err)
			}
			return fmt.Errorf("failed to create session: %w", err)
		}

		// Create step progress for each step
		for _, step := range scenario.Steps {
			progress := models.ScenarioStepProgress{
				SessionID: session.ID,
				StepOrder: step.Order,
				Status:    "locked",
			}
			switch {
			case step.Order < startOrder:
				progress.Status = "completed"
				progress.CompletedAt = &now
			case step.Order == startOrder:
				progress.Status = "active"
			}
			if err := tx.Create(&progress).Error; err != nil {
				return fmt.Errorf("failed to create step progress: %w", err)
			}
		}

		// Every flag step gets its flag. FlagsEnabled is only the import-time
		// default for has_flag: gating on it here left editor-built flag steps
		// with nothing to find.
		if s.flagService != nil {
			if err := ensureFlagSecret(tx, scenario); err != nil {
				return err
			}
			flags := s.flagService.GenerateFlags(scenario, session.ID, userID)
			for i := range flags {
				if err := tx.Create(&flags[i]).Error; err != nil {
					return fmt.Errorf("failed to create flag: %w", err)
				}
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	// After the commit: a setup_failed run's terminal was only stopped and still holds budget.
	ReleaseTerminals(s.db, s.deleteTerminal, zombie)

	// Reload session with associations
	if err := s.db.Preload("StepProgress").Preload("Flags").First(session, "id = ?", session.ID).Error; err != nil {
		return nil, fmt.Errorf("failed to reload session: %w", err)
	}

	if session.TerminalSessionID != nil && s.verificationService != nil {
		slog.Info("StartScenario post-create",
			"session_id", session.ID,
			"terminal_id", *session.TerminalSessionID,
			"crash_traps", scenario.CrashTraps,
			"flags_count", len(session.Flags),
			"steps_count", len(scenario.Steps),
		)

		// For crash_traps scenarios: push /etc/challenge/config.json with all flags
		// BEFORE running the background script (setup.sh reads this file)
		if scenario.CrashTraps && len(session.Flags) > 0 {
			if err := s.deployChallengeConfig(*session.TerminalSessionID, scenario, session, userID); err != nil {
				slog.Error("failed to deploy challenge config", "session_id", session.ID, "err", err)
				return nil, fmt.Errorf("failed to deploy challenge config: %w", err)
			}
		}

		// Build the world for the step the run starts on: vocabulary and
		// scenario setup script first (global env prep), then every step's
		// background script through it.
		job := buildJob{
			sessionID:  session.ID,
			terminalID: *session.TerminalSessionID,
			scenario:   scenario,
			// A copy: the build adopts script-chosen answers into its flags, in
			// the background, while the caller still holds the session.
			flags:        slices.Clone(session.Flags),
			locale:       session.Locale,
			throughOrder: startOrder,
			phase:        provisioningPhaseStepSetup,
		}
		runsScripts := s.buildRunsScripts(job)
		slog.Info("StartScenario build", "session_id", session.ID, "runs_scripts", runsScripts)
		if runsScripts {
			// Set session to provisioning — frontend will poll until active
			s.db.Model(session).Updates(map[string]any{
				"status":             "provisioning",
				"provisioning_phase": "setup_script",
			})
			session.Status = "provisioning"
			session.ProvisioningPhase = "setup_script"

			go s.runLaunchBuild(job)
		} else {
			// Nothing to run: the build is only the flag and the intro banner,
			// so it happens inline and the run stays active. Going through
			// buildWorld all the same keeps one rule for what the starting
			// step gets. Both are best-effort and log their own failures;
			// reprovision-step is the retry.
			_ = s.buildWorld(job)
			s.db.Model(session).Update("build_seconds", 0)
			// Nothing ran, but the container was still created with the
			// build features attached — a scenario can declare them and
			// have no scripts. Close the window here too.
			if !s.finishBuildOrFail(session.ID, *session.TerminalSessionID) {
				session.Status = statusSetupFailed
			}
		}
	}

	return session, nil
}

// PreviewOption configures optional behavior for PreviewScenario.
type PreviewOption func(*previewConfig)

type previewConfig struct {
	// startAtStep is the Order of the step the preview starts on; nil means
	// the first step, as a launch does.
	startAtStep *int
}

// WithStartAtStep starts the preview on the step whose Order is order, built
// as a learner arriving there would find it, rather than on the first step.
func WithStartAtStep(order int) PreviewOption {
	return func(c *previewConfig) {
		c.startAtStep = &order
	}
}

func newPreviewConfig(opts []PreviewOption) *previewConfig {
	cfg := &previewConfig{}
	for _, o := range opts {
		o(cfg)
	}
	return cfg
}

// PreviewScenario creates a preview session for testing a scenario without
// group assignment. Authorization is the caller's: the preview route allows
// whoever may run the scenario (CanRunScenario).
func (s *ScenarioSessionService) PreviewScenario(userID string, scenarioID uuid.UUID, terminalSessionID string, opts ...PreviewOption) (*models.ScenarioSession, error) {
	scenario, err := s.loadScenarioWithSteps(scenarioID)
	if err != nil {
		return nil, err
	}

	startOrder := scenario.Steps[0].Order
	if cfg := newPreviewConfig(opts); cfg.startAtStep != nil {
		startOrder = *cfg.startAtStep
	}

	// Preview runs in the scenario's own language: there is no learner here to
	// have chosen one.
	return s.startRun(userID, scenario, terminalSessionID, "", startOrder, true)
}

// ReplacePreviewRun makes way for a new preview of the scenario by userID: it
// abandons their open preview run, if any, and returns that run's terminal so
// the caller can delete it — every "test from this step" is a new preview,
// and the old one would otherwise hold budget until its TTL.
//
// A run that is not a preview is real progress and is never replaced: a
// resumable one is ErrActiveSessionExists. A zombie is left to startRun, which
// abandons it as a launch does.
func (s *ScenarioSessionService) ReplacePreviewRun(userID string, scenarioID uuid.UUID) (string, error) {
	existing, mode, err := findExistingSession(s.db, userID, scenarioID)
	if err != nil || existing == nil {
		return "", err
	}
	if !existing.IsPreview {
		if mode != ResumeModeNone {
			return "", ErrActiveSessionExists
		}
		return "", nil
	}
	// Not abandonable means it ended in the meantime: its terminal still goes.
	if err := s.AbandonSession(existing.ID); err != nil && !errors.Is(err, ErrSessionNotAbandonable) {
		return "", err
	}
	if existing.TerminalSessionID == nil {
		return "", nil
	}
	return *existing.TerminalSessionID, nil
}

// runLaunchBuild builds the world for the first step asynchronously and
// transitions the session from "provisioning" to "active" once it is built, or
// to "setup_failed" if a script fails.
func (s *ScenarioSessionService) runLaunchBuild(job buildJob) {
	started := time.Now()
	defer s.keepBuildAlive(job.sessionID)()
	// Deferred rather than placed at the end: this function returns from
	// several points — setup failures, an abandoned session, a recovered panic —
	// and every one of them leaves a container still holding the network its
	// setup asked for.
	defer s.finishBuildOrFail(job.sessionID, job.terminalID)

	defer func() {
		if r := recover(); r != nil {
			observability.Metrics.ScenarioSetupPanic.Add(1)
			slog.Error("launch build panic recovered",
				"session_id", job.sessionID,
				"panic", r,
				"stack", string(debug.Stack()))
			// Match the existing error-path updates: gate on status='provisioning'
			// so we don't clobber an abandoned session.
			s.db.Model(&models.ScenarioSession{}).
				Where("id = ? AND status = ?", job.sessionID, "provisioning").
				Updates(map[string]any{
					"status":             "setup_failed",
					"provisioning_phase": "",
				})
			s.tryStopTerminal(job.terminalID, job.sessionID)
		}
	}()

	if err := s.buildWorldOnMachine(job); err != nil {
		if errors.Is(err, errBuildAbandoned) {
			slog.Warn("scenario session setup stopped: row no longer in provisioning (likely abandoned mid-setup)", "session_id", job.sessionID)
			return
		}
		slog.Error("scenario setup failed", "session_id", job.sessionID, "err", err)
		s.db.Model(&models.ScenarioSession{}).
			Where("id = ? AND status = ?", job.sessionID, "provisioning").
			Updates(map[string]any{
				"status":             "setup_failed",
				"provisioning_phase": "",
			})
		observability.Metrics.ScenarioSetupFailed.Add(1)
		s.tryStopTerminal(job.terminalID, job.sessionID)
		return
	}

	// Transition to active — only if still provisioning (not abandoned meanwhile)
	result := s.db.Model(&models.ScenarioSession{}).
		Where("id = ? AND status = ?", job.sessionID, "provisioning").
		Updates(map[string]any{
			"build_seconds":      s.buildSeconds(job.terminalID, started),
			"status":             "active",
			"provisioning_phase": "",
		})
	if result.Error != nil {
		slog.Error("scenario session active-transition failed", "session_id", job.sessionID, "err", result.Error)
		return
	}
	if result.RowsAffected == 0 {
		slog.Warn("scenario session setup complete but row no longer in provisioning (likely abandoned mid-setup)", "session_id", job.sessionID)
		return
	}
	slog.Info("scenario session setup complete", "session_id", job.sessionID)
}

// buildJob is everything buildWorld needs to put a container in the state a
// learner at step throughOrder expects.
type buildJob struct {
	sessionID  uuid.UUID
	terminalID string
	scenario   *models.Scenario
	flags      []models.ScenarioFlag
	locale     string
	// throughOrder is the step the learner will be on: every step up to and
	// including it is built, none after.
	throughOrder int
	// phase is the provisioning_phase reported while the steps' scripts run.
	phase string
}

// errBuildAbandoned stops a build whose run left "provisioning" under it —
// abandoned, most likely. Nobody is waiting for the rest of the world.
var errBuildAbandoned = errors.New("run no longer provisioning")

// buildWorld is the one place that knows how a container becomes a scenario's
// world at a given step: the hostname, the shell prompt, the vocabulary and the scenario's setup script, then
// every step's background script and flag, in order, through throughOrder.
//
// Status transitions and the failure policy are the caller's: this reports the
// first script that failed, or errBuildAbandoned, and changes nothing else on
// the run.
func (s *ScenarioSessionService) buildWorld(job buildJob) error {
	s.writeLocalHostname(job, job.terminalID, RunHostname(job.scenario))
	s.writeShellPrompt(job, job.terminalID, job.scenario.MainTemplate())
	if err := s.runScenarioSetup(job); err != nil {
		return err
	}
	runTerminals := s.runTerminals(job.terminalID)
	for _, terminalID := range runTerminals {
		s.writeQuizAnswers(job.sessionID, terminalID)
	}
	for i := range job.scenario.Steps {
		step := &job.scenario.Steps[i]
		if step.Order > job.throughOrder {
			break
		}
		if err := s.buildStep(job, step); err != nil {
			return err
		}
	}

	for _, terminalID := range runTerminals {
		s.reportMachineBuilt(terminalID)
	}

	// Say so once, loudly, if this scenario wants banners on an image that
	// cannot draw them. The symptom is otherwise just "nothing happens".
	for _, terminalID := range runTerminals {
		s.warnIfEffectsUnsupported(terminalID, job.scenario, job.sessionID)
	}
	return nil
}

// lostMachines are machines a build can lose and get back: one in the
// learner's browser comes back empty when the tab is reloaded.
type lostMachines interface {
	// BuildOn marks terminalID as being built until done is called: a machine
	// lost meanwhile is taken back, not ended.
	BuildOn(terminalID string) (done func())
	// AwaitMachine waits for terminalID's machine to be back.
	AwaitMachine(terminalID string) bool
}

// maxBuildRestarts bounds the builds started over for one run: a tab reloaded
// again and again does not keep a build going.
const maxBuildRestarts = 3

// buildWorldOnMachine is buildWorld, started over on the machine that comes
// back when the learner's tab is reloaded mid-build: a machine in the
// browser comes back empty.
func (s *ScenarioSessionService) buildWorldOnMachine(job buildJob) error {
	machines, ok := s.verificationService.(lostMachines)
	if !ok {
		return s.buildWorld(job)
	}
	defer machines.BuildOn(job.terminalID)()
	err := s.buildWorld(job)
	for restarts := 0; restarts < maxBuildRestarts && errors.Is(err, ErrNoMachineAgent); restarts++ {
		if !machines.AwaitMachine(job.terminalID) {
			return err
		}
		slog.Info("the learner's machine came back empty mid-build: building again", "session_id", job.sessionID)
		err = s.buildWorld(job)
	}
	return err
}

// buildRunsScripts reports whether buildWorld(job) would run anything in the
// container: the vocabulary, the scenario's setup script, or the background
// script of any step it builds. Only such a build is worth taking off the
// request; the rest is a flag and a banner.
//
// A vocabulary that cannot be generated counts as work, so the build that
// meets the same error reports it the way any failed setup is reported.
func (s *ScenarioSessionService) buildRunsScripts(job buildJob) bool {
	if install, err := lexiconInstall(s.db, job.scenario.ID, job.locale); err != nil || install != "" {
		return true
	}
	// A runtime that names its machines only at the build (the browser)
	// runs a command in each: inline, it would hold the request until the
	// learner's tab, which boots after it, answers.
	if !terminalModels.SessionCapabilities(job.terminalID).HostnameAtCreate && RunHostname(job.scenario) != "" {
		return true
	}
	// What the lab adds to a machine runs on a copied one too.
	if slices.ContainsFunc(job.scenario.Machines, func(m models.ScenarioMachine) bool { return m.SetupScript != "" }) {
		return true
	}
	// The main machine's script counts unless the runtime copied the machine
	// from its template's build, for certain; every other machine's counts
	// even then (setUpLabMachine skips it): at worst a build that runs
	// nothing is taken off the request.
	mainIsCopied := s.templateBuildCopiedInto(job.terminalID) != "" && !terminalModels.SessionCapabilities(job.terminalID).ConfirmsBuilds
	if (job.scenario.MainTemplate().SetupScript != "" && !mainIsCopied) || slices.ContainsFunc(job.scenario.Machines, func(m models.ScenarioMachine) bool {
		return m.Order != models.MainMachineOrder && m.MachineTemplate != nil && m.MachineTemplate.SetupScript != ""
	}) {
		return true
	}
	for i := range job.scenario.Steps {
		step := &job.scenario.Steps[i]
		if step.Order <= job.throughOrder && step.BackgroundScript != "" {
			return true
		}
	}
	return false
}

// machineSetupScript is the machine's setup script left to run on the run's
// machine: none when it started from its template's build, where it has run
// already (startedFromBuild). A terminal row that cannot be read counts as a
// plain machine: running the script again beats running a lab without it.
func (s *ScenarioSessionService) machineSetupScript(terminalID string, scenario *models.Scenario) (string, error) {
	fromBuild, err := s.startedFromBuild(terminalID)
	if err != nil || fromBuild {
		return "", err
	}
	return scenario.MainTemplate().SetupScript, nil
}

// templateBuildCopiedInto is the template build terminalID's machine started
// from (Terminal.TemplateBuild), "" for one built from its distribution.
func (s *ScenarioSessionService) templateBuildCopiedInto(terminalID string) string {
	var builds []string
	s.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", terminalID).Pluck("template_build", &builds)
	if len(builds) == 0 {
		return ""
	}
	return builds[0]
}

// scenarioSetupOrder stands for the scenario-level setup script where a step
// order is expected: it comes before every step.
const scenarioSetupOrder = -1

// runScenarioSetup installs the world's vocabulary and runs the scenario-level
// setup script, which prepare the environment before any step does.
func (s *ScenarioSessionService) runScenarioSetup(job buildJob) error {
	// The world's vocabulary goes in before anything that builds the world.
	// Generated here, per session, because the locale is a property of the
	// session: a scenario seeded with one language's lexicon baked in could
	// only ever build that language's world.
	install, err := lexiconInstall(s.db, job.scenario.ID, job.locale)
	if err != nil {
		return fmt.Errorf("cannot build the world's vocabulary: %w", err)
	}
	// Every machine is set up at once: the machines of a lab run are
	// independent until its steps run, which come after.
	var setups setupGroup
	setups.Go(func() error {
		if err := s.setUpMachine(job, job.terminalID, job.scenario, install); err != nil {
			return fmt.Errorf("scenario setup script: %w", err)
		}
		return nil
	})
	setups.Go(func() error { return s.runLabMachineSetups(job, install) })
	return setups.Wait()
}

// stepTerminal is the terminal every action of step acts on in the run whose
// terminal is runTerminalID: the step's machine's (RunMachineTerminal). The
// one place a step's actions find their machine.
func (s *ScenarioSessionService) stepTerminal(runTerminalID string, step *models.ScenarioStep) (string, error) {
	return RunMachineTerminal(s.db, runTerminalID, step.Machine)
}

// runTerminals are the terminals of every machine of the run, its own alone
// when they cannot be read.
func (s *ScenarioSessionService) runTerminals(runTerminalID string) []string {
	terminals, err := terminalModels.RunSessionIDs(s.db, runTerminalID)
	if err != nil {
		return []string{runTerminalID}
	}
	return terminals
}

// stepMachineView is the lab seen from the machine of its step at stepOrder:
// the environment of that step's scripts is its machine's. The lab itself
// for a step on the main machine, or a machine not loaded.
func stepMachineView(lab *models.Scenario, stepOrder int) *models.Scenario {
	step := FindStepByOrder(lab.Steps, stepOrder)
	if step == nil || step.Machine == "" {
		return lab
	}
	for _, machine := range lab.Machines {
		if machine.Name == step.Machine && machine.MachineTemplate != nil {
			view := labMachineView(lab, machine)
			return &view
		}
	}
	return lab
}

// runLabMachineSetups builds each machine of a lab run but the main one, on
// its own terminal, as the main machine is built: its template's shell
// prompt, the vocabulary, then its template's setup script.
func (s *ScenarioSessionService) runLabMachineSetups(job buildJob, install string) error {
	if len(job.scenario.Machines) <= 1 {
		return nil
	}
	terminals, err := RunMachineTerminals(s.db, job.terminalID)
	if err != nil {
		return err
	}
	// The machines are independent: their setups run side by side.
	var setups setupGroup
	setups.SetLimit(labSetupConcurrency)
	machines := slices.SortedFunc(slices.Values(job.scenario.Machines), func(a, b models.ScenarioMachine) int { return a.Order - b.Order })
	for _, machine := range machines {
		if machine.Order == models.MainMachineOrder {
			continue
		}
		terminal, ok := terminals[machine.Name]
		if !ok || machine.MachineTemplate == nil {
			return fmt.Errorf("%w: %s", ErrRunMachineMissing, machine.Name)
		}
		setups.Go(func() error { return s.setUpLabMachine(job, machine, terminal, install) })
	}
	return setups.Wait()
}

// setupGroup runs machine setups side by side. A setup that panics is raised
// again in the goroutine that waits, where the build recovers it as it
// recovers its own: a panic in a setup's goroutine would end the process.
type setupGroup struct {
	errgroup.Group
	once     sync.Once
	panicked any
}

func (g *setupGroup) Go(setup func() error) {
	g.Group.Go(func() error {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("machine setup panicked", "panic", r, "stack", string(debug.Stack()))
				g.once.Do(func() { g.panicked = r })
			}
		}()
		return setup()
	})
}

func (g *setupGroup) Wait() error {
	err := g.Group.Wait()
	if g.panicked != nil {
		panic(g.panicked)
	}
	return err
}

// labSetupConcurrency is how many machines of a lab run are set up at once.
const labSetupConcurrency = 4

// setUpLabMachine writes a machine's shell prompt and runs its template's
// setup script (none on a machine copied from a template build,
// machineSetupScript), unless the run was abandoned meanwhile.
func (s *ScenarioSessionService) setUpLabMachine(job buildJob, machine models.ScenarioMachine, terminal, install string) error {
	if !s.heartbeat(job.sessionID, job.phase) {
		return errBuildAbandoned
	}
	s.writeLocalHostname(job, terminal, machine.Name)
	s.writeShellPrompt(job, terminal, machine.MachineTemplate)
	view := labMachineView(job.scenario, machine)
	if err := s.setUpMachine(job, terminal, &view, install); err != nil {
		return fmt.Errorf("machine %s setup script: %w", machine.Name, err)
	}
	return nil
}

// labSetupsTimeout is the wait a lab's machines add to its main machine's
// template's setup: what the lab adds to the main machine, and the setups of
// the others, labSetupConcurrency at a time, each script under the setup
// script's timeout.
func (s *ScenarioSessionService) labSetupsTimeout(scenarioID uuid.UUID, steps []models.ScenarioStep) int {
	var machines []models.ScenarioMachine
	if err := s.db.Select("order", "setup_script").Where("scenario_id = ?", scenarioID).Find(&machines).Error; err != nil {
		return 0
	}
	mainScripts, others, othersScripts := 0, 0, 1 // their template's
	for _, machine := range machines {
		if machine.Order != models.MainMachineOrder {
			others++
		}
		if machine.SetupScript == "" {
			continue
		}
		if machine.Order == models.MainMachineOrder {
			mainScripts = 1
		} else {
			othersScripts = 2
		}
	}
	batches := (others + labSetupConcurrency - 1) / labSetupConcurrency
	return (mainScripts + batches*othersScripts) * effectiveTimeout(steps, &models.ScenarioStep{Order: scenarioSetupOrder})
}

// setUpMachine runs install, the run's vocabulary, with what is left of the
// machine's template's setup script (machineSetupScript), then what the lab
// adds to the machine (ScenarioMachine.SetupScript); lab is the lab seen from
// it. Two scripts, each run by its own interpreter.
func (s *ScenarioSessionService) setUpMachine(job buildJob, terminalID string, lab *models.Scenario, install string) error {
	script, err := s.machineSetupScript(terminalID, lab)
	if err != nil {
		return err
	}
	return s.runMachineSetup(terminalID, lab, []string{install + script, lab.MainMachine().SetupScript}, job)
}

// runMachineSetup runs a machine's setup scripts on its terminal, with the
// environment its template gives (lab is the lab seen from that machine), and
// reports it built unless a step's script still has to run on it.
func (s *ScenarioSessionService) runMachineSetup(terminalID string, lab *models.Scenario, setupScripts []string, job buildJob) error {
	stepsFollow := s.stepScriptsRunOn(job, terminalID)
	if strings.Join(setupScripts, "") != "" || stepsFollow {
		s.reportMachine(terminalID, terminalModels.BuildStateSetup)
	}
	for _, script := range setupScripts {
		if err := s.runSetupScript(terminalID, lab, script, job); err != nil {
			s.reportMachineFailed(terminalID, err)
			return err
		}
	}
	if !stepsFollow {
		s.reportMachineBuilt(terminalID)
	}
	return nil
}

func (s *ScenarioSessionService) runSetupScript(terminalID string, lab *models.Scenario, setupScript string, job buildJob) error {
	if setupScript == "" {
		return nil
	}
	slog.Info("executing scenario setup script", "session_id", job.sessionID, "script_len", len(setupScript))
	// The scenario-level setup script is not a step and has no "current"
	// flag; crash_traps scenarios hand it the whole set through config.json.
	setupStep := &models.ScenarioStep{Order: scenarioSetupOrder, BackgroundScript: setupScript}
	_, err := s.executeBackgroundScript(terminalID, lab, setupStep, provisioningEnv(lab, job.locale))
	return err
}

// buildStep runs one step's background script and plants its flag.
//
// Only the step the learner will be on adopts the answer its script declares
// and stages its intro: an earlier step is already solved, and its stored flag
// is the one the learner submitted.
func (s *ScenarioSessionService) buildStep(job buildJob, step *models.ScenarioStep) error {
	current := step.Order == job.throughOrder
	terminalID, err := s.stepTerminal(job.terminalID, step)
	if err != nil {
		return err
	}

	if step.BackgroundScript != "" {
		if !s.heartbeat(job.sessionID, job.phase) {
			return errBuildAbandoned
		}
		stdout, err := s.executeBackgroundScript(terminalID, job.scenario, step, stepProvisioningEnv(job.scenario, job.flags, step.Order, job.locale))
		if err != nil {
			s.reportMachineFailed(terminalID, err)
			return fmt.Errorf("step %d setup: %w", step.Order, err)
		}
		if current {
			s.adoptScriptChosenAnswer(stdout, job.flags, step)
		}
	}

	// Unlike a mid-scenario advance, a flag that fails to land here is not
	// escalated to setup_failed: that would stop the terminal over a flag the
	// learner can get back with reprovision-step.
	if len(job.flags) > 0 {
		_ = s.deploySingleFlagToContainer(terminalID, job.scenario, job.flags, step.Order)
	}

	if current {
		// The intro cannot be drawn now — no console has attached yet — so it
		// is staged as the MOTD and rendered when the learner's shell starts.
		s.stageIntroForLogin(terminalID, step, job.sessionID)
		// The foreground script cannot be typed now either: it waits for the
		// learner's own console (DeliverPendingForeground). A console already
		// open may be a supervisor's, who must never be typed at.
		s.leaveForegroundPending(job.sessionID, step)
	}
	return nil
}

// leaveForegroundPending records that step's foreground script is waiting for
// the learner's console. A step without one leaves nothing pending.
func (s *ScenarioSessionService) leaveForegroundPending(sessionID uuid.UUID, step *models.ScenarioStep) {
	if step.ForegroundScript == "" {
		return
	}
	if err := s.db.Model(&models.ScenarioSession{}).Where("id = ?", sessionID).
		Update("pending_foreground_order", step.Order).Error; err != nil {
		slog.Error("could not leave the foreground script pending: it will not be typed",
			"session_id", sessionID, "step_order", step.Order, "err", err)
	}
}

// BuildBeatEvery is how often a build at work says so on its run.
var BuildBeatEvery = 15 * time.Second

// maxBuildBeat bounds it, so that a build hung for good is reaped in the end.
const maxBuildBeat = time.Hour

// keepBuildAlive refreshes the run's updated_at until stop is called: a script
// may run for minutes, and a run without a sign of life is one whose build
// died with its process (stuckProvisioningTimeout).
func (s *ScenarioSessionService) keepBuildAlive(sessionID uuid.UUID) (stop func()) {
	ctx, cancel := context.WithTimeout(context.Background(), maxBuildBeat)
	beat := time.NewTicker(BuildBeatEvery)
	go func() {
		defer beat.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-beat.C:
				s.db.Model(&models.ScenarioSession{}).Where("id = ? AND status = ?", sessionID, statusProvisioning).
					UpdateColumn("updated_at", time.Now())
			}
		}
	}()
	return cancel
}

// heartbeat reports the build's progress on the run, which also refreshes
// updated_at so a long build is not taken for a stuck one by the reaper. It
// answers false once the run is no longer provisioning, so the build stops.
//
// A failed write is logged and the build goes on: it says nothing about the
// run having left provisioning.
func (s *ScenarioSessionService) heartbeat(sessionID uuid.UUID, phase string) bool {
	result := s.db.Model(&models.ScenarioSession{}).
		Where("id = ? AND status = ?", sessionID, "provisioning").
		Update("provisioning_phase", phase)
	if result.Error != nil {
		slog.Error("provisioning heartbeat failed", "session_id", sessionID, "err", result.Error)
		return true
	}
	return result.RowsAffected > 0
}

// asyncProvisioningThresholdSeconds is the declared budget past which a step's
// provisioning is taken off the advance request. Holding the learner's
// verify/submit response open for longer than this reads as a hang, so the work
// moves to a goroutine and the session reports "provisioning" instead.
//
// It sits BELOW bgScriptTimeoutDefault on purpose, which looks like the rule
// contradicting itself and is not. A step that declares nothing keeps running
// inline under the default ceiling, because that is what it did before these
// fields existed and this feature is not allowed to change it. The threshold
// governs only what an author explicitly asked for. So declaring 30 is a
// statement — "this step really takes that long, take it off the request" —
// while inheriting 30 is a ceiling nobody claimed, and the two are treated
// differently by design.
const asyncProvisioningThresholdSeconds = 15

// runsAsynchronously is the single owner of the sync-versus-async provisioning
// rule: a step either opts in explicitly, or declares a budget long enough that
// running it inline would stall the learner's request.
//
// It reads BackgroundTimeoutSeconds directly rather than effectiveTimeout on
// purpose. A timeout is a ceiling, not an expected duration — a step allowed 60s
// usually finishes in well under a second — so the fallback default says nothing
// about how long a step actually takes. Deciding from effectiveTimeout would
// make every step that declares nothing async, which is exactly the behaviour
// change these fields exist to avoid. Zero means unspecified, and unspecified
// keeps today's behaviour.
func runsAsynchronously(step *models.ScenarioStep) bool {
	return step.BackgroundAsync || step.BackgroundTimeoutSeconds > asyncProvisioningThresholdSeconds
}

// provisionNextStep prepares the container for the step the session just
// advanced to: it runs that step's background script and deploys its flag. The
// returned status is what the advance responses hand the client — see
// dto.StepProvisioningStatus for what each field commits to.
//
// The advance itself is never rolled back when provisioning fails. By the time
// this runs the flag is burned and the progress row is committed; an async
// failure surfaces as a "setup_failed" session and a sync one as
// next_step_provisioning_failed, both retryable through reprovision-step.
func (s *ScenarioSessionService) provisionNextStep(session *models.ScenarioSession, nextStepOrder int) dto.StepProvisioningStatus {
	if session.TerminalSessionID == nil {
		return dto.StepProvisioningStatus{}
	}
	step := FindStepByOrder(session.Scenario.Steps, nextStepOrder)
	if step == nil {
		return dto.StepProvisioningStatus{}
	}

	hasScript := step.BackgroundScript != ""
	hasFlag := findFlagByStepOrder(session.Flags, nextStepOrder) != nil
	// The foreground script counts as work too. Leaving it out of this check
	// meant a step that declared only a foreground script fell out here and was
	// never run at all — the one shape where it is the entire content of the
	// step.
	hasForeground := step.ForegroundScript != ""
	if !hasScript && !hasFlag && !hasForeground {
		return dto.StepProvisioningStatus{}
	}

	if hasScript && runsAsynchronously(step) {
		// An advance may only start setup on a session that is actually running.
		if !s.startAsyncStepProvisioning(session, step, []string{statusActive, statusInProgress}) {
			// The session was abandoned out from under the advance; there is
			// nobody left to poll.
			return dto.StepProvisioningStatus{}
		}
		return dto.StepProvisioningStatus{
			NextStepProvisioning:       true,
			ProvisioningTimeoutSeconds: effectiveTimeout(session.Scenario.Steps, step),
		}
	}

	if err := s.runStepProvisioning(session.ID, *session.TerminalSessionID, &session.Scenario, session.Flags, step, session.Locale); err != nil {
		observability.Metrics.ScenarioStepProvisioningFailed.Add(1)
		slog.Error("step provisioning failed", "session_id", session.ID, "step_order", step.Order, "err", err)
		return dto.StepProvisioningStatus{NextStepProvisioningFailed: true}
	}
	// Setup finished inline: the step is already playable, nothing to report.
	return dto.StepProvisioningStatus{}
}

// ocfFlagCurrentEnv carries a step's own flag into its background script.
// The OCF_ prefix is load-bearing: challenge content plants decoy environment
// variables of its own, and a platform-owned name is what makes a leak audit
// ("does any process still expose it?") greppable.
const ocfFlagCurrentEnv = "OCF_FLAG_CURRENT"

// ocfLocaleEnv names the language a session's world is built in.
const ocfLocaleEnv = models.RunLocaleEnv

// ocfSessionUserEnv names the uid the learner's console will run as, for the
// benefit of the scripts that build the world before it does.
const ocfSessionUserEnv = "OCF_SESSION_USER"

// stepProvisioningEnv builds the environment a step's background script runs
// with: its own flag, and nothing else.
//
// Passing the whole flag set would defeat the point. A learner who reaches
// root-equivalent inside the container — levels 7 and 9 hold NOPASSWD sudo by
// design — could then read every later level's flag out of one process
// environment and skip the rest of the run.
//
// Returns nil when there is nothing to pass, so a scenario without flags sends
// exactly the request it sends today rather than an empty, confusing variable.
func stepProvisioningEnv(scenario *models.Scenario, flags []models.ScenarioFlag, stepOrder int, locale string) map[string]string {
	env := provisioningEnv(stepMachineView(scenario, stepOrder), locale)
	flag := findFlagByStepOrder(flags, stepOrder)
	if flag == nil || flag.ExpectedFlag == "" {
		return env
	}
	if env == nil {
		env = map[string]string{}
	}
	env[ocfFlagCurrentEnv] = flag.ExpectedFlag
	return env
}

// lexiconInstall builds the shell that writes a scenario's vocabulary into the
// container, or "" when the scenario has none — which is every scenario that
// predates this and stays working untouched.
//
// The heredoc delimiter is quoted: the lexicon is data at this point, and
// letting the provisioning shell expand it would resolve every path against the
// host rather than writing it out.
func lexiconInstall(db *gorm.DB, scenarioID uuid.UUID, locale string) (string, error) {
	if locale == "" {
		var scenario models.Scenario
		if err := db.Select("default_locale").First(&scenario, "id = ?", scenarioID).Error; err != nil {
			return "", err
		}
		locale = scenario.DefaultLocale
	}
	if locale == "" {
		// No locale at all means a scenario that never declared languages. Its
		// scripts name their own world, as they always have.
		return "", nil
	}

	body, err := GenerateLexicon(db, scenarioID, locale)
	if err != nil || body == "" {
		return "", err
	}
	return fmt.Sprintf("cat > %s <<'OCF_LEXICON'\n%sOCF_LEXICON\n", LexiconContainerPath, body), nil
}

// provisioningEnv tells the container what it is being built as: which
// language, and who the learner will be.
//
// Content reads the locale to pick the right world vocabulary, so it has to
// reach the scenario's setup script as well as each step's — the setup script
// is where the world's names are installed, and a locale that arrived one step
// late would build an English world for a French session.
//
// Nil rather than an empty map when there is nothing to say: callers pass this
// straight through, and every session that exists today has neither.
func provisioningEnv(scenario *models.Scenario, locale string) map[string]string {
	env := map[string]string{}
	if locale != "" {
		env[ocfLocaleEnv] = locale
	}
	// The scripts that build the world need the same uid the console will
	// attach as, or they cannot hand the learner anything they own. Told here
	// rather than written a second time in a setup script: two copies of one
	// uid disagree eventually, and the day they do the learner owns nothing in
	// their own world and every mission fails on a permission error.
	// The caller checked scenario.Template(): a template missing here is a
	// bug to surface, not a root build to run quietly.
	if sessionUser := scenario.MainTemplate().SessionUser; sessionUser != nil {
		env[ocfSessionUserEnv] = strconv.Itoa(*sessionUser)
	}
	if len(env) == 0 {
		return nil
	}
	return env
}

// stepAnswerMarker lets a background script tell OCF what the answer to its own
// step is, by printing it: "OCF_ANSWER: Tuesday".
//
// It exists because some questions only have an answer once the session picks
// one. "What day of the week was this date?" is a fine exercise and a poor
// flag: with a fixed date the answer is the same for every student and travels
// between them in one message. The scenario draws the date per session, so only
// the scenario knows the answer — and it needs a way to say so.
//
// Carried on the script's stdout, which is already read, rather than through a
// file: a file costs a second round trip into the container on every flag step,
// to serve the few that use this.
//
// The learner is root and could read the answer out of the container. That is
// fine — they could equally run `date -d` instead of `cal`. What they cannot do
// is tell a classmate, because the classmate's session asks a different
// question.
const stepAnswerMarker = "OCF_ANSWER:"

// parseStepAnswer returns the answer a background script declared, or "".
//
// The last marker wins, so a script that recomputes is not betrayed by an
// earlier draft, and a line that merely mentions the marker mid-sentence is
// ignored: it has to start the line.
func parseStepAnswer(stdout string) string {
	answer := ""
	for line := range strings.SplitSeq(stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(trimmed, stepAnswerMarker); ok {
			answer = strings.TrimSpace(after)
		}
	}
	return answer
}

// adoptScriptChosenAnswer replaces a step's generated flag with the answer its
// background script declared, when it declared one.
//
// Silent when there is none: that is every step that does not use the
// mechanism. A failure to store leaves the generated token in place, which
// makes the step unanswerable rather than answerable by the wrong word — the
// safer direction, and it is logged.
func (s *ScenarioSessionService) adoptScriptChosenAnswer(stdout string, flags []models.ScenarioFlag, step *models.ScenarioStep) {
	if !step.HasFlag {
		return
	}
	answer := parseStepAnswer(stdout)
	if answer == "" {
		return
	}
	flag := findFlagByStepOrder(flags, step.Order)
	if flag == nil {
		return
	}

	if err := s.db.Model(&models.ScenarioFlag{}).
		Where("session_id = ? AND step_order = ?", flag.SessionID, flag.StepOrder).
		Update("expected_flag", answer).Error; err != nil {
		slog.Error("step answer declared but not stored; the step keeps its generated flag and cannot be answered",
			"session_id", flag.SessionID, "step_order", flag.StepOrder, "err", err)
		return
	}
	flag.ExpectedFlag = answer
}

// runStepProvisioning executes a step's background script and then deploys the
// step's flag. The flag is deployed even when the script failed: the advance is
// already committed, and a learner facing a half-provisioned level is better
// served by having the flag in place than by having nothing.
//
// The foreground script runs last, after the environment it acts on exists.
func (s *ScenarioSessionService) runStepProvisioning(sessionID uuid.UUID, terminalSessionID string, scenario *models.Scenario, flags []models.ScenarioFlag, step *models.ScenarioStep, locale string) error {
	// The step's script runs as the template's session user: a run loaded
	// without its template would run it as root, so it does not run at all.
	if _, err := scenario.Template(); err != nil {
		return err
	}
	terminalSessionID, err := s.stepTerminal(terminalSessionID, step)
	if err != nil {
		return err
	}
	s.writeQuizAnswers(sessionID, terminalSessionID)
	stdout, scriptErr := s.executeBackgroundScript(terminalSessionID, scenario, step, stepProvisioningEnv(scenario, flags, step.Order, locale))
	s.adoptScriptChosenAnswer(stdout, flags, step)
	flagErr := s.deploySingleFlagToContainer(terminalSessionID, scenario, flags, step.Order)
	if scriptErr != nil {
		return scriptErr
	}
	if flagErr != nil {
		// A flag that never landed leaves the step unsolvable just as surely as
		// a failed script, so it counts as a provisioning failure too.
		return flagErr
	}
	s.runForegroundScript(sessionID, terminalSessionID, step)
	return nil
}

// runForegroundScript types a step's foreground script into the learner's own
// shell, which is what distinguishes it from the background script: it runs
// where the learner is looking, in their session, so they see it happen and its
// effects on the shell — a cd, an export, a function — persist for them.
//
// Best-effort by design, and the only path here that is. A foreground script is
// a demonstration: KillerCoda scenarios use it to show a command rather than to
// build the level, and the level itself is already provisioned by the time this
// runs. Failing the advance over a demonstration would cost the learner a step
// they had legitimately earned.
//
// The commonest reason it cannot be typed is that no console is attached — the
// learner has not opened their terminal, or has closed it. That is not a fault:
// the script is left pending, as a build leaves it, and typed on the learner's
// next attach (DeliverPendingForeground).
func (s *ScenarioSessionService) runForegroundScript(sessionID uuid.UUID, terminalSessionID string, step *models.ScenarioStep) {
	if s.verificationService == nil {
		return
	}

	script := step.ForegroundScript
	if script == "" {
		return
	}
	err := s.verificationService.WriteToConsole(terminalSessionID, script)
	switch {
	case err == nil:
		slog.Info("foreground script sent to console", "step_order", step.Order)
	case errors.Is(err, ErrNoLiveConsole):
		slog.Info("foreground script left pending: no console attached", "step_order", step.Order)
		s.leaveForegroundPending(sessionID, step)
	default:
		slog.Warn("failed to send foreground script to console", "step_order", step.Order, "err", err)
	}
}

// LearnerConsoleAttached is the console-attach observer: the learner's own
// console has opened on terminalSessionID.
func (s *ScenarioSessionService) LearnerConsoleAttached(terminalSessionID string) {
	s.StartPreparedRunClock(terminalSessionID)
	s.MarkRunReady(terminalSessionID)
	s.DeliverPendingForeground(terminalSessionID)
}

// StartPreparedRunClock starts the clock of a run a trainer prepared
// (ClockStartsOnOpen) on its learner's first console attach: the run's
// StartedAt becomes now and its machines get the plan's whole duration again.
// The run held its budget from the preparation; only its time moves.
//
// The mark is claimed before tt-backend is asked, so of two attaches racing
// (a reload, a second tab, a second machine's console) exactly one restarts
// the clock. Should tt-backend refuse, the claim is put back and the next
// attach tries again.
func (s *ScenarioSessionService) StartPreparedRunClock(terminalSessionID string) {
	if terminalSessionID == "" || s.restartClock == nil {
		return
	}
	run, err := s.FindSessionByTerminal(terminalSessionID)
	if err != nil || !run.ClockStartsOnOpen || run.TerminalSessionID == nil {
		return // no run, or not a prepared one waiting for its learner
	}
	claim := s.db.Model(&models.ScenarioSession{}).Where("id = ? AND clock_starts_on_open = ?", run.ID, true).
		Updates(map[string]any{"clock_starts_on_open": false, "started_at": time.Now()})
	if claim.Error != nil || claim.RowsAffected != 1 {
		return // another attach started it
	}
	if err := s.restartClock(*run.TerminalSessionID); err != nil {
		slog.Warn("could not restart a prepared run's clock; the next attach tries again", "session_id", run.ID, "err", err)
		if restoreErr := s.db.Model(&models.ScenarioSession{}).Where("id = ?", run.ID).
			Updates(map[string]any{"clock_starts_on_open": true, "started_at": run.StartedAt}).Error; restoreErr != nil {
			slog.Error("could not put a prepared run's clock back to wait for its learner", "session_id", run.ID, "err", restoreErr)
		}
	}
}

// DeliverPendingForeground types the foreground script a build or a live
// attempt left pending (leaveForegroundPending) once the learner's own console
// has attached to the terminal. It is the console-attach observer, so like EndCrashTrapRun it has
// nobody to answer and reports through logs.
//
// The pending order is claimed before anything is typed, so of two attaches
// racing (a reload, a second tab) exactly one types it. The claim also requires
// the run to still be on that step: a learner who solved it without opening the
// console never gets its demonstration typed into the next step's shell.
// One narrow race is accepted: if the first of two near-simultaneous attaches
// fails to type it and puts it back after the second has looked, neither types
// it, and it waits for the learner's next attach.
func (s *ScenarioSessionService) DeliverPendingForeground(terminalSessionID string) {
	if terminalSessionID == "" || s.verificationService == nil {
		return
	}
	session, err := s.FindSessionByTerminal(terminalSessionID)
	if err != nil || session.PendingForegroundOrder == nil {
		return // plain terminal, or nothing waiting
	}
	order := *session.PendingForegroundOrder

	var step models.ScenarioStep
	if err := s.db.Where("scenario_id = ? AND \"order\" = ?", session.ScenarioID, order).First(&step).Error; err != nil {
		slog.Error("could not load the step of a pending foreground script", "session_id", session.ID, "step_order", order, "err", err)
		return
	}
	// The script waits for its own machine's console, in a lab run.
	if session.TerminalSessionID == nil {
		return
	}
	stepTerminal, err := s.stepTerminal(*session.TerminalSessionID, &step)
	if err != nil || stepTerminal != terminalSessionID {
		return
	}

	claim := s.db.Model(&models.ScenarioSession{}).
		Where("id = ? AND pending_foreground_order = ? AND current_step = ? AND status IN ?",
			session.ID, order, order, []string{statusActive, statusInProgress, statusProvisioning}).
		Update("pending_foreground_order", nil)
	if claim.Error != nil {
		slog.Error("could not claim the pending foreground script", "session_id", session.ID, "err", claim.Error)
		return
	}
	if claim.RowsAffected != 1 {
		return // another attach typed it, or the run has moved on
	}

	script := step.ForegroundScript
	if err := s.verificationService.WriteToConsole(terminalSessionID, script); err != nil {
		// Put it back, guarded the same way, so the learner's next attach
		// tries again instead of the demonstration being lost.
		if restoreErr := s.db.Model(&models.ScenarioSession{}).
			Where("id = ? AND pending_foreground_order IS NULL AND current_step = ?", session.ID, order).
			Update("pending_foreground_order", order).Error; restoreErr != nil {
			slog.Error("could not put the foreground script back as pending: it will not be typed",
				"session_id", session.ID, "step_order", order, "err", restoreErr)
		}
		if errors.Is(err, ErrNoLiveConsole) {
			// The console closed again before the script got there: not a fault.
			slog.Info("foreground script left pending: no console attached", "session_id", session.ID, "step_order", order)
		} else {
			slog.Warn("failed to type the pending foreground script; left pending for the next attach",
				"session_id", session.ID, "step_order", order, "err", err)
		}
		return
	}
	slog.Info("pending foreground script sent to console", "session_id", session.ID, "step_order", order)
}

// startAsyncStepProvisioning moves the session to "provisioning" and runs the
// step's setup in a goroutine. The transition is guarded so an abandon racing
// the advance is not resurrected; if it lost the race no goroutine is spawned
// and the call reports false.
//
// fromStatuses is the caller's business, not this function's: an advance may
// only start setup on a running session, while a retry legitimately starts from
// one whose setup already failed. Passing it in is what lets the retry go
// straight to "provisioning" — clearing setup_failed first would mean two
// writes, with the session briefly claiming to be playable in between.
func (s *ScenarioSessionService) startAsyncStepProvisioning(session *models.ScenarioSession, step *models.ScenarioStep, fromStatuses []string) bool {
	result := s.db.Model(&models.ScenarioSession{}).
		Where("id = ? AND status IN ?", session.ID, fromStatuses).
		Updates(map[string]any{
			"status":             statusProvisioning,
			"provisioning_phase": provisioningPhaseStepSetup,
			// This run types the step's foreground live once the level is
			// built, so a copy left pending must not be typed before that.
			"pending_foreground_order": nil,
		})
	if result.Error != nil {
		slog.Error("failed to mark session provisioning", "session_id", session.ID, "step_order", step.Order, "err", result.Error)
		return false
	}
	if result.RowsAffected == 0 {
		slog.Warn("skipping async step provisioning: session no longer active", "session_id", session.ID, "step_order", step.Order)
		return false
	}

	go s.runAsyncStepProvisioning(session.ID, *session.TerminalSessionID, &session.Scenario, session.Flags, step, session.Locale)
	return true
}

// runAsyncStepProvisioning is the goroutine body behind
// startAsyncStepProvisioning. It mirrors runLaunchBuild's safety pattern — panic
// recovery, every status write guarded on the session still being in
// "provisioning" — with one deliberate difference: a mid-scenario failure
// leaves the terminal running. The learner already has a working shell, and
// killing it would cost them the whole run for one bad level.
func (s *ScenarioSessionService) runAsyncStepProvisioning(sessionID uuid.UUID, terminalSessionID string, scenario *models.Scenario, flags []models.ScenarioFlag, step *models.ScenarioStep, locale string) {
	defer s.keepBuildAlive(sessionID)()
	defer func() {
		if r := recover(); r != nil {
			observability.Metrics.ScenarioStepProvisioningPanic.Add(1)
			slog.Error("step provisioning panic recovered",
				"session_id", sessionID,
				"step_order", step.Order,
				"panic", r,
				"stack", string(debug.Stack()))
			s.failStepProvisioning(sessionID)
		}
	}()

	if err := s.runStepProvisioning(sessionID, terminalSessionID, scenario, flags, step, locale); err != nil {
		observability.Metrics.ScenarioStepProvisioningFailed.Add(1)
		slog.Error("step provisioning failed", "session_id", sessionID, "step_order", step.Order, "err", err)
		s.failStepProvisioning(sessionID)
		if _, hasIntro := introBanner(step); hasIntro {
			if stepTerminal, err := s.stepTerminal(terminalSessionID, step); err == nil {
				s.releaseHeldScreen(&stepTerminal)
			}
		}
		return
	}

	result := s.db.Model(&models.ScenarioSession{}).
		Where("id = ? AND status = ?", sessionID, "provisioning").
		Updates(map[string]any{
			"status":             "active",
			"provisioning_phase": "",
		})
	if result.Error != nil {
		slog.Error("step provisioning active-transition failed", "session_id", sessionID, "err", result.Error)
		return
	}
	if result.RowsAffected == 0 {
		slog.Warn("step provisioning complete but row no longer in provisioning (likely abandoned mid-setup)", "session_id", sessionID)
		return
	}
	slog.Info("step provisioning complete", "session_id", sessionID, "step_order", step.Order)

	// The intro is drawn here rather than when provisioning was handed off, so
	// it announces a level that actually exists — and so the transition screen
	// the outro held stays up for the whole wait instead of being taken down at
	// the moment the wait begins.
	if banner, ok := introBanner(step); ok {
		if stepTerminal, err := s.stepTerminal(terminalSessionID, step); err == nil {
			s.drawBanner(stepTerminal, banner, sessionID, step.Order, "--resume")
		}
	}
}

// failStepProvisioning records a mid-scenario provisioning failure. The
// terminal is intentionally left running, unlike the launch build's failure path.
//
// A failure to record the failure is logged rather than dropped: this is the
// path that gets the session out of "provisioning", so if it silently does
// nothing the learner waits on a state that will only clear when the reaper
// gets to it, minutes later.
func (s *ScenarioSessionService) failStepProvisioning(sessionID uuid.UUID) {
	result := s.db.Model(&models.ScenarioSession{}).
		Where("id = ? AND status = ?", sessionID, "provisioning").
		Updates(map[string]any{
			"status":             "setup_failed",
			"provisioning_phase": "",
		})
	if result.Error != nil {
		slog.Error("failed to record step provisioning failure",
			"session_id", sessionID, "err", result.Error)
	}
}

// ReprovisionCurrentStep re-runs the current step's background script against
// the learner's existing container. It is the recovery path for a failed
// advance: the advance itself is never rolled back, so the only way back into a
// playable state is to retry the setup.
//
// force exports FORCE=1 into the script so it redoes work its idempotency
// markers would otherwise skip.
func (s *ScenarioSessionService) ReprovisionCurrentStep(sessionID uuid.UUID, force bool) (*dto.ReprovisionStepResponse, error) {
	session, err := s.loadReprovisionableSession(sessionID)
	if err != nil {
		return nil, err
	}

	step := FindStepByOrder(session.Scenario.Steps, session.CurrentStep)
	if step == nil {
		return nil, fmt.Errorf("current step (order=%d) not found", session.CurrentStep)
	}

	runnable, err := s.resolveRunnableStep(step, force)
	if err != nil {
		return nil, err
	}

	if runsAsynchronously(runnable) {
		// Straight to "provisioning" from whichever state the retry was
		// accepted in, including setup_failed. From there the goroutine owns
		// the outcome.
		if !s.startAsyncStepProvisioning(session, runnable, reprovisionableStatuses) {
			return nil, fmt.Errorf("session is no longer active")
		}
		return &dto.ReprovisionStepResponse{StepOrder: step.Order, Status: statusProvisioning}, nil
	}

	// Synchronous: run first, then record the outcome, so a failed retry never
	// leaves the session claiming to be playable. The retry types the step's
	// foreground itself, so a copy left pending would be typed a second time.
	if err := s.db.Model(&models.ScenarioSession{}).Where("id = ?", session.ID).
		Update("pending_foreground_order", nil).Error; err != nil {
		slog.Error("could not take over the pending foreground script", "session_id", session.ID, "err", err)
	}
	if err := s.runStepProvisioning(session.ID, *session.TerminalSessionID, &session.Scenario, session.Flags, runnable, session.Locale); err != nil {
		observability.Metrics.ScenarioStepProvisioningFailed.Add(1)
		slog.Error("step reprovisioning failed", "session_id", session.ID, "step_order", step.Order, "err", err)
		s.setSessionRunState(session.ID, statusSetupFailed)
		return nil, fmt.Errorf("step provisioning failed: %w", err)
	}
	s.setSessionRunState(session.ID, statusActive)
	return &dto.ReprovisionStepResponse{StepOrder: step.Order, Status: statusActive}, nil
}

// setSessionRunState moves a session between the two states reprovisioning can
// produce. The guard restricts it to reprovisionableStatuses, so an abandon
// racing the retry still wins.
func (s *ScenarioSessionService) setSessionRunState(sessionID uuid.UUID, status string) {
	result := s.db.Model(&models.ScenarioSession{}).
		Where("id = ? AND status IN ?", sessionID, reprovisionableStatuses).
		Updates(map[string]any{
			"status":             status,
			"provisioning_phase": "",
		})
	if result.Error != nil {
		slog.Error("failed to set session run state",
			"session_id", sessionID, "status", status, "err", result.Error)
	}
}

// loadReprovisionableSession loads a session and rejects the states in which
// re-running a step's setup makes no sense. A session already provisioning has
// a goroutine on the job; a completed or abandoned one has no run to repair.
func (s *ScenarioSessionService) loadReprovisionableSession(sessionID uuid.UUID) (*models.ScenarioSession, error) {
	var session models.ScenarioSession
	if err := s.db.Preload("Scenario.Machines.MachineTemplate").Preload("Scenario.Steps", func(db *gorm.DB) *gorm.DB {
		return db.Order("\"order\" ASC")
	}).Preload("Flags").First(&session, "id = ?", sessionID).Error; err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}
	if !slices.Contains(reprovisionableStatuses, session.Status) {
		return nil, fmt.Errorf("session status %q cannot be reprovisioned", session.Status)
	}
	DropForeignTerminal(s.db, &session)
	if session.TerminalSessionID == nil {
		return nil, fmt.Errorf("no terminal session attached")
	}
	return &session, nil
}

// resolveRunnableStep returns a copy of the step carrying its background script,
// optionally force-flagged. A copy, so the injected flag never leaks into the
// session's loaded step.
func (s *ScenarioSessionService) resolveRunnableStep(step *models.ScenarioStep, force bool) (*models.ScenarioStep, error) {
	if !step.CanReset() {
		return nil, fmt.Errorf("current step has no background script to run")
	}
	script := step.BackgroundScript
	if force {
		script = injectForceFlag(script)
	}

	runnable := *step
	runnable.BackgroundScript = script
	return &runnable, nil
}

// CurrentStepProvisioningTimeout returns the effective timeout of the step a
// session is currently provisioning, or 0 when it is not provisioning at all.
// It exists so a client that polls session info — after a page reload, say, and
// so never saw the advance response — can still derive when to stop waiting.
//
// A run built through several steps waits on the whole build, not one step: a
// rebuild (phase "replay"), and a preview started past the first step, which
// replays the same scripts. A preview advancing mid-run past its first step is
// reported the same way — a longer wait than it needs, never a shorter one.
func (s *ScenarioSessionService) CurrentStepProvisioningTimeout(session *models.ScenarioSession) int {
	if session.Status != "provisioning" {
		return 0
	}
	var steps []models.ScenarioStep
	if err := s.db.Where("scenario_id = ?", session.ScenarioID).Find(&steps).Error; err != nil {
		return 0
	}
	step := FindStepByOrder(steps, session.CurrentStep)
	if step == nil {
		return 0
	}
	replaysEarlierSteps := session.IsPreview && !isInitialSetup(steps, step)
	if session.ProvisioningPhase == provisioningPhaseReplay || replaysEarlierSteps {
		return machineStartTimeout(session) + replayProvisioningTimeout(steps, session.CurrentStep) + s.labSetupsTimeout(session.ScenarioID, steps)
	}
	if isInitialSetup(steps, step) {
		return machineStartTimeout(session) + effectiveTimeout(steps, step) + s.labSetupsTimeout(session.ScenarioID, steps)
	}
	return effectiveTimeout(steps, step)
}

// machineStartTimeout is the seconds a build of session may wait for its
// machine before its first script: none where the machine starts ahead of the
// learner's page, localBootWait where the page starts it.
func machineStartTimeout(session *models.ScenarioSession) int {
	if terminalModels.RuntimeCapabilities(session.Machine, false).StartsAhead {
		return 0
	}
	return int(localBootWait.Seconds())
}

// GetCurrentStep returns the current step content for a session.
// While setup is running the response carries status "provisioning" instead of
// step content, so the frontend can show its loading state. Setup is no longer
// step 0's privilege — a step can provision mid-scenario — so these responses
// report the session's real step order rather than a hardcoded 0.
func (s *ScenarioSessionService) GetCurrentStep(sessionID uuid.UUID) (*dto.CurrentStepResponse, error) {
	var session models.ScenarioSession
	if err := s.db.Preload("Scenario.Steps", func(db *gorm.DB) *gorm.DB {
		return db.Order("\"order\" ASC")
	}).Preload("StepProgress").First(&session, "id = ?", sessionID).Error; err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}

	if session.Status == "provisioning" {
		// No content yet, but the kind of step being prepared: the page lays
		// out a quiz differently from a terminal step and should open on the
		// right one.
		stepType, machine := "", ""
		if i := slices.IndexFunc(session.Scenario.Steps, func(st models.ScenarioStep) bool { return st.Order == session.CurrentStep }); i >= 0 {
			stepType, machine = session.Scenario.Steps[i].StepType, session.Scenario.Steps[i].Machine
		}
		return &dto.CurrentStepResponse{
			StepOrder:  session.CurrentStep,
			TotalSteps: len(session.Scenario.Steps),
			Title:      "Setting up environment...",
			Status:     "provisioning",
			StepType:   stepType,
			Machine:    machine,
		}, nil
	}

	if session.Status == "setup_failed" {
		return &dto.CurrentStepResponse{
			StepOrder:  session.CurrentStep,
			TotalSteps: len(session.Scenario.Steps),
			Title:      "Environment setup failed",
			Status:     "setup_failed",
		}, nil
	}

	// Find the current step
	var currentStep *models.ScenarioStep
	for i := range session.Scenario.Steps {
		if session.Scenario.Steps[i].Order == session.CurrentStep {
			currentStep = &session.Scenario.Steps[i]
			break
		}
	}
	if currentStep == nil {
		return nil, fmt.Errorf("current step (order=%d) not found in scenario", session.CurrentStep)
	}

	// Find step progress status
	stepStatus := "locked"
	for _, sp := range session.StepProgress {
		if sp.StepOrder == session.CurrentStep {
			stepStatus = sp.Status
			break
		}
	}

	response, err := s.buildStepResponse(&session, currentStep, stepStatus)
	if err != nil || stepStatus != "completed" {
		return response, err
	}
	gate, err := stepGateOf(s.db, &session)
	if err != nil {
		return nil, fmt.Errorf("failed to read the step gate: %w", err)
	}
	response.WaitingAtGate = gateHoldsAfter(session.Scenario.Steps, session.CurrentStep, gate)
	return response, nil
}

// StepPosition returns the 1-based display position of the step with the given
// order among the (already order-sorted) steps. 0 means the order was not
// found.
//
// Exported because it is the single answer to "which level is this?", and every
// surface that labels a step for a learner has to give the same one. Orders are
// data-driven — 0-based from a KillerCoda import, 1-based from the editor — so
// `order + 1` is right for some scenarios and off by one for others. The
// validated-flags list showed raw orders and so numbered the first level 0.
func StepPosition(steps []models.ScenarioStep, order int) int {
	return slices.IndexFunc(steps, func(s models.ScenarioStep) bool { return s.Order == order }) + 1
}

// stepPositionInfo returns the step's display position plus the full ordered
// lists of orders and types, which clients use to map any order to its
// position, and to the kind of step it is, locally.
func stepPositionInfo(steps []models.ScenarioStep, order int) (int, []int, []string) {
	orders := make([]int, len(steps))
	types := make([]string, len(steps))
	for i := range steps {
		orders[i] = steps[i].Order
		types[i] = steps[i].StepType
	}
	return StepPosition(steps, order), orders, types
}

// loadSanitizedQuestions fetches the quiz questions for a step and returns them
// without the CorrectAnswer/Explanation fields (those are only revealed in
// per-question results after submission).
func loadSanitizedQuestions(db *gorm.DB, stepID uuid.UUID) []dto.CurrentStepQuestion {
	var questions []models.ScenarioStepQuestion
	if err := db.Where("step_id = ?", stepID).Order("\"order\" ASC").Find(&questions).Error; err != nil {
		slog.Warn("failed to load quiz questions", "step_id", stepID, "err", err)
		return nil
	}
	out := make([]dto.CurrentStepQuestion, 0, len(questions))
	for _, q := range questions {
		out = append(out, dto.CurrentStepQuestion{
			ID:           q.ID,
			Order:        q.Order,
			QuestionText: q.QuestionText,
			QuestionType: q.QuestionType,
			Options:      q.Options,
		})
	}
	return out
}

// GetStepByOrder returns the content of a specific step by its order for a session.
// Only completed or active steps can be viewed — locked steps are forbidden.
func (s *ScenarioSessionService) GetStepByOrder(sessionID uuid.UUID, stepOrder int) (*dto.CurrentStepResponse, error) {
	var session models.ScenarioSession
	if err := s.db.Preload("Scenario.Steps", func(db *gorm.DB) *gorm.DB {
		return db.Order("\"order\" ASC")
	}).Preload("StepProgress").First(&session, "id = ?", sessionID).Error; err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}

	// Find the step at the given order
	var targetStep *models.ScenarioStep
	for i := range session.Scenario.Steps {
		if session.Scenario.Steps[i].Order == stepOrder {
			targetStep = &session.Scenario.Steps[i]
			break
		}
	}
	if targetStep == nil {
		return nil, fmt.Errorf("step (order=%d) not found in scenario", stepOrder)
	}

	// Find step progress status
	stepStatus := "locked"
	for _, sp := range session.StepProgress {
		if sp.StepOrder == stepOrder {
			stepStatus = sp.Status
			break
		}
	}

	// Only allow viewing completed or active steps
	if stepStatus == "locked" {
		return nil, fmt.Errorf("step is locked")
	}

	return s.buildStepResponse(&session, targetStep, stepStatus)
}

// attachQuizReview gives a learner back the answers they submitted to a quiz
// step and its correction, re-graded the way SubmitQuiz graded them. Only where
// SubmitQuiz showed that correction: never on an exam step.
func (s *ScenarioSessionService) attachQuizReview(session *models.ScenarioSession, step *models.ScenarioStep, response *dto.CurrentStepResponse) {
	if step.StepType != "quiz" || !(step.ShowImmediateFeedback || session.IsPreview) {
		return
	}
	recorded := ""
	for _, sp := range session.StepProgress {
		if sp.StepOrder == step.Order {
			recorded = sp.QuizAnswers
			break
		}
	}
	if recorded == "" {
		return // not submitted yet
	}
	var answers map[uuid.UUID]string
	if err := json.Unmarshal([]byte(recorded), &answers); err != nil {
		// The step stays readable; only the replay is lost.
		slog.Warn("recorded quiz answers are unreadable", "session_id", session.ID, "step_order", step.Order, "err", err)
		return
	}
	var questions []models.ScenarioStepQuestion
	if err := s.db.Where("step_id = ?", step.ID).Order("\"order\" ASC").Find(&questions).Error; err != nil {
		slog.Warn("failed to load quiz questions for review", "session_id", session.ID, "step_order", step.Order, "err", err)
		return
	}
	graded := ScoreQuiz(*step, questions, answers)
	response.QuizAnswers = answers
	response.QuizResult = &dto.SubmitQuizResponse{
		Score:              &graded.Score,
		CorrectCount:       &graded.CorrectCount,
		Total:              len(questions),
		PerQuestionResults: quizQuestionResults(questions, graded),
	}
}

// buildStepResponse is the one way a learner reads a step, current or past: its
// prose and progressive hints in the session's language, its quiz questions
// without their answers, how many hints were already revealed, and a submitted
// quiz's replay where its correction may be shown.
func (s *ScenarioSessionService) buildStepResponse(session *models.ScenarioSession, step *models.ScenarioStep, stepStatus string) (*dto.CurrentStepResponse, error) {
	// Resolve the step's prose in the language this session was started in.
	stepText := ResolveStepText(s.db, *step, session.Locale)
	textContent := stepText.Text
	hintContent := stepText.Hint

	position, stepOrders, stepTypes := stepPositionInfo(session.Scenario.Steps, step.Order)
	response := &dto.CurrentStepResponse{
		StepOrder:             step.Order,
		Position:              position,
		StepOrders:            stepOrders,
		StepTypes:             stepTypes,
		TotalSteps:            len(session.Scenario.Steps),
		Title:                 stepText.Title,
		Text:                  textContent,
		Hint:                  hintContent,
		Status:                stepStatus,
		HasFlag:               step.HasFlag,
		StepType:              step.StepType,
		Resettable:            step.CanReset(),
		Machine:               step.Machine,
		TextContent:           textContent,
		ShowImmediateFeedback: step.ShowImmediateFeedback,
		QuizScoringMode:       step.ScoringMode(),
		QuizWrongPenalty:      step.WrongPenalty(),
		ShowTerminal:          step.ShowTerminal,
	}

	// Quiz and survey steps: populate the sanitized question list (no
	// correct_answer/explanation)
	if step.AsksQuestions() {
		response.Questions = loadSanitizedQuestions(s.db, step.ID)
	}

	// Add progressive hint metadata
	hints, err := StepHints(s.db, *step, session.Locale)
	if err != nil {
		return nil, err
	}
	if len(hints) > 0 {
		response.HintsTotalCount = len(hints)
		response.HintsRevealed = hintsRevealedAt(session.StepProgress, step.Order, len(hints))
		// Don't leak single hint content when progressive hints exist
		response.Hint = ""
	}

	s.attachQuizReview(session, step, response)
	return response, nil
}

// VerifyCurrentStep runs the verify script for the current step.
func (s *ScenarioSessionService) VerifyCurrentStep(sessionID uuid.UUID) (*dto.VerifyStepResponse, error) {
	var session models.ScenarioSession
	if err := s.db.Preload("Scenario.Machines.MachineTemplate").Preload("Scenario.Steps", func(db *gorm.DB) *gorm.DB {
		return db.Order("\"order\" ASC")
	}).Preload("StepProgress").Preload("Flags").First(&session, "id = ?", sessionID).Error; err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}

	if err := RequireActiveSession(&session); err != nil {
		return nil, err
	}
	if currentStepCompleted(&session) {
		return nil, ErrWaitingAtGate
	}

	DropForeignTerminal(s.db, &session)
	if session.TerminalSessionID == nil {
		return nil, fmt.Errorf("no terminal session attached")
	}

	// Find current step
	var currentStep *models.ScenarioStep
	for i := range session.Scenario.Steps {
		if session.Scenario.Steps[i].Order == session.CurrentStep {
			currentStep = &session.Scenario.Steps[i]
			break
		}
	}
	if currentStep == nil {
		return nil, fmt.Errorf("current step (order=%d) not found", session.CurrentStep)
	}

	stepType := currentStep.StepType

	// Branch on step_type. Flag, quiz and survey steps have dedicated
	// submission endpoints; calling /verify on them is a client error.
	switch stepType {
	case "flag":
		return nil, ErrVerifyFlagStep
	case models.StepTypeQuiz, models.StepTypeSurvey:
		return nil, ErrVerifyQuizStep
	case "info":
		// Info steps have no script — clicking "next" advances the session.
		return s.passCurrentStep(&session)
	}

	// Steps without a verify script auto-pass when the user clicks verify
	var passed bool
	var output string
	if currentStep.VerifyScript == "" {
		passed = true
	} else {
		terminalSessionID, err := s.stepTerminal(*session.TerminalSessionID, currentStep)
		if err != nil {
			return nil, fmt.Errorf("verification failed: %w", err)
		}
		passed, output, err = s.verificationService.VerifyStep(terminalSessionID, currentStep)
		if err != nil {
			return nil, fmt.Errorf("verification failed: %w", err)
		}
	}

	response := &dto.VerifyStepResponse{
		Passed: passed,
		Output: output,
	}

	// Wrap all DB updates in a transaction for consistency
	// Captured before the transaction: advanceToNextStep updates current_step
	// through GORM, which writes the new value back onto this struct, so after
	// the transaction session.CurrentStep is already the step just entered.
	leftStep := session.CurrentStep
	txErr := s.db.Transaction(func(tx *gorm.DB) error {
		// Update step progress verify attempts
		if err := tx.Model(&models.ScenarioStepProgress{}).
			Where("session_id = ? AND step_order = ?", session.ID, session.CurrentStep).
			Update("verify_attempts", gorm.Expr("verify_attempts + 1")).Error; err != nil {
			return fmt.Errorf("failed to update verify attempts: %w", err)
		}

		if passed {
			now := time.Now()
			nextStep, held, err := s.advanceToNextStep(tx, &session, now)
			if err != nil {
				return err
			}
			response.NextStep, response.WaitingAtGate = nextStep, held
		}

		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	response.StepProvisioningStatus = s.finishAdvance(&session, leftStep, response.NextStep)

	return response, nil
}

// ErrSkipNotForward rejects a skip to the current step or an earlier one: the
// steps a learner already went through cannot be replayed on the same
// container, whose state has moved on.
var ErrSkipNotForward = errors.New("can only skip forward, to a later step")

// ErrSkipRaced rejects a skip whose run moved on (a verify, another skip)
// between the read and the write.
var ErrSkipRaced = errors.New("the session moved to another step meanwhile, reload and retry")

// SkipToStep moves an active run forward to a later step, on a trainer's
// decision. The steps in between are marked skipped, not completed, so the
// grade does not count them.
//
// Only the target step's setup runs. A step that can be skipped to must
// therefore build its own preconditions from whatever state the container is
// in — the same contract pause/resume already relies on.
func (s *ScenarioSessionService) SkipToStep(sessionID uuid.UUID, targetOrder int) (*dto.SkipToStepResponse, error) {
	var session models.ScenarioSession
	if err := s.db.Preload("Scenario.Machines.MachineTemplate").Preload("Scenario.Steps", func(db *gorm.DB) *gorm.DB {
		return db.Order("\"order\" ASC")
	}).Preload("Flags").First(&session, "id = ?", sessionID).Error; err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}
	if err := RequireActiveSession(&session); err != nil {
		return nil, err
	}
	DropForeignTerminal(s.db, &session)
	if session.TerminalSessionID == nil {
		return nil, fmt.Errorf("no terminal session attached")
	}
	if FindStepByOrder(session.Scenario.Steps, targetOrder) == nil {
		return nil, fmt.Errorf("step (order=%d) not found", targetOrder)
	}
	leftStep := session.CurrentStep
	if targetOrder <= leftStep {
		return nil, ErrSkipNotForward
	}

	txErr := s.db.Transaction(func(tx *gorm.DB) error {
		// Conditional on the step read above, so a verify landing meanwhile
		// is not overwritten.
		moved := tx.Model(&models.ScenarioSession{}).
			Where("id = ? AND current_step = ?", session.ID, leftStep).
			Update("current_step", targetOrder)
		if moved.Error != nil {
			return fmt.Errorf("failed to move session: %w", moved.Error)
		}
		if moved.RowsAffected == 0 {
			return ErrSkipRaced
		}
		// completed_at is when the learner left the step: the target step's
		// time — its time_spent, the class view's timer — starts there.
		if err := tx.Model(&models.ScenarioStepProgress{}).
			Where("session_id = ? AND step_order >= ? AND step_order < ? AND status <> ?", session.ID, leftStep, targetOrder, "completed").
			Updates(map[string]any{"status": "skipped", "completed_at": time.Now()}).Error; err != nil {
			return fmt.Errorf("failed to mark steps skipped: %w", err)
		}
		return tx.Model(&models.ScenarioStepProgress{}).
			Where("session_id = ? AND step_order = ?", session.ID, targetOrder).
			Update("status", "active").Error
	})
	if txErr != nil {
		return nil, txErr
	}
	session.CurrentStep = targetOrder

	// No outro banner: the learner did not finish the step they leave.
	status := s.provisionNextStep(&session, targetOrder)
	if !status.NextStepProvisioning && !status.NextStepProvisioningFailed {
		s.emitIntroBanner(&session, targetOrder)
	}
	return &dto.SkipToStepResponse{StepOrder: targetOrder, StepProvisioningStatus: status}, nil
}

// testVerifyOutputLimit caps the output returned to the author: a runaway
// script must not turn into a megabyte JSON response.
const testVerifyOutputLimit = 16 * 1024

// TestVerifyScript runs a candidate verify script in the session's container
// and reports how it went. It writes nothing — no attempt counted, no step
// completed — so an author can try a check on their preview as often as they
// like without moving it.
func (s *ScenarioSessionService) TestVerifyScript(session *models.ScenarioSession, script string) (*dto.TestVerifyScriptResponse, error) {
	if err := RequireActiveSession(session); err != nil {
		return nil, err
	}
	if session.TerminalSessionID == nil {
		return nil, fmt.Errorf("%w: no terminal session attached", ErrSessionNotActive)
	}

	var current models.ScenarioStep
	if err := s.db.Where("scenario_id = ? AND \"order\" = ?", session.ScenarioID, session.CurrentStep).First(&current).Error; err != nil {
		return nil, fmt.Errorf("load the current step: %w", err)
	}
	terminalSessionID, err := s.stepTerminal(*session.TerminalSessionID, &current)
	if err != nil {
		return nil, err
	}

	started := time.Now()
	exitCode, output, err := RunVerifyScript(s.verificationService, terminalSessionID, script)
	if err != nil {
		return nil, err
	}
	if len(output) > testVerifyOutputLimit {
		output = output[:testVerifyOutputLimit] + "\n[output truncated]"
	}

	return &dto.TestVerifyScriptResponse{
		Passed:     exitCode == 0,
		ExitCode:   exitCode,
		Output:     output,
		DurationMs: time.Since(started).Milliseconds(),
	}, nil
}

// passCurrentStep marks the current step completed as passed and advances the
// run, with no check: an info step has none (its "verify" is clicking
// "next"), and a teacher's validation stands in for one.
func (s *ScenarioSessionService) passCurrentStep(session *models.ScenarioSession) (*dto.VerifyStepResponse, error) {
	now := time.Now()
	response := &dto.VerifyStepResponse{Passed: true}

	// Captured before the transaction: advanceToNextStep updates current_step
	// through GORM, which writes the new value back onto this struct, so after
	// the transaction session.CurrentStep is already the step just entered.
	leftStep := session.CurrentStep
	txErr := s.db.Transaction(func(tx *gorm.DB) error {
		nextStep, held, err := s.advanceToNextStep(tx, session, now)
		if err != nil {
			return err
		}
		response.NextStep, response.WaitingAtGate = nextStep, held
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	response.StepProvisioningStatus = s.finishAdvance(session, leftStep, response.NextStep)

	return response, nil
}

// SubmitQuiz scores a quiz answer set for the current step and advances the
// session. ScoreQuiz grades the answers under the step's scoring mode. The full submitted
// answer set is persisted as JSON on ScenarioStepProgress for the teacher
// dashboard. Quiz steps are graded but NOT gated — even a 0% quiz advances.
//
// TODO: per-question persistence — see issue #283 follow-up. Karim wants each
// answer persisted as it's submitted (so a tab close / network drop doesn't
// lose answered questions); a separate POST .../quiz-answer endpoint will
// cover that without changing this final-submission contract.
//
// A survey step goes through here too, but it is never scored: every question
// is optional (an empty submission is fine), the progress row stores the
// answers with no score, and the response never carries a correction.
func (s *ScenarioSessionService) SubmitQuiz(sessionID uuid.UUID, input dto.SubmitQuizInput) (*dto.SubmitQuizResponse, error) {
	var session models.ScenarioSession
	if err := s.db.Preload("Scenario.Machines.MachineTemplate").Preload("Scenario.Steps", func(db *gorm.DB) *gorm.DB {
		return db.Order("\"order\" ASC")
	}).Preload("StepProgress").Preload("Flags").First(&session, "id = ?", sessionID).Error; err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}
	// An advance is written before the next step is set up: a failed read
	// must not pass for "no terminal" and skip that setup silently.
	if err := DropForeignTerminal(s.db, &session); err != nil {
		return nil, err
	}

	if err := RequireActiveSession(&session); err != nil {
		return nil, err
	}
	if currentStepCompleted(&session) {
		return nil, ErrWaitingAtGate
	}

	// Find the current step
	currentStep := FindStepByOrder(session.Scenario.Steps, session.CurrentStep)
	if currentStep == nil {
		return nil, fmt.Errorf("current step (order=%d) not found", session.CurrentStep)
	}

	if !currentStep.AsksQuestions() {
		return nil, fmt.Errorf("current step is not a quiz or survey step")
	}
	isSurvey := currentStep.StepType == models.StepTypeSurvey
	// Reject empty quiz submissions (controller maps this to 400); a survey's
	// questions are all optional.
	if len(input.Answers) == 0 && !isSurvey {
		return nil, fmt.Errorf("answers are required")
	}

	// Load every question for this step so we can validate IDs and score
	// answers against the canonical correct_answer.
	var questions []models.ScenarioStepQuestion
	if err := s.db.Where("step_id = ?", currentStep.ID).Order("\"order\" ASC").Find(&questions).Error; err != nil {
		return nil, fmt.Errorf("failed to load questions: %w", err)
	}
	if len(questions) == 0 {
		return nil, fmt.Errorf("step has no questions")
	}

	// Build a lookup so we can reject answers with unknown question IDs and
	// score with O(1) per submitted answer.
	byID := make(map[uuid.UUID]models.ScenarioStepQuestion, len(questions))
	for _, q := range questions {
		byID[q.ID] = q
	}
	for qID := range input.Answers {
		if _, ok := byID[qID]; !ok {
			return nil, fmt.Errorf("answer references unknown question id %s", qID)
		}
	}

	response := &dto.SubmitQuizResponse{Total: len(questions)}
	answersJSON, err := json.Marshal(input.Answers)
	if err != nil {
		return nil, fmt.Errorf("failed to encode answers: %w", err)
	}
	if isSurvey {
		for qID, answer := range input.Answers {
			if problem := surveyAnswerProblem(byID[qID], answer); problem != "" {
				return nil, fmt.Errorf("answer to question %s: %s", qID, problem)
			}
		}
		return s.recordQuizProgress(&session, response, models.StepTypeSurvey, string(answersJSON), nil, nil)
	}

	graded := ScoreQuiz(*currentStep, questions, input.Answers)
	score := graded.Score
	// The grade and the per-question breakdown (correct_answer + explanation)
	// are readable from the browser's devtools once in the response. In exam
	// mode (show_immediate_feedback=false) the teacher chose to withhold both,
	// so the flag gates the API payload, not just what the UI renders (§7.5,
	// decided 2026-08-06). A preview is the author checking their own quiz, so
	// it always gets the full correction.
	if currentStep.ShowImmediateFeedback || session.IsPreview {
		response.Score = &score
		response.CorrectCount = &graded.CorrectCount
		response.PerQuestionResults = quizQuestionResults(questions, graded)
	}

	return s.recordQuizProgress(&session, response, models.StepTypeQuiz, string(answersJSON), &score, &graded.CorrectCount)
}

// recordQuizProgress writes a quiz or survey submission onto the current
// step's progress row, advances the session and fills in the response's next
// step. score and correctCount are nil for a survey, which is never scored.
func (s *ScenarioSessionService) recordQuizProgress(session *models.ScenarioSession, response *dto.SubmitQuizResponse, stepType, answersJSON string, score *float64, correctCount *int) (*dto.SubmitQuizResponse, error) {
	now := time.Now()
	// Captured before the transaction: advanceToNextStep updates current_step
	// through GORM, which writes the new value back onto this struct, so after
	// the transaction session.CurrentStep is already the step just entered.
	leftStep := session.CurrentStep
	txErr := s.db.Transaction(func(tx *gorm.DB) error {
		// Persist the score + answer payload + step_type on the progress row
		// so the teacher dashboard can report per-attempt grades without
		// joining ScenarioStep.
		if err := tx.Model(&models.ScenarioStepProgress{}).
			Where("session_id = ? AND step_order = ?", session.ID, session.CurrentStep).
			Updates(map[string]any{
				"step_type":          stepType,
				"quiz_score":         score,
				"quiz_correct_count": correctCount,
				"quiz_answers":       answersJSON,
			}).Error; err != nil {
			return fmt.Errorf("failed to persist quiz progress: %w", err)
		}

		// Mirror the just-persisted quiz score onto the in-memory progress
		// slice so advanceToNextStep's weighted grade calculation sees it.
		// The preloaded StepProgress slice was loaded before this update.
		for i := range session.StepProgress {
			if session.StepProgress[i].StepOrder == session.CurrentStep {
				session.StepProgress[i].StepType = stepType
				session.StepProgress[i].QuizScore = score
				session.StepProgress[i].QuizCorrectCount = correctCount
				break
			}
		}

		nextStep, held, err := s.advanceToNextStep(tx, session, now)
		if err != nil {
			return err
		}
		response.NextStep, response.WaitingAtGate = nextStep, held
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	response.StepProvisioningStatus = s.finishAdvance(session, leftStep, response.NextStep)

	return response, nil
}

// maxSurveyFreeTextRunes caps a free-text survey answer, counted in
// characters so an accented answer gets the same room as a plain one.
const maxSurveyFreeTextRunes = 4000

// surveyAnswerProblem says why a survey answer is not one its question could
// have produced, or "". Every survey question is optional, so "" (and "[]"
// for multi_answer) is always fine.
func surveyAnswerProblem(q models.ScenarioStepQuestion, answer string) string {
	switch q.QuestionType {
	case "free_text":
		if n := utf8.RuneCountInString(answer); n > maxSurveyFreeTextRunes {
			return fmt.Sprintf("free text is limited to %d characters (got %d)", maxSurveyFreeTextRunes, n)
		}
		return ""
	case "multiple_choice", "multi_answer":
		if answer == "" {
			return ""
		}
		options, problem := optionCount(q.Options)
		if problem != "" {
			return problem
		}
		if q.QuestionType == "multiple_choice" {
			index, err := strconv.Atoi(answer)
			if err != nil || strconv.Itoa(index) != answer || index < 0 || index >= options {
				return fmt.Sprintf("%q is not an option index (0 to %d)", answer, options-1)
			}
			return ""
		}
		var indexes []int
		if err := json.Unmarshal([]byte(answer), &indexes); err != nil {
			return fmt.Sprintf("%q is not a JSON array of option indexes", answer)
		}
		for _, index := range indexes {
			if index < 0 || index >= options {
				return fmt.Sprintf("%d is not an option index (0 to %d)", index, options-1)
			}
		}
		return ""
	default:
		return fmt.Sprintf("question_type %q cannot be answered in a survey", q.QuestionType)
	}
}

// quizQuestionResults is the post-submission correction, one entry per
// question in graded order.
func quizQuestionResults(questions []models.ScenarioStepQuestion, graded QuizGrade) []dto.QuizQuestionResult {
	results := make([]dto.QuizQuestionResult, 0, len(questions))
	for i, q := range questions {
		results = append(results, dto.QuizQuestionResult{
			QuestionID:    q.ID,
			Correct:       graded.Questions[i].Correct,
			CorrectAnswer: q.CorrectAnswer,
			Explanation:   q.Explanation,
			OptionPoints:  q.OptionPoints,
			EarnedPoints:  graded.Questions[i].Earned,
			MaxPoints:     graded.Questions[i].Max,
		})
	}
	return results
}

// SubmitFlag validates a flag submission for the current step.
func (s *ScenarioSessionService) SubmitFlag(sessionID uuid.UUID, submittedFlag string) (*dto.SubmitFlagResponse, error) {
	var session models.ScenarioSession
	if err := s.db.Preload("Scenario.Machines.MachineTemplate").Preload("Scenario.Steps", func(db *gorm.DB) *gorm.DB {
		return db.Order("\"order\" ASC")
	}).Preload("StepProgress").Preload("Flags").First(&session, "id = ?", sessionID).Error; err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}
	// An advance is written before the next step is set up: a failed read
	// must not pass for "no terminal" and skip that setup silently.
	if err := DropForeignTerminal(s.db, &session); err != nil {
		return nil, err
	}

	if err := RequireActiveSession(&session); err != nil {
		return nil, err
	}
	if currentStepCompleted(&session) {
		return nil, ErrWaitingAtGate
	}

	flag := findFlagByStepOrder(session.Flags, session.CurrentStep)
	if flag == nil {
		return nil, fmt.Errorf("no flag found for current step %d", session.CurrentStep)
	}

	// Check brute-force lockout
	const maxFlagAttempts = 20
	if flag.FlagAttempts >= maxFlagAttempts {
		return &dto.SubmitFlagResponse{
			Correct: false,
			Message: "Too many attempts. Flag submission locked for this step.",
		}, nil
	}

	// Validate the flag
	isCorrect := s.flagService.ValidateFlag(flag.ExpectedFlag, submittedFlag)

	now := time.Now()

	response := &dto.SubmitFlagResponse{
		Correct: isCorrect,
		Message: "Incorrect flag",
	}

	if !isCorrect {
		// For incorrect flags, update outside the transaction since no step advancement is needed
		s.db.Model(flag).Updates(map[string]any{
			"submitted_flag": submittedFlag,
			"submitted_at":   now,
			"is_correct":     false,
			"flag_attempts":  gorm.Expr("flag_attempts + 1"),
		})
		return response, nil
	}

	response.Message = "Correct flag"

	// For correct flags, update the flag record inside the transaction to ensure
	// atomicity with step advancement — if the transaction fails, the flag
	// won't be incorrectly marked as correct while the step hasn't advanced.
	// Captured before the transaction: advanceToNextStep updates current_step
	// through GORM, which writes the new value back onto this struct, so after
	// the transaction session.CurrentStep is already the step just entered.
	leftStep := session.CurrentStep
	txErr := s.db.Transaction(func(tx *gorm.DB) error {
		// Update flag record inside the transaction
		if err := tx.Model(flag).Updates(map[string]any{
			"submitted_flag": submittedFlag,
			"submitted_at":   now,
			"is_correct":     true,
			"flag_attempts":  gorm.Expr("flag_attempts + 1"),
		}).Error; err != nil {
			return fmt.Errorf("failed to update flag: %w", err)
		}

		nextStep, held, err := s.advanceToNextStep(tx, &session, now)
		if err != nil {
			return err
		}
		response.NextStep, response.WaitingAtGate = nextStep, held

		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	response.StepProvisioningStatus = s.finishAdvance(&session, leftStep, response.NextStep)

	return response, nil
}

// runTranslations are the translations of the labs of runs into the
// languages they are played in, so a run is listed in its own language.
func runTranslations(db *gorm.DB, runs []models.ScenarioSession) (ScenarioTranslations, error) {
	scenarioIDs := make([]uuid.UUID, 0, len(runs))
	locales := make([]string, 0, len(runs))
	for _, run := range runs {
		scenarioIDs = append(scenarioIDs, run.ScenarioID)
		locales = append(locales, run.Locale)
	}
	return LoadScenarioTranslations(db, scenarioIDs, locales)
}

// GetMySessions returns all scenario sessions for the authenticated user.
func (s *ScenarioSessionService) GetMySessions(userID string) ([]dto.MySessionResponse, error) {
	var sessions []models.ScenarioSession
	if err := s.db.Preload("Scenario", func(db *gorm.DB) *gorm.DB {
		return db.Select("id, title, crash_traps, organization_id")
	}).Preload("StepProgress").
		Where("user_id = ?", userID).
		Order("started_at DESC").
		Find(&sessions).Error; err != nil {
		return nil, fmt.Errorf("failed to fetch sessions: %w", err)
	}

	terminals, err := terminalsForSessions(s.db, sessions)
	if err != nil {
		return nil, err
	}
	withheld, err := WithheldGradeSessions(s.db, sessions)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve grade visibility: %w", err)
	}
	scenarioIDs, _ := gradedRunKeys(sessions)
	examLocked, err := ExamLockedRuns(s.db, scenarioIDs, []string{userID})
	if err != nil {
		return nil, fmt.Errorf("failed to resolve exam attempts: %w", err)
	}
	translations, err := runTranslations(s.db, sessions)
	if err != nil {
		return nil, fmt.Errorf("failed to read the labs' translations: %w", err)
	}

	result := make([]dto.MySessionResponse, 0, len(sessions))
	for _, session := range sessions {
		totalSteps := len(session.StepProgress)
		completedSteps := 0
		for _, sp := range session.StepProgress {
			if sp.Status == "completed" {
				completedSteps++
			}
		}

		terminal := terminalFor(terminals, &session)
		mode := RunResumeMode(&session, terminal, session.Scenario.CrashTraps)
		resp := dto.MySessionResponse{
			ID:                session.ID,
			ScenarioID:        session.ScenarioID,
			ScenarioTitle:     translations.Text(session.Scenario, session.Locale).Title,
			TrainerID:         session.TrainerID,
			Status:            session.Status,
			ProvisioningPhase: session.ProvisioningPhase,
			Grade:             session.Grade,
			GradeWithheld:     withheld[session.ID],
			ExamLocked:        lockedRunOf(examLocked, session),
			CurrentStep:       session.CurrentStep,
			TotalSteps:        totalSteps,
			CompletedSteps:    completedSteps,
			StartedAt:         session.StartedAt,
			CompletedAt:       session.CompletedAt,
			TerminalSessionID: session.TerminalSessionID,
			IsPreview:         session.IsPreview,
			Resumable:         mode != ResumeModeNone,
			EndsOnStop:        EndsOnStop(&session, terminal, session.Scenario.CrashTraps),
			ResumeMode:        string(mode),
			OrganizationID:    RunOrganization(terminal, &session.Scenario),
			Locale:            session.Locale,
		}
		if resp.GradeWithheld {
			resp.Grade = nil
		}
		result = append(result, resp)
	}
	return result, nil
}

// ErrSessionNotAbandonable marks an abandon refused because the run is already
// over — completed or abandoned — or does not exist. It is a state conflict
// the caller can read, not a failure: answered as a 500 it made an abandon
// that had already succeeded look like one that had not, and the natural
// reaction to that is to retry a call that will refuse again for the same
// reason.
var ErrSessionNotAbandonable = errors.New("session is not abandonable")

// AbandonOwnRun is the learner's own abandon. A run whose exam was submitted
// is refused: abandoning it is the first half of starting over, and the second
// half would be refused, leaving the learner with neither run.
func (s *ScenarioSessionService) AbandonOwnRun(session *models.ScenarioSession) error {
	if !session.IsPreview {
		if err := RefuseIfExamLocked(s.db, session.UserID, session.ScenarioID); err != nil {
			return err
		}
	}
	return s.AbandonSession(session.ID)
}

// CleanUpDeletedScenario abandons every open run of a scenario and deletes its
// assignments, so no learner keeps a run or a class card on a deleted lab,
// and deletes its machines, switches and cables. The lab's machine templates
// stay: deleting a lab never deletes a template, its own one becomes unused
// for its managers to keep, promote or delete. It takes the db so callers can
// run it inside their delete transaction, before or after the scenario row is
// deleted, and returns the abandoned runs for
// ReleaseTerminals after the commit.
func CleanUpDeletedScenario(db *gorm.DB, scenarioID uuid.UUID) ([]models.ScenarioSession, error) {
	runs, err := AbandonOpenRuns(db, "scenario_id = ?", scenarioID)
	if err != nil {
		return nil, fmt.Errorf("abandon sessions: %w", err)
	}
	if err := db.Where("scenario_id = ?", scenarioID).Delete(&models.ScenarioAssignment{}).Error; err != nil {
		return nil, fmt.Errorf("delete assignments: %w", err)
	}
	if err := deleteLabNetwork(db, scenarioID); err != nil {
		return nil, err
	}
	return runs, nil
}

// deleteLabNetwork soft-deletes the deleted lab's cables, switches and
// machines: they go with it, as nothing runs them any more.
func deleteLabNetwork(db *gorm.DB, scenarioID uuid.UUID) error {
	for _, part := range []any{&models.ScenarioCable{}, &models.ScenarioSwitch{}, &models.ScenarioMachine{}} {
		if err := db.Where("scenario_id = ?", scenarioID).Delete(part).Error; err != nil {
			return fmt.Errorf("delete the lab's %T rows: %w", part, err)
		}
	}
	return nil
}

// AbandonOpenRuns abandons the open runs matching query/args and returns them
// with their terminal session ids, read from the same statement so only the
// runs actually abandoned are released. The condition is a required argument
// so no caller can abandon every open run on the platform by forgetting it.
func AbandonOpenRuns(db *gorm.DB, query string, args ...any) ([]models.ScenarioSession, error) {
	var runs []models.ScenarioSession
	err := db.Where(query, args...).Model(&runs).
		Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}, {Name: "user_id"}, {Name: "terminal_session_id"}}}).
		Where("status IN ?", models.OpenSessionStatuses).
		Updates(map[string]any{"status": "abandoned"}).Error
	if err != nil {
		return nil, err
	}
	return runs, nil
}

// ReleaseTerminals deletes the terminals of abandoned runs, best-effort: a
// failure is logged and never undoes the abandon. Stopping is not enough: a
// stopped terminal keeps its share of the plan's CPU/RAM budget by design, so
// every abandoned run left stopped drains the learner's allowance until
// nothing launches. Call it outside any transaction: DeleteSession calls
// tt-backend and writes through its own db handle. Only a terminal of the
// run's own user is released (TerminalOfAnotherUser); runs must carry UserID.
func ReleaseTerminals(db *gorm.DB, deleteTerminal TerminalDeleteFunc, runs []models.ScenarioSession) {
	for _, run := range runs {
		if run.TerminalSessionID == nil || *run.TerminalSessionID == "" || TerminalOfAnotherUser(db, &run) {
			continue
		}
		if deleteTerminal == nil {
			slog.Error("terminal to delete but no delete callback is wired — container left running",
				"terminal_session_id", *run.TerminalSessionID, "session_id", run.ID)
			continue
		}
		if err := deleteTerminal(*run.TerminalSessionID); err != nil {
			slog.Warn("failed to delete the terminal of an abandoned run",
				"session_id", run.ID, "terminal_session_id", *run.TerminalSessionID, "err", err)
		}
	}
}

// TerminalOfAnotherUser reports whether the run points at a terminal held by
// someone other than the run's user. A run row could once be created with any
// terminal id, so the id alone proves nothing: such a run must never act on,
// or release, that container. A missing terminal row is not another user's.
// An owner that cannot be read counts as another user's (fail closed).
func TerminalOfAnotherUser(db *gorm.DB, run *models.ScenarioSession) bool {
	foreign, err := terminalOfAnotherUser(db, run)
	return foreign || err != nil
}

func terminalOfAnotherUser(db *gorm.DB, run *models.ScenarioSession) (bool, error) {
	if run.TerminalSessionID == nil || *run.TerminalSessionID == "" {
		return false, nil
	}
	var owners []string
	// Unscoped: a soft-deleted terminal still has its owner.
	if err := db.Unscoped().Model(&terminalModels.Terminal{}).Where("session_id = ?", *run.TerminalSessionID).
		Pluck("user_id", &owners).Error; err != nil {
		slog.Error("could not read the owner of a run's terminal", "session_id", run.ID, "err", err)
		return false, fmt.Errorf("read the owner of the run's terminal: %w", err)
	}
	if len(owners) > 0 && owners[0] != run.UserID {
		slog.Warn("run points at a terminal of another user — left alone",
			"session_id", run.ID, "terminal_session_id", *run.TerminalSessionID)
		return true, nil
	}
	return false, nil
}

// DropForeignTerminal forgets, on this loaded copy only, a terminal id that
// names another user's terminal: everything after the load then treats the
// run as one with no terminal attached. Every load of a run that acts on its
// terminal (exec, console, start, history, handing the id back) calls it.
// When the owner cannot be read the id is dropped too, and the error returned
// for callers that must not mistake a failed read for "no terminal".
func DropForeignTerminal(db *gorm.DB, run *models.ScenarioSession) error {
	foreign, err := terminalOfAnotherUser(db, run)
	if foreign || err != nil {
		run.TerminalSessionID = nil
	}
	return err
}

// AbandonSession marks a session as abandoned. Which statuses qualify is
// owned by models.OpenSessionStatuses; see there for why each one is in.
//
// The running setup goroutine is safe against this: all its status writes are
// gated on WHERE status='provisioning', so once we flip to abandoned here it
// can no longer resurrect the session.
func (s *ScenarioSessionService) AbandonSession(sessionID uuid.UUID) error {
	result := s.db.Model(&models.ScenarioSession{}).
		Where("id = ? AND status IN ?", sessionID, models.OpenSessionStatuses).
		Update("status", "abandoned")

	if result.Error != nil {
		return fmt.Errorf("failed to abandon session: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("%w: session not found, already finished or already abandoned", ErrSessionNotAbandonable)
	}

	return nil
}

// FindSessionByTerminal returns the most recent scenario session attached to a
// terminal session, or an error when the terminal is not running one (an
// ordinary dashboard terminal, typically).
//
// Canonical owner of the "which run is this terminal running?" lookup: the
// by-terminal endpoint the frontend polls and the crash-trap permadeath path
// must never disagree about which run a reused terminal belongs to.
func (s *ScenarioSessionService) FindSessionByTerminal(terminalSessionID string) (*models.ScenarioSession, error) {
	var session models.ScenarioSession
	// A lab run's machine leads to the run, which names its main machine.
	terminals, err := terminalModels.RunSessionIDs(s.db, terminalSessionID)
	if err != nil {
		return nil, err
	}
	// A run whose user is not the terminal's owner never shadows the owner's run.
	err = s.db.Where("terminal_session_id IN ?", terminals).
		Where("NOT EXISTS (SELECT 1 FROM terminals t WHERE t.session_id = ? AND t.user_id <> scenario_sessions.user_id)", terminalSessionID).
		Order("created_at DESC").
		First(&session).Error
	if err != nil {
		return nil, err
	}
	return &session, nil
}

// EndCrashTrapRun applies permadeath: the learner's shell was SIGKILLed (close
// code 4137) in a crash_traps run, so the run is abandoned and the container
// deleted — deleted, not stopped, because a stopped persistent container is
// resumable. Platform stops close the console with 4300 (tt#145) and never
// reach here. Known gaps: stops tt-backend did not start (cluster evacuate,
// an operator's `incus stop`, OOM) still close with 4137, so drain sessions
// before Incus maintenance; a trap that halts or powers off the container ends
// the run only if init's teardown SIGKILLs the shell (a SIGTERM or SIGHUP
// leaves it open).
//
// Only crash_traps scenarios arm this. Anywhere else (an ordinary scenario, or
// a terminal with no scenario session at all) a killed shell stays the
// recoverable accident it has always been, and this is a no-op.
//
// Called from a websocket teardown with no request to answer and nobody
// waiting on a result, so it reports through logs rather than an error: every
// "nothing to do here" branch is an expected outcome, not a failure.
func (s *ScenarioSessionService) EndCrashTrapRun(terminalSessionID string) {
	if terminalSessionID == "" {
		return
	}

	session, err := s.FindSessionByTerminal(terminalSessionID)
	if err != nil {
		return // plain terminal, not a scenario run
	}

	var scenario models.Scenario
	if err := s.db.Select("id", "crash_traps").
		First(&scenario, "id = ?", session.ScenarioID).Error; err != nil {
		slog.Warn("could not read the scenario behind a killed shell",
			"session_id", session.ID, "scenario_id", session.ScenarioID, "err", err)
		return
	}
	if !scenario.CrashTraps {
		return
	}

	if err := s.AbandonSession(session.ID); err != nil {
		// AbandonSession only matches active/provisioning rows, so this is the
		// ordinary outcome for a run that had already ended.
		slog.Debug("crash-trap kill hit a run that was already over",
			"session_id", session.ID, "status", session.Status)
		return
	}
	s.tryDeleteTerminal(terminalSessionID, session.ID)
	slog.Info("crash trap ended the run: the learner's shell was killed",
		"session_id", session.ID, "scenario_id", session.ScenarioID,
		"terminal_session_id", terminalSessionID)
}

// tryDeleteTerminal deletes a terminal session the run is done with — a crash
// trap's, a rebuild's that will not finish, or a completed run's machine in
// the browser (best-effort, logs on failure).
func (s *ScenarioSessionService) tryDeleteTerminal(terminalSessionID string, sessionID uuid.UUID) {
	if s.deleteTerminal == nil {
		slog.Error("terminal to delete but no delete callback is wired — container left running",
			"terminal_session_id", terminalSessionID, "session_id", sessionID)
		return
	}
	if err := s.deleteTerminal(terminalSessionID); err != nil {
		slog.Error("failed to delete terminal — container may be orphaned",
			"terminal_session_id", terminalSessionID, "session_id", sessionID, "err", err)
	}
}

// hintsRevealedAt returns how many hints the learner has revealed on a step,
// capped at the step's current hint count: editing a step's hint can leave
// fewer hints than the learner had already revealed.
func hintsRevealedAt(progress []models.ScenarioStepProgress, stepOrder, totalHints int) int {
	for _, sp := range progress {
		if sp.StepOrder == stepOrder {
			return min(sp.HintsRevealed, totalHints)
		}
	}
	return 0
}

// RevealHint reveals a progressive hint for a given step in a session.
// Hints must be revealed sequentially (level 1 before level 2, etc.).
// Re-reading an already revealed hint is idempotent.
func (s *ScenarioSessionService) RevealHint(sessionID uuid.UUID, stepOrder int, level int) (*dto.RevealHintResponse, error) {
	// 1. Load session, verify it's active
	var session models.ScenarioSession
	if err := s.db.First(&session, "id = ?", sessionID).Error; err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}
	if err := RequireActiveSession(&session); err != nil {
		return nil, err
	}

	// 2. Load step progress, verify step is not locked
	var progress models.ScenarioStepProgress
	if err := s.db.Where("session_id = ? AND step_order = ?", sessionID, stepOrder).First(&progress).Error; err != nil {
		return nil, fmt.Errorf("step progress not found: %w", err)
	}
	if progress.Status == "locked" {
		return nil, fmt.Errorf("step is locked")
	}

	// 3. Find the step model (by scenario_id + order)
	var step models.ScenarioStep
	if err := s.db.Where("scenario_id = ? AND \"order\" = ?", session.ScenarioID, stepOrder).First(&step).Error; err != nil {
		return nil, fmt.Errorf("step not found: %w", err)
	}

	// 4. Load this step's hints in the session's language
	hints, err := StepHints(s.db, step, session.Locale)
	if err != nil {
		return nil, err
	}
	totalHints := len(hints)
	if totalHints == 0 {
		return nil, fmt.Errorf("no hints available for this step")
	}

	// 5. Validate level bounds
	if level < 1 || level > totalHints {
		return nil, fmt.Errorf("invalid hint level %d (must be between 1 and %d)", level, totalHints)
	}

	// 6. Enforce sequential reveal: level must be <= hints_revealed + 1
	if level > progress.HintsRevealed+1 {
		return nil, fmt.Errorf("must reveal hint %d before hint %d", progress.HintsRevealed+1, level)
	}

	// 7. Pick the hint at this level
	hint := hints[level-1]

	// 8. If level > hints_revealed: update hints_revealed (idempotent for re-reads).
	// Only ever raised: two reveals racing must not lower the count a
	// challenge's hint penalty is read from.
	if level > progress.HintsRevealed {
		if err := s.db.Model(&models.ScenarioStepProgress{}).
			Where("session_id = ? AND step_order = ? AND hints_revealed < ?", sessionID, stepOrder, level).
			Update("hints_revealed", level).Error; err != nil {
			return nil, fmt.Errorf("failed to record the hint: %w", err)
		}
	}

	return &dto.RevealHintResponse{
		Level:   level,
		Content: hint.Content,
		Total:   totalHints,
	}, nil
}

// advanceToNextStep is the one way a run moves forward: it marks the current
// step completed, then either completes the session (last step), holds the run
// on the step it just finished (the class's step gate covers the next step), or
// enters the next step. It returns the step entered, nil when the session
// completed or when held; held tells those two apart.
func (s *ScenarioSessionService) advanceToNextStep(tx *gorm.DB, session *models.ScenarioSession, now time.Time) (next *int, held bool, err error) {
	if err := markCurrentStepCompleted(tx, session, now); err != nil {
		return nil, false, err
	}
	nextOrder, hasNext := nextStepOrder(session.Scenario.Steps, session.CurrentStep)
	if !hasNext {
		return nil, false, completeSession(tx, session, now)
	}
	gate, err := stepGateOf(tx, session)
	if err != nil {
		return nil, false, fmt.Errorf("failed to read the step gate: %w", err)
	}
	if gateHoldsAfter(session.Scenario.Steps, session.CurrentStep, gate) {
		return nil, true, nil
	}
	if err := enterStep(tx, session, nextOrder); err != nil {
		return nil, false, err
	}
	return &nextOrder, false, nil
}

// markCurrentStepCompleted marks the run's current step completed with the
// time spent on it, measured from when the learner started it:
//   - Step 0: from session start
//   - Other steps: from when the previous step was completed (or skipped)
func markCurrentStepCompleted(tx *gorm.DB, session *models.ScenarioSession, now time.Time) error {
	var stepProgress models.ScenarioStepProgress
	if err := tx.Where("session_id = ? AND step_order = ?", session.ID, session.CurrentStep).First(&stepProgress).Error; err == nil {
		stepStartTime := session.StartedAt
		// Find the previous step's completion time — or the skip that left it
		var prevStep models.ScenarioStepProgress
		if err := tx.Where("session_id = ? AND step_order < ? AND status IN ?",
			session.ID, session.CurrentStep, []string{"completed", "skipped"}).
			Order("step_order DESC").First(&prevStep).Error; err == nil && prevStep.CompletedAt != nil {
			stepStartTime = *prevStep.CompletedAt
		}
		timeSpent := int(now.Sub(stepStartTime).Seconds())
		if err := tx.Model(&models.ScenarioStepProgress{}).
			Where("session_id = ? AND step_order = ?", session.ID, session.CurrentStep).
			Updates(map[string]any{
				"status":             "completed",
				"completed_at":       now,
				"time_spent_seconds": timeSpent,
			}).Error; err != nil {
			return fmt.Errorf("failed to mark step completed: %w", err)
		}
	} else {
		// Fallback: update without time calculation
		if err := tx.Model(&models.ScenarioStepProgress{}).
			Where("session_id = ? AND step_order = ?", session.ID, session.CurrentStep).
			Updates(map[string]any{
				"status":       "completed",
				"completed_at": now,
			}).Error; err != nil {
			return fmt.Errorf("failed to mark step completed: %w", err)
		}
	}
	return nil
}

// completeSession ends the run on its last step, with its weighted grade.
func completeSession(tx *gorm.DB, session *models.ScenarioSession, now time.Time) error {
	// Calculate weighted grade: each step contributes its own weight.
	//   terminal/flag/info → 1.0 if completed else 0.0
	//   quiz               → progress.QuizScore (0 if nil)
	//   survey             → not graded
	// Mirror the just-applied "completed" status onto the in-memory
	// session.StepProgress slice for the current step so the helper
	// counts it as completed. Quiz scores must be set on the in-memory
	// slice by the caller (SubmitQuiz) before reaching here.
	for i := range session.StepProgress {
		if session.StepProgress[i].StepOrder == session.CurrentStep {
			session.StepProgress[i].Status = "completed"
			if session.StepProgress[i].CompletedAt == nil {
				completedAt := now
				session.StepProgress[i].CompletedAt = &completedAt
			}
			break
		}
	}
	// A run with nothing gradable (only surveys) stores no grade.
	var grade *float64
	if HasGradableStep(session.Scenario.Steps) {
		weighted := ComputeWeightedGradeFromLoaded(session.Scenario.Steps, session.StepProgress, nil)
		grade = &weighted
	}

	// Mark session as completed with grade
	if err := tx.Model(session).Updates(map[string]any{
		"status":       "completed",
		"completed_at": now,
		"grade":        grade,
	}).Error; err != nil {
		return fmt.Errorf("failed to mark session completed: %w", err)
	}
	session.Status = "completed"
	return nil
}

// finishAdvance does, once an advance is committed, what the run reached
// needs: the transition into next, or, for a run that completed, the end of
// its machine in the learner's browser.
func (s *ScenarioSessionService) finishAdvance(session *models.ScenarioSession, leftStep int, next *int) dto.StepProvisioningStatus {
	if next != nil {
		return s.runStepTransition(session, leftStep, *next)
	}
	if session.Status == "completed" {
		s.endLocalMachine(session)
		// After the commit: a failed count must not roll back the run's end.
		countGuestChallengeRun(s.db, session, ChallengeEventFinish)
	}
	return dto.StepProvisioningStatus{}
}

// endLocalMachine ends the terminal of a run in the learner's browser that is
// over, so the learner, who has one live at a time, may launch the next lab
// (plan rule 8). The sweep then closes the tab and forgets it. A container
// is kept: the learner may still look around in it until it expires.
func (s *ScenarioSessionService) endLocalMachine(session *models.ScenarioSession) {
	if session.TerminalSessionID == nil || !terminalModels.SessionCapabilities(*session.TerminalSessionID).OneLiveRunPerLearner ||
		TerminalOfAnotherUser(s.db, session) {
		return
	}
	s.tryDeleteTerminal(*session.TerminalSessionID, session.ID)
}

// enterStep moves the run from its current step to nextOrder and unlocks it.
// The move is conditional on the step the caller read, so two concurrent
// advances cannot both move the run: the loser gets ErrSkipRaced.
func enterStep(tx *gorm.DB, session *models.ScenarioSession, nextOrder int) error {
	moved := tx.Model(&models.ScenarioSession{}).
		Where("id = ? AND current_step = ?", session.ID, session.CurrentStep).
		Update("current_step", nextOrder)
	if moved.Error != nil {
		return fmt.Errorf("failed to advance step: %w", moved.Error)
	}
	if moved.RowsAffected == 0 {
		return ErrSkipRaced
	}
	session.CurrentStep = nextOrder

	if err := tx.Model(&models.ScenarioStepProgress{}).
		Where("session_id = ? AND step_order = ?", session.ID, nextOrder).
		Update("status", "active").Error; err != nil {
		return fmt.Errorf("failed to unlock next step: %w", err)
	}
	return nil
}

// deploySingleFlagToContainer pushes the flag for a specific step into the student's container.
// This is called on step transitions so that each flag is deployed only after its step's
// background script has run (which may create the directories the flag path depends on).
//
// It returns an error only when a flag that should have landed did not. Having
// nothing to deploy, and the deliberate policy skips (crash_traps placing its
// own flags, a path outside the allowlist), are not failures — they are logged
// and reported as success, because no step is left unsolvable by them.
func (s *ScenarioSessionService) deploySingleFlagToContainer(terminalSessionID string, scenario *models.Scenario, flags []models.ScenarioFlag, stepOrder int) error {
	if s.verificationService == nil {
		return nil
	}

	flag := findFlagByStepOrder(flags, stepOrder)
	if flag == nil {
		return nil // No flag for this step (step may not have HasFlag enabled)
	}

	// The step definition carries FlagPath
	step := FindStepByOrder(scenario.Steps, stepOrder)
	if step == nil {
		return nil
	}

	// Determine the target path for the flag file.
	//
	// No declared path means the scenario places the flag itself — through its
	// background script, which receives the value in OCF_FLAG_CURRENT. Writing
	// one anyway put the answer at a guessable /tmp path, which is a leak in
	// exactly the way the crash_traps branch below already said it was: a step
	// whose whole point is that the learner must work out where to look is
	// solved by listing /tmp instead.
	//
	// crash_traps kept its own early return for the same reason (setup.sh
	// places flags from config.json there); the rule was always about who owns
	// placement, never about that one flavour of scenario.
	flagPath := step.FlagPath
	if flagPath == "" {
		return nil
	}

	// Validate flag path - prevent path traversal
	if strings.Contains(flagPath, "..") {
		slog.Warn("skipping flag deployment: path contains '..'", "step_order", flag.StepOrder, "path", flagPath)
		return nil
	}
	allowedPrefixes := defaultAllowedFlagPaths
	if scenario.AllowedFlagPaths != "" {
		allowedPrefixes = parseAllowedFlagPaths(scenario.AllowedFlagPaths)
	}
	if !isFlagPathAllowed(flagPath, allowedPrefixes) {
		slog.Warn("skipping flag deployment: path not in allowed prefix", "step_order", flag.StepOrder, "path", flagPath)
		return nil
	}

	// Push the flag file to the container (with trailing newline for clean cat output)
	if err := s.verificationService.PushFile(terminalSessionID, flagPath, flag.ExpectedFlag+"\n", "0644"); err != nil {
		slog.Warn("failed to deploy flag to container", "step_order", flag.StepOrder, "path", flagPath, "err", err)
		return fmt.Errorf("failed to deploy flag for step %d: %w", flag.StepOrder, err)
	}
	return nil
}

// deployChallengeConfig pushes /etc/challenge/config.json to the run's containers.
// This is required for crash_traps scenarios where setup.sh reads flags from this file.
// The config contains the student ID, all flags (keyed by step order), and the initial password.
func (s *ScenarioSessionService) deployChallengeConfig(terminalSessionID string, scenario *models.Scenario, session *models.ScenarioSession, userID string) error {
	if s.verificationService == nil {
		return fmt.Errorf("verification service not available")
	}

	// Build the flags map: {"0": "FLAG{...}", "1": "FLAG{...}", ...}
	flagsMap := make(map[string]string)
	for _, flag := range session.Flags {
		flagsMap[fmt.Sprintf("%d", flag.StepOrder)] = flag.ExpectedFlag
	}

	config := map[string]any{
		"student_id":       userID,
		"challenge":        scenario.Name,
		"initial_password": "challenge2026",
		"flags":            flagsMap,
	}

	configJSON, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal challenge config: %w", err)
	}

	// Push to /tmp/ (tt-backend restricts paths), setup.sh will move it. Every
	// machine of a lab run gets it: any of them may run the setup that reads it.
	for _, terminalID := range s.runTerminals(terminalSessionID) {
		if err := s.verificationService.PushFile(terminalID, "/tmp/challenge_config.json", string(configJSON), "0600"); err != nil {
			return fmt.Errorf("failed to push challenge config: %w", err)
		}
	}

	slog.Info("deployed challenge config", "session_id", session.ID, "flags_count", len(flagsMap))
	return nil
}

// maxInlineScriptSize is the max script size that can be passed as a command argument.
// tt-backend limits each exec argument to 4KB; scripts larger than this
// are pushed as temp files and executed from disk.
const maxInlineScriptSize = 4000

// Background script execution timeouts, in seconds.
// The initial setup gets a longer timeout because it typically runs the full
// environment setup (user creation, service provisioning, package installs, etc.).
const (
	bgScriptTimeoutInitial = 300 // 5 minutes for initial setup
	bgScriptTimeoutDefault = 30  // subsequent steps, unless the step overrides it

	// MaxBackgroundTimeoutSeconds is the ceiling on what a step may declare:
	// a learner waits for it.
	MaxBackgroundTimeoutSeconds = 600
)

// effectiveTimeout resolves how long a step's background script may run.
// An explicit per-step value always wins; otherwise the initial setup gets the
// long budget and later steps the default.
//
// The clamp is here, at the single point every caller reads the value through,
// rather than only at the API boundary: BackgroundTimeoutSeconds also arrives
// by import, by seed and by duplication, and none of those pass through the
// entity DTOs. Clamping on read is the one place none of them can bypass.
//
// steps are the scenario's, which is what says whether this one is its first.
func effectiveTimeout(steps []models.ScenarioStep, step *models.ScenarioStep) int {
	if step.BackgroundTimeoutSeconds > 0 {
		return min(step.BackgroundTimeoutSeconds, MaxBackgroundTimeoutSeconds)
	}
	if isInitialSetup(steps, step) {
		return bgScriptTimeoutInitial
	}
	return bgScriptTimeoutDefault
}

// isInitialSetup reports whether a script builds from a bare container: no step
// of the scenario comes before it. That is the scenario's first step whatever
// its number — editor-made scenarios start at 1, seeded ones at 0 — and the
// order=-1 sentinel used for the scenario-level setup script.
func isInitialSetup(steps []models.ScenarioStep, step *models.ScenarioStep) bool {
	return !slices.ContainsFunc(steps, func(other models.ScenarioStep) bool { return other.Order < step.Order })
}

// executeBackgroundScript runs a step's background script in the student's container.
// Returns nil on success, an error if the script could not be pushed/executed or exited non-zero.
//
// Small scripts (<=4000 bytes) are passed inline via /bin/sh -c.
// Large scripts are pushed as temp files via PushFile, then executed from disk
// and cleaned up afterward, to avoid tt-backend's 4KB exec argument limit.
func (s *ScenarioSessionService) executeBackgroundScript(terminalSessionID string, scenario *models.Scenario, step *models.ScenarioStep, env map[string]string) (string, error) {
	bgScript := step.BackgroundScript
	if bgScript == "" {
		return "", nil
	}
	if s.verificationService == nil {
		return "", fmt.Errorf("verification service not available")
	}
	timeout := effectiveTimeout(scenario.Steps, step)
	exitCode, stdout, stderr, err := s.runBuildScript(terminalSessionID, bgScript, step.Order, env, timeout)

	if err != nil {
		slog.Error("background script failed to execute", "step_order", step.Order, "err", err, "stdout", truncateLog(stdout), "stderr", truncateLog(stderr))
		return stdout, fmt.Errorf("script execution failed: %w", err)
	}
	if exitCode != 0 {
		slog.Error("background script exited with non-zero code", "step_order", step.Order, "exit_code", exitCode, "stdout", truncateLog(stdout), "stderr", truncateLog(stderr))
		return stdout, fmt.Errorf("script exited with code %d: %s", exitCode, stderr)
	}
	slog.Info("background script completed", "step_order", step.Order, "exit_code", 0)
	return stdout, nil
}

// runBuildScript runs a script that builds a run's machine — the machine's
// setup script or a step's background script — as every run does: through
// its shebang's interpreter, with set -e injected so any failing command
// stops it rather than leave a broken environment behind, pushed to a file
// under /root/ when too long to pass inline.
func (s *ScenarioSessionService) runBuildScript(terminalSessionID, script string, order int, env map[string]string, timeout int) (int, string, string, error) {
	tmpPath := fmt.Sprintf("/root/.ocf_bg_%d.sh", order)
	return runScriptInContainer(s.verificationService, terminalSessionID, models.ParseShebang(script), models.ScriptAsRun(script), tmpPath, env, timeout)
}

// MachineSetupResult is what the machine's setup script did on a test boot:
// what it printed and its exit status.
type MachineSetupResult struct {
	Output   string
	ExitCode int
	// FromBuild is the template build the machine was copied from, its
	// script already run; then nothing ran here.
	FromBuild string
}

// RunMachineSetup runs the setup script of run's machine on terminalSessionID
// as a lab run's setup runs it (machineSetupScript, runBuildScript, the run's
// environment and its initial-setup timeout), then closes the build window
// whatever the script did. A machine copied from a template build ran it
// already: nothing runs. For a test boot: a run of no lab, so no lexicon and
// no flags.
func (s *ScenarioSessionService) RunMachineSetup(terminalSessionID string, run *models.Scenario) (MachineSetupResult, error) {
	defer s.finishBuildOrFail(uuid.Nil, terminalSessionID)
	script, err := s.machineSetupScript(terminalSessionID, run)
	if err != nil {
		return MachineSetupResult{}, err
	}
	if script == "" {
		return MachineSetupResult{FromBuild: s.templateBuildCopiedInto(terminalSessionID)}, nil
	}
	exitCode, stdout, stderr, err := s.runBuildScript(terminalSessionID, script, scenarioSetupOrder,
		provisioningEnv(run, ""), bgScriptTimeoutInitial)
	return MachineSetupResult{Output: combinedOutput(stdout, stderr), ExitCode: exitCode}, err
}

// findExistingSession reports the session that stands between this learner and a
// new run of this scenario, and how it can be resumed.
//
// A session in one of the blocking statuses is not automatically a run the
// learner can return to: its terminal may be gone underneath it. Such a session
// is a zombie (ResumeModeNone) and the caller may abandon it; any other mode is a
// real run — live, paused or to rebuild — the learner should resume rather
// than relaunch.
//
// This is the single definition of that rule. The launch path evaluates it inside
// its transaction and acts on it; the availability endpoint evaluates it read-only
// through HasResumableRun and GetResumableRuns, so the button and the card
// cannot disagree.
func findExistingSession(db *gorm.DB, userID string, scenarioID uuid.UUID) (*models.ScenarioSession, ResumeMode, error) {
	var existing models.ScenarioSession
	err := db.Where("user_id = ? AND scenario_id = ? AND status IN ?",
		userID, scenarioID, models.OpenSessionStatuses).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ResumeModeNone, nil
	}
	if err != nil {
		return nil, ResumeModeNone, fmt.Errorf("failed to check for an existing session: %w", err)
	}
	mode, err := resumeModeOf(db, &existing)
	if err != nil {
		return nil, ResumeModeNone, err
	}
	return &existing, mode, nil
}

// resumeModeOf loads what RunResumeMode needs to judge one run — its terminal
// and whether its scenario has crash traps — and applies it.
func resumeModeOf(db *gorm.DB, session *models.ScenarioSession) (ResumeMode, error) {
	var scenario models.Scenario
	if err := db.Select("crash_traps").First(&scenario, "id = ?", session.ScenarioID).Error; err != nil {
		return ResumeModeNone, fmt.Errorf("failed to read the run's scenario: %w", err)
	}
	return resumeModeGiven(db, session, scenario.CrashTraps), nil
}

// resumeModeGiven is resumeModeOf for a caller that already holds the
// scenario's crash-traps flag: it loads only the run's terminal.
func resumeModeGiven(db *gorm.DB, session *models.ScenarioSession, crashTraps bool) ResumeMode {
	DropForeignTerminal(db, session)
	var terminal *terminalModels.Terminal
	if session.TerminalSessionID != nil {
		var t terminalModels.Terminal
		if err := db.Where("session_id = ?", *session.TerminalSessionID).First(&t).Error; err == nil {
			terminal = &t
		}
	}
	return RunResumeMode(session, terminal, crashTraps)
}

// terminalsForSessions loads the terminals backing a set of sessions, keyed by
// terminal session id, in one query. Both surfaces that judge resumability over
// a list — the launcher's availability answer and the learner's own session
// list — need exactly this context, so they load it the same way rather than
// each writing the join.
func terminalsForSessions(db *gorm.DB, sessions []models.ScenarioSession) (map[string]*terminalModels.Terminal, error) {
	byID := make(map[string]*terminalModels.Terminal, len(sessions))

	ids := make([]string, 0, len(sessions))
	for i := range sessions {
		if sessions[i].TerminalSessionID != nil {
			ids = append(ids, *sessions[i].TerminalSessionID)
		}
	}
	if len(ids) == 0 {
		return byID, nil
	}

	var terminals []terminalModels.Terminal
	if err := db.Where("session_id IN ?", ids).Find(&terminals).Error; err != nil {
		return nil, fmt.Errorf("failed to list session terminals: %w", err)
	}
	for i := range terminals {
		byID[terminals[i].SessionID] = &terminals[i]
	}
	// As DropForeignTerminal, from the rows already loaded: a run never
	// carries another user's terminal past this point.
	for i := range sessions {
		if id := sessions[i].TerminalSessionID; id != nil && byID[*id] != nil && byID[*id].UserID != sessions[i].UserID {
			sessions[i].TerminalSessionID = nil
		}
	}
	return byID, nil
}

// terminalFor returns the terminal backing a session, or nil when it has none
// or its row is gone — both of which RunResumeMode reads as "not a run".
func terminalFor(terminals map[string]*terminalModels.Terminal, session *models.ScenarioSession) *terminalModels.Terminal {
	if session.TerminalSessionID == nil {
		return nil
	}
	return terminals[*session.TerminalSessionID]
}

// ResumeMode says how a learner gets back into an open scenario run, or that
// they cannot. It is a wire value (active_session_resume_mode, resume_mode):
// the launcher picks its copy from it.
type ResumeMode string

const (
	// ResumeModeNone: nothing to return to — the run is a zombie.
	ResumeModeNone ResumeMode = ""
	// ResumeModeLive: the terminal is running; reattach to it.
	ResumeModeLive ResumeMode = "live"
	// ResumeModePaused: the terminal is stopped but still holds its container;
	// start it again and the learner is back at the step they left.
	ResumeModePaused ResumeMode = "paused"
	// ResumeModeRebuild: the container is gone but the run's progress is not;
	// a new terminal is built as a learner at the current step would find it.
	ResumeModeRebuild ResumeMode = "rebuild"
)

// RunResumeMode is the rule itself, expressed once over data every caller
// already holds. Only an open run can be resumed: a completed or abandoned run
// is over whatever state its terminal is in. setup_failed is open but never
// resumable because its environment is broken, and a session with no terminal
// has nothing to return to. Otherwise the terminal decides: alive right now
// (Terminal.IsLive) is a live resume; still holding its container
// (Terminal.HoldsContainer) is a paused one.
//
// A running run whose container is gone is rebuilt, unless the container was
// the run: crash traps are permadeath, and a preview is an author's throwaway
// run. crashTraps is the run's scenario's flag.
//
// For active/in_progress runs bound to a terminal, CleanupZombieScenarioSessions
// is the SQL complement of this rule; TestZombieCleanupAgreesWithRunResumeMode
// keeps the two in step.
func RunResumeMode(session *models.ScenarioSession, terminal *terminalModels.Terminal, crashTraps bool) ResumeMode {
	if !slices.Contains(models.OpenSessionStatuses, session.Status) ||
		session.Status == statusSetupFailed || session.TerminalSessionID == nil {
		return ResumeModeNone
	}
	// Both predicates are nil-safe: a missing terminal row holds no container.
	if terminal.IsLive() {
		return ResumeModeLive
	}
	if terminal.HoldsContainer() {
		return ResumeModePaused
	}
	running := session.Status == statusActive || session.Status == statusInProgress
	if running && !session.IsPreview && !crashTraps {
		return ResumeModeRebuild
	}
	return ResumeModeNone
}

// EndsOnStop says stopping the run's terminal now ends the run: the run can
// be resumed today, and RunResumeMode, judging the terminal as the stop
// leaves it (Terminal.StateAfterStop), says it no longer can. A run with
// nothing to stop is not ended by a stop.
func EndsOnStop(session *models.ScenarioSession, terminal *terminalModels.Terminal, crashTraps bool) bool {
	if terminal == nil || RunResumeMode(session, terminal, crashTraps) == ResumeModeNone {
		return false
	}
	stopped := *terminal
	stopped.State = terminal.StateAfterStop()
	return RunResumeMode(session, &stopped, crashTraps) == ResumeModeNone
}

// ExistingRun is the learner's open run of the scenario and how it can be
// resumed (findExistingSession); nil when they have none.
func (s *ScenarioSessionService) ExistingRun(userID string, scenarioID uuid.UUID) (*models.ScenarioSession, ResumeMode, error) {
	return findExistingSession(s.db, userID, scenarioID)
}

// HasResumableRun reports whether the learner has a run of this scenario they
// can resume (live, paused or to rebuild). Read-only: unlike the launch path
// it never abandons a zombie.
func (s *ScenarioSessionService) HasResumableRun(userID string, scenarioID uuid.UUID) (bool, error) {
	_, mode, err := findExistingSession(s.db, userID, scenarioID)
	return mode != ResumeModeNone, err
}

// ResumeModeOf reports how the given run can be resumed.
func (s *ScenarioSessionService) ResumeModeOf(session *models.ScenarioSession) (ResumeMode, error) {
	return resumeModeOf(s.db, session)
}

// ResumeModeGiven reports how the given run can be resumed, for a caller that
// already holds its scenario's crash-traps flag.
func (s *ScenarioSessionService) ResumeModeGiven(session *models.ScenarioSession, crashTraps bool) ResumeMode {
	return resumeModeGiven(s.db, session, crashTraps)
}

// ResumableRun is a run the learner can resume, and how.
type ResumableRun struct {
	Session *models.ScenarioSession
	Mode    ResumeMode
}

// GetResumableRuns returns the resumable run of each scenario, if any, in
// three queries, keyed by scenario. The availability endpoint lists every
// scenario a learner can see, so asking per scenario would reproduce the
// per-row lookup that made the class analytics page slow.
func (s *ScenarioSessionService) GetResumableRuns(userID string, scenarioIDs []uuid.UUID) (map[uuid.UUID]ResumableRun, error) {
	runs := make(map[uuid.UUID]ResumableRun)
	if len(scenarioIDs) == 0 {
		return runs, nil
	}

	var sessions []models.ScenarioSession
	if err := s.db.Where("user_id = ? AND scenario_id IN ? AND status IN ?",
		userID, scenarioIDs, models.OpenSessionStatuses).Find(&sessions).Error; err != nil {
		return nil, fmt.Errorf("failed to list existing sessions: %w", err)
	}
	if len(sessions) == 0 {
		return runs, nil
	}

	terminalsByID, err := terminalsForSessions(s.db, sessions)
	if err != nil {
		return nil, err
	}
	var crashTrapIDs []uuid.UUID
	if err := s.db.Model(&models.Scenario{}).
		Where("id IN ? AND crash_traps = ?", scenarioIDs, true).
		Pluck("id", &crashTrapIDs).Error; err != nil {
		return nil, fmt.Errorf("failed to list crash-trap scenarios: %w", err)
	}

	for i := range sessions {
		session := &sessions[i]
		mode := RunResumeMode(session, terminalFor(terminalsByID, session), slices.Contains(crashTrapIDs, session.ScenarioID))
		if mode != ResumeModeNone {
			runs[session.ScenarioID] = ResumableRun{Session: session, Mode: mode}
		}
	}
	return runs, nil
}
