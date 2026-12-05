package scenarios_test

// Red-phase tests for the weighted grade computation introduced alongside the
// step-type-aware quiz feature. The legacy `CalculateGrade` simply divides
// completed steps by total steps. The new helper distinguishes step types:
//
//   - terminal/flag/info → counts 1.0 if status="completed", else 0
//   - quiz                → counts the per-step QuizScore (a fraction in [0,1])
//                            if QuizScore is non-nil; otherwise 0
//
// Legacy rows with empty step_type are treated as "terminal" so older sessions
// keep their grades.

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// --- Pure-helper tests on ComputeWeightedGradeFromLoaded ---

func TestWeightedGrade_AllTerminalSteps_AllCompleted_100(t *testing.T) {
	steps := []models.ScenarioStep{
		{Order: 0, StepType: "terminal"},
		{Order: 1, StepType: "terminal"},
		{Order: 2, StepType: "terminal"},
	}
	now := time.Now()
	progress := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "completed", CompletedAt: &now},
		{StepOrder: 1, Status: "completed", CompletedAt: &now},
		{StepOrder: 2, Status: "completed", CompletedAt: &now},
	}

	grade := services.ComputeWeightedGradeFromLoaded(steps, progress, nil)
	assert.InDelta(t, 100.0, grade, 0.01)
}

func TestWeightedGrade_AllTerminalSteps_TwoOfThreeCompleted_66Pct(t *testing.T) {
	steps := []models.ScenarioStep{
		{Order: 0, StepType: "terminal"},
		{Order: 1, StepType: "terminal"},
		{Order: 2, StepType: "terminal"},
	}
	now := time.Now()
	progress := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "completed", CompletedAt: &now},
		{StepOrder: 1, Status: "completed", CompletedAt: &now},
		{StepOrder: 2, Status: "active"},
	}

	grade := services.ComputeWeightedGradeFromLoaded(steps, progress, nil)
	assert.InDelta(t, 66.666, grade, 0.01)
}

func TestWeightedGrade_QuizStep_HalfScore_Counts50(t *testing.T) {
	steps := []models.ScenarioStep{
		{Order: 0, StepType: "terminal"},
		{Order: 1, StepType: "quiz"},
	}
	now := time.Now()
	score := 0.5
	progress := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "completed", CompletedAt: &now},
		{StepOrder: 1, Status: "completed", CompletedAt: &now, StepType: "quiz", QuizScore: &score},
	}

	// (1.0 + 0.5) / 2 = 0.75 → 75%
	grade := services.ComputeWeightedGradeFromLoaded(steps, progress, nil)
	assert.InDelta(t, 75.0, grade, 0.01)
}

func TestWeightedGrade_QuizStep_NotSubmitted_CountsZero(t *testing.T) {
	steps := []models.ScenarioStep{
		{Order: 0, StepType: "terminal"},
		{Order: 1, StepType: "quiz"},
	}
	now := time.Now()
	progress := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "completed", CompletedAt: &now},
		// Quiz step exists but no QuizScore yet — must count as 0.
		{StepOrder: 1, Status: "active", StepType: "quiz"},
	}

	// (1.0 + 0.0) / 2 = 0.5 → 50%
	grade := services.ComputeWeightedGradeFromLoaded(steps, progress, nil)
	assert.InDelta(t, 50.0, grade, 0.01)
}

func TestWeightedGrade_InfoStep_Completed_CountsOne(t *testing.T) {
	steps := []models.ScenarioStep{
		{Order: 0, StepType: "info"},
	}
	now := time.Now()
	progress := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "completed", CompletedAt: &now, StepType: "info"},
	}

	grade := services.ComputeWeightedGradeFromLoaded(steps, progress, nil)
	assert.InDelta(t, 100.0, grade, 0.01)
}

func TestWeightedGrade_FlagStep_Completed_CountsOne(t *testing.T) {
	steps := []models.ScenarioStep{
		{Order: 0, StepType: "flag"},
	}
	now := time.Now()
	progress := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "completed", CompletedAt: &now, StepType: "flag"},
	}

	grade := services.ComputeWeightedGradeFromLoaded(steps, progress, nil)
	assert.InDelta(t, 100.0, grade, 0.01)
}

func TestWeightedGrade_NoSteps_ReturnsZero(t *testing.T) {
	grade := services.ComputeWeightedGradeFromLoaded(nil, nil, nil)
	assert.InDelta(t, 0.0, grade, 0.01)
}

