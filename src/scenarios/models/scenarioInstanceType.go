package models

import (
	"fmt"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScenarioInstanceType represents a compatible instance type for a scenario (multi-OS support)
type ScenarioInstanceType struct {
	entityManagementModels.BaseModel
	ScenarioID   uuid.UUID `gorm:"type:uuid;not null;index" json:"scenario_id" mapstructure:"scenario_id"`
	// MachineTemplateID is the template this image belongs to, the one every
	// reader goes through; ScenarioID only says which lab added it.
	MachineTemplateID *uuid.UUID `gorm:"type:uuid;index" json:"-" mapstructure:"machine_template_id"`
	InstanceType string    `gorm:"type:varchar(255);not null" json:"instance_type" mapstructure:"instance_type"`
	OsType       string    `gorm:"type:varchar(50)" json:"os_type,omitempty" mapstructure:"os_type"`
	Priority     int       `gorm:"default:0" json:"priority" mapstructure:"priority"`
}

// Implement interfaces for entity management system
// BeforeCreate attaches the image to its scenario's machine template when the
// caller named only the scenario, which is every create path but the template's own.
func (s *ScenarioInstanceType) BeforeCreate(tx *gorm.DB) error {
	if err := s.BaseModel.BeforeCreate(tx); err != nil {
		return err
	}
	if s.MachineTemplateID != nil {
		return nil
	}
	var templateIDs []uuid.UUID
	if err := tx.Session(&gorm.Session{NewDB: true}).Model(&Scenario{}).
		Where("id = ? AND machine_template_id IS NOT NULL", s.ScenarioID).
		Pluck("machine_template_id", &templateIDs).Error; err != nil {
		return err
	}
	if len(templateIDs) == 0 {
		return fmt.Errorf("scenario %s: %w", s.ScenarioID, ErrMachineTemplateNotLoaded)
	}
	s.MachineTemplateID = &templateIDs[0]
	return nil
}

func (s ScenarioInstanceType) GetBaseModel() entityManagementModels.BaseModel {
	return s.BaseModel
}

func (s ScenarioInstanceType) GetReferenceObject() string {
	return "ScenarioInstanceType"
}

// TableName specifies the table name
func (ScenarioInstanceType) TableName() string {
	return "scenario_instance_types"
}
