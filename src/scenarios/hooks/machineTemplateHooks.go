package scenarioHooks

import (
	"soli/formations/src/entityManagement/hooks"

	"gorm.io/gorm"
)

// NewMachineTemplateHooks are the hooks guarding writes to machine templates.
func NewMachineTemplateHooks(db *gorm.DB) []hooks.Hook {
	return nil
}
