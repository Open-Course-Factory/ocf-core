package scenarios_test

// Every edit of a learning path leaves an audit row (#713, Qualiopi): what a
// class's learners were given to do, in which order, and who changed it. Ids
// only in the metadata, so erasing a user leaves nothing of them.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	auditModels "soli/formations/src/audit/models"
	"soli/formations/src/scenarios/models"
)

type pathAuditDetails struct {
	LabIDsBefore      []uuid.UUID `json:"lab_ids_before"`
	LabIDsAfter       []uuid.UUID `json:"lab_ids_after"`
	LockedOrderBefore *bool       `json:"locked_order_before"`
	LockedOrderAfter  *bool       `json:"locked_order_after"`
	ClassIDs          []uuid.UUID `json:"class_ids"`
	LearningPathID    *uuid.UUID  `json:"learning_path_id"`
	ScenarioID        *uuid.UUID  `json:"scenario_id"`
}

func pathAuditRows(t *testing.T, db *gorm.DB, pathID uuid.UUID) []auditModels.AuditLog {
	t.Helper()
	var rows []auditModels.AuditLog
	require.NoError(t, db.Where("target_type = ? AND target_id = ?", "learning_path", pathID).Order("created_at, id").Find(&rows).Error)
	return rows
}

func pathAudit(t *testing.T, row auditModels.AuditLog) pathAuditDetails {
	t.Helper()
	var details pathAuditDetails
	require.NoError(t, json.Unmarshal([]byte(row.Metadata), &details))
	return details
}

func boolRef(b bool) *bool { return &b }

// A create, an edit and its reach into the classes, and a delete each leave
// one row naming the trainer, with the labs and the order before and after
// and the classes the edit reached.
func TestLearningPathAudit_EachEditLeavesARow(t *testing.T) {
	f := newClassPathFixture(t)
	trainer := uuid.NewString()
	addOrgMember(t, f.db, f.school, trainer, "teacher")
	subscribeToClassroomPlan(t, f.db, trainer, true)
	r := learningPathRouter(t, f.db, trainer, asMember)

	w := callTemplates(t, r, http.MethodPost, "/learning-paths", map[string]any{"title": "Audited", "organization_id": f.school, "scenario_ids": []uuid.UUID{f.first.ID}})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created struct {
		ID uuid.UUID `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	putPathOnClass(t, f.db, f.class, pathWithID(created.ID, f.first.ID))

	w = callTemplates(t, r, http.MethodPatch, "/learning-paths/"+created.ID.String(),
		map[string]any{"scenario_ids": []uuid.UUID{f.first.ID, f.last.ID}, "locked_order": true})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("learning_path_id = ?", created.ID).Update("learning_path_id", nil).Error)
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodDelete, "/learning-paths/"+created.ID.String(), nil).Code)

	rows := pathAuditRows(t, f.db, created.ID)
	require.Len(t, rows, 4)
	events := []auditModels.AuditEventType{}
	for _, row := range rows {
		events = append(events, row.EventType)
		assert.Equal(t, trainer, row.ActorID.String())
		assert.Equal(t, f.school, *row.OrganizationID)
	}
	assert.Equal(t, []auditModels.AuditEventType{auditModels.AuditEventLearningPathCreated, auditModels.AuditEventLearningPathUpdated,
		auditModels.AuditEventLearningPathAppliedToClasses, auditModels.AuditEventLearningPathDeleted}, events)
	assert.Equal(t, []uuid.UUID{f.first.ID}, pathAudit(t, rows[0]).LabIDsAfter)
	edit := pathAudit(t, rows[1])
	assert.Equal(t, []uuid.UUID{f.first.ID}, edit.LabIDsBefore)
	assert.Equal(t, []uuid.UUID{f.first.ID, f.last.ID}, edit.LabIDsAfter)
	assert.Equal(t, boolRef(false), edit.LockedOrderBefore)
	assert.Equal(t, boolRef(true), edit.LockedOrderAfter)
	assert.Equal(t, []uuid.UUID{f.class}, pathAudit(t, rows[2]).ClassIDs)
	assert.Equal(t, []uuid.UUID{f.first.ID, f.last.ID}, pathAudit(t, rows[3]).LabIDsBefore)
	assert.NotContains(t, rows[1].Metadata, "Audited", "ids only")
}

func pathWithID(id uuid.UUID, labs ...uuid.UUID) models.LearningPath {
	path := models.LearningPath{ScenarioIDs: labs}
	path.ID = id
	return path
}

// A path's edit, its reach into the classes and their audit go together: when
// one fails, the edit fails and nothing of it stays.
func TestLearningPathAudit_AnEditWhoseAuditFailsLeavesNothing(t *testing.T) {
	f := newClassPathFixture(t)
	putPathOnClass(t, f.db, f.class, f.path)
	require.NoError(t, f.db.Migrator().DropTable(&auditModels.AuditLog{}))
	t.Cleanup(func() { require.NoError(t, f.db.AutoMigrate(&auditModels.AuditLog{})) })

	w := callTemplates(t, learningPathRouter(t, f.db, "school-teacher", asMember), http.MethodPatch,
		"/learning-paths/"+f.path.ID.String(), map[string]any{"title": "Renamed", "scenario_ids": []uuid.UUID{f.first.ID}})

	assert.GreaterOrEqual(t, w.Code, 400, w.Body.String())
	var kept models.LearningPath
	require.NoError(t, f.db.First(&kept, "id = ?", f.path.ID).Error)
	assert.Equal(t, "Networking", kept.Title)
	assert.Equal(t, []uuid.UUID{f.first.ID, f.last.ID}, kept.ScenarioIDs)
	assert.True(t, f.classAssignments(t)[f.last.ID].IsActive, "the class is left as it was")
}
