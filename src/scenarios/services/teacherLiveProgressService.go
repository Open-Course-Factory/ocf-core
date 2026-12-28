package services

// teacherLiveProgressService.go — the merged per-learner class view (ocf-front
// #310). "Sessions en direct" (the supervision wall) and "Activité" (scenario
// progress) used to answer the same teacher question from two backends joined on
// nothing. GetGroupLiveProgress answers it once, keyed per learner: presence,
// scenario position, and assignment results on a single row.
//
// The invariant the whole file exists to protect: EVERY apprenant of the class
// gets a row. The surface invigilates exams, so a learner who has done nothing
// must read as "not started" — never be silently absent from the list.
//
// Its counterpart since #480: the invigilator is not invigilated. Teaching staff
// hold class memberships too (the creator is auto-enrolled as owner), and
// groupModels.LearnerRoles decides which of those memberships are apprenants.
//
// Nothing here re-derives a predicate that already has a home. Presence uses the
// terminal scopes shared with the supervision wall, the assignment list comes
// from activeAssignmentsByGroup (teacherGroupsService.go), and hint counts use
// the same SQL expression as the per-scenario results table.

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// Learner standing on an assignment, as rendered by the class view.
const (
	LearnerStatusNotStarted = "not_started"
	LearnerStatusInProgress = "in_progress"
	LearnerStatusCompleted  = "completed"
)

// sessionStatusCompleted is the scenario_sessions.status value that ends a run.
const sessionStatusCompleted = "completed"

// LearnerIdleThreshold is how long a PRESENT learner may go without scenario
// activity before the teacher surfaces flag them as idle — the "stuck but not
// asking" detector. Exported (and echoed in the API as idle_threshold_minutes)
// so the frontend labels the badge from the value that actually produced the
// count, instead of hard-coding a second copy that can drift.
const LearnerIdleThreshold = 10 * time.Minute

// LearnerStuckAttempts is how many failed checks of their current step make a
// learner stuck on it.
const LearnerStuckAttempts = 3

// sessionHintsUsedExpr is the canonical SQL for "how many hints has this session
// revealed": the sum over its step progress rows. Shared by the per-scenario
// results table (ScenarioResultItem.TotalHintsUsed) and the live class view so
// the two can never report different hint counts for the same learner. Assumes
// the scenario_sessions row is aliased `ss`.
const sessionHintsUsedExpr = `(SELECT COALESCE(SUM(hints_revealed), 0) FROM scenario_step_progress WHERE session_id = ss.id)`

// LearnerLiveProgress is one row of the class view: who the learner is, whether
// they are present, and where they stand on each of the class's assignments.
type LearnerLiveProgress struct {
	UserID    string `json:"user_id"`
	UserName  string `json:"user_name,omitempty"`
	UserEmail string `json:"user_email,omitempty"`
	// Connected is presence in THIS class: a terminal session that is alive right
	// now (models.RunningDisplayScope) AND supervisable in the group's
	// organization (models.SupervisableByGroupOrgScope). A personal session, one
	// launched in another org, and a past-expiry zombie row all read false — the
	// same rule the supervision wall lists tiles by.
	Connected bool `json:"connected"`
	// TerminalSessionID is the live session the "watch / take hand" actions
	// target, most recent first when a learner has several. Nil when absent.
	TerminalSessionID *string `json:"terminal_session_id,omitempty"`
	// CurrentLab is the lab their live machine runs, assigned to the class or not.
	// Nil when absent, and on a machine started without a lab.
	CurrentLab *CurrentLab `json:"current_lab,omitempty"`
	// LastActivityAt is the learner's most recent scenario interaction across the
	// class's assignments — the step-progress row's update stamp, which every
	// verify attempt, hint reveal, quiz submission and step completion bumps.
	//
	// It is scenario activity, NOT keystrokes: ocf-core stores no per-command
	// timestamp (tt-backend owns command history), so a learner typing in the
	// terminal without touching a step does not refresh it. Nil when the learner
	// has not started any assignment.
	LastActivityAt *time.Time `json:"last_activity_at,omitempty"`
	// Idle is isLearnerIdle applied to this row — present, but no scenario
	// activity for LearnerIdleThreshold. Sent computed so the row and the "N
	// inactifs" badge on the classes console cannot disagree.
	Idle        bool                        `json:"idle"`
	Assignments []LearnerAssignmentProgress `json:"assignments"`
}

// CurrentLab names the lab a live machine runs.
type CurrentLab struct {
	ScenarioID uuid.UUID `json:"scenario_id"`
	Title      string    `json:"title"`
}

