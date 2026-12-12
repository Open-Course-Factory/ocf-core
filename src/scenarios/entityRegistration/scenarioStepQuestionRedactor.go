package scenarioRegistration

import (
	"fmt"

	"soli/formations/src/auth/access"
	sqldb "soli/formations/src/db"
	groupServices "soli/formations/src/groups/services"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// hideQuestionAnswerKeys strips CorrectAnswer + Explanation from each question
// whose scenario the caller may not run (issue #293), with the same rule as
// the question authorization hook (scenarioHooks.ScenarioStepQuestionAuthorizationHook):
//
//	question.StepID → ScenarioStep.ScenarioID → Scenario → CanRunScenario
//
// It settles a whole page at once, so its cost does not grow with the page.
// A question whose step or scenario cannot be found is stripped.
func hideQuestionAnswerKeys(c *gin.Context, questions []*dto.ScenarioStepQuestionOutput) error {
	if access.IsAdmin(readRoles(c)) {
		return nil
	}
	runnable := map[uuid.UUID]bool{}
	if userID := c.GetString("userId"); userID != "" {
		var err error
		runnable, err = stepsCallerMayRun(sqldb.DB, questionStepIDs(questions), userID)
		if err != nil {
			return fmt.Errorf("hideQuestionAnswerKeys: check run permission: %w", err)
		}
	}
	for _, question := range questions {
		if !runnable[question.StepID] {
			stripScenarioStepQuestionDto(question)
		}
	}
	return nil
}

func questionStepIDs(questions []*dto.ScenarioStepQuestionOutput) []uuid.UUID {
	ids := make([]uuid.UUID, len(questions))
	for i, question := range questions {
		ids[i] = question.StepID
	}
	return ids
}

// stepsCallerMayRun maps each found step to whether userID may run its
// scenario.
func stepsCallerMayRun(db *gorm.DB, stepIDs []uuid.UUID, userID string) (map[uuid.UUID]bool, error) {
	var steps []models.ScenarioStep
	if err := db.Select("id", "scenario_id").Where("id IN ?", stepIDs).Find(&steps).Error; err != nil {
		return nil, err
	}
	scenarioIDs := make([]uuid.UUID, len(steps))
	for i, step := range steps {
		scenarioIDs[i] = step.ScenarioID
	}
	var scenarios []models.Scenario
	if err := db.Where("id IN ?", scenarioIDs).Find(&scenarios).Error; err != nil {
		return nil, err
	}
	verdicts, err := scenarioHooks.CanRunScenarios(db, groupServices.NewGroupService(db), scenarios, userID)
	if err != nil {
		return nil, err
	}
	runnable := make(map[uuid.UUID]bool, len(steps))
	for _, step := range steps {
		runnable[step.ID] = verdicts[step.ScenarioID]
	}
	return runnable, nil
}

// stripScenarioStepQuestionDto zeros CorrectAnswer + Explanation in place.
// JSON `omitempty` drops the empty strings entirely from the response.
// QuestionText, Options, Order, Points stay visible — non-managers can see
// the quiz, just not the answer key.
func stripScenarioStepQuestionDto(out *dto.ScenarioStepQuestionOutput) {
	out.CorrectAnswer = ""
	out.Explanation = ""
}
