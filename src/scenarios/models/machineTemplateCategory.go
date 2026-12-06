package models

import (
	entityManagementModels "soli/formations/src/entityManagement/models"
)

// MachineTemplateCategory files machine templates in the library. Platform
// administrators keep the list; every member reads it.
type MachineTemplateCategory struct {
	entityManagementModels.BaseModel
	// Name and Description are the French; the English ones are optional, and
	// an English interface falls back to the French without them.
	Name          string  `gorm:"type:varchar(40);not null" json:"name"`
	Description   string  `gorm:"type:text" json:"description,omitempty"`
	NameEn        *string `gorm:"type:varchar(40)" json:"name_en,omitempty"`
	DescriptionEn *string `gorm:"type:text" json:"description_en,omitempty"`
	// DisplayOrder sorts the categories in the library, lowest first.
	DisplayOrder int `gorm:"default:0" json:"display_order"`
}

func (MachineTemplateCategory) TableName() string {
	return "machine_template_categories"
}

func (c MachineTemplateCategory) GetBaseModel() entityManagementModels.BaseModel {
	return c.BaseModel
}

func (c MachineTemplateCategory) GetReferenceObject() string {
	return "MachineTemplateCategory"
}
