package controller

import (
	"slices"

	ems "soli/formations/src/entityManagement/entityManagementService"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// mayReadItem holds GET /:id to the entity's id-list read scope
// (RegisterReadScope), so a known UUID does not reveal a row the list hides.
func (genericController genericController) mayReadItem(ctx *gin.Context, entityName string, id uuid.UUID) (bool, error) {
	if scope, ok := ems.GlobalEntityRegistrationService.ItemReadScope(entityName); ok {
		return genericController.inReadScope(ctx, scope, id)
	}
	return true, nil
}

// inReadScope asks the list scope about this one row; nil ids is unscoped.
// ponytail: loads every readable id for one GET; give ListScope a per-row
// form if a scoped entity grows to thousands of rows.
func (genericController genericController) inReadScope(ctx *gin.Context, scope ems.ListScope, id uuid.UUID) (bool, error) {
	ids, err := scope(ctx, genericController.db)
	if err != nil || ids == nil {
		return err == nil, err
	}
	return slices.Contains(ids, id.String()), nil
}