// LearnerAssignmentProgress is where one learner stands on one of the class's
// active assignments. An assignment the learner never opened is reported
// all-zero rather than omitted — "assigned, untouched" is the state an
// invigilator most needs to see.
type LearnerAssignmentProgress struct {
	AssignmentID  uuid.UUID  `json:"assignment_id"`
	ScenarioID    uuid.UUID  `json:"scenario_id"`
	ScenarioTitle string     `json:"scenario_title"`
	CourseName    string     `json:"course_name,omitempty"`
	Deadline      *time.Time `json:"deadline,omitempty"`
	// Tags are the lab's tags, drawn in the trainer's language.
	Tags []dto.LabTagRef `json:"tags"`
	// PathPlace places the lab in its path; absent for a lab on its own.
	*dto.PathPlace
	// SessionID is the attempt this row describes, nil when not started.
	SessionID *uuid.UUID `json:"session_id,omitempty"`
	// Status is the three-value standing the class view renders:
	// not_started / in_progress / completed.
	Status string `json:"status"`
	// SessionStatus is the RAW scenario_sessions.status behind Status, empty when
	// not started. It exists because Status collapses every non-completed attempt
	// into in_progress: an abandoned or setup_failed run must not be relabelled
	// "never started" in an exam view, so the honest value stays available for the
	// UI to display.
	SessionStatus string `json:"session_status,omitempty"`
	// TerminalSessionID is the attempt's machine while it is live in this class.
	TerminalSessionID *string `json:"terminal_session_id,omitempty"`
	// Present is whether the learner is on this lab now (presentOnLab).
	Present     bool `json:"present"`
	CurrentStep int  `json:"current_step"`
	// CurrentStepNumber is the 1-based position of CurrentStep among the
	// scenario's steps (StepPosition), 0 when not started. Clients display
	// it; CurrentStep is a raw order that may start at 0 or 1.
	CurrentStepNumber int    `json:"current_step_number"`
	CurrentStepTitle  string `json:"current_step_title,omitempty"`
	TotalSteps        int    `json:"total_steps"`
	// CurrentStepElapsedSeconds is how long the learner has been on the step they
	// are on now. Nil unless the attempt is in progress.
	CurrentStepElapsedSeconds *int       `json:"current_step_elapsed_seconds,omitempty"`
	HintsUsed                 int        `json:"hints_used"`
	FailedAttempts            int        `json:"failed_attempts"` // on the current step, 0 once it is done
	Grade                     *float64   `json:"grade,omitempty"`
	StartedAt                 *time.Time `json:"started_at,omitempty"`
	CompletedAt               *time.Time `json:"completed_at,omitempty"`
	// StepGate is this assignment's gate as the 1-based number of the first
	// step the class may not enter yet, nil when open.
	StepGate *int `json:"step_gate,omitempty"`
	// WaitingAtGate: the learner finished their current step and a gate of
	// one of their classes keeps them out of the next one.
	WaitingAtGate bool `json:"waiting_at_gate"`
	// NeedsHelp is learnerNeedsHelp: whom the trainer goes to first.
	NeedsHelp bool `json:"needs_help"`
}

// GetGroupLiveProgress returns one row per ACTIVE APPRENANT of groupID, joining
// supervision presence, scenario position and assignment results. Staff
// memberships get no row — a teacher does not invigilate themselves (#480).
//
// Cost is a constant nine queries regardless of class size: the group, its
// learners, its assignments, live terminals, the labs those run, learner attempts, those attempts'
// step progress, the assigned scenarios' steps, and the learners' step gates. Identity resolution adds no
// SQL (cached Casdoor lookups).
//
// An unknown group, a group with no apprenant (a staff-only class included), and
// a group with no assignment all yield a valid (non-nil) slice rather than an
// error: the caller has already cleared Layer 2, so "nothing to show" is an
// answer, not a fault.
func (s *TeacherDashboardService) GetGroupLiveProgress(groupID uuid.UUID) ([]LearnerLiveProgress, error) {
	var group groupModels.ClassGroup
	if err := s.db.Where("id = ?", groupID).First(&group).Error; err != nil {
		// A well-formed id for a group that is gone lists nothing.
		return []LearnerLiveProgress{}, nil
	}

	var learnerIDs []string
	if err := s.db.Model(&groupModels.GroupMember{}).
		Where("group_id = ? AND is_active = ?", groupID, true).
		Scopes(groupModels.LearnerRoleScope("group_members")).
		Order("user_id ASC").
		Pluck("user_id", &learnerIDs).Error; err != nil {
		return nil, fmt.Errorf("failed to load class learners: %w", err)
	}
	if len(learnerIDs) == 0 {
		return []LearnerLiveProgress{}, nil
	}

	sources, err := s.loadLiveProgressSources(group, learnerIDs)
	if err != nil {
		return nil, err
	}

	rows := make([]LearnerLiveProgress, 0, len(learnerIDs))
	for _, userID := range learnerIDs {
		rows = append(rows, buildLearnerLiveProgress(userID, sources))
	}
	resolveUserIdentities(rows,
		func(row LearnerLiveProgress) string { return row.UserID },
		func(row *LearnerLiveProgress, info userInfo) {
			row.UserName, row.UserEmail = info.Name, info.Email
		})
	return rows, nil
}

