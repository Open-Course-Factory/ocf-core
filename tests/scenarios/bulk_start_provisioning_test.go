package scenarios_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	entityManagementModels "soli/formations/src/entityManagement/models"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// bulkStartFixture builds the smallest world a bulk start needs: a team org, a
// scenario inside it, a plan every member resolves to, and a class whose roles
// the caller chooses.
//
// membersByRole is role -> user IDs, so a test can state "one manager and two
// members" and then assert on who was actually started.
func bulkStartFixture(t *testing.T, name string, membersByRole map[string][]string) (*services.TeacherDashboardService, *capturingTTService, models.Scenario, uuid.UUID) {
	t.Helper()
	db := freshTestDB(t)

	orgID := uuid.New()
	ownerID := name + "-owner"
	require.NoError(t, db.Omit("Metadata").Create(&orgModels.Organization{
		BaseModel:        entityManagementModels.BaseModel{ID: orgID},
		Name:             name + "-org",
		DisplayName:      name + " Org",
		OwnerUserID:      ownerID,
		IsActive:         true,
		OrganizationType: orgModels.OrgTypeTeam,
	}).Error)

	scenario := models.Scenario{
		Name:           name,
		Title:          name,
		Machines:       models.MainMachineOn(&models.MachineTemplate{InstanceType: "xs"}),
		CreatedByID:    ownerID,
		OrganizationID: &orgID,
	}
	require.NoError(t, db.Create(&scenario).Error)
	for i := range 2 {
		require.NoError(t, db.Create(&models.ScenarioStep{
			ScenarioID: scenario.ID, Order: i, Title: "Step", TextContent: "content",
		}).Error)
	}

	// Persistence is on, as it is on the tier that runs classes: a test that
	// asks whether the container came out persistent needs a plan that allows it.
	plan := paymentModels.SubscriptionPlan{
		Name:                        name + "-plan",
		IsActive:                    true,
		MaxSessionDurationMinutes:   240,
		CommandHistoryRetentionDays: 30,
		DataPersistenceEnabled:      true,
	}
	require.NoError(t, db.Create(&plan).Error)
	// The class's organization holds the plan: a learner's own plan does not
	// apply in a team organization.
	require.NoError(t, db.Create(&paymentModels.OrganizationSubscription{
		OrganizationID: orgID, SubscriptionPlanID: plan.ID, Status: "active",
		CurrentPeriodStart: time.Now().Add(-24 * time.Hour), CurrentPeriodEnd: time.Now().Add(30 * 24 * time.Hour),
	}).Error)

	ttMock := newCapturingTTService()
	groupID := uuid.New()
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.ClassGroup{
		BaseModel: entityManagementModels.BaseModel{ID: groupID},
		Name:      name + "-class", DisplayName: name + " Class", OwnerUserID: ownerID, OrganizationID: &orgID, MaxMembers: 50,
	}).Error)
	for role, users := range membersByRole {
		for _, uid := range users {
			require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{
				GroupID: groupID, UserID: uid, Role: groupModels.GroupMemberRole(role),
				JoinedAt: time.Now(), IsActive: true,
			}).Error)
			require.NoError(t, db.Omit("Metadata").Create(&orgModels.OrganizationMember{
				BaseModel:      entityManagementModels.BaseModel{ID: uuid.New()},
				OrganizationID: orgID,
				UserID:         uid,
				Role:           "member",
				JoinedAt:       time.Now(),
				IsActive:       true,
			}).Error)
			require.NoError(t, db.Create(&paymentModels.UserSubscription{
				UserID:             uid,
				SubscriptionPlanID: plan.ID,
				Status:             "active",
				CurrentPeriodStart: time.Now().Add(-24 * time.Hour),
				CurrentPeriodEnd:   time.Now().Add(30 * 24 * time.Hour),
			}).Error)
			ttMock.addKey(uid)
		}
	}

	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})
	dashSvc := services.NewTeacherDashboardService(db, ttMock, sessionSvc)
	return dashSvc, ttMock, scenario, groupID
}

