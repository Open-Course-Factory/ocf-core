package scenarios_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/casdoor"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/scenarios/models"
)

// The class lab page names the class a run was assigned through and the
// assignment's deadline.
const sessionInfoLearner = "info-learner"

func sessionInfoBody(t *testing.T, db *gorm.DB, session models.ScenarioSession) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+session.ID.String()+"/info", nil)
	setupTestRouterWithUser(db, session.UserID).ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body
}

func runOf(t *testing.T, db *gorm.DB, scenarioID uuid.UUID, userID string) models.ScenarioSession {
	t.Helper()
	session := models.ScenarioSession{ScenarioID: scenarioID, UserID: userID, Status: "active", StartedAt: time.Now()}
	require.NoError(t, db.Create(&session).Error)
	return session
}

func sessionInfoScenario(t *testing.T, db *gorm.DB) models.Scenario {
	t.Helper()
	scenario := models.Scenario{Name: "info-" + uuid.NewString(), Title: "Info", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "teacher-1"}
	require.NoError(t, db.Create(&scenario).Error)
	return scenario
}

func TestGetSessionInfo_AssignedThroughClass_ReturnsGroupNameAndDueAt(t *testing.T) {
	db := freshTestDB(t)
	scenario := sessionInfoScenario(t, db)
	group := newGroupWithMember(t, db, "groupe-b", sessionInfoLearner)
	require.NoError(t, db.Model(&group).Update("display_name", "Groupe B").Error)
	deadline := time.Date(2026, 12, 18, 17, 0, 0, 0, time.UTC)
	assignment := createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")
	require.NoError(t, db.Model(assignment).Update("deadline", deadline).Error)

	body := sessionInfoBody(t, db, runOf(t, db, scenario.ID, sessionInfoLearner))

	assert.Equal(t, "Groupe B", body["group_name"])
	assert.Equal(t, deadline.Format(time.RFC3339), body["due_at"])
}

// The deadline is the class's even once it has passed: that is when the page
// most needs to say so.
func TestGetSessionInfo_DeadlinePassed_StillReturnsDueAt(t *testing.T) {
	db := freshTestDB(t)
	scenario := sessionInfoScenario(t, db)
	group := newGroupWithMember(t, db, "late", sessionInfoLearner)
	past := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	assignment := createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")
	require.NoError(t, db.Model(assignment).Update("deadline", past).Error)

	body := sessionInfoBody(t, db, runOf(t, db, scenario.ID, sessionInfoLearner))

	assert.Equal(t, past.Format(time.RFC3339), body["due_at"])
}

func TestGetSessionInfo_OrgAssignmentWithoutDeadline_ReturnsOrganizationOnly(t *testing.T) {
	db := freshTestDB(t)
	scenario := sessionInfoScenario(t, db)
	orgID := createTestOrg(t, db, "org-owner")
	addOrgMember(t, db, orgID, sessionInfoLearner, orgModels.OrgRoleMember)
	createScenarioAssignment(t, db, scenario.ID, nil, &orgID, "org")

	body := sessionInfoBody(t, db, runOf(t, db, scenario.ID, sessionInfoLearner))

	assert.NotContains(t, body, "group_name", "an org-wide assignment names no class")
	assert.NotContains(t, body, "parent_group_name")
	assert.NotContains(t, body, "due_at")
	assert.Equal(t, "Test Org", body["organization_name"], "the assignment's own organization")
}

// The chip reads "BTS SIO 1 · Groupe B": the parent class, then the class,
// with the class's organization alongside.
func TestGetSessionInfo_SubClassOfAnOrg_ReturnsParentAndOrganizationNames(t *testing.T) {
	db := freshTestDB(t)
	scenario := sessionInfoScenario(t, db)
	orgID := createTestOrg(t, db, "org-owner")
	parent := createClassGroup(t, db, "bts-sio-1", "teacher-1", nil)
	require.NoError(t, db.Model(&parent).Update("display_name", "BTS SIO 1").Error)
	group := newGroupWithMember(t, db, "groupe-b", sessionInfoLearner)
	require.NoError(t, db.Model(&group).Updates(map[string]any{
		"display_name": "Groupe B", "parent_group_id": parent.ID, "organization_id": orgID,
	}).Error)
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	body := sessionInfoBody(t, db, runOf(t, db, scenario.ID, sessionInfoLearner))

	assert.Equal(t, "Groupe B", body["group_name"])
	assert.Equal(t, "BTS SIO 1", body["parent_group_name"])
	assert.Equal(t, "Test Org", body["organization_name"])
}

func TestGetSessionInfo_PersonalRun_ReturnsNeither(t *testing.T) {
	db := freshTestDB(t)
	scenario := sessionInfoScenario(t, db)

	body := sessionInfoBody(t, db, runOf(t, db, scenario.ID, sessionInfoLearner))

	assert.NotContains(t, body, "group_name")
	assert.NotContains(t, body, "parent_group_name")
	assert.NotContains(t, body, "organization_name")
	assert.NotContains(t, body, "due_at")
}

// Another class's assignment of the scenario is not the learner's: the run
// reads like any unassigned one, and keeps the rest of its answer.
func TestGetSessionInfo_AssignedToAnotherClassOnly_ReturnsNeither(t *testing.T) {
	db := freshTestDB(t)
	scenario := sessionInfoScenario(t, db)
	group := newGroupWithMember(t, db, "someone-elses", "another-learner")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")
	session := runOf(t, db, scenario.ID, sessionInfoLearner)

	body := sessionInfoBody(t, db, session)

	assert.NotContains(t, body, "group_name")
	assert.NotContains(t, body, "due_at")
	assert.Equal(t, session.ID.String(), body["id"])
	assert.Equal(t, "active", body["status"])
}

// The lab page titles the terminal card with the machine's name.
func TestGetSessionInfo_ScenarioHostname_ReturnedWhenSet(t *testing.T) {
	db := freshTestDB(t)
	named := sessionInfoScenario(t, db)
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", named.MainMachine().MachineTemplateID).Update("hostname", "srv-inventaire").Error)
	unnamed := sessionInfoScenario(t, db)

	body := sessionInfoBody(t, db, runOf(t, db, named.ID, sessionInfoLearner))
	assert.Equal(t, "srv-inventaire", body["hostname"])

	body = sessionInfoBody(t, db, runOf(t, db, unnamed.ID, sessionInfoLearner))
	assert.NotContains(t, body, "hostname")
}

// A guest has no class: its run reads like any unassigned one, even when the
// challenge is assigned to some class, and the challenge player still gets the
// machine's name for the terminal card.
func TestGetSessionInfo_GuestRun_NoClassButHostname(t *testing.T) {
	db := freshTestDB(t)
	scenario := sessionInfoScenario(t, db)
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", scenario.MainMachine().MachineTemplateID).Update("hostname", "srv-inventaire").Error)
	group := newGroupWithMember(t, db, "someone-elses", "another-learner")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")
	session := runOf(t, db, scenario.ID, casdoor.GuestUserIDPrefix+uuid.NewString())

	body := sessionInfoBody(t, db, session)

	for _, key := range []string{"group_name", "parent_group_name", "organization_name", "due_at"} {
		assert.NotContains(t, body, key)
	}
	assert.Equal(t, "srv-inventaire", body["hostname"])
	assert.Equal(t, session.ID.String(), body["id"])
}