// liveProgressSources bundles the batched lookups the per-learner assembler
// reads, so assembling a row stays a pure function of already-loaded data — the
// same split loadScenarioGraph / sessionTracking use for the bulk detail path.
type liveProgressSources struct {
	assignments []groupAssignmentRow
	// presenceByUser maps a present learner to their live terminal session ids,
	// most recent first. Absence from the map IS "not connected".
	presenceByUser         map[string][]string
	labByMachine           map[string]CurrentLab
	sessionsByUserScenario map[learnerScenarioKey]learnerSessionRow
	stepsByScenario        map[uuid.UUID]scenarioStepIndex
	// classesByRun gives each learner's effective step gate per scenario.
	classesByRun map[learnerRun]learnerClasses
	now          time.Time
}

// learnerScenarioKey identifies one learner's standing on one scenario.
type learnerScenarioKey struct {
	userID     string
	scenarioID uuid.UUID
}

// scenarioStepIndex is a scenario's step list in the views the class view
// needs: how many steps there are, the title at each order, and the steps
// themselves in order, to find the step after the current one.
type scenarioStepIndex struct {
	total        int
	titleByOrder map[int]string
	steps        []models.ScenarioStep
}

// learnerSessionRow is one learner attempt at one scenario, with the aggregates
// the class view renders folded in.
type learnerSessionRow struct {
	SessionID   uuid.UUID
	UserID      string
	ScenarioID  uuid.UUID
	Status      string
	Grade       *float64
	CurrentStep int
	StartedAt   time.Time
	CompletedAt *time.Time
	HintsUsed   int
	// LastStepCompletedAt is when the learner finished their most recent step —
	// i.e. when they entered the one they are on now.
	LastStepCompletedAt *time.Time
	LastActivityAt      *time.Time
	// CurrentStepCompleted: the step the run is on is done; on a run still
	// going, the learner is waiting at a gate.
	CurrentStepCompleted bool
	// FailedAttempts on the current step, 0 once it is done.
	FailedAttempts int
	// TerminalSessionID is the attempt's machine, live or not.
	TerminalSessionID *string
}

// loadLiveProgressSources runs the whole batched query plan behind one class
// view. Every lookup is keyed by the class's learner list or its assignments, so
// the query count does not grow with class size.
func (s *TeacherDashboardService) loadLiveProgressSources(group groupModels.ClassGroup, learnerIDs []string) (liveProgressSources, error) {
	assignmentsByGroup, err := s.activeAssignmentsByGroup([]uuid.UUID{group.ID})
	if err != nil {
		return liveProgressSources{}, fmt.Errorf("failed to load class assignments: %w", err)
	}
	assignments := assignmentsByGroup[group.ID]
	scenarioIDs := assignedScenarioIDs(assignments)

	presence, err := s.livePresenceByUser(group.OrganizationID, learnerIDs)
	if err != nil {
		return liveProgressSources{}, err
	}
	labs, err := s.labByMachine(presence)
	if err != nil {
		return liveProgressSources{}, err
	}
	sessions, err := s.learnerAttemptsByScenario(learnerIDs, scenarioIDs)
	if err != nil {
		return liveProgressSources{}, err
	}
	steps, err := s.stepIndexByScenario(scenarioIDs)
	if err != nil {
		return liveProgressSources{}, err
	}
	classes, err := learnerClassAssignments(s.db, scenarioIDs, learnerIDs)
	if err != nil {
		return liveProgressSources{}, fmt.Errorf("failed to load step gates: %w", err)
	}

	return liveProgressSources{
		assignments:            assignments,
		presenceByUser:         presence,
		labByMachine:           labs,
		sessionsByUserScenario: sessions,
		stepsByScenario:        steps,
		classesByRun:           classes,
		now:                    time.Now(),
	}, nil
}

// assignedScenarioIDs lists the distinct scenarios a class's active assignments
// point at. Two assignments of the same scenario must not fan the IN () clause out.
func assignedScenarioIDs(assignments []groupAssignmentRow) []uuid.UUID {
	seen := make(map[uuid.UUID]bool, len(assignments))
	ids := make([]uuid.UUID, 0, len(assignments))
	for _, assignment := range assignments {
		if !seen[assignment.ScenarioID] {
			seen[assignment.ScenarioID] = true
			ids = append(ids, assignment.ScenarioID)
		}
	}
	return ids
}