// TestBulkStartScenario_BuildsTheContainerTheScenarioAsked verifies that a class
// launch asks for the size and the features the scenario declares — including
// the build-time ones.
//
// This is the defect that broke a live class: bulk start hardcoded size "S" and
// sent no features at all, so a scenario declaring build_features ["network"]
// got a container with no interface. Its setup script then could not resolve
// deb.debian.org, apt exited 100, and every learner landed in setup_failed
// while the same scenario launched one-at-a-time worked perfectly.
func TestBulkStartScenario_BuildsTheContainerTheScenarioAsked(t *testing.T) {
	dashSvc, ttMock, scenario, groupID := bulkStartFixture(t, "provisioning", map[string][]string{
		"member": {"provisioning-learner"},
	})

	provisioning := services.ScenarioProvisioning{
		Backend:       "some-backend",
		Distribution:  "Debian",
		Size:          "xs",
		Features:      map[string]bool{"effects": true},
		BuildFeatures: map[string]bool{"network": true},
	}
	result, err := dashSvc.BulkStartScenario(groupID, scenario.ID, provisioning, 0, "trainer")
	require.NoError(t, err)
	require.Empty(t, result.Errors)
	require.Len(t, ttMock.capturedInputs, 1)

	got := ttMock.capturedInputs[0]
	assert.Equal(t, "xs", got.Size,
		"the scenario's own size must reach the container, not a hardcoded default")
	assert.Equal(t, "Debian", got.Distribution)
	assert.Equal(t, "some-backend", got.Backend)
	assert.Equal(t, map[string]bool{"network": true}, got.BuildFeatures,
		"a scenario whose setup installs packages needs its build-time network")
	assert.Equal(t, map[string]bool{"effects": true}, got.Features)
	assert.Equal(t, "persistent", got.PersistenceMode,
		"the plan allows persistence, so the class's containers must be pausable "+
			"like the same learner's own launch — an empty mode resolves to ephemeral")
}

// TestBulkStartScenario_CrashTrapsFollowPlanPersistence verifies that a class
// launch of a crash-trap scenario follows the plan's persistence like any other
// scenario, so learners can pause it. Permadeath deletes the container itself
// when a trap fires; it no longer needs an ephemeral one.
func TestBulkStartScenario_CrashTrapsFollowPlanPersistence(t *testing.T) {
	dashSvc, ttMock, scenario, groupID := bulkStartFixture(t, "crashtraps", map[string][]string{
		"member": {"crashtraps-learner"},
	})
	require.NoError(t, sharedTestDB.Model(&models.Scenario{}).
		Where("id = ?", scenario.ID).Update("crash_traps", true).Error)

	result, err := dashSvc.BulkStartScenario(groupID, scenario.ID, services.ScenarioProvisioning{
		Distribution: "Debian", Size: "xs",
	}, 0, "trainer")
	require.NoError(t, err)
	require.Empty(t, result.Errors)
	require.Len(t, ttMock.capturedInputs, 1)

	assert.Equal(t, "persistent", ttMock.capturedInputs[0].PersistenceMode,
		"crash_traps must not force ephemeral on a class launch: the plan allows "+
			"persistence, so the learner's crash-trap run must be pausable")
}

// TestBulkStartScenario_ClosesTheProvisioningWindow verifies that a class launch
// gives the build-time features back once setup is done.
//
// Half of the same defect, and the more dangerous half: the teacher controller
// built a session service without wiring the build-complete callback, and
// finishBuild returns silently when it is nil. Handing out build features
// without this would leave every learner's machine holding a NIC nobody
// intended, for the whole session.
func TestBulkStartScenario_ClosesTheProvisioningWindow(t *testing.T) {
	dashSvc, ttMock, scenario, groupID := bulkStartFixture(t, "buildwindow", map[string][]string{
		"member": {"buildwindow-learner"},
	})

	_, err := dashSvc.BulkStartScenario(groupID, scenario.ID, services.ScenarioProvisioning{
		Distribution:  "Debian",
		Size:          "xs",
		BuildFeatures: map[string]bool{"network": true},
	}, 0, "trainer")
	require.NoError(t, err)

	assert.Equal(t, []string{"terminal-buildwindow-learner"}, ttMock.buildCompleted,
		"the provisioning window must be closed for every container the class launch built")
}

