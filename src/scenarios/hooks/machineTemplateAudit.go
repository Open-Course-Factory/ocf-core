package scenarioHooks

import (
	"encoding/json"
	"fmt"
	"time"

	auditModels "soli/formations/src/audit/models"
	auditServices "soli/formations/src/audit/services"
	"soli/formations/src/entityManagement/hooks"
	groupServices "soli/formations/src/groups/services"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// templateAuditDetails is an audit row's metadata: ids only, no name, so that
// erasing a user (anonymizeAuditLogs, which clears the actor) leaves nothing
// of them in the row.
type templateAuditDetails struct {
	LabIDs []uuid.UUID `json:"lab_ids"`
	// Machine is the lab machine a link row is about.
	Machine string `json:"machine,omitempty"`
	// FrozenTemplateID is the copy a freeze kept the labs on.
	FrozenTemplateID *uuid.UUID `json:"frozen_template_id,omitempty"`
	// PreviousTemplateID is the template a repointed lab ran on before.
	PreviousTemplateID *uuid.UUID `json:"previous_template_id,omitempty"`
}

// auditTemplateChange writes, with tx, the audit row of a change to template
// made by userID, in the organization orgID. A user id that is not a UUID (no
// Casdoor user) records no actor.
func auditTemplateChange(tx *gorm.DB, event auditModels.AuditEventType, userID string, template *models.MachineTemplate, orgID *uuid.UUID, details templateAuditDetails) error {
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
		OrganizationID: orgID,
		Action:         string(event),
		Status:         "success",
		Metadata:       string(metadata),
		// A training organisation shows which machine its learners had for
		// three years (Qualiopi evidence).
		RetentionYears: 3,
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
	return auditTemplateChange(h.db, event, ctx.UserID, template, template.OrganizationID, templateAuditDetails{})
}

// MachineTemplateHistoryEntry is one audit row of a template, as one who may
// manage it reads it: the labs it reached that they may see, and how many
// others, as the template's usage shows them.
type MachineTemplateHistoryEntry struct {
	Event              string      `json:"event"`
	At                 time.Time   `json:"at"`
	ActorID            *uuid.UUID  `json:"actor_id"`
	LabIDs             []uuid.UUID `json:"lab_ids"`
	OtherLabCount      int         `json:"other_lab_count"`
	FrozenTemplateID   *uuid.UUID  `json:"frozen_template_id,omitempty"`
	PreviousTemplateID *uuid.UUID  `json:"previous_template_id,omitempty"`
}

// MachineTemplateHistoryFor is a page of the template's audit rows, newest
// first, and how many rows it has in all.
func MachineTemplateHistoryFor(db *gorm.DB, templateID uuid.UUID, userID string, roles []string, page, pageSize int) ([]MachineTemplateHistoryEntry, int64, error) {
	rows := db.Model(&auditModels.AuditLog{}).Where("target_type = ? AND target_id = ?", "machine_template", templateID)
	var total int64
	if err := rows.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var logs []auditModels.AuditLog
	if err := rows.Order("created_at DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&logs).Error; err != nil {
		return nil, 0, err
	}
	visible := labVisibilityCache{db: db, groupSvc: groupServices.NewGroupService(db), userID: userID, roles: roles, seen: map[uuid.UUID]bool{}}
	entries := make([]MachineTemplateHistoryEntry, 0, len(logs))
	for _, row := range logs {
		entry, err := historyEntry(row, &visible)
		if err != nil {
			return nil, 0, err
		}
		entries = append(entries, entry)
	}
	return entries, total, nil
}

func historyEntry(row auditModels.AuditLog, visible *labVisibilityCache) (MachineTemplateHistoryEntry, error) {
	var details templateAuditDetails
	if err := json.Unmarshal([]byte(row.Metadata), &details); err != nil {
		return MachineTemplateHistoryEntry{}, err
	}
	entry := MachineTemplateHistoryEntry{Event: string(row.EventType), At: row.CreatedAt, ActorID: row.ActorID, LabIDs: []uuid.UUID{},
		FrozenTemplateID: details.FrozenTemplateID, PreviousTemplateID: details.PreviousTemplateID}
	for _, labID := range details.LabIDs {
		seen, err := visible.lab(labID)
		if err != nil {
			return MachineTemplateHistoryEntry{}, err
		}
		if seen {
			entry.LabIDs = append(entry.LabIDs, labID)
		} else {
			entry.OtherLabCount++
		}
	}
	return entry, nil
}

// labVisibilityCache answers labVisibleTo once per lab of a history page,
// for labs since deleted too; a lab gone from the database is not seen.
// ponytail: one query per lab of the page; batch them if pages get long.
type labVisibilityCache struct {
	db       *gorm.DB
	groupSvc groupServices.GroupService
	userID   string
	roles    []string
	seen     map[uuid.UUID]bool
}

func (c *labVisibilityCache) lab(labID uuid.UUID) (bool, error) {
	if seen, known := c.seen[labID]; known {
		return seen, nil
	}
	var labs []models.Scenario
	if err := c.db.Unscoped().Select(labVisibilityColumns).Where("id = ?", labID).Limit(1).Find(&labs).Error; err != nil {
		return false, err
	}
	seen := false
	if len(labs) == 1 {
		var err error
		if seen, err = labVisibleTo(c.db, c.groupSvc, &labs[0], c.userID, c.roles); err != nil {
			return false, err
		}
	}
	c.seen[labID] = seen
	return seen, nil
}

// auditMachineMoved records the lab machine named machineName moving from one
// template to another; nothing when they are the same. The row belongs to the
// lab's organization, which a public template has not.
func auditMachineMoved(db *gorm.DB, userID string, lab *models.Scenario, machineName string, from, to uuid.UUID) error {
	if from == to {
		return nil
	}
	return auditMachineLink(db, auditModels.AuditEventMachineTemplateLabRepointed, userID, lab, machineName, to, &from)
}

// auditMachineLink records an event of the link between the lab machine
// named machineName and the template templateID: the machine moved to it
// (previous, the template it left), added on it, or removed from it.
func auditMachineLink(db *gorm.DB, event auditModels.AuditEventType, userID string, lab *models.Scenario, machineName string, templateID uuid.UUID, previous *uuid.UUID) error {
	var template models.MachineTemplate
	if err := db.Select("id", "name").First(&template, "id = ?", templateID).Error; err != nil {
		return err
	}
	details := templateAuditDetails{LabIDs: []uuid.UUID{lab.ID}, Machine: machineName, PreviousTemplateID: previous}
	return auditTemplateChange(db, event, userID, &template, lab.OrganizationID, details)
}

// labMachineAuditHook records, for the machine routes, a machine added to a
// lab on a template, moved to another one, or removed.
type labMachineAuditHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *labMachineAuditHook) Execute(ctx *hooks.HookContext) error {
	machine, ok := ctx.NewEntity.(*models.ScenarioMachine)
	if !ok {
		return fmt.Errorf("lab machine audit: unexpected %T", ctx.NewEntity)
	}
	lab, err := loadScenarioByID(h.db, machine.ScenarioID)
	if err != nil {
		return err
	}
	switch ctx.HookType {
	case hooks.AfterCreate:
		return auditMachineLink(h.db, auditModels.AuditEventMachineTemplateLabMachineAdded, ctx.UserID, lab, machine.Name, machine.MachineTemplateID, nil)
	case hooks.AfterDelete:
		return auditMachineLink(h.db, auditModels.AuditEventMachineTemplateLabMachineRemoved, ctx.UserID, lab, machine.Name, machine.MachineTemplateID, nil)
	}
	before, ok := ctx.OldEntity.(*models.ScenarioMachine)
	if !ok {
		return fmt.Errorf("lab machine audit: unexpected %T", ctx.OldEntity)
	}
	return auditMachineMoved(h.db, ctx.UserID, lab, machine.Name, before.MachineTemplateID, machine.MachineTemplateID)
}