func TestWeightedGrade_LegacyEmptyStepType_TreatedAsTerminal(t *testing.T) {
	// Legacy rows: step_type is empty string. Must be treated as "terminal".
	steps := []models.ScenarioStep{
		{Order: 0, StepType: ""},
		{Order: 1, StepType: ""},
	}
	now := time.Now()
	progress := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "completed", CompletedAt: &now},
		{StepOrder: 1, Status: "completed", CompletedAt: &now},
	}

	grade := services.ComputeWeightedGradeFromLoaded(steps, progress, nil)
	assert.InDelta(t, 100.0, grade, 0.01)
}

func TestWeightedGrade_QuizScoreFullCredit_AndTerminalIncomplete(t *testing.T) {
	// Quiz fully correct (1.0), terminal step still active. Mid-run grade.
	steps := []models.ScenarioStep{
		{Order: 0, StepType: "terminal"},
		{Order: 1, StepType: "quiz"},
	}
	now := time.Now()
	full := 1.0
	progress := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "active"}, // terminal not yet completed
		{StepOrder: 1, Status: "completed", CompletedAt: &now, StepType: "quiz", QuizScore: &full},
	}

	// (0.0 + 1.0) / 2 = 0.5 → 50%
	grade := services.ComputeWeightedGradeFromLoaded(steps, progress, nil)
	assert.InDelta(t, 50.0, grade, 0.01)
}

// --- ComputeWeightedGrade (DB-backed wrapper) integration tests ---

func TestCalculateGrade_QuizSession_UsesWeightedFormula(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name: "wgrade-quiz", Title: "Weighted Grade Quiz",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}), CreatedByID: "c1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	require.NoError(t, db.Create(&models.ScenarioStep{
		ScenarioID: scenario.ID, Order: 0, Title: "Terminal", StepType: "terminal",
	}).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{
		ScenarioID: scenario.ID, Order: 1, Title: "Quiz", StepType: "quiz",
	}).Error)

	session := models.ScenarioSession{
		ScenarioID: scenario.ID, UserID: "wg-student-1", Status: "active",
		StartedAt: time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	now := time.Now()
	score := 0.6
	require.NoError(t, db.Create(&models.ScenarioStepProgress{
		SessionID: session.ID, StepOrder: 0, Status: "completed", CompletedAt: &now,
	}).Error)
	require.NoError(t, db.Create(&models.ScenarioStepProgress{
		SessionID: session.ID, StepOrder: 1, Status: "completed", CompletedAt: &now,
		StepType: "quiz", QuizScore: &score,
	}).Error)

	// (1.0 + 0.6) / 2 = 0.8 → 80%
	grade, err := services.ComputeWeightedGrade(db, session.ID)
	require.NoError(t, err)
	assert.InDelta(t, 80.0, grade, 0.01,
		"a quiz at 60% combined with a completed terminal must yield 80% under the weighted formula")
}

func TestGetScenarioResults_PartialGrade_UsesWeightedFormula(t *testing.T) {
	db := freshTestDB(t)

	groupID := uuid.New()
	require.NoError(t, db.Exec(`INSERT INTO group_members (id, group_id, user_id, role, joined_at, is_active)
		VALUES (?, ?, ?, ?, ?, ?)`,
		uuid.New(), groupID, "wg-results-s1", "member", time.Now(), true).Error)

	scenario := models.Scenario{
		Name: "wgrade-results", Title: "Weighted Results",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}), CreatedByID: "c1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	require.NoError(t, db.Create(&models.ScenarioStep{
		ScenarioID: scenario.ID, Order: 0, Title: "Terminal", StepType: "terminal",
	}).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{
		ScenarioID: scenario.ID, Order: 1, Title: "Quiz", StepType: "quiz",
	}).Error)

	// Active (not completed) session — no Grade set yet, partial is computed.
	session := models.ScenarioSession{
		ScenarioID: scenario.ID, UserID: "wg-results-s1", Status: "active",
		StartedAt: time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	now := time.Now()
	score := 0.5
	require.NoError(t, db.Create(&models.ScenarioStepProgress{
		SessionID: session.ID, StepOrder: 0, Status: "completed", CompletedAt: &now,
	}).Error)
	require.NoError(t, db.Create(&models.ScenarioStepProgress{
		SessionID: session.ID, StepOrder: 1, Status: "completed", CompletedAt: &now,
		StepType: "quiz", QuizScore: &score,
	}).Error)

	svc := services.NewTeacherDashboardService(db, nil, nil)
	paginated, err := svc.GetScenarioResults(groupID, scenario.ID, nil, nil)
	require.NoError(t, err)
	require.Len(t, paginated.Items, 1)

	// Old (broken) behaviour computed completed_steps / total_steps = 2/2 = 100%,
	// or 1/2 = 50% if it didn't count the quiz as completed. Neither is correct.
	// New behaviour: (1.0 terminal + 0.5 quiz) / 2 = 0.75 → 75%.
	require.NotNil(t, paginated.Items[0].Grade,
		"partial grade must be computed for active session with progress")
	assert.InDelta(t, 75.0, *paginated.Items[0].Grade, 0.01,
		"partial grade in scenario results must use the weighted formula (terminal=1.0, quiz=score)")
}

