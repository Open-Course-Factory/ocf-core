package scenarios_test

// Writing labs is for the plans that include it (#710). The free plan runs
// labs and writes none: a free account's own labs stay runnable, read-only.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	entityManagementModels "soli/formations/src/entityManagement/models"
	groupServices "soli/formations/src/groups/services"
	orgModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

// subscribeToLabPlan gives userID an active personal subscription to a plan
// that writes labs or not.
func subscribeToLabPlan(t *testing.T, db *gorm.DB, userID string, writesLabs bool) {
	t.Helper()
	plan := &paymentModels.SubscriptionPlan{BaseModel: entityManagementModels.BaseModel{ID: uuid.New()},
		Name: "Plan of " + userID, IsActive: true, Currency: "eur", BillingInterval: "month",
		LabAuthoringEnabled: writesLabs}
	require.NoError(t, db.Create(plan).Error)
	require.NoError(t, db.Create(&paymentModels.UserSubscription{UserID: userID, SubscriptionPlanID: plan.ID,
		Status: "active", SubscriptionType: "personal"}).Error)
}

// grantLabAuthoring subscribes each user to one shared plan that writes labs:
// the paying teachers and managers the authoring tests act as.
func grantLabAuthoring(t *testing.T, db *gorm.DB, userIDs ...string) {
	t.Helper()
	plan := &paymentModels.SubscriptionPlan{BaseModel: entityManagementModels.BaseModel{ID: uuid.New()},
		Name: "Lab authoring " + uuid.NewString(), IsActive: true, Currency: "eur", BillingInterval: "month",
		LabAuthoringEnabled: true}
	require.NoError(t, db.Create(plan).Error)
	for _, userID := range userIDs {
		require.NoError(t, db.Create(&paymentModels.UserSubscription{UserID: userID, SubscriptionPlanID: plan.ID,
			Status: "active", SubscriptionType: "personal"}).Error)
	}
}

// createPersonalOrgOf creates the personal organization every account owns.
func createPersonalOrgOf(t *testing.T, db *gorm.DB, userID string) uuid.UUID {
	t.Helper()
	personal := orgModels.Organization{Name: "personal-" + userID, DisplayName: "Personal", OwnerUserID: userID,
		OrganizationType: orgModels.OrgTypePersonal, MaxMembers: 1, IsActive: true}
	require.NoError(t, db.Omit("Metadata").Create(&personal).Error)
	addOrgMember(t, db, personal.ID, userID, orgModels.OrgRoleOwner)
	return personal.ID
}

func TestCanManageScenario_FreeAuthorKeepsTheirLabRunnableButReadOnly(t *testing.T) {
	db := freshTestDB(t)
	groupSvc := groupServices.NewGroupService(db)
	for author, writesLabs := range map[string]bool{"free-author": false, "paying-author": true} {
		subscribeToLabPlan(t, db, author, writesLabs)
		lab := createTeacherScenario(t, db, createPersonalOrgOf(t, db, author), "lab-of-"+author, author)

		manages, err := scenarioHooks.CanManageScenario(db, groupSvc, lab, author)
		require.NoError(t, err)
		assert.Equal(t, writesLabs, manages, author)
		runs, err := scenarioHooks.CanRunScenario(db, groupSvc, lab, author)
		require.NoError(t, err)
		assert.True(t, runs, "%s still runs their own lab", author)
		sees, err := scenarioHooks.CanSeeScenario(db, groupSvc, lab, author)
		require.NoError(t, err)
		assert.True(t, sees, "%s still sees their own lab", author)
	}
}

