package scenarios_test

// Every change to a machine template, and every lab moved to another one,
// leaves one audit row: the evidence a training organisation shows of which
// machine its learners had, and who changed it.

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	auditModels "soli/formations/src/audit/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	scenarioController "soli/formations/src/scenarios/routes"
)

type templateAuditDetails struct {
	LabIDs             []uuid.UUID `json:"lab_ids"`
	Machine            string      `json:"machine"`
	FrozenTemplateID   *uuid.UUID  `json:"frozen_template_id"`
	PreviousTemplateID *uuid.UUID  `json:"previous_template_id"`
}

// templateAuditRows are the audit rows about the template, oldest first.
func templateAuditRows(t *testing.T, db *gorm.DB, templateID uuid.UUID) []auditModels.AuditLog {
	t.Helper()
	var rows []auditModels.AuditLog
	require.NoError(t, db.Where("target_id = ?", templateID).Order("created_at").Find(&rows).Error)
	return rows
}

func auditDetails(t *testing.T, row auditModels.AuditLog) templateAuditDetails {
	t.Helper()
	var details templateAuditDetails
	require.NoError(t, json.Unmarshal([]byte(row.Metadata), &details))
	return details
}

func TestMachineTemplateAudit_Create_OneRowNamingTheAuthor(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "router", "title": "Router", "instance_type": "s",
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var out struct {
		ID uuid.UUID `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))

	rows := templateAuditRows(t, db, out.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, auditModels.AuditEventMachineTemplateCreated, rows[0].EventType)
	assert.Equal(t, teacher, rows[0].ActorID.String())
	assert.Equal(t, "machine_template", rows[0].TargetType)
	assert.Equal(t, orgID, *rows[0].OrganizationID)
	assert.Empty(t, auditDetails(t, rows[0]).LabIDs)
	// A training organisation keeps this evidence three years.
	assert.WithinDuration(t, rows[0].CreatedAt.AddDate(3, 0, 0), rows[0].ExpiresAt, time.Minute)
}

// The organization's create route saves the template itself: it is audited
// as the generic POST is.
func TestMachineTemplateAudit_OrgCreate_OneRow(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateOrgRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "router", "title": "Router", "instance_type": "s",
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	rows := templateAuditRows(t, db, createdTemplate(t, db, w.Body.Bytes()).ID)
	require.Len(t, rows, 1)
	assert.Equal(t, auditModels.AuditEventMachineTemplateCreated, rows[0].EventType)
	assert.Equal(t, teacher, rows[0].ActorID.String())
}

func TestMachineTemplateAudit_Delete_OneRow(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodDelete, "/machine-templates/"+template.ID.String(), nil).Code)

	rows := templateAuditRows(t, db, template.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, auditModels.AuditEventMachineTemplateDeleted, rows[0].EventType)
	assert.Equal(t, teacher, rows[0].ActorID.String())
}

func TestMachineTemplateAudit_EditOfAnUnusedTemplate_OneUpdatedRow(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"setup_script": "echo v2"}).Code)

	rows := templateAuditRows(t, db, template.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, auditModels.AuditEventMachineTemplateUpdated, rows[0].EventType)
	assert.Equal(t, teacher, rows[0].ActorID.String())
	assert.Empty(t, auditDetails(t, rows[0]).LabIDs)
}

func TestMachineTemplateAudit_EditForAllLabs_NamesEveryLab(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	manager := seedTemplateAuthorIn(t, db, *f.template.OrganizationID, "manager", true)
	r := machineTemplateRouter(t, db, manager, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo v2", "mode": "all"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	rows := templateAuditRows(t, db, f.template.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, auditModels.AuditEventMachineTemplateAppliedToLabs, rows[0].EventType)
	assert.Equal(t, manager, rows[0].ActorID.String())
	assert.ElementsMatch(t, []uuid.UUID{f.ownLab.ID, f.foreignLab.ID}, auditDetails(t, rows[0]).LabIDs,
		"labs of other organizations too: their machine changed")
}

func TestMachineTemplateAudit_EditWithFreeze_NamesTheLabsAndTheirFrozenCopy(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	r := machineTemplateRouter(t, db, f.teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo v2", "mode": "freeze"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	rows := templateAuditRows(t, db, f.template.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, auditModels.AuditEventMachineTemplateFrozenForLabs, rows[0].EventType)
	details := auditDetails(t, rows[0])
	assert.ElementsMatch(t, []uuid.UUID{f.ownLab.ID, f.foreignLab.ID}, details.LabIDs)
	require.NotNil(t, details.FrozenTemplateID)
	assert.Equal(t, labTemplateID(t, db, f.ownLab.ID), *details.FrozenTemplateID, "the copy the labs now run on")
}

// An edit that changes nothing, or is refused, leaves no row.
func TestMachineTemplateAudit_NoOpOrRefusedEdit_NoRow(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	r := machineTemplateRouter(t, db, f.teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo router"}).Code)
	require.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo v2", "mode": "all"}).Code)

	assert.Empty(t, templateAuditRows(t, db, f.template.ID))
}

func templateHistoryRouter(t *testing.T, db *gorm.DB, userID string, roles []string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", roles)
		c.Next()
	})
	r.GET("/api/v1/machine-templates/:id/history", scenarioController.NewMachineTemplateController(db).History)
	return r
}

type templateHistoryPage struct {
	Data []struct {
		Event         string      `json:"event"`
		ActorID       *uuid.UUID  `json:"actor_id"`
		LabIDs        []uuid.UUID `json:"lab_ids"`
		OtherLabCount int         `json:"other_lab_count"`
	} `json:"data"`
	Total       int64 `json:"total"`
	HasNextPage bool  `json:"hasNextPage"`
}

func readTemplateHistory(t *testing.T, r *gin.Engine, templateID uuid.UUID, query string) templateHistoryPage {
	t.Helper()
	w := callTemplates(t, r, http.MethodGet, "/machine-templates/"+templateID.String()+"/history"+query, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page templateHistoryPage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	return page
}

// The template's author reads its history, newest first, a page at a time.
func TestMachineTemplateHistory_ItsManager_ReadsNewestFirstByPage(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})
	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "router", "title": "Router", "instance_type": "s",
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	template := createdTemplate(t, db, w.Body.Bytes())
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"setup_script": "echo v2"}).Code)

	page := readTemplateHistory(t, templateHistoryRouter(t, db, teacher, []string{"member"}), template.ID, "?size=1")

	assert.Equal(t, int64(2), page.Total)
	assert.True(t, page.HasNextPage)
	require.Len(t, page.Data, 1)
	assert.Equal(t, string(auditModels.AuditEventMachineTemplateUpdated), page.Data[0].Event, "the newest first")
	assert.Equal(t, teacher, page.Data[0].ActorID.String())
}

// The history follows the edit rule: a colleague who may not edit the
// template is refused, a learner who cannot read it is told it is not there.
func TestMachineTemplateHistory_WhoMayNotManageIt_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "lab", author, &orgID, false)
	colleague := seedTemplateAuthorIn(t, db, orgID, "teacher", true)
	learner := seedTemplateAuthorIn(t, db, orgID, "member", true)
	path := "/machine-templates/" + labTemplateID(t, db, lab.ID).String() + "/history"

	assert.Equal(t, http.StatusForbidden, callTemplates(t, templateHistoryRouter(t, db, colleague, []string{"member"}), http.MethodGet, path, nil).Code,
		"another teacher's lab machine")
	assert.Equal(t, http.StatusNotFound, callTemplates(t, templateHistoryRouter(t, db, learner, []string{"member"}), http.MethodGet, path, nil).Code)
	assert.Equal(t, http.StatusOK, callTemplates(t, templateHistoryRouter(t, db, uuid.NewString(), []string{"administrator"}), http.MethodGet, path, nil).Code)
}

// A change applied to a lab of another organization names only the labs the
// reader may see, and counts the others, as the template's usage does.
func TestMachineTemplateHistory_ForeignLabs_CountedNotNamed(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	manager := seedTemplateAuthorIn(t, db, *f.template.OrganizationID, "manager", true)
	r := machineTemplateRouter(t, db, manager, []string{"member"})
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo v2", "mode": "all"}).Code)

	page := readTemplateHistory(t, templateHistoryRouter(t, db, manager, []string{"member"}), f.template.ID, "")

	require.Len(t, page.Data, 1)
	assert.Equal(t, []uuid.UUID{f.ownLab.ID}, page.Data[0].LabIDs)
	assert.Equal(t, 1, page.Data[0].OtherLabCount)
}

// A lab's main machine moved to another template through the lab PATCH.
func TestMachineTemplateAudit_MainMachinePointedAtAnotherTemplate_OneRowOnTheNewTemplate(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	previous := labTemplateID(t, db, lab.ID)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": public.ID}).Code)

	rows := templateAuditRows(t, db, public.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, auditModels.AuditEventMachineTemplateLabRepointed, rows[0].EventType)
	assert.Equal(t, teacher, rows[0].ActorID.String())
	assert.Equal(t, orgID, *rows[0].OrganizationID, "the lab's organization: a public template has none")
	details := auditDetails(t, rows[0])
	assert.Equal(t, []uuid.UUID{lab.ID}, details.LabIDs)
	assert.Equal(t, lab.MainMachine().Name, details.Machine)
	require.NotNil(t, details.PreviousTemplateID)
	assert.Equal(t, previous, *details.PreviousTemplateID)
}

// A lab moved to another organization gets a copy of a template it shared:
// that move of its machine is recorded too.
func TestMachineTemplateAudit_OrganizationMoveGivingTheMachineACopy_OneRow(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	_, orgA := seedTemplateAuthor(t, db, "teacher", true)
	_, orgB := seedTemplateAuthor(t, db, "teacher", true)
	shared := makeTemplate(t, db, "org-a-router", &orgA, false)
	lab := makeScenario(t, db, "lab", "author", &orgA, false)
	sibling := makeScenario(t, db, "sibling", "author", &orgA, false)
	pointLabAt(t, db, lab, shared.ID)
	pointLabAt(t, db, sibling, shared.ID)
	r := setupScenarioPatchRouter(t, db, uuid.NewString(), []string{"administrator"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"organization_id": orgB}).Code)

	rows := templateAuditRows(t, db, labTemplateID(t, db, lab.ID))
	require.Len(t, rows, 1)
	assert.Equal(t, auditModels.AuditEventMachineTemplateLabRepointed, rows[0].EventType)
	assert.Equal(t, orgB, *rows[0].OrganizationID)
	assert.Equal(t, shared.ID, *auditDetails(t, rows[0]).PreviousTemplateID)
}

// The machines a lab adds, moves and removes through the machine routes
// leave a row on the template each one ran on.
func TestMachineTemplateAudit_LabMachineRoutes_AddMoveAndRemoveRecorded(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	r := f.as(t, f.author)
	code, body := f.addMachine(t, r, "client", 1)
	require.Equal(t, http.StatusCreated, code, body)
	machineID := body["id"].(string)
	other := makeTemplate(t, f.db, "workstation", f.lab.OrganizationID, false)
	path := ems.ResourceBasePath("ScenarioMachine") + "/" + machineID

	w := callTemplates(t, r, http.MethodPatch, path, map[string]any{"machine_template_id": other.ID})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = callTemplates(t, r, http.MethodDelete, path, nil)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	left := templateAuditRows(t, f.db, f.template.ID)
	require.Len(t, left, 1)
	assert.Equal(t, auditModels.AuditEventMachineTemplateLabMachineAdded, left[0].EventType)
	assert.Equal(t, f.author, left[0].ActorID.String())
	assert.Equal(t, "client", auditDetails(t, left[0]).Machine)
	assert.Equal(t, []uuid.UUID{f.lab.ID}, auditDetails(t, left[0]).LabIDs)

	reached := templateAuditRows(t, f.db, other.ID)
	require.Len(t, reached, 2)
	assert.Equal(t, auditModels.AuditEventMachineTemplateLabRepointed, reached[0].EventType)
	assert.Equal(t, f.template.ID, *auditDetails(t, reached[0]).PreviousTemplateID)
	assert.Equal(t, "client", auditDetails(t, reached[0]).Machine)
	assert.Equal(t, auditModels.AuditEventMachineTemplateLabMachineRemoved, reached[1].EventType)
	assert.Equal(t, "client", auditDetails(t, reached[1]).Machine)
}

// Renaming or moving a machine on the drawing keeps its template: no row.
func TestMachineTemplateAudit_LabMachineEditKeepingItsTemplate_NoRow(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	r := f.as(t, f.author)
	code, body := f.addMachine(t, r, "client", 1)
	require.Equal(t, http.StatusCreated, code, body)

	w := callTemplates(t, r, http.MethodPatch, ems.ResourceBasePath("ScenarioMachine")+"/"+body["id"].(string), map[string]any{"name": "desktop", "x": 40})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	assert.Len(t, templateAuditRows(t, f.db, f.template.ID), 1, "the add alone")
}

// A lab's own machine is still edited through the lab: that edit of its
// template is recorded as one on the template is.
func TestMachineTemplateAudit_MachineEditThroughTheLab_OneRow(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"setup_script": "echo mine"}).Code)

	rows := templateAuditRows(t, db, labTemplateID(t, db, lab.ID))
	require.Len(t, rows, 1)
	assert.Equal(t, auditModels.AuditEventMachineTemplateAppliedToLabs, rows[0].EventType)
	assert.Equal(t, teacher, rows[0].ActorID.String())
	assert.Equal(t, []uuid.UUID{lab.ID}, auditDetails(t, rows[0]).LabIDs)
}

// A lab save that names the machine's fields without changing them records
// nothing.
func TestMachineTemplateAudit_LabSaveWithTheSameMachine_NoRow(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	templateID := labTemplateID(t, db, lab.ID)
	current := reloadTemplate(t, db, templateID).SetupScript
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"setup_script": current, "title": "Renamed"}).Code)

	assert.Empty(t, templateAuditRows(t, db, templateID))
}

// freezeErr is the error of models.FreezeForItsLabs, for tests that do not
// need the frozen copy's id.
func freezeErr(_ uuid.UUID, err error) error { return err }