// --- Survey steps (#568): never graded ---

// A survey is opinion, not achievement: it adds nothing to the grade and is
// not counted among the steps the grade divides by, answered or not.
func TestComputeWeightedGrade_SurveyStep_ExcludedFromGrade(t *testing.T) {
	steps := []models.ScenarioStep{
		{Order: 0, StepType: "terminal"},
		{Order: 1, StepType: "survey"},
	}
	now := time.Now()

	answered := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "completed", CompletedAt: &now},
		{StepOrder: 1, Status: "completed", CompletedAt: &now, StepType: "survey"},
	}
	assert.InDelta(t, 100.0, services.ComputeWeightedGradeFromLoaded(steps, answered, nil), 0.01,
		"a completed survey does not change the grade")

	unanswered := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "completed", CompletedAt: &now},
		{StepOrder: 1, Status: "active", StepType: "survey"},
	}
	assert.InDelta(t, 100.0, services.ComputeWeightedGradeFromLoaded(steps, unanswered, nil), 0.01,
		"an unanswered survey does not lower the grade")

	onlySurveyDone := []models.ScenarioStepProgress{
		{StepOrder: 0, Status: "active"},
		{StepOrder: 1, Status: "completed", CompletedAt: &now, StepType: "survey"},
	}
	assert.InDelta(t, 0.0, services.ComputeWeightedGradeFromLoaded(steps, onlySurveyDone, nil), 0.01,
		"answering the survey earns no credit")
}

// Regression: the correct-answer counts already ignore every step but quiz
// and flag, so survey questions never enter the denominator.
func TestComputeCorrectCounts_SurveyStep_Ignored(t *testing.T) {
	surveyStepID := uuid.New()
	quizStepID := uuid.New()
	steps := []models.ScenarioStep{
		{BaseModel: entityModelWithID(surveyStepID), Order: 0, StepType: "survey"},
		{BaseModel: entityModelWithID(quizStepID), Order: 1, StepType: "quiz"},
	}
	two := 2
	progress := []models.ScenarioStepProgress{
		{StepOrder: 0, StepType: "survey", Status: "completed", QuizAnswers: `{}`},
		{StepOrder: 1, StepType: "quiz", Status: "completed", QuizScore: new(1.0), QuizCorrectCount: &two},
	}
	questionCounts := map[uuid.UUID]int{surveyStepID: 4, quizStepID: 2}

	correct, total := services.ComputeCorrectCountsFromLoaded(steps, progress, nil, questionCounts)
	assert.Equal(t, int64(2), correct)
	assert.Equal(t, int64(2), total, "survey questions are not counted")
}

// --- Survey-only scenarios have no grade (review of !685) ---