// livePresenceByUser maps each present learner to their live terminal session
// ids, most recent first. The caller passes an already learner-filtered id list, so this query needs
// no role predicate of its own.
//
// Both halves of "present" come from their single homes in terminalTrainer/models
// — RunningDisplayScope for "alive right now", SupervisableByGroupOrgScope for
// "visible to this class" — so a row can never disagree with the supervision wall
// about who is connected.
//
// The single-group scope form is used deliberately: the group's org is already in
// hand, so the comparison binds a parameter instead of correlating two columns,
// side-stepping the terminals.organization_id (text) vs class_groups.organization_id
// (uuid) mismatch that the joined form has to CAST around.
//
// Platform administrators get NO org bypass here, unlike the ad-hoc supervision
// listing: this row sits next to TeacherGroupSummary.LiveSessionCount, which is
// computed without a bypass, and a view where one learner shows "connected" while
// the class counter says zero is worse than a strict answer.
func (s *TeacherDashboardService) livePresenceByUser(groupOrgID *uuid.UUID, learnerIDs []string) (map[string][]string, error) {
	presence := make(map[string][]string, len(learnerIDs))
	if len(learnerIDs) == 0 {
		return presence, nil
	}

	var rows []struct {
		UserID    string
		SessionID string
	}
	err := s.db.Table("terminals").
		Select("terminals.user_id as user_id, terminals.session_id as session_id").
		Where("terminals.user_id IN ?", learnerIDs).
		Scopes(terminalModels.RunningDisplayScope, terminalModels.SupervisableByGroupOrgScope(groupOrgID)).
		Order("terminals.created_at DESC").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to load live sessions: %w", err)
	}
	for _, row := range rows {
		presence[row.UserID] = append(presence[row.UserID], row.SessionID)
	}
	return presence, nil
}

// labByMachine names the lab each of the class's live machines runs. A machine
// started without a lab is not in the map.
func (s *TeacherDashboardService) labByMachine(presence map[string][]string) (map[string]CurrentLab, error) {
	labs := make(map[string]CurrentLab)
	machines := slices.Concat(slices.Collect(maps.Values(presence))...)
	if len(machines) == 0 {
		return labs, nil
	}

	var runs []struct {
		TerminalSessionID string
		ScenarioID        uuid.UUID
		Title             string
	}
	err := s.db.Model(&models.ScenarioSession{}).
		Select("scenario_sessions.terminal_session_id, scenario_sessions.scenario_id, scenarios.title").
		Joins("JOIN scenarios ON scenarios.id = scenario_sessions.scenario_id").
		Where("scenario_sessions.terminal_session_id IN ?", machines).
		Scan(&runs).Error
	if err != nil {
		return nil, fmt.Errorf("failed to load the labs of live sessions: %w", err)
	}
	scenarioIDs := make([]uuid.UUID, 0, len(runs))
	for _, run := range runs {
		scenarioIDs = append(scenarioIDs, run.ScenarioID)
	}
	translations, err := s.labTranslations(scenarioIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to read the labs' translations: %w", err)
	}
	for _, run := range runs {
		labs[run.TerminalSessionID] = CurrentLab{ScenarioID: run.ScenarioID, Title: translations.Title(run.ScenarioID, run.Title, s.locale)}
	}
	return labs, nil
}

// learnerAttemptsByScenario returns the attempt that represents each learner's
// standing on each assigned scenario, keyed by (learner, scenario) and carrying
// the timestamps the class view renders.
func (s *TeacherDashboardService) learnerAttemptsByScenario(learnerIDs []string, scenarioIDs []uuid.UUID) (map[learnerScenarioKey]learnerSessionRow, error) {
	attempts, err := s.chooseLearnerAttempts(learnerIDs, scenarioIDs)
	if err != nil {
		return nil, err
	}
	if err := s.attachProgressTimestamps(attempts); err != nil {
		return nil, err
	}
	return attempts, nil
}

// chooseLearnerAttempts loads every non-preview attempt the class's members made
// at the assigned scenarios and keeps one per (learner, scenario) — see
// supersedesAttempt for which one and why.
func (s *TeacherDashboardService) chooseLearnerAttempts(learnerIDs []string, scenarioIDs []uuid.UUID) (map[learnerScenarioKey]learnerSessionRow, error) {
	chosen := make(map[learnerScenarioKey]learnerSessionRow)
	if len(learnerIDs) == 0 || len(scenarioIDs) == 0 {
		return chosen, nil
	}

	var rows []learnerSessionRow
	err := s.db.Raw(`
		SELECT ss.id as session_id, ss.user_id, ss.scenario_id, ss.status, ss.grade,
		       ss.current_step, ss.started_at, ss.completed_at, ss.terminal_session_id,
		       `+sessionHintsUsedExpr+` as hints_used
		FROM scenario_sessions ss
		WHERE ss.user_id IN ? AND ss.scenario_id IN ?
		  AND ss.is_preview = false AND ss.deleted_at IS NULL
		ORDER BY ss.started_at ASC
	`, learnerIDs, scenarioIDs).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to load learner sessions: %w", err)
	}

	for _, row := range rows {
		key := learnerScenarioKey{userID: row.UserID, scenarioID: row.ScenarioID}
		if current, seen := chosen[key]; !seen || supersedesAttempt(row, current) {
			chosen[key] = row
		}
	}
	return chosen, nil
}

