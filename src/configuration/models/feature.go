package models

import (
	entityManagementModels "soli/formations/src/entityManagement/models"
)

// Feature represents a global feature toggle
type Feature struct {
	entityManagementModels.BaseModel
	Key         string `gorm:"type:varchar(100);uniqueIndex;not null" json:"key"`
	Name        string `gorm:"type:varchar(200);not null" json:"name"`
	Description string `gorm:"type:text" json:"description"`
	// No GORM default: Create omits zero-value columns, so a default of true
	// silently turned every feature declared disabled into an enabled one.
	Enabled bool `json:"enabled"`
	// Public opens the flag to visitors who are not signed in; no GORM
	// default either, for the same reason.
	Public   bool   `json:"public"`
	Category string `gorm:"type:varchar(50)" json:"category"` // e.g., "modules", "features"
	Module   string `gorm:"type:varchar(100)" json:"module"`  // e.g., "courses", "labs", "terminals"
	Value    string `gorm:"type:text" json:"value,omitempty"`
}

// FeatureDefinition defines a feature that a module wants to register
type FeatureDefinition struct {
	Key         string
	Name        string
	Description string
	Enabled     bool   // Default enabled state
	Public      bool   // Opened to visitors who are not signed in
	Category    string // e.g., "modules", "features"
	Module      string // Module name that owns this feature
	Value       string
}
