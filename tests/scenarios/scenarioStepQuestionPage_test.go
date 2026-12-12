package scenarios_test

// The question list settles a whole page at once: the cost of hiding answer
// keys must not grow with the number of questions on the page.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
)

// countQueries counts the SELECTs run on db while fn runs.
func countQueries(t *testing.T, db *gorm.DB, fn func()) int {
	t.Helper()
	count, counting := 0, false
	tally := func(*gorm.DB) {
		if counting {
			count++
		}
	}
	name := "test:count-" + uuid.NewString()
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(name, tally))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register(name, tally))
	counting = true
	fn()
	counting = false
	return count
}

func addQuestions(t *testing.T, db *gorm.DB, stepID uuid.UUID, n int) {
	t.Helper()
	for i := range n {
		require.NoError(t, db.Create(&models.ScenarioStepQuestion{
			StepID:        stepID,
			Order:         i + 2,
			QuestionText:  fmt.Sprintf("Question %d", i),
			QuestionType:  "free_text",
			CorrectAnswer: "SECRET-ANSWER-42",
			Explanation:   "SECRET-EXPLANATION-don't-leak-this",
		}).Error)
	}
}

func listQuestionsQueryCount(t *testing.T, questionsOnPage int) int {
	t.Helper()
	db := freshTestDB(t)
	orgID := uuid.New()
	_, step, _ := buildLeakyScenarioWithSetupScript(t, db, "page-cost", "creator-page-cost", &orgID)
	addQuestions(t, db, step.ID, questionsOnPage-1)
	router := setupExtendedReadAuthzTest(t, db, "outsider-page-cost", []string{"member"})

	return countQueries(t, db, func() {
		w := httptest.NewRecorder()
		req, _ := http.NewRequest("GET", "/api/v1/scenario-step-questions?size=100", nil)
		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
}

// listQuestionsByID lists the questions through the router, keyed by ID.
func listQuestionsByID(t *testing.T, router http.Handler) map[string]map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-step-questions", nil)
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var page struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	byID := map[string]map[string]any{}
	for _, q := range page.Data {
		byID[q["id"].(string)] = q
	}
	return byID
}

func TestListScenarioStepQuestions_QueryCount_DoesNotGrowWithThePage(t *testing.T) {
	small := listQuestionsQueryCount(t, 2)
	large := listQuestionsQueryCount(t, 10)

	t.Logf("queries for a page of 2 questions: %d, of 10 questions: %d", small, large)
	assert.Equal(t, small, large)
}

func TestListScenarioStepQuestions_MixedPage_SettlesEachQuestionByItsOwnScenario(t *testing.T) {
	db := freshTestDB(t)
	callerID := "author-mixed-page"
	_, _, ownQuestion := buildLeakyScenarioWithSetupScript(t, db, "mixed-own", callerID, nil)
	_, _, foreignQuestion := buildLeakyScenarioWithSetupScript(t, db, "mixed-foreign", "someone-else", nil)
	orphan := models.ScenarioStepQuestion{
		StepID:        uuid.New(),
		QuestionText:  "Orphan",
		QuestionType:  "free_text",
		CorrectAnswer: "SECRET-ANSWER-42",
		Explanation:   "SECRET-EXPLANATION-don't-leak-this",
	}
	require.NoError(t, db.Create(&orphan).Error)
	router := setupExtendedReadAuthzTest(t, db, callerID, []string{"member"})

	byID := listQuestionsByID(t, router)
	require.Len(t, byID, 3)
	assertQuestionBodyHasFullContent(t, byID[ownQuestion.ID.String()])
	assertQuestionBodyStripped(t, byID[foreignQuestion.ID.String()])
	assertQuestionBodyStripped(t, byID[orphan.ID.String()])
}

// The page check reuses one verdict per organisation; authorship still has to
// be settled per scenario.
func TestListScenarioStepQuestions_SameOrganisation_AuthorshipStillDecidesPerScenario(t *testing.T) {
	db := freshTestDB(t)
	callerID := "author-same-org"
	orgID := uuid.New()
	_, _, ownQuestion := buildLeakyScenarioWithSetupScript(t, db, "same-org-own", callerID, &orgID)
	_, _, foreignQuestion := buildLeakyScenarioWithSetupScript(t, db, "same-org-foreign", "someone-else", &orgID)
	router := setupExtendedReadAuthzTest(t, db, callerID, []string{"member"})

	byID := listQuestionsByID(t, router)
	require.Len(t, byID, 2)
	assertQuestionBodyHasFullContent(t, byID[ownQuestion.ID.String()])
	assertQuestionBodyStripped(t, byID[foreignQuestion.ID.String()])
}
