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
