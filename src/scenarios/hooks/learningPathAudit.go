package scenarioHooks

import (
	"encoding/json"
	"slices"

	auditModels "soli/formations/src/audit/models"
	auditServices "soli/formations/src/audit/services"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// pathAuditDetails is a path audit row's metadata: ids only, no name, so that
// erasing a user leaves nothing of them in the row, as templateAuditDetails.
type pathAuditDetails struct {
	LabIDsBefore      []uuid.UUID `json:"lab_ids_before,omitempty"`
	LabIDsAfter       []uuid.UUID `json:"lab_ids_after,omitempty"`
	LockedOrderBefore *bool       `json:"locked_order_before,omitempty"`
	LockedOrderAfter  *bool       `json:"locked_order_after,omitempty"`
	// ClassIDs are the classes an edit reached.
	ClassIDs []uuid.UUID `json:"class_ids,omitempty"`
}

// pathStateBefore and pathStateAfter are a path's labs and order, as an audit
// row records them on either side of a change.
func pathStateBefore(details *pathAuditDetails, path *models.LearningPath) {
	details.LabIDsBefore = slices.Clone(path.ScenarioIDs)
	locked := path.LockedOrder
	details.LockedOrderBefore = &locked
}

func pathStateAfter(details *pathAuditDetails, path *models.LearningPath) {
	details.LabIDsAfter = slices.Clone(path.ScenarioIDs)
	locked := path.LockedOrder
	details.LockedOrderAfter = &locked
}

// auditPathChange writes the audit row of a change to path made by userID. A
// user id that is not a UUID (no Casdoor user) records no actor.
func auditPathChange(db *gorm.DB, event auditModels.AuditEventType, userID string, path *models.LearningPath, details pathAuditDetails) error {
	metadata, err := json.Marshal(details)
	if err != nil {
		return err
	}
	entry := auditModels.AuditLogCreate{
		EventType:      event,
		Severity:       auditModels.AuditSeverityInfo,
		TargetID:       &path.ID,
		TargetType:     "learning_path",
		TargetName:     path.Title,
		OrganizationID: path.OrganizationID,
		Action:         string(event),
		Status:         "success",
		Metadata:       string(metadata),
		// A training organisation shows what its learners were given to do
		// for three years (Qualiopi evidence).
		RetentionYears: 3,
	}
	if actor, err := uuid.Parse(userID); err == nil {
		entry.ActorID = &actor
	}
	return auditServices.LogAll(db, []auditModels.AuditLogCreate{entry})
}
