// tests/scenarios/publicScenariosPicker_test.go
//
// The seeded catalogue (GameShell and friends) is public: is_public = true and
// no owning organisation. A teacher assigning work to a class must be able to
// pick it, so the group picker offers it under a third source, "public", next
// to the organisation's own scenarios ("org") and the ones already assigned to
// the group ("group"). The same public/not-archived rule lets an organisation
// copy a public scenario into its own catalogue.
package scenarios_test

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
	groupServices "soli/formations/src/groups/services"
	orgModels "soli/formations/src/organizations/models"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

func markScenarioPublic(t *testing.T, db *gorm.DB, scenarioID uuid.UUID) {
	t.Helper()
	require.NoError(t, db.Model(&models.Scenario{}).
		Where("id = ?", scenarioID).Update("is_public", true).Error)
}

func archiveScenarioRow(t *testing.T, db *gorm.DB, scenarioID uuid.UUID) {
	t.Helper()
	require.NoError(t, db.Model(&models.Scenario{}).
		Where("id = ?", scenarioID).Update("archived_at", time.Now()).Error)
}

// pickerSourcesByName returns the picker's answer for a group as name → source.
func pickerSourcesByName(t *testing.T, router *gin.Engine, groupID uuid.UUID) map[string]string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/groups/"+groupID.String()+"/scenarios", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var items []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &items))
	sources := make(map[string]string, len(items))
	for _, item := range items {
		name := item["name"].(string)
		_, seen := sources[name]
		require.False(t, seen, "scenario %q must appear once in the picker", name)
		sources[name] = item["source"].(string)
	}
	return sources
}

// pickerFixture is an org manager owning one class in that org.
func pickerFixture(t *testing.T, db *gorm.DB) (orgID, groupID uuid.UUID, router *gin.Engine) {
	t.Helper()
	orgID = createTestOrg(t, db, "org-owner")
	addOrgMember(t, db, orgID, "org-manager", orgModels.OrgRoleManager)
	groupID = createTestGroupInOrg(t, db, orgID, "org-manager")
	addGroupMember(t, db, groupID, "org-manager", groupModels.GroupMemberRoleOwner)
	router = setupOrgTestRouterWithUserAndRoles(t, db, "org-manager", []string{"member"})
	return orgID, groupID, router
}

func TestGroupPicker_OffersPublicScenariosUnderThePublicSource(t *testing.T) {
	db := freshTestDB(t)
	_, groupID, router := pickerFixture(t, db)

	public := createTestScenarioNoOrg(t, db, "catalogue-public")
	markScenarioPublic(t, db, public.ID)

	sources := pickerSourcesByName(t, router, groupID)
	assert.Equal(t, "public", sources["catalogue-public"],
		"a public scenario nobody owns and nobody assigned is offered as \"public\"")
}

func TestGroupPicker_PublicScenarioOwnedByTheOrgKeepsTheOrgSource(t *testing.T) {
	db := freshTestDB(t)
	orgID, groupID, router := pickerFixture(t, db)

	owned := createTestScenarioForOrg(t, db, orgID, "org-and-public")
	markScenarioPublic(t, db, owned.ID)

	sources := pickerSourcesByName(t, router, groupID)
	assert.Equal(t, "org", sources["org-and-public"],
		"the org section keeps precedence over the public one")
}

func TestGroupPicker_PublicScenarioAlreadyAssignedKeepsTheGroupSource(t *testing.T) {
	db := freshTestDB(t)
	_, groupID, router := pickerFixture(t, db)

	assigned := createTestScenarioNoOrg(t, db, "assigned-and-public")
	markScenarioPublic(t, db, assigned.ID)
	createScenarioAssignment(t, db, assigned.ID, &groupID, nil, "group")

	sources := pickerSourcesByName(t, router, groupID)
	assert.Equal(t, "group", sources["assigned-and-public"],
		"an existing assignment keeps precedence over the public section")
}

func TestGroupPicker_ArchivedPublicScenarioIsNotOffered(t *testing.T) {
	db := freshTestDB(t)
	_, groupID, router := pickerFixture(t, db)

	retired := createTestScenarioNoOrg(t, db, "public-but-archived")
	markScenarioPublic(t, db, retired.ID)
	archiveScenarioRow(t, db, retired.ID)

	sources := pickerSourcesByName(t, router, groupID)
	assert.NotContains(t, sources, "public-but-archived")
}

func TestGroupPicker_PrivateScenarioOfAnotherOrgStaysHidden(t *testing.T) {
	db := freshTestDB(t)
	_, groupID, router := pickerFixture(t, db)

	otherOrgID := createTestOrg(t, db, "other-org-owner")
	createTestScenarioForOrg(t, db, otherOrgID, "foreign-private")
	createTestScenarioNoOrg(t, db, "orphan-private")

	sources := pickerSourcesByName(t, router, groupID)
	assert.NotContains(t, sources, "foreign-private")
	assert.NotContains(t, sources, "orphan-private")
}