// gradeFixture creates a scenario with the given step types, each quiz and
// survey carrying one multiple_choice question (answer "0"), assigned to a
// fresh class, and an active session for learner on step 0.
func gradeFixture(t *testing.T, learner string, stepTypes ...string) (uuid.UUID, uuid.UUID, models.ScenarioSession, []uuid.UUID) {
	t.Helper()
	db := freshTestDB(t)
	scenario := models.Scenario{Name: "grade-" + uuid.NewString(), Title: "Grade", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}), CreatedByID: "c1"}
	require.NoError(t, db.Create(&scenario).Error)
	group := newGroupWithMember(t, db, "class-"+uuid.NewString(), learner)
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	session := models.ScenarioSession{ScenarioID: scenario.ID, UserID: learner, Status: "active", StartedAt: time.Now()}
	require.NoError(t, db.Create(&session).Error)

	var questionIDs []uuid.UUID
	for i, stepType := range stepTypes {
		step := models.ScenarioStep{ScenarioID: scenario.ID, Order: i, Title: stepType, StepType: stepType}
		require.NoError(t, db.Create(&step).Error)
		q := models.ScenarioStepQuestion{StepID: step.ID, Order: 1, QuestionText: "Pick", QuestionType: "multiple_choice", Options: `["a","b"]`}
		if stepType == "quiz" {
			q.CorrectAnswer = "0"
			q.Points = 1
		}
		require.NoError(t, db.Create(&q).Error)
		questionIDs = append(questionIDs, q.ID)
		status := "locked"
		if i == 0 {
			status = "active"
		}
		require.NoError(t, db.Create(&models.ScenarioStepProgress{SessionID: session.ID, StepOrder: i, Status: status}).Error)
	}
	return scenario.ID, group.ID, session, questionIDs
}

func reloadSession(t *testing.T, id uuid.UUID) models.ScenarioSession {
	t.Helper()
	var s models.ScenarioSession
	require.NoError(t, sharedTestDB.First(&s, "id = ?", id).Error)
	return s
}

// Nothing in a survey-only scenario counts toward a grade, so the run ends
// with no grade at all — not 0%, which reads as a failed learner.
func TestComputeWeightedGrade_SurveyOnly_HasNoGrade(t *testing.T) {
	_, _, session, _ := gradeFixture(t, "grade-survey-only", "survey")
	svc := services.NewScenarioSessionService(sharedTestDB, &mockFlagService{}, &mockVerificationService{})

	_, err := svc.SubmitQuiz(session.ID, dto.SubmitQuizInput{Answers: map[uuid.UUID]string{}})
	require.NoError(t, err)

	done := reloadSession(t, session.ID)
	assert.Equal(t, "completed", done.Status)
	assert.Nil(t, done.Grade, "a survey-only run is not gradable: Grade must stay NULL")
}

// The trainer's results table computes a partial grade for any session with
// no stored grade; for a survey-only scenario there is none to compute.
func TestGetScenarioResults_SurveyOnly_GradeIsNil(t *testing.T) {
	scenarioID, groupID, session, _ := gradeFixture(t, "grade-survey-results", "survey")

	results, err := services.NewTeacherDashboardService(sharedTestDB, nil, nil).GetScenarioResults(groupID, scenarioID, nil, nil)
	require.NoError(t, err)
	require.Len(t, results.Items, 1)
	assert.Equal(t, session.ID, results.Items[0].SessionID)
	assert.Nil(t, results.Items[0].Grade, "active survey-only session: no partial grade")

	// Same once the run is over and stored with a NULL grade.
	now := time.Now()
	require.NoError(t, sharedTestDB.Model(&models.ScenarioSession{}).Where("id = ?", session.ID).
		Updates(map[string]any{"status": "completed", "completed_at": now, "grade": nil}).Error)
	results, err = services.NewTeacherDashboardService(sharedTestDB, nil, nil).GetScenarioResults(groupID, scenarioID, nil, nil)
	require.NoError(t, err)
	require.Len(t, results.Items, 1)
	assert.Nil(t, results.Items[0].Grade, "completed survey-only session: no grade")
}

// A survey next to a quiz leaves the grade to the quiz alone.
func TestSubmitQuiz_QuizThenSurvey_GradeIsTheQuizAlone(t *testing.T) {
	_, _, session, qIDs := gradeFixture(t, "grade-quiz-survey", "quiz", "survey")
	svc := services.NewScenarioSessionService(sharedTestDB, &mockFlagService{}, &mockVerificationService{})

	_, err := svc.SubmitQuiz(session.ID, dto.SubmitQuizInput{Answers: map[uuid.UUID]string{qIDs[0]: "1"}}) // wrong
	require.NoError(t, err)
	_, err = svc.SubmitQuiz(session.ID, dto.SubmitQuizInput{Answers: map[uuid.UUID]string{qIDs[1]: "0"}})
	require.NoError(t, err)

	done := reloadSession(t, session.ID)
	assert.Equal(t, "completed", done.Status)
	require.NotNil(t, done.Grade)
	assert.InDelta(t, 0.0, *done.Grade, 0.01, "the quiz scored 0, so the run scores 0 — the survey adds nothing")
}
