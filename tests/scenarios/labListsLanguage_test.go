package scenarios_test

// A lab list speaks the learner's language: a lab with a translation in the
// request's language (Accept-Language) shows its title and description in it,
// any other language gets the lab's own wording.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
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
