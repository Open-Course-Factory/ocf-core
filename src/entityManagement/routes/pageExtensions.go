package controller

import (
	ems "soli/formations/src/entityManagement/entityManagementService"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// finishReadDtos completes the DTOs a generic GET handler returns: computed
// fields first, then the redactor, so a redacted field stays redacted.
func finishReadDtos(ctx *gin.Context, entityName string, dtos []any, db *gorm.DB) error {
	if computed, ok := ems.GlobalEntityRegistrationService.GetComputed(entityName); ok {
		if err := computed(ctx, dtos); err != nil {
			return err
		}
	}
	return applyDtoRedactor(ctx, entityName, dtos, db)
}