// --- OrgDuplicateScenario: copying a public scenario into an organisation ---

func postOrgDuplicate(t *testing.T, router *gin.Engine, orgID, scenarioID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()
	url := "/api/v1/organizations/" + orgID.String() + "/scenarios/" + scenarioID.String() + "/duplicate"
	req := httptest.NewRequest(http.MethodPost, url, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestOrgDuplicateScenario_CopiesAPublicScenarioIntoTheOrg(t *testing.T) {
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "org-manager")
	addOrgMember(t, db, orgID, "org-manager", orgModels.OrgRoleManager)
	source := createTestScenarioNoOrg(t, db, "catalogue-to-copy")
	markScenarioPublic(t, db, source.ID)

	grantLabAuthoring(t, db, "org-manager")
	router := setupDuplicateTestRouter(t, db, "org-manager", []string{"member"})
	w := postOrgDuplicate(t, router, orgID, source.ID)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, orgID.String(), resp["organization_id"],
		"the copy belongs to the organisation that asked for it")

	var copied models.Scenario
	require.NoError(t, db.First(&copied, "id = ?", resp["id"]).Error)
	require.NotNil(t, copied.OrganizationID)
	assert.Equal(t, orgID, *copied.OrganizationID)
	assert.NotEqual(t, source.ID, copied.ID)
}

func TestOrgDuplicateScenario_RefusesAnArchivedPublicScenario(t *testing.T) {
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "org-manager")
	addOrgMember(t, db, orgID, "org-manager", orgModels.OrgRoleManager)
	source := createTestScenarioNoOrg(t, db, "retired-catalogue")
	markScenarioPublic(t, db, source.ID)
	archiveScenarioRow(t, db, source.ID)

	router := setupDuplicateTestRouter(t, db, "org-manager", []string{"member"})
	w := postOrgDuplicate(t, router, orgID, source.ID)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestOrgDuplicateScenario_StillRefusesAPrivateScenarioOfAnotherOrg(t *testing.T) {
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "org-manager")
	addOrgMember(t, db, orgID, "org-manager", orgModels.OrgRoleManager)
	otherOrgID := createTestOrg(t, db, "other-org-owner")
	source := createTestScenarioForOrg(t, db, otherOrgID, "foreign-private")

	router := setupDuplicateTestRouter(t, db, "org-manager", []string{"member"})
	w := postOrgDuplicate(t, router, orgID, source.ID)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// A private platform scenario assigned to a class the caller manages is one
// they can see, so they can copy it into their organisation to adapt it — the
// same rule the class picker's duplicate route applies.
func TestOrgDuplicateScenario_CopiesAPlatformScenarioAssignedToTheirClass(t *testing.T) {
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "org-manager")
	addOrgMember(t, db, orgID, "org-manager", orgModels.OrgRoleManager)
	grantLabAuthoring(t, db, "org-manager")
	class := groupModels.ClassGroup{Name: "dup-class", DisplayName: "Class", OwnerUserID: "org-manager", OrganizationID: &orgID}
	require.NoError(t, db.Omit("Metadata").Create(&class).Error)
	source := createTestScenarioNoOrg(t, db, "assigned-platform")
	createScenarioAssignment(t, db, source.ID, &class.ID, nil, "group")

	router := setupDuplicateTestRouter(t, db, "org-manager", []string{"member"})
	w := postOrgDuplicate(t, router, orgID, source.ID)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	var copied models.Scenario
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NoError(t, db.First(&copied, "id = ?", resp["id"]).Error)
	assert.Equal(t, orgID, *copied.OrganizationID)
	assert.False(t, copied.IsPublic)
	assert.Equal(t, "org-manager", copied.CreatedByID)
	assert.Empty(t, copied.FlagSecret, "the copy gets its own flag secret at its first run")

	editable, err := scenarioHooks.CanManageScenario(db, groupServices.NewGroupService(db), &copied, "org-manager")
	require.NoError(t, err)
	assert.True(t, editable, "the copy is the caller's to edit")
}

// A scenario never leaves its organisation, even for the person who wrote it:
// its author, now managing another organisation, cannot copy it across.
func TestOrgDuplicateScenario_AuthorCannotCarryAnOrgScenarioIntoAnotherOrg(t *testing.T) {
	db := freshTestDB(t)
	homeOrg := createTestOrg(t, db, "home-owner")
	otherOrg := createTestOrg(t, db, "org-manager")
	addOrgMember(t, db, otherOrg, "org-manager", orgModels.OrgRoleManager)
	source := createTestScenarioForOrg(t, db, homeOrg, "authored-at-home")
	require.NoError(t, db.Model(source).Update("created_by_id", "org-manager").Error)

	router := setupDuplicateTestRouter(t, db, "org-manager", []string{"member"})
	w := postOrgDuplicate(t, router, otherOrg, source.ID)

	assert.Equal(t, http.StatusNotFound, w.Code)
}