// Running stays a matter of role: an author whose plan writes no labs still
// runs and sees a lab they wrote, even one outside any organization, and the
// public catalogue.
func TestCanRunScenario_FreeAuthorRunsTheirLabOutsideAnyOrganization(t *testing.T) {
	db := freshTestDB(t)
	groupSvc := groupServices.NewGroupService(db)
	subscribeToLabPlan(t, db, "free-author", false)
	lab := createTestScenarioNoOrg(t, db, "platform-lab-of-free-author")
	require.NoError(t, db.Model(lab).Update("created_by_id", "free-author").Error)
	lab.CreatedByID = "free-author"

	runs, err := scenarioHooks.CanRunScenario(db, groupSvc, lab, "free-author")
	require.NoError(t, err)
	assert.True(t, runs)
	sees, err := scenarioHooks.CanSeeScenario(db, groupSvc, lab, "free-author")
	require.NoError(t, err)
	assert.True(t, sees)

	catalogueLab := createTestScenarioNoOrg(t, db, "catalogue-lab")
	markScenarioPublic(t, db, catalogueLab.ID)
	catalogueLab.IsPublic = true
	sees, err = scenarioHooks.CanSeeScenario(db, groupSvc, catalogueLab, "free-author")
	require.NoError(t, err)
	assert.True(t, sees, "a public lab stays open to a free account")
}

// assertRefusedForThePlan checks err is the 403 a front can tell apart from
// any other refusal: the plan, not the role, said no.
func assertRefusedForThePlan(t *testing.T, err error) {
	t.Helper()
	var refusal *entityErrors.EntityError
	require.True(t, errors.As(err, &refusal), "want an EntityError, got %v", err)
	assert.Equal(t, http.StatusForbidden, refusal.HTTPStatus)
	assert.Equal(t, paymentServices.LabAuthoringDeniedReason, refusal.Details["reason"])
}

func TestScenarioPatch_FreeAuthor_RefusedForThePlan(t *testing.T) {
	db := freshTestDB(t)
	subscribeToLabPlan(t, db, "free-author", false)
	lab := createTeacherScenario(t, db, createPersonalOrgOf(t, db, "free-author"), "free-lab", "free-author")

	err := scenarioHooks.NewScenarioAuthorizationHook(db).Execute(&hooks.HookContext{
		EntityName: "Scenario", HookType: hooks.BeforeUpdate, EntityID: lab.ID,
		OldEntity: lab, NewEntity: map[string]any{"title": "renamed"},
		UserID: "free-author", UserRoles: []string{"member"},
	})

	assertRefusedForThePlan(t, err)
}

// Every route that writes a new lab into an organization asks the plan: a
// free account writes none into its personal organization, a paying or
// contract one does. Copying the public catalogue is writing a lab too.
func TestLabCreationRoutes_FollowThePlanInThePersonalOrganization(t *testing.T) {
	for _, writesLabs := range []bool{false, true} {
		db := freshTestDB(t)
		const author = "solo-author"
		subscribeToLabPlan(t, db, author, writesLabs)
		org := createPersonalOrgOf(t, db, author).String()
		catalogueLab := createTestScenarioNoOrg(t, db, "catalogue-lab")
		markScenarioPublic(t, db, catalogueLab.ID)
		upload, uploadType := scenarioArchive(t, "Uploaded lab")
		router := authoringRouter(t, db, author)

		for route, w := range map[string]*httptest.ResponseRecorder{
			"create": serve(router, http.MethodPost, "/api/v1/organizations/"+org+"/scenarios",
				jsonBody(t, map[string]any{"name": "new-lab", "title": "New lab", "instance_type": "ubuntu:22.04"}), "application/json"),
			"import":    serve(router, http.MethodPost, "/api/v1/organizations/"+org+"/scenarios/import-json", seedScenarioJSON(t, "Imported lab"), "application/json"),
			"upload":    serve(router, http.MethodPost, "/api/v1/organizations/"+org+"/scenarios/upload", upload, uploadType),
			"duplicate": serve(router, http.MethodPost, "/api/v1/organizations/"+org+"/scenarios/"+catalogueLab.ID.String()+"/duplicate", nil, ""),
		} {
			if writesLabs {
				assert.Contains(t, []int{http.StatusOK, http.StatusCreated}, w.Code, "%s: %s", route, w.Body.String())
				continue
			}
			assert.Equal(t, http.StatusForbidden, w.Code, "%s: %s", route, w.Body.String())
			assert.Contains(t, w.Body.String(), `"reason":"`+paymentServices.LabAuthoringDeniedReason+`"`, route)
		}
		if !writesLabs {
			var written int64
			require.NoError(t, db.Model(&models.Scenario{}).Where("created_by_id = ?", author).Count(&written).Error)
			assert.Zero(t, written, "a refused route writes nothing")
		}
	}
}

