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
	// ClassIDs are the classes an edit reached, or the class a trainer
	// started a lab in.
	ClassIDs []uuid.UUID `json:"class_ids,omitempty"`
	// LearningPathID and ScenarioID: on a row about a learner a trainer
	// started the lab for while the class's path still held them, the path and
	// the lab. The learner is the row's target, so erasing them clears it.
	LearningPathID *uuid.UUID `json:"learning_path_id,omitempty"`
	ScenarioID     *uuid.UUID `json:"scenario_id,omitempty"`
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

// auditPathChange writes the audit row of a change to path made by userID.
func auditPathChange(db *gorm.DB, event auditModels.AuditEventType, userID string, path *models.LearningPath, details pathAuditDetails) error {
	entry, err := pathAuditEntry(event, userID, path.OrganizationID, details)
	if err != nil {
		return err
	}
	entry.TargetID, entry.TargetType, entry.TargetName = &path.ID, "learning_path", path.Title
	return auditServices.LogAll(db, []auditModels.AuditLogCreate{entry})
}

// pathAuditEntry is an audit row of a learning path's, in the organization
// orgID, by userID, without its target. A user id that is not a UUID (no
// Casdoor user) records no actor.
func pathAuditEntry(event auditModels.AuditEventType, userID string, orgID *uuid.UUID, details pathAuditDetails) (auditModels.AuditLogCreate, error) {
	metadata, err := json.Marshal(details)
	if err != nil {
		return auditModels.AuditLogCreate{}, err
	}
	entry := auditModels.AuditLogCreate{
		EventType:      event,
		Severity:       auditModels.AuditSeverityInfo,
		OrganizationID: orgID,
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
	return entry, nil
}

// AuditTrainerStartPastPathLock records, one row per learner, that trainerID
// started the lab in the class for learners its locked path still holds
// (ClassPathLocks): a trainer's start ignores the order (decision 5), and the
// training organisation keeps the evidence. learners are those the start
// reached. Each row targets its learner, so erasing them clears it
// (anonymizeAuditLogs); a learner id that is not a UUID is not named at all.
func AuditTrainerStartPastPathLock(db *gorm.DB, trainerID string, classID, scenarioID uuid.UUID, learners []string) error {
	locks, err := ClassPathLocks(db, classID, scenarioID, learners)
	if err != nil || len(locks) == 0 {
		return err
	}
	var entries []auditModels.AuditLogCreate
	var path *models.LearningPath // the class's path, the same for every learner it holds
	for _, learner := range learners {
		lock, held := locks[learner]
		if !held {
			continue
		}
		if path == nil {
			path = &models.LearningPath{}
			if err := db.Select("id", "organization_id").First(path, "id = ?", lock.PathID).Error; err != nil {
				return err
			}
		}
		entry, err := lockBypassEntry(trainerID, learner, classID, scenarioID, path)
		if err != nil {
			return err
		}
		entries = append(entries, entry)
	}
	return auditServices.LogAll(db, entries)
}

func lockBypassEntry(trainerID, learner string, classID, scenarioID uuid.UUID, path *models.LearningPath) (auditModels.AuditLogCreate, error) {
	details := pathAuditDetails{ClassIDs: []uuid.UUID{classID}, LearningPathID: &path.ID, ScenarioID: &scenarioID}
	entry, err := pathAuditEntry(auditModels.AuditEventLearningPathLockBypassed, trainerID, path.OrganizationID, details)
	if err != nil {
		return entry, err
	}
	entry.TargetType = "user"
	if learnerID, err := uuid.Parse(learner); err == nil {
		entry.TargetID = &learnerID
	}
	return entry, nil
}