// attachProgressTimestamps fills in, for each chosen attempt, when the learner
// entered their current step and when they last did anything.
//
// The timestamps are derived in Go rather than as SQL aggregates because SQLite
// (the unit-test dialect) loses a column's datetime affinity through MAX(),
// handing the driver a string that will not scan into *time.Time. Reading them
// off the loaded rows is dialect-portable, and only the attempts that survived
// selection are queried.
func (s *TeacherDashboardService) attachProgressTimestamps(attempts map[learnerScenarioKey]learnerSessionRow) error {
	sessionIDs := make([]uuid.UUID, 0, len(attempts))
	for _, attempt := range attempts {
		sessionIDs = append(sessionIDs, attempt.SessionID)
	}

	progressBySession, err := s.stepProgressBySession(sessionIDs)
	if err != nil {
		return err
	}
	for key, attempt := range attempts {
		attempt.LastStepCompletedAt, attempt.LastActivityAt = summarizeProgressTimestamps(progressBySession[attempt.SessionID])
		for _, step := range progressBySession[attempt.SessionID] {
			if step.StepOrder != attempt.CurrentStep {
				continue
			}
			if step.Status == "completed" {
				attempt.CurrentStepCompleted = true
			} else {
				attempt.FailedAttempts = step.VerifyAttempts
			}
		}
		attempts[key] = attempt
	}
	return nil
}

// summarizeProgressTimestamps derives, from one session's step progress rows,
// when the learner finished their most recent step (i.e. entered the one they
// are on) and when they last did anything at all.
//
// "Anything at all" is the row's update stamp, which GORM bumps on every verify
// attempt, hint reveal, quiz submission and step transition. It is scenario
// activity, not keystrokes — see LearnerLiveProgress.LastActivityAt. The
// group-wide counterpart of this staleness rule is the HAVING clause in
// staleActivityMembersByGroup; both are driven by LearnerIdleThreshold and must
// change together.
//
// Both results are nil for a session with no progress rows at all.
func summarizeProgressTimestamps(progress []models.ScenarioStepProgress) (lastStepCompletedAt, lastActivityAt *time.Time) {
	for _, step := range progress {
		lastStepCompletedAt = laterTime(lastStepCompletedAt, step.CompletedAt)
		updatedAt := step.UpdatedAt
		lastActivityAt = laterTime(lastActivityAt, &updatedAt)
	}
	return lastStepCompletedAt, lastActivityAt
}

// supersedesAttempt decides which of two attempts at the same scenario better
// represents a learner's standing: a completed run always wins (the class view
// reports achievement, and a retry after passing must not hide the pass), then a
// live one over an abandoned one, and finally the more recent start.
func supersedesAttempt(candidate, current learnerSessionRow) bool {
	if candidateRank, currentRank := attemptRank(candidate.Status), attemptRank(current.Status); candidateRank != currentRank {
		return candidateRank > currentRank
	}
	return candidate.StartedAt.After(current.StartedAt)
}

// attemptRank orders scenario_sessions.status values by how much standing they
// confer. Only the relative order matters, never the numbers themselves.
func attemptRank(status string) int {
	switch status {
	case sessionStatusCompleted:
		return 3
	case "active", "provisioning":
		return 2
	default: // abandoned, setup_failed, anything a later migration adds
		return 1
	}
}