// A free author's own lab is read-only over HTTP, and the refusal names the
// plan so the front can offer the plans page instead of a bare 403.
func TestFreeAuthor_EditAndArchiveRefusedForThePlanOverHTTP(t *testing.T) {
	db := freshTestDB(t)
	subscribeToLabPlan(t, db, "free-author", false)
	lab := createTeacherScenario(t, db, createPersonalOrgOf(t, db, "free-author"), "free-lab", "free-author")
	router := setupArchiveRouter(t, db, "free-author", []string{"member"})

	for action, w := range map[string]*httptest.ResponseRecorder{
		"edit":    patchScenarioJSON(t, router, lab.ID, `{"title":"renamed"}`),
		"archive": postArchive(t, router, lab.ID, "archive"),
	} {
		assert.Equal(t, http.StatusForbidden, w.Code, "%s: %s", action, w.Body.String())
		assert.Contains(t, w.Body.String(), `"reason":"`+paymentServices.LabAuthoringDeniedReason+`"`, action)
	}
	assert.Equal(t, "Test: free-lab", storedScenario(t, db, lab.ID).Title)
}

// The custom routes that need edit rights name the plan too.
func TestFreeAuthor_OrgDeleteRefusedForThePlan(t *testing.T) {
	db := freshTestDB(t)
	subscribeToLabPlan(t, db, "free-author", false)
	org := createPersonalOrgOf(t, db, "free-author")
	lab := createTeacherScenario(t, db, org, "free-lab", "free-author")

	w := serve(authoringRouter(t, db, "free-author"), http.MethodDelete, "/api/v1/organizations/"+org.String()+"/scenarios/"+lab.ID.String(), nil, "")

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"reason":"`+paymentServices.LabAuthoringDeniedReason+`"`)
}

// The list's can_manage follows the plan of each lab's organization, row by
// row, even though the plan is resolved once per organization of the page.
func TestListScenarios_CanManage_FollowsThePlanOfEachOrganization(t *testing.T) {
	db := freshTestDB(t)
	const author = "two-org-author"
	subscribeToLabPlan(t, db, author, false)
	personal := createPersonalOrgOf(t, db, author)
	team := createTestOrg(t, db, author)
	addOrgMember(t, db, team, author, orgModels.OrgRoleOwner)
	teamPlan := &paymentModels.SubscriptionPlan{Name: "Team plan", IsActive: true, LabAuthoringEnabled: true}
	require.NoError(t, db.Create(teamPlan).Error)
	require.NoError(t, db.Create(&paymentModels.OrganizationSubscription{OrganizationID: team,
		SubscriptionPlanID: teamPlan.ID, Status: "active",
		CurrentPeriodStart: time.Now(), CurrentPeriodEnd: time.Now().AddDate(1, 0, 0)}).Error)
	for _, name := range []string{"personal-1", "personal-2"} {
		makeScenario(t, db, name, author, &personal, false)
	}
	for _, name := range []string{"team-1", "team-2"} {
		makeScenario(t, db, name, author, &team, false)
	}
	// Resolving a plan in an organization loads that organization first
	// (resolveForOrg); nothing else on this page reads the table.
	var planReads atomic.Int64
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("count_plan_reads", func(tx *gorm.DB) {
		if tx.Statement.Table == "organizations" {
			planReads.Add(1)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove("count_plan_reads") })
	router := setupScenarioReadAuthzTest(t, db, author, []string{"member"}, "/scenarios")

	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/api/v1/scenarios", nil)
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data []struct {
			Name      string `json:"name"`
			CanManage bool   `json:"can_manage"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	verdicts := map[string]bool{}
	for _, s := range page.Data {
		verdicts[s.Name] = s.CanManage
	}
	assert.Equal(t, map[string]bool{"personal-1": false, "personal-2": false, "team-1": true, "team-2": true}, verdicts)
	assert.EqualValues(t, 2, planReads.Load(), "the plan is resolved once per organization, not once per row")
}
