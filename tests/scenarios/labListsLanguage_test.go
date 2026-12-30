package scenarios_test

// A lab list speaks the learner's language: a lab with a translation in the
// request's language (Accept-Language) shows its title and description in it,
// any other language gets the lab's own wording.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	groupModels "soli/formations/src/groups/models"
	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	"soli/formations/src/scenarios/services"
)

// cardsIn is the catalogue as userID sees it, asked in acceptLanguage.
func cardsIn(t *testing.T, db *gorm.DB, userID, acceptLanguage string) []map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", userID); c.Set("userRoles", []string{"admin"}); c.Next() })
	router.GET("/api/v1/scenario-sessions/available",
		paymentMiddleware.InjectOrgContext(),
		paymentMiddleware.InjectEffectivePlan(paymentServices.NewEffectivePlanService(db)),
		scenarioController.NewScenarioLaunchController(db).GetAvailableScenarios)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/available", nil)
	req.Header.Set("Accept-Language", acceptLanguage)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

// englishLabTranslatedToFrench is a lab written in English with a French
// translation of its title and description.
func englishLabTranslatedToFrench(t *testing.T, db *gorm.DB, userID string) *models.Scenario {
	t.Helper()
	scenario := seedPersistenceScenario(t, db, userID, false)
	require.NoError(t, db.Model(scenario).Updates(map[string]any{"title": "Shell Basics", "description": "Learn the shell",
		"locales": `["en","fr"]`}).Error)
	require.NoError(t, db.Create(&models.ScenarioTranslation{ScenarioID: scenario.ID, Locale: "fr",
		Title: "Les bases du shell", Description: "Apprendre le shell"}).Error)
	return scenario
}

func TestGetAvailableScenarios_TitleFollowsTheRequestLanguage(t *testing.T) {
	db, userID, _, _ := localLaunchFixture(t, false, "", models.ScenarioMachineIncus)
	require.NoError(t, db.Where("1 = 1").Delete(&models.Scenario{}).Error)
	englishLabTranslatedToFrench(t, db, userID)
	offered := cardsIn(t, db, userID, "")[0]["available_locales"]

	for acceptLanguage, want := range map[string][2]string{
		"fr-FR,fr;q=0.9,en;q=0.8": {"Les bases du shell", "Apprendre le shell"},
		"en":                      {"Shell Basics", "Learn the shell"},
		"de":                      {"Shell Basics", "Learn the shell"},
		"":                        {"Shell Basics", "Learn the shell"},
	} {
		t.Run(acceptLanguage, func(t *testing.T) {
			got := cardsIn(t, db, userID, acceptLanguage)
			require.Len(t, got, 1)
			assert.Equal(t, want[0], got[0]["title"])
			assert.Equal(t, want[1], got[0]["description"])
			assert.Equal(t, offered, got[0]["available_locales"], "the language choice stays as offered")
		})
	}
}

// A learner's run is listed with the lab's title in the language it is
// played in, so the list and the run read the same.
func TestGetMySessions_TitleFollowsTheRunLanguage(t *testing.T) {
	db := freshTestDB(t)
	userID := "my-runs-language-user"
	scenario := englishLabTranslatedToFrench(t, db, userID)
	inFrench := models.ScenarioSession{ScenarioID: scenario.ID, UserID: userID, Status: "active", Locale: "fr", StartedAt: time.Now()}
	inItsOwnLanguage := models.ScenarioSession{ScenarioID: scenario.ID, UserID: userID, Status: "completed", StartedAt: time.Now().Add(-time.Hour)}
	require.NoError(t, db.Create(&inFrench).Error)
	require.NoError(t, db.Create(&inItsOwnLanguage).Error)

	runs, err := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{}).GetMySessions(userID)

	require.NoError(t, err)
	titles := map[string]string{}
	for _, run := range runs {
		titles[run.ID.String()] = run.ScenarioTitle
	}
	assert.Equal(t, "Les bases du shell", titles[inFrench.ID.String()])
	assert.Equal(t, "Shell Basics", titles[inItsOwnLanguage.ID.String()])
}