// TestBulkStartScenario_StartsLearnersOnly verifies that starting a scenario for
// a class starts it for the people being taught.
//
// The query filtered on is_active alone, so the class owner and any co-manager
// got a session too — a class of three learners produced five containers, two
// of them for trainers who never asked. groupModels.LearnerRoles already owns
// the definition of who counts as an apprenant; the class card's learner_count
// is computed from it, which is exactly why the two figures disagreed.
func TestBulkStartScenario_StartsLearnersOnly(t *testing.T) {
	dashSvc, ttMock, scenario, groupID := bulkStartFixture(t, "learners", map[string][]string{
		"owner":   {"learners-owner-acct"},
		"manager": {"learners-manager"},
		"member":  {"learners-s1", "learners-s2", "learners-s3"},
	})

	result, err := dashSvc.BulkStartScenario(groupID, scenario.ID, services.ScenarioProvisioning{
		Distribution: "Debian", Size: "xs",
	}, 0, "trainer")
	require.NoError(t, err)
	require.Empty(t, result.Errors)

	assert.Equal(t, 3, result.Created, "only the three learners should be started")
	assert.ElementsMatch(t,
		[]string{"learners-s1", "learners-s2", "learners-s3"},
		ttMock.capturedUserIDs,
		"neither the class owner nor a co-manager should be handed a container")
}

// TestResetGroupScenarioSessions_ClearsFailedRuns verifies that a trainer's
// class reset reaches a run whose setup died.
//
// The reset carried its own status list, and it lacked setup_failed while the
// learner's abandon had just gained it — so after the class launch that broke
// in production, the five failed sessions could each be abandoned by their
// learner but not reset by the trainer who had created them. The list now has
// one owner, models.OpenSessionStatuses.
func TestResetGroupScenarioSessions_ClearsFailedRuns(t *testing.T) {
	db := freshTestDB(t)
	groupID, scenarioID := uuid.New(), uuid.New()

	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{
		GroupID: groupID, UserID: "reset-learner", Role: groupModels.GroupMemberRole("member"),
		JoinedAt: time.Now(), IsActive: true,
	}).Error)
	failed := models.ScenarioSession{
		BaseModel:  entityManagementModels.BaseModel{ID: uuid.New()},
		ScenarioID: scenarioID, UserID: "reset-learner", Status: "setup_failed",
	}
	require.NoError(t, db.Create(&failed).Error)

	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})
	dashSvc := services.NewTeacherDashboardService(db, newCapturingTTService(), sessionSvc)

	count, _, err := dashSvc.ResetGroupScenarioSessions(groupID, scenarioID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count, "a failed run is exactly the one a class reset exists to clear")

	var reloaded models.ScenarioSession
	require.NoError(t, db.First(&reloaded, "id = ?", failed.ID).Error)
	assert.Equal(t, "abandoned", reloaded.Status)
}

// TestResetGroupScenarioSessions_LearnersOnly verifies that a class reset is
// the mirror of a class start: it clears the learners' runs and leaves the
// staff's alone. A manager previewing the scenario in their own session must
// not lose it because a colleague reset the class.
func TestResetGroupScenarioSessions_LearnersOnly(t *testing.T) {
	db := freshTestDB(t)
	groupID, scenarioID := uuid.New(), uuid.New()

	for uid, role := range map[string]string{"reset-only-learner": "member", "reset-only-manager": "manager"} {
		require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{
			GroupID: groupID, UserID: uid, Role: groupModels.GroupMemberRole(role),
			JoinedAt: time.Now(), IsActive: true,
		}).Error)
		require.NoError(t, db.Create(&models.ScenarioSession{
			BaseModel:  entityManagementModels.BaseModel{ID: uuid.New()},
			ScenarioID: scenarioID, UserID: uid, Status: "active",
		}).Error)
	}

	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})
	dashSvc := services.NewTeacherDashboardService(db, newCapturingTTService(), sessionSvc)

	count, _, err := dashSvc.ResetGroupScenarioSessions(groupID, scenarioID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count, "only the learner's run is the class's to reset")

	var managerRun models.ScenarioSession
	require.NoError(t, db.First(&managerRun, "user_id = ?", "reset-only-manager").Error)
	assert.Equal(t, "active", managerRun.Status, "a manager's own run is not the class's")
}