// stepIndexByScenario loads the steps of the assigned scenarios and indexes them
// by order, so a learner's current_step can be named without a per-row query.
//
// It deliberately does NOT reuse loadScenarioGraph, which answers a superset of
// this question: that loader also fetches the scenarios and every quiz question
// of every step, and this endpoint is polled live by an open class view.
//
// The duplicate-order rule is the one loadScenarioGraph and GetSessionDetail
// already follow — nothing enforces (scenario_id, order) as unique, so the first
// row wins rather than a JOIN multiplying the result set.
func (s *TeacherDashboardService) stepIndexByScenario(scenarioIDs []uuid.UUID) (map[uuid.UUID]scenarioStepIndex, error) {
	index := make(map[uuid.UUID]scenarioStepIndex, len(scenarioIDs))
	if len(scenarioIDs) == 0 {
		return index, nil
	}

	var steps []models.ScenarioStep
	if err := s.db.Select("id", "scenario_id", `"order"`, "title").
		Where("scenario_id IN ?", scenarioIDs).
		Order(`"order" ASC, id ASC`).
		Find(&steps).Error; err != nil {
		return nil, fmt.Errorf("failed to load scenario steps: %w", err)
	}

	for _, step := range steps {
		entry, ok := index[step.ScenarioID]
		if !ok {
			entry = scenarioStepIndex{titleByOrder: make(map[int]string)}
		}
		entry.total++
		entry.steps = append(entry.steps, step)
		if _, duplicate := entry.titleByOrder[step.Order]; !duplicate {
			entry.titleByOrder[step.Order] = step.Title
		}
		index[step.ScenarioID] = entry
	}
	return index, nil
}

// buildLearnerLiveProgress assembles one class-view row. Pure: no DB access, so
// the query plan above stays readable in one place.
func buildLearnerLiveProgress(userID string, src liveProgressSources) LearnerLiveProgress {
	liveMachines := src.presenceByUser[userID]
	row := LearnerLiveProgress{
		UserID:      userID,
		Connected:   len(liveMachines) > 0,
		Assignments: make([]LearnerAssignmentProgress, 0, len(src.assignments)),
	}
	if row.Connected {
		// Most recent wins: a learner with several live sessions is watched on
		// the one they most likely just opened.
		row.TerminalSessionID = &liveMachines[0]
	}
	for _, machine := range liveMachines {
		if lab, found := src.labByMachine[machine]; found {
			row.CurrentLab = &lab
			break
		}
	}

	for _, assignment := range src.assignments {
		var attempt *learnerSessionRow
		if found, started := src.sessionsByUserScenario[learnerScenarioKey{userID: userID, scenarioID: assignment.ScenarioID}]; started {
			attempt = &found
			row.LastActivityAt = laterTime(row.LastActivityAt, found.LastActivityAt)
		}
		gate := src.classesByRun[learnerRun{ScenarioID: assignment.ScenarioID, UserID: userID}].StepGate
		progress := buildLearnerAssignmentProgress(assignment, attempt, src.stepsByScenario[assignment.ScenarioID], gate, src.now)
		if attempt != nil {
			if attempt.TerminalSessionID != nil && slices.Contains(liveMachines, *attempt.TerminalSessionID) {
				progress.TerminalSessionID = attempt.TerminalSessionID
			}
			progress.Present = presentOnLab(*attempt, progress.TerminalSessionID != nil, src.now)
		}
		row.Assignments = append(row.Assignments, progress)
	}

	row.Idle = isLearnerIdle(row.Connected, row.LastActivityAt, src.now)
	for i := range row.Assignments {
		row.Assignments[i].NeedsHelp = learnerNeedsHelp(row.Assignments[i], row.Idle)
	}
	return row
}

// buildLearnerAssignmentProgress states where one learner stands on one
// assignment. A nil attempt means they never opened it — a reported state
// (not_started), not a reason to omit the entry.
// gate is the learner's effective gate on the scenario, which may come from
// another of their classes than this assignment's.
func buildLearnerAssignmentProgress(assignment groupAssignmentRow, attempt *learnerSessionRow, steps scenarioStepIndex, gate *int, now time.Time) LearnerAssignmentProgress {
	progress := LearnerAssignmentProgress{
		AssignmentID:  assignment.AssignmentID,
		ScenarioID:    assignment.ScenarioID,
		ScenarioTitle: assignment.ScenarioTitle,
		Tags:          assignment.Tags,
		CourseName:    assignment.CourseName,
		Deadline:      assignment.Deadline,
		PathPlace:     assignment.PathPlace,
		TotalSteps:    steps.total,
		Status:        LearnerStatusNotStarted,
		StepGate:      gateStepNumber(steps.steps, assignment.StepGate),
	}
	if attempt == nil {
		return progress
	}

	progress.SessionID = &attempt.SessionID
	progress.SessionStatus = attempt.Status
	progress.Status = learnerStatusFor(attempt.Status)
	progress.CurrentStep = attempt.CurrentStep
	progress.CurrentStepNumber = StepPosition(steps.steps, attempt.CurrentStep)
	progress.CurrentStepTitle = steps.titleByOrder[attempt.CurrentStep]
	progress.HintsUsed = attempt.HintsUsed
	progress.FailedAttempts = attempt.FailedAttempts
	progress.Grade = attempt.Grade
	progress.StartedAt = &attempt.StartedAt
	progress.CompletedAt = attempt.CompletedAt
	if progress.Status == LearnerStatusInProgress {
		progress.CurrentStepElapsedSeconds = elapsedOnCurrentStep(*attempt, now)
		runGoesOn := attempt.Status == statusActive || attempt.Status == statusInProgress
		progress.WaitingAtGate = runGoesOn && attempt.CurrentStepCompleted && gateHoldsAfter(steps.steps, attempt.CurrentStep, gate)
	}
	return progress
}

