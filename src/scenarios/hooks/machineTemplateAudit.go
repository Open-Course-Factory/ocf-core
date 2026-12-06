package scenarioHooks

import (
	"encoding/json"
	"fmt"

	auditModels "soli/formations/src/audit/models"
	auditServices "soli/formations/src/audit/services"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// templateAuditDetails is an audit row's metadata: ids only, no name, so that
// erasing a user (anonymizeAuditLogs, which clears the actor) leaves nothing
// of them in the row.
type templateAuditDetails struct {
	LabIDs []uuid.UUID `json:"lab_ids"`
	// FrozenTemplateID is the copy a freeze kept the labs on.
	FrozenTemplateID *uuid.UUID `json:"frozen_template_id,omitempty"`
	// PreviousTemplateID is the template a repointed lab ran on before.
	PreviousTemplateID *uuid.UUID `json:"previous_template_id,omitempty"`
}

// auditTemplateChange writes, with tx, the audit row of a change to template
// made by userID. A user id that is not a UUID (no Casdoor user) records no
// actor.
func auditTemplateChange(tx *gorm.DB, event auditModels.AuditEventType, userID string, template *models.MachineTemplate, details templateAuditDetails) error {
	if details.LabIDs == nil {
		details.LabIDs = []uuid.UUID{}
	}
	metadata, err := json.Marshal(details)
	if err != nil {
		return err
	}
	entry := auditModels.AuditLogCreate{
		EventType:      event,
		Severity:       auditModels.AuditSeverityInfo,
		TargetID:       &template.ID,
		TargetType:     "machine_template",
		TargetName:     template.Name,
		OrganizationID: template.OrganizationID,
		Action:         string(event),
		Status:         "success",
		Metadata:       string(metadata),
	}
	if actor, err := uuid.Parse(userID); err == nil {
		entry.ActorID = &actor
	}
	return auditServices.LogAll(tx, []auditModels.AuditLogCreate{entry})
}

// labsReachedBy is the audit of an edit of the template: the live labs
// running on it, which the edit reaches unless it freezes first.
func labsReachedBy(tx *gorm.DB, templateID uuid.UUID) (templateAuditDetails, error) {
	var labIDs []uuid.UUID
	err := models.LabsRunningOn(tx, templateID).Pluck("scenarios.id", &labIDs).Error
	return templateAuditDetails{LabIDs: labIDs}, err
}

// templateEditEvent names an edit by what it did to the labs on the template:
// kept them on a frozen copy, changed their machine, or there were none.
func templateEditEvent(audit templateAuditDetails) auditModels.AuditEventType {
	if audit.FrozenTemplateID != nil {
		return auditModels.AuditEventMachineTemplateFrozenForLabs
	}
	if len(audit.LabIDs) > 0 {
		return auditModels.AuditEventMachineTemplateAppliedToLabs
	}
	return auditModels.AuditEventMachineTemplateUpdated
}

// machineTemplateAuditHook records a template's creation and deletion; an
// edit is recorded by machineTemplateSaveHook, in the edit's transaction.
type machineTemplateAuditHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *machineTemplateAuditHook) Execute(ctx *hooks.HookContext) error {
	template, ok := ctx.NewEntity.(*models.MachineTemplate)
	if !ok {
		return fmt.Errorf("machine template audit: unexpected %T", ctx.NewEntity)
	}
	event := auditModels.AuditEventMachineTemplateCreated
	if ctx.HookType == hooks.AfterDelete {
		event = auditModels.AuditEventMachineTemplateDeleted
	}
	return auditTemplateChange(h.db, event, ctx.UserID, template, templateAuditDetails{})
}
