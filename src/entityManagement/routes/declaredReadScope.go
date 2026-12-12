package controller

import (
	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/repositories/filters"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// callerOf reads the identity the auth or identify middleware stamped.
func callerOf(ctx *gin.Context) access.Caller {
	return access.Caller{UserID: ctx.GetString("userId"), Roles: ctx.GetStringSlice("userRoles")}
}

// declaredReadScope returns the Read rule of an entity that declares Access,
// bound to the caller, or nil when the entity has no Access or the caller is an
// administrator, who passes every rule. An Access entity without a Read rule
// has no mounted read route; should one be reached, it hides every row.
func declaredReadScope(ctx *gin.Context, entityName string) filters.ReadScope {
	declared := ems.GlobalEntityRegistrationService.GetDeclaredAccess(entityName)
	caller := callerOf(ctx)
	if declared == nil || access.IsAdmin(caller.Roles) {
		return nil
	}
	read := declared.Read
	if read == nil {
		return func(q *gorm.DB) *gorm.DB { return q.Where("1 = 0") }
	}
	return func(q *gorm.DB) *gorm.DB { return read.Scope(q, caller) }
}
