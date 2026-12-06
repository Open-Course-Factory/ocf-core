package models

import (
	"time"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MachineTemplateBoot is a template's machine brought up outside a lab — a
// test boot or a template session — while its setup script runs in the
// background: the request answers once the terminal is up, and the front
// reads this row until the setup is over. It outlives the request, so a core
// restart mid-setup leaves it running_setup until FailStalledTemplateBoots
// writes it off.
type MachineTemplateBoot struct {
	entityManagementModels.BaseModel
	MachineTemplateID uuid.UUID `gorm:"type:uuid;not null;index" json:"machine_template_id"`
	UserID            string    `gorm:"type:varchar(255);not null;index" json:"user_id"`
	TerminalSessionID string    `gorm:"type:varchar(255);not null" json:"terminal_session_id"`
	// Status is running_setup until the setup is over: ready once it ran to
	// its exit status, whatever that status, failed when it was interrupted.
	Status         string `gorm:"type:varchar(20);not null;index" json:"status"`
	SetupOutput    string `gorm:"type:text" json:"setup_output"`
	SetupExitCode  *int   `json:"setup_exit_code"`
	SetupFromBuild bool   `gorm:"not null;default:false" json:"setup_from_build"`
}

func (b MachineTemplateBoot) GetBaseModel() entityManagementModels.BaseModel { return b.BaseModel }

func (b MachineTemplateBoot) GetReferenceObject() string { return "MachineTemplateBoot" }

func (MachineTemplateBoot) TableName() string { return "machine_template_boots" }

const (
	MachineTemplateBootRunningSetup = "running_setup"
	MachineTemplateBootReady        = "ready"
	MachineTemplateBootFailed       = "failed"
)

// FinishMachineTemplateBoot records how bootID's setup went. Only a boot
// still running its setup is finished: one written off in the meantime stays
// failed, as its reader was told.
func FinishMachineTemplateBoot(db *gorm.DB, bootID uuid.UUID, status, output string, exitCode *int, fromBuild bool) error {
	return db.Model(&MachineTemplateBoot{}).
		Where("id = ? AND status = ?", bootID, MachineTemplateBootRunningSetup).
		Updates(map[string]any{
			"status":           status,
			"setup_output":     output,
			"setup_exit_code":  exitCode,
			"setup_from_build": fromBuild,
		}).Error
}

// Elapsed is how long the boot's setup has run, or ran: a finished boot is
// written once more, when it finishes.
func (b MachineTemplateBoot) Elapsed(now time.Time) time.Duration {
	if b.Status != MachineTemplateBootRunningSetup {
		return b.UpdatedAt.Sub(b.CreatedAt)
	}
	return now.Sub(b.CreatedAt)
}
