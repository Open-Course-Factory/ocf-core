package scenarios_test

// An organization's extra disks (a machine template's empty disks, created per
// run) share one capacity, in GB, across every run of the organization in use
// at once. A run that would take more is refused, by its launch and by the
// launch check alike.

import (
	"bytes"
	"encoding/json"
	stderrors "errors"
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
	orgModels "soli/formations/src/organizations/models"
	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	"soli/formations/src/scenarios/services"
	ttDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// seedDiskQuotaOrg is an organization holding quotaGB of extra disks.
func seedDiskQuotaOrg(t *testing.T, db *gorm.DB, quotaGB int) uuid.UUID {
	t.Helper()
	orgID := createTestOrg(t, db, "org-owner-"+uuid.NewString()[:8])
	require.NoError(t, db.Model(&orgModels.Organization{}).Where("id = ?", orgID).Update("extra_disk_quota_gb", quotaGB).Error)
	return orgID
}

// seedRunWithDisks is a running session of userID in orgID holding diskGB of extra disks.
func seedRunWithDisks(t *testing.T, db *gorm.DB, userID string, orgID *uuid.UUID, diskGB int, state terminalModels.TerminalState) {
	t.Helper()
	require.NoError(t, db.Create(&terminalModels.Terminal{SessionID: "disk-" + uuid.NewString(), UserID: userID,
		OrganizationID: orgID, State: state, ExpiresAt: time.Now().Add(time.Hour), ExtraDiskGB: diskGB,
		UserTerminalKeyID: uuid.New()}).Error)
}

func TestExtraDiskQuotaRefusal_RunBeyondWhatTheOrgHasLeft_RefusedWithTheNumbers(t *testing.T) {
	db := freshTestDB(t)
	orgID := seedDiskQuotaOrg(t, db, 10)
	seedRunWithDisks(t, db, "someone", &orgID, 8, terminalModels.StateRunning)

	err := terminalModels.ExtraDiskQuotaRefusal(db, "learner", &orgID, 4)

	var exceeded *terminalModels.DiskQuotaExceededError
	require.True(t, stderrors.As(err, &exceeded), "got %v", err)
	assert.Equal(t, terminalModels.DiskQuotaExceededError{QuotaGB: 10, UsedGB: 8, RequestedGB: 4}, *exceeded)
}

// newDiskLabFixture is the launch check's lab, in an organization holding
// quotaGB of extra disks, whose router machine carries two disks of 4 GB.
func newDiskLabFixture(t *testing.T, quotaGB int) launchCheckFixture {
	t.Helper()
	f := newLaunchCheckFixture(t)
	require.NoError(t, f.db.Model(&orgModels.Organization{}).Where("id = ?", f.orgID).Update("extra_disk_quota_gb", quotaGB).Error)
	var router models.MachineTemplate
	require.NoError(t, f.db.First(&router, "name = ?", "router").Error)
	router.Disks = []models.MachineDisk{{Name: "data1", SizeGB: 4, Type: "block"}, {Name: "data2", SizeGB: 4, Type: "block"}}
	require.NoError(t, f.db.Select("disks").Save(&router).Error)
	return f
}

// launchIn launches the lab as the learner in the fixture's organization.
func (f launchCheckFixture) launchIn(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", f.learner); c.Set("userRoles", []string{"member"}); c.Next() })
	ctrl := scenarioController.NewScenarioLaunchController(f.db)
	router.POST("/api/v1/scenario-sessions/launch", paymentMiddleware.InjectOrgContext(),
		paymentMiddleware.InjectEffectivePlan(paymentServices.NewEffectivePlanService(f.db)), paymentMiddleware.RequirePlan(), ctrl.LaunchScenario)
	body, _ := json.Marshal(map[string]string{"scenario_id": f.lab.ID.String(), "organization_id": f.orgID.String()})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scenario-sessions/launch", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	f.waitForTheBuild(t)
	return w
}

func TestLaunchLab_DisksBeyondTheOrgQuota_RefusedWithTheNumbersBeforeAnythingStarts(t *testing.T) {
	f := newDiskLabFixture(t, 10)
	seedRunWithDisks(t, f.db, "someone-else", &f.orgID, 4, terminalModels.StateRunning)

	w := f.launchIn(t)

	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "disk_quota_exceeded", body["reason"])
	assert.EqualValues(t, 10, body["disk_quota_gb"])
	assert.EqualValues(t, 4, body["disk_used_gb"])
	assert.EqualValues(t, 8, body["disk_requested_gb"])
	assert.Empty(t, f.tt.labBodies, "tt-backend is never asked")
}