// teacherGroupsIn is GET /teacher/groups for teacher, asked in acceptLanguage.
func teacherGroupsIn(t *testing.T, db *gorm.DB, teacher, acceptLanguage string) []map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", teacher); c.Set("userRoles", []string{"member"}); c.Next() })
	router.GET("/api/v1/teacher/groups", scenarioController.NewTeacherController(db).GetMyGroups)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/teacher/groups", nil)
	req.Header.Set("Accept-Language", acceptLanguage)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func TestTeacherGroups_AssignedLabTitleFollowsTheRequestLanguage(t *testing.T) {
	db := freshTestDB(t)
	const teacher = "teacher-language"
	group := createOwnedClassGroup(t, db, "class-language", teacher, nil)
	scenario := englishLabTranslatedToFrench(t, db, teacher)
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	for acceptLanguage, want := range map[string]string{"fr": "Les bases du shell", "en": "Shell Basics", "de": "Shell Basics"} {
		t.Run(acceptLanguage, func(t *testing.T) {
			groups := teacherGroupsIn(t, db, teacher, acceptLanguage)
			require.Len(t, groups, 1)
			assignments, _ := groups[0]["assignments"].([]any)
			require.Len(t, assignments, 1)
			assert.Equal(t, want, assignments[0].(map[string]any)["scenario_title"])
		})
	}
}

// The live class names the lab a learner is on, assigned or running, in the
// trainer's language.
func TestGroupLiveProgress_LabTitlesFollowTheTrainersLanguage(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "live-language", "teacher-live-language", &orgID)
	addGroupMember(t, db, group.ID, "learner-on-it", groupModels.GroupMemberRoleMember)
	scenario := englishLabTranslatedToFrench(t, db, "teacher-live-language")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")
	seedLiveRun(t, db, orgID, scenario.ID, "learner-on-it", models.ScenarioStepProgress{Status: "active"})

	rows, err := services.NewTeacherDashboardService(db, nil, nil).InLocale("fr").GetGroupLiveProgress(group.ID)

	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Assignments, 1)
	assert.Equal(t, "Les bases du shell", rows[0].Assignments[0].ScenarioTitle)
	require.NotNil(t, rows[0].CurrentLab)
	assert.Equal(t, "Les bases du shell", rows[0].CurrentLab.Title)
}

// The trainer's detail of a run titles the lab and its steps in the language
// the run is played in: what the learner saw.
func TestGetSessionDetails_TitlesFollowTheRunLanguage(t *testing.T) {
	db := freshTestDB(t)
	groupID := uuid.New()
	scenario := englishLabTranslatedToFrench(t, db, "teacher-detail-language")
	var step models.ScenarioStep
	require.NoError(t, db.Where("scenario_id = ?", scenario.ID).First(&step).Error)
	require.NoError(t, db.Model(&step).Update("title", "Open a shell").Error)
	require.NoError(t, db.Create(&models.ScenarioStepTranslation{StepID: step.ID, Locale: "fr", Title: "Ouvrir un shell"}).Error)
	require.NoError(t, db.Create(&models.ScenarioAssignment{ScenarioID: scenario.ID, GroupID: &groupID, Scope: "group",
		CreatedByID: "teacher-detail-language", IsActive: true}).Error)
	runs := map[string]models.ScenarioSession{}
	for user, locale := range map[string]string{"learner-fr": "fr", "learner-own": ""} {
		require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{GroupID: groupID, UserID: user, Role: "member",
			JoinedAt: time.Now(), IsActive: true}).Error)
		run := models.ScenarioSession{ScenarioID: scenario.ID, UserID: user, Status: "active", Locale: locale, StartedAt: time.Now()}
		require.NoError(t, db.Create(&run).Error)
		require.NoError(t, db.Create(&models.ScenarioStepProgress{SessionID: run.ID, StepOrder: step.Order, Status: "active"}).Error)
		runs[user] = run
	}

	details, err := services.NewTeacherDashboardService(db, nil, nil).
		GetSessionDetails(groupID, []uuid.UUID{runs["learner-fr"].ID, runs["learner-own"].ID})

	require.NoError(t, err)
	require.Len(t, details, 2)
	inFrench, inItsOwnLanguage := details[0], details[1]
	assert.Equal(t, "Les bases du shell", inFrench.ScenarioTitle)
	require.Len(t, inFrench.Steps, 1)
	assert.Equal(t, "Ouvrir un shell", inFrench.Steps[0].StepTitle)
	assert.Equal(t, "Shell Basics", inItsOwnLanguage.ScenarioTitle)
	require.Len(t, inItsOwnLanguage.Steps, 1)
	assert.Equal(t, "Open a shell", inItsOwnLanguage.Steps[0].StepTitle)
}
