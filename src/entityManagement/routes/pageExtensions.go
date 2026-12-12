package controller

import (
	ems "soli/formations/src/entityManagement/entityManagementService"
	filterStrategies "soli/formations/src/entityManagement/repositories/filters"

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

// ClaimRegisteredFilters takes the entity's declared filter parameters out of
// the column filters and stores their scopes, bound to the request's values,
// under the sentinel key the repository applies.
func ClaimRegisteredFilters(ctx *gin.Context, entityName string, filters map[string]any) {
	var scopes []filterStrategies.Scope
	for param, filter := range ems.GlobalEntityRegistrationService.GetFilters(entityName) {
		delete(filters, param)
		value := ctx.Query(param)
		if value == "" {
			continue
		}
		scopes = append(scopes, func(q *gorm.DB) *gorm.DB { return filter.Scope(q, value, ctx) })
	}
	if len(scopes) > 0 {
		filters[filterStrategies.ScopesKey] = scopes
	}
}