func TestLaunchLab_DisksWithinTheOrgQuota_RecordedOnTheMachineThatHasThem(t *testing.T) {
	f := newDiskLabFixture(t, 12)
	seedRunWithDisks(t, f.db, "someone-else", &f.orgID, 4, terminalModels.StateRunning)

	w := f.launchIn(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	terminals := f.labTerminals(t)
	assert.Equal(t, 8, terminals["router"].ExtraDiskGB)
	assert.Zero(t, terminals[f.lab.MainMachine().Name].ExtraDiskGB)
	_, used, err := terminalModels.ExtraDiskUsage(f.db, f.learner, &f.orgID)
	require.NoError(t, err)
	assert.Equal(t, 12, used)
}

// The launch check reports the launch's refusal: now, against what the
// organization's runs hold; on an idle account, the lab's disks alone.
func TestLaunchCheck_DisksBeyondWhatTheOrgHasLeft_CanLaunchLaterButNotNow(t *testing.T) {
	f := newDiskLabFixture(t, 10)
	seedRunWithDisks(t, f.db, "someone-else", &f.orgID, 4, terminalModels.StateRunning)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, true, body["can_launch"], body)
	assert.Equal(t, false, body["fits_now"], body)
	assert.Equal(t, "disk_quota_exceeded", body["now_reason"], body)
	assert.Contains(t, body["now_message"], "8 GB")
}

func TestLaunchCheck_LabDisksBeyondTheWholeOrgQuota_CannotLaunch(t *testing.T) {
	f := newDiskLabFixture(t, 6)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, false, body["can_launch"], body)
	assert.Equal(t, "disk_quota_exceeded", body["reason"], body)
}

// A test boot judges no launch: the run's start alone refuses it, as it would
// any lone session whose disks the organization has no room left for.
func TestMachineTemplateTestBoot_DisksBeyondTheOrgQuota_RefusedWithTheNumbers(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	seedPersistenceUserKey(t, db, teacher)
	require.NoError(t, db.Model(&orgModels.Organization{}).Where("id = ?", orgID).Update("extra_disk_quota_gb", 6).Error)
	seedRunWithDisks(t, db, "someone-else", &orgID, 2, terminalModels.StateRunning)
	template := models.MachineTemplate{Name: "storage", Title: "Storage", OrganizationID: &orgID, InstanceType: "S", OsType: "deb",
		InstanceKind: models.InstanceKindVM, Disks: []models.MachineDisk{{Name: "raw", SizeGB: 5, Type: "block"}}}
	require.NoError(t, db.Create(&template).Error)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := testBoot(t, db, teacher, template.ID.String())

	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "disk_quota_exceeded", body["reason"])
	assert.EqualValues(t, 6, body["disk_quota_gb"])
	assert.EqualValues(t, 2, body["disk_used_gb"])
	assert.EqualValues(t, 5, body["disk_requested_gb"])
	assert.Nil(t, rec.gotBody, "tt-backend is never asked for the machine")
}

// diskQuotaRefusingTTService refuses every session as the composer does when
// the organization has no room left for its disks.
type diskQuotaRefusingTTService struct{ *capturingTTService }

func (m diskQuotaRefusingTTService) StartComposedSession(string, ttDto.CreateComposedSessionInput, any) (*ttDto.TerminalSessionResponse, error) {
	return nil, &terminalModels.DiskQuotaExceededError{QuotaGB: 10, UsedGB: 8, RequestedGB: 4}
}

// A class start names the disk refusal by its code, for the trainer to read.
func TestBulkStartScenario_DisksBeyondTheOrgQuota_TheLearnerErrorNamesTheRefusal(t *testing.T) {
	db := freshTestDB(t)
	learner := "bulk-disk-learner"
	scenario := models.Scenario{Name: "bulk-disks", Title: "Bulk disks", CreatedByID: "creator1",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"})}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "Step", TextContent: "content"}).Error)
	plan := paymentModels.SubscriptionPlan{Name: "Bulk disk plan", IsActive: true, MaxSessionDurationMinutes: 240}
	require.NoError(t, db.Create(&plan).Error)
	require.NoError(t, db.Create(&paymentModels.UserSubscription{UserID: learner, SubscriptionPlanID: plan.ID, Status: "active",
		CurrentPeriodStart: time.Now().Add(-time.Hour), CurrentPeriodEnd: time.Now().Add(24 * time.Hour)}).Error)
	groupID := createClassGroup(t, db, "bulk-disk-class", "trainer", nil).ID
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{GroupID: groupID, UserID: learner, Role: "member", JoinedAt: time.Now(), IsActive: true}).Error)
	tt := newCapturingTTService()
	tt.addKey(learner)
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})
	dashboard := services.NewTeacherDashboardService(db, diskQuotaRefusingTTService{tt}, sessionSvc)

	result, err := dashboard.BulkStartScenario(groupID, scenario.ID, services.ScenarioProvisioning{Distribution: "ubuntu:22.04", Size: "xs"}, 0, "")

	require.NoError(t, err)
	require.Len(t, result.Errors, 1)
	assert.Equal(t, terminalModels.DiskQuotaExceededReason, result.Errors[0].Reason)
	assert.Contains(t, result.Errors[0].Error, "4 GB")
}
