package controller

import (
	"slices"

	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// mayReadItem applies the per-row rules of GET /<entity>/:id that need a query.
// mayReadItem holds GET /:id to the list's membership rule, so a known UUID
// does not reveal a row the list hides.
func (genericController genericController) mayReadItem(ctx *gin.Context, entityName string, id uuid.UUID, entity any) (bool, error) {
	if scope, ok := ems.GlobalEntityRegistrationService.ItemReadScope(entityName); ok {
		return genericController.inReadScope(ctx, scope, id)
	}
	config := ems.GlobalEntityRegistrationService.GetMembershipConfig(entityName)
	if config == nil {
		return true, nil
	}
	return genericController.callerIsMember(ctx, config, id, entity)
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

// callerIsMember asks the list's own filter about this one row, so a row can be
// read by ID exactly when the caller could find it in the list.
func (genericController genericController) callerIsMember(ctx *gin.Context, config *entityManagementInterfaces.MembershipConfig, id uuid.UUID, entity any) (bool, error) {
	return genericController.scopeAdmitsRow(membershipReadScope(callerOf(ctx), config), id, entity)
}
