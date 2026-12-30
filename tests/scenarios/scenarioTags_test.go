package scenarios_test

// A lab carries an ordered list of the platform's tags (Scenario.TagKeys), by
// key: the first gives its colour.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/initialization"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func tagsOf(t *testing.T, db *gorm.DB, id uuid.UUID) []string {
	t.Helper()
	var s models.Scenario
	require.NoError(t, db.First(&s, "id = ?", id).Error)
	return s.TagKeys
}

func seededLabTags(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, initialization.SeedLabTags(db))
}

func TestPATCHScenario_Tags_KnownKeysStoredInOrder_OthersRefused(t *testing.T) {
	db := freshTestDB(t)
	seededLabTags(t, db)
	scenario := &models.Scenario{Name: "tags", Title: "Tags", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "S"}), SourceType: "builtin", CreatedByID: "creator"}
	require.NoError(t, db.Create(scenario).Error)
	r := setupScenarioPatchRouter(t, db, "creator", []string{"administrator"})
	withScenarioHooks(t, db)
	url := "/scenarios/" + scenario.ID.String()

	require.Equal(t, http.StatusNoContent, sendJSON(t, r, http.MethodPatch, url, map[string]any{"tag_keys": []string{"network", "linux"}}).Code)
	assert.Equal(t, []string{"network", "linux"}, tagsOf(t, db, scenario.ID))

	w := sendJSON(t, r, http.MethodPatch, url, map[string]any{"tag_keys": []string{"network", "cooking"}})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "cooking", "the refusal names the unknown key")
	assert.Equal(t, http.StatusBadRequest, sendJSON(t, r, http.MethodPatch, url, map[string]any{"tag_keys": []string{"linux", "linux"}}).Code, "a key twice")
	assert.Equal(t, []string{"network", "linux"}, tagsOf(t, db, scenario.ID), "a refused list changes nothing")

	require.Equal(t, http.StatusNoContent, sendJSON(t, r, http.MethodPatch, url, map[string]any{"title": "Renamed"}).Code)
	assert.Equal(t, []string{"network", "linux"}, tagsOf(t, db, scenario.ID), "absent keeps")
	require.Equal(t, http.StatusNoContent, sendJSON(t, r, http.MethodPatch, url, map[string]any{"tag_keys": []string{}}).Code)
	assert.Empty(t, tagsOf(t, db, scenario.ID), "an empty list clears")
}

func TestOrgCreateScenario_Tags_KnownSaved_UnknownRefused(t *testing.T) {
	db := freshTestDB(t)
	seededLabTags(t, db)
	withScenarioHooks(t, db)
	ownerID := "org-owner-tags"
	orgID := createTestOrg(t, db, ownerID)
	addOrgMember(t, db, orgID, ownerID, orgModels.OrgRoleOwner)
	grantLabAuthoring(t, db, ownerID)
	router := setupOrgTestRouterWithUserAndRoles(t, db, ownerID, []string{"Member"})
	create := func(name string, tags []string) int {
		return sendJSON(t, router, http.MethodPost, "/organizations/"+orgID.String()+"/scenarios", map[string]any{
			"name": name, "title": name, "instance_type": "ubuntu:22.04", "tag_keys": tags,
		}).Code
	}

	require.Equal(t, http.StatusCreated, create("tagged", []string{"security"}))
	var tagged models.Scenario
	require.NoError(t, db.First(&tagged, "name = ?", "tagged").Error)
	assert.Equal(t, []string{"security"}, tagged.TagKeys)

	assert.Equal(t, http.StatusBadRequest, create("unknown-tag", []string{"cooking"}))
}

