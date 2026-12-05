package models

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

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

// PreferenceOrderedImages are images as a machine keeps them, as new rows:
// in priority order, names trimmed, blank names dropped (an empty name never
// matches a distribution), the position as the priority. The one rule for
// images, whether a lab's import or a template's author wrote them
// (services.BuildCompatibleInstanceTypes). The rows name no lab: a copy is
// not added by its source's lab. Whoever adds them sets ScenarioID.
func PreferenceOrderedImages(images []ScenarioInstanceType) []ScenarioInstanceType {
	sorted := slices.Clone(images)
	slices.SortStableFunc(sorted, func(a, b ScenarioInstanceType) int { return cmp.Compare(a.Priority, b.Priority) })
	out := make([]ScenarioInstanceType, 0, len(sorted))
	for _, image := range sorted {
		name := strings.TrimSpace(image.InstanceType)
		if name == "" {
			continue
		}
		out = append(out, ScenarioInstanceType{InstanceType: name, OsType: strings.TrimSpace(image.OsType), Priority: len(out)})
	}
	return out
}

// SameImages says a and b are the same distributions in the same order.
func SameImages(a, b []ScenarioInstanceType) bool {
	return slices.EqualFunc(PreferenceOrderedImages(a), PreferenceOrderedImages(b), func(x, y ScenarioInstanceType) bool {
		return x.InstanceType == y.InstanceType && x.OsType == y.OsType
	})
}