// learnerStatusFor maps a raw scenario_sessions.status onto the three-value
// standing the class view renders. Everything that exists and is not completed
// counts as engagement — an abandoned run included, since telling an invigilator
// a student "never started" when they started and gave up is the worse error.
// LearnerAssignmentProgress.SessionStatus keeps the raw value available.
func learnerStatusFor(sessionStatus string) string {
	if sessionStatus == sessionStatusCompleted {
		return LearnerStatusCompleted
	}
	return LearnerStatusInProgress
}

// elapsedOnCurrentStep is how long the learner has been sitting on the step they
// are on now: time since they finished the previous step, falling back to the
// session start for the first one. It mirrors how SessionStepDetail.StartedAt
// derives a step's start — no column records it, because a step begins exactly
// when its predecessor ends.
func elapsedOnCurrentStep(session learnerSessionRow, now time.Time) *int {
	enteredAt := session.StartedAt
	if session.LastStepCompletedAt != nil && session.LastStepCompletedAt.After(enteredAt) {
		enteredAt = *session.LastStepCompletedAt
	}
	elapsed := max(int(now.Sub(enteredAt).Seconds()),
		// Rows written under a different clock must not render as negative time.
		0)
	return &elapsed
}

// isLearnerIdle is the SINGLE definition of the "stuck but not asking" signal,
// shared by the per-learner class view and the "N inactifs" badge on the classes
// console: PRESENT, but no scenario activity for LearnerIdleThreshold.
//
// Presence is required on purpose. A learner with no live session is ABSENT,
// which the class view already reports as connected=false; counting them idle as
// well would show one student twice under two labels that mean different things.
// A present learner with no activity at all is likewise not idle — "not started"
// is its own reported state.
func isLearnerIdle(connected bool, lastActivityAt *time.Time, now time.Time) bool {
	if !connected || lastActivityAt == nil {
		return false
	}
	return now.Sub(*lastActivityAt) > LearnerIdleThreshold
}

// presentOnLab: the lab's machine runs; or the lab has none (a quiz), it is
// under way, and the learner did something in it lately.
func presentOnLab(attempt learnerSessionRow, machineLive bool, now time.Time) bool {
	if attempt.TerminalSessionID != nil {
		return machineLive
	}
	underWay := attempt.Status == statusActive || attempt.Status == statusInProgress
	return underWay && attempt.LastActivityAt != nil && now.Sub(*attempt.LastActivityAt) <= LearnerIdleThreshold
}

// learnerNeedsHelp: on the lab now, and stuck on the step, by failed checks or
// by doing nothing. One waiting at the gate waits for the trainer, not for help.
func learnerNeedsHelp(lab LearnerAssignmentProgress, idle bool) bool {
	onTheStep := lab.Present && lab.Status == LearnerStatusInProgress && !lab.WaitingAtGate
	return onTheStep && (idle || lab.FailedAttempts >= LearnerStuckAttempts)
}

// laterTime returns whichever of two optional instants is more recent.
func laterTime(current, candidate *time.Time) *time.Time {
	if candidate == nil {
		return current
	}
	if current == nil || candidate.After(*current) {
		return candidate
	}
	return current
}

// idleMemberCountsByGroup counts, per group, the APPRENANTS isLearnerIdle flags:
// present in the class, but with stale scenario activity. It is the cross-class
// aggregate of the same predicate the per-learner view applies, evaluated in Go
// against two batched lookups rather than re-spelled as SQL — one definition of
// "idle", two surfaces.
//
// It counts LEARNERS, one per learner regardless of how many terminals they
// hold, and feeds TeacherGroupSummary.IdleMemberCount. Both halves restrict to
// groupModels.LearnerRoles, so an enrolled teacher who left a terminal open
// never lands in the "N inactifs" badge.
func (s *TeacherDashboardService) idleMemberCountsByGroup(groupIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	counts := make(map[uuid.UUID]int, len(groupIDs))
	if len(groupIDs) == 0 {
		return counts, nil
	}

	presentByGroup, err := s.livePresentMembersByGroup(groupIDs)
	if err != nil {
		return nil, err
	}
	staleByGroup, err := s.staleActivityMembersByGroup(groupIDs, time.Now().Add(-LearnerIdleThreshold))
	if err != nil {
		return nil, err
	}

	// Present AND stale — the same conjunction isLearnerIdle applies to a single
	// row, with the staleness half answered in SQL because this surface counts
	// across every class the caller teaches.
	for groupID, presentUsers := range presentByGroup {
		stale := staleByGroup[groupID]
		for userID := range presentUsers {
			if stale[userID] {
				counts[groupID]++
			}
		}
	}
	return counts, nil
}

