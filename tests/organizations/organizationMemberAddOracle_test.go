package organizations_tests

// #722: someone who does not manage an organization must not learn who is
// in it, or who was offboarded from it, by trying to add people to it. The
// refusal is the same whatever the person's state, and whether the
// organization exists.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	ems "soli/formations/src/entityManagement/entityManagementService"
	controller "soli/formations/src/entityManagement/routes"
	orgRegistration "soli/formations/src/organizations/entityRegistration"
	"soli/formations/src/organizations/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrgMemberCreate_Outsider_GetsTheSameRefusalWhateverTheTargetsState(t *testing.T) {
	db, orgID := seedGenericWritesOrg(t)
	markOffboarded(t, db, orgID, "teacher-1")

	prev := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	orgRegistration.RegisterOrganizationMember(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = prev })
	gc := controller.NewGenericController(db, nil)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", "outsider"); c.Set("userRoles", platformMember); c.Next() })
	router.POST("/api/v1/organization-members", gc.AddEntity)
	post := func(org uuid.UUID, userID string) (int, string) {
		body := `{"organization_id":"` + org.String() + `","user_id":"` + userID + `","role":"member"}`
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/organization-members", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}

	code, refusal := post(orgID, "stranger")
	require.Equal(t, http.StatusForbidden, code, refusal)

	targets := []struct {
		name   string
		orgID  uuid.UUID
		userID string
	}{
		{"active member", orgID, "student-1"},
		{"offboarded member", orgID, "teacher-1"},
		{"stranger in an organization that does not exist", uuid.New(), "stranger"},
	}
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			code, body := post(target.orgID, target.userID)
			assert.Equal(t, http.StatusForbidden, code)
			assert.Equal(t, refusal, body, "the refusal must not tell who is or was in the organization")
		})
	}
	var strangerRows int64
	db.Model(&models.OrganizationMember{}).Where("user_id = ?", "stranger").Count(&strangerRows)
	assert.Zero(t, strangerRows, "no membership row may be written")
}
