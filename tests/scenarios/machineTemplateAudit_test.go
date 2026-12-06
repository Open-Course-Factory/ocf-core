package scenarios_test

// Every change to a machine template, and every lab moved to another one,
// leaves one audit row: the evidence a training organisation shows of which
// machine its learners had, and who changed it.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	auditModels "soli/formations/src/audit/models"
)

type templateAuditDetails struct {
	LabIDs             []uuid.UUID `json:"lab_ids"`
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

	w := callTemplates(t, r, http.MethodPost, "/machine-templates", map[string]any{
		"name": "router", "title": "Router", "instance_type": "s", "organization_id": orgID,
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

// freezeErr is the error of models.FreezeForItsLabs, for tests that do not
// need the frozen copy's id.
func freezeErr(_ uuid.UUID, err error) error { return err }