// A lab's repository names its tags in its index.json (extensions.ocf.tags).
// A re-import that says nothing keeps them, and for one release the former
// single subject (extensions.ocf.subject) reads as a one-tag list.
func TestImportScenario_TagsFromIndex(t *testing.T) {
	db := freshTestDB(t)
	seededLabTags(t, db)
	importer := services.NewScenarioImporterService(db)
	imported := func(extensions string) uuid.UUID {
		t.Helper()
		lab, err := importer.ImportFromDirectory(writeHostnameScenarioDir(t, extensions), "tags-user", nil, nil, "")
		require.NoError(t, err)
		return lab.ID
	}

	id := imported(`"tags": ["network", "linux"]`)
	assert.Equal(t, []string{"network", "linux"}, tagsOf(t, db, id))

	imported(`"flags": false`)
	assert.Equal(t, []string{"network", "linux"}, tagsOf(t, db, id), "absent keeps")

	imported(`"subject": "security"`)
	assert.Equal(t, []string{"security"}, tagsOf(t, db, id), "the former subject is a one-tag list")

	imported(`"subject": "security", "tags": ["containers"]`)
	assert.Equal(t, []string{"containers"}, tagsOf(t, db, id), "tags win over the former subject")

	_, err := importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"tags": ["cooking"]`), "tags-user", nil, nil, "")
	assert.Error(t, err, "an unknown tag is refused")
	assert.Equal(t, []string{"containers"}, tagsOf(t, db, id))
}

// An exported lab keeps its tags in order, from its archive and from its JSON
// export, and a re-seed that says nothing keeps them.
func TestExportImport_KeepsTheTags(t *testing.T) {
	db := freshTestDB(t)
	seededLabTags(t, db)
	scenario := models.Scenario{
		Name: "tags-export", Title: "Tags Export", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"}), SourceType: "seed", CreatedByID: "user-1",
		TagKeys: []string{"security", "network"}, Steps: []models.ScenarioStep{{Order: 0, Title: "Only Step", TextContent: "Content"}},
	}
	require.NoError(t, db.Create(&scenario).Error)
	exporter := services.NewScenarioExportService(db)

	archive, _, err := exporter.ExportAsArchive(scenario.ID)
	require.NoError(t, err)
	assert.Contains(t, string(indexJSONOf(t, archive)), `"tags": [`)

	exported, err := exporter.ExportAsJSON(scenario.ID)
	require.NoError(t, err)
	require.NotNil(t, exported.TagKeys)
	assert.Equal(t, []string{"security", "network"}, *exported.TagKeys)
	exported.Title = "Tags Export Again"
	org := uuid.New()
	seeder := services.NewScenarioSeedService(db)
	seeded, _, err := seeder.SeedScenario(*exported, "user-1", nil, &org)
	require.NoError(t, err)
	assert.Equal(t, []string{"security", "network"}, tagsOf(t, db, seeded.ID))

	exported.TagKeys = nil
	reseeded, _, err := seeder.SeedScenario(*exported, "user-1", nil, &org)
	require.NoError(t, err)
	require.Equal(t, seeded.ID, reseeded.ID, "the same lab, seeded again")
	assert.Equal(t, []string{"security", "network"}, tagsOf(t, db, seeded.ID), "absent keeps")

	unknown := []string{"cooking"}
	exported.TagKeys = &unknown
	_, _, err = seeder.SeedScenario(*exported, "user-1", nil, &org)
	assert.Error(t, err, "an unknown tag is refused")
}

func TestDuplicateScenario_KeepsTheTags(t *testing.T) {
	db := freshTestDB(t)
	source := createFullSourceScenario(t, db, nil)
	require.NoError(t, db.Model(&models.Scenario{}).Where("id = ?", source.ID).Update("tag_keys", `["programming","linux"]`).Error)

	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(source.ID, "user1", nil, nil)

	require.NoError(t, err)
	assert.Equal(t, []string{"programming", "linux"}, tagsOf(t, db, copied.ID))
}

// The catalogue card draws a lab's tags: in its order, each named in the
// request's language, with its colour.
func TestGetAvailableScenarios_CardCarriesTheTags(t *testing.T) {
	db, userID, scenario, _ := localLaunchFixture(t, false, "", models.ScenarioMachineIncus)
	seededLabTags(t, db)
	require.NoError(t, db.Model(scenario).Update("tag_keys", `["network","linux"]`).Error)

	for acceptLanguage, want := range map[string][]any{
		"fr": {map[string]any{"key": "network", "name": "Réseau", "color": "violet"}, map[string]any{"key": "linux", "name": "Linux et shell", "color": "green"}},
		"en": {map[string]any{"key": "network", "name": "Networking", "color": "violet"}, map[string]any{"key": "linux", "name": "Linux and shell", "color": "green"}},
	} {
		got := cardsIn(t, db, userID, acceptLanguage)
		require.Len(t, got, 1)
		assert.Equal(t, want, got[0]["tags"], acceptLanguage)
	}

	require.NoError(t, db.Model(scenario).Update("tag_keys", `[]`).Error)
	assert.Equal(t, []any{}, cardsIn(t, db, userID, "fr")[0]["tags"], "no tags is an empty list, never null")
}

// getJSONIn is GET path through router, asked in acceptLanguage, decoded.
func getJSONIn(t *testing.T, router http.Handler, path, acceptLanguage string) any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Accept-Language", acceptLanguage)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

// A lab read through the scenario routes carries its keys (tag_keys, what an
// edit sends back) and its tags drawn in the request's language.
func TestGetScenario_CarriesTagKeysAndTheTagsInTheRequestLanguage(t *testing.T) {
	db := freshTestDB(t)
	seededLabTags(t, db)
	scenario := buildLeakyScenario(t, db, "tagged-read", "creator", nil)
	require.NoError(t, db.Model(scenario).Update("tag_keys", `["security"]`).Error)
	router := setupScenarioReadAuthzTest(t, db, "admin-1", []string{"administrator"}, "/scenarios")

	one := getJSONIn(t, router, "/api/v1/scenarios/"+scenario.ID.String(), "en").(map[string]any)
	assert.Equal(t, []any{"security"}, one["tag_keys"])
	assert.Equal(t, []any{map[string]any{"key": "security", "name": "Security", "color": "rose"}}, one["tags"])

	page := getJSONIn(t, router, "/api/v1/scenarios", "fr").(map[string]any)
	items, _ := page["data"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, []any{map[string]any{"key": "security", "name": "Sécurité", "color": "rose"}}, items[0].(map[string]any)["tags"])
}

// A lab created through the organization's route answers with its tags drawn.
func TestOrgCreateScenario_AnswersWithTheTags(t *testing.T) {
	db := freshTestDB(t)
	seededLabTags(t, db)
	withScenarioHooks(t, db)
	ownerID := "org-owner-tags-answer"
	orgID := createTestOrg(t, db, ownerID)
	addOrgMember(t, db, orgID, ownerID, orgModels.OrgRoleOwner)
	grantLabAuthoring(t, db, ownerID)
	router := setupOrgTestRouterWithUserAndRoles(t, db, ownerID, []string{"Member"})

	w := sendJSON(t, router, http.MethodPost, "/organizations/"+orgID.String()+"/scenarios", map[string]any{
		"name": "answered", "title": "Answered", "instance_type": "ubuntu:22.04", "tag_keys": []string{"containers"},
	})

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, []any{map[string]any{"key": "containers", "name": "Conteneurs", "color": "teal"}}, out["tags"])
}

// The managers' lab lists, an organization's and a group's, draw each lab's
// tags in the request's language.
func TestOrgAndGroupScenarioLists_DrawTheTags(t *testing.T) {
	db := freshTestDB(t)
	seededLabTags(t, db)
	ownerID := "owner-tag-lists"
	orgID := createTestOrg(t, db, ownerID)
	addOrgMember(t, db, orgID, ownerID, orgModels.OrgRoleOwner)
	grantLabAuthoring(t, db, ownerID)
	groupID := createTestGroupInOrg(t, db, orgID, ownerID)
	addGroupMember(t, db, groupID, ownerID, groupModels.GroupMemberRoleOwner)
	lab := createTestScenarioForOrg(t, db, orgID, "tagged-in-lists")
	require.NoError(t, db.Model(lab).Update("tag_keys", `["programming"]`).Error)
	createScenarioAssignment(t, db, lab.ID, &groupID, nil, "group")
	router := setupOrgTestRouterWithUserAndRoles(t, db, ownerID, []string{"Member"})
	want := []any{map[string]any{"key": "programming", "name": "Programming", "color": "yellow"}}

	for _, path := range []string{"/api/v1/organizations/" + orgID.String() + "/scenarios", "/api/v1/groups/" + groupID.String() + "/scenarios"} {
		rows, _ := getJSONIn(t, router, path, "en").([]any)
		require.Len(t, rows, 1, path)
		assert.Equal(t, want, rows[0].(map[string]any)["tags"], path)
	}
}

// An assignment's lab summary draws the lab's tags in the request's language.
func TestScenarioAssignments_SummaryDrawsTheTags(t *testing.T) {
	db := freshTestDB(t)
	seededLabTags(t, db)
	lab := createTestScenarioNoOrg(t, db, "assigned-tagged")
	require.NoError(t, db.Model(lab).Update("tag_keys", `["sysadmin"]`).Error)
	groupID := uuid.New()
	createScenarioAssignment(t, db, lab.ID, &groupID, nil, "group")
	router := setupSubEntityReadTest(t, db, "x", []string{"administrator"})

	page := getJSONIn(t, router, "/api/v1/scenario-assignments", "fr").(map[string]any)

	items, _ := page["data"].([]any)
	require.Len(t, items, 1)
	summary, _ := items[0].(map[string]any)["scenario"].(map[string]any)
	assert.Equal(t, []any{map[string]any{"key": "sysadmin", "name": "Administration système", "color": "blue"}}, summary["tags"])
}

// The trainer's class console and live class draw each assigned lab's tags
// in the trainer's language.
func TestTeacherClassLists_DrawTheAssignedLabsTags(t *testing.T) {
	db := freshTestDB(t)
	seededLabTags(t, db)
	const teacher = "teacher-tags"
	orgID := uuid.New()
	group := createOwnedClassGroup(t, db, "class-tags", teacher, &orgID)
	addGroupMember(t, db, group.ID, "learner-tags", groupModels.GroupMemberRoleMember)
	lab := createTestScenarioNoOrg(t, db, "class-tagged")
	require.NoError(t, db.Model(lab).Update("tag_keys", `["network"]`).Error)
	createScenarioAssignment(t, db, lab.ID, &group.ID, nil, "group")

	groups := teacherGroupsIn(t, db, teacher, "en")
	require.Len(t, groups, 1)
	assignments, _ := groups[0]["assignments"].([]any)
	require.Len(t, assignments, 1)
	assert.Equal(t, []any{map[string]any{"key": "network", "name": "Networking", "color": "violet"}}, assignments[0].(map[string]any)["tags"])

	rows, err := services.NewTeacherDashboardService(db, nil, nil).InLocale("fr").GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Assignments, 1)
	assert.Equal(t, []dto.LabTagRef{{Key: "network", Name: "Réseau", Color: models.LabTagColorViolet}}, rows[0].Assignments[0].Tags)
}