// livePresentMembersByGroup lists, per group, the active APPRENANTS with a live
// supervisable terminal. It is the multi-group form of livePresenceByUser and
// uses the joined org scope, which CASTs both sides because the live schema has
// terminals.organization_id as text and class_groups.organization_id as uuid.
//
// Unlike livePresenceByUser it joins group_members itself rather than receiving
// a filtered id list, so it applies groupModels.LearnerRoleScope directly.
func (s *TeacherDashboardService) livePresentMembersByGroup(groupIDs []uuid.UUID) (map[uuid.UUID]map[string]bool, error) {
	present := make(map[uuid.UUID]map[string]bool, len(groupIDs))
	if len(groupIDs) == 0 {
		return present, nil
	}

	var rows []struct {
		GroupID uuid.UUID
		UserID  string
	}
	err := s.db.Table("terminals").
		Select("gm.group_id as group_id, gm.user_id as user_id").
		Joins("JOIN group_members gm ON gm.user_id = terminals.user_id AND gm.is_active = ? AND gm.deleted_at IS NULL", true).
		Joins("JOIN class_groups cg ON cg.id = gm.group_id AND cg.deleted_at IS NULL").
		Where("gm.group_id IN ?", groupIDs).
		Scopes(
			terminalModels.RunningDisplayScope,
			terminalModels.SupervisableByJoinedGroupOrgScope("cg"),
			groupModels.LearnerRoleScope("gm"),
		).
		Group("gm.group_id, gm.user_id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to load present learners: %w", err)
	}
	for _, row := range rows {
		if present[row.GroupID] == nil {
			present[row.GroupID] = make(map[string]bool)
		}
		present[row.GroupID][row.UserID] = true
	}
	return present, nil
}

// staleActivityMembersByGroup lists, per group, the APPRENANTS whose last
// scenario interaction on that group's ACTIVE assignments predates `before`.
//
// It answers the staleness half of "idle" for a caller's whole class list. The
// per-learner counterpart is summarizeProgressTimestamps feeding isLearnerIdle;
// the comparison is spelled twice — once as this HAVING clause, once in Go —
// because one surface counts across many classes while the other reports a
// timestamp for a single row. Both are driven by LearnerIdleThreshold, and both
// read the same population (non-preview sessions of learner-role members on the
// group's active assignments), so they must change together.
//
// The role list is bound from groupModels.LearnerRoles rather than spelled out,
// since raw SQL cannot take its LearnerRoleScope. Restricting here is belt and
// braces — idleMemberCountsByGroup only ever looks these users up among the
// already learner-filtered present ones — but it keeps the returned set honest
// for anyone who reads it on its own.
//
// Only the group/user pair is selected: SQLite loses a column's datetime
// affinity through MAX(), so the aggregate stays inside HAVING where it is
// compared rather than returned.
func (s *TeacherDashboardService) staleActivityMembersByGroup(groupIDs []uuid.UUID, before time.Time) (map[uuid.UUID]map[string]bool, error) {
	stale := make(map[uuid.UUID]map[string]bool, len(groupIDs))
	if len(groupIDs) == 0 {
		return stale, nil
	}

	var rows []struct {
		GroupID uuid.UUID
		UserID  string
	}
	err := s.db.Raw(`
		SELECT gm.group_id as group_id, ss.user_id as user_id
		FROM scenario_step_progress sp
		JOIN scenario_sessions ss ON ss.id = sp.session_id AND ss.is_preview = false AND ss.deleted_at IS NULL
		JOIN group_members gm ON gm.user_id = ss.user_id AND gm.group_id IN ? AND gm.is_active = true AND gm.deleted_at IS NULL
		     AND gm.role IN ?
		JOIN scenario_assignments sa ON sa.scenario_id = ss.scenario_id AND sa.group_id = gm.group_id
		     AND sa.is_active = true AND sa.deleted_at IS NULL
		WHERE sp.deleted_at IS NULL
		GROUP BY gm.group_id, ss.user_id
		HAVING MAX(sp.updated_at) < ?
	`, groupIDs, groupModels.LearnerRoles, before).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to load scenario activity: %w", err)
	}
	for _, row := range rows {
		if stale[row.GroupID] == nil {
			stale[row.GroupID] = make(map[string]bool)
		}
		stale[row.GroupID][row.UserID] = true
	}
	return stale, nil
}
