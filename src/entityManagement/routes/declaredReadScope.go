package controller

import (
	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/repositories/filters"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// callerOf reads the identity the auth or identify middleware stamped.
func callerOf(ctx *gin.Context) access.Caller {
	return access.Caller{UserID: ctx.GetString("userId"), Roles: ctx.GetStringSlice("userRoles")}
}

// declaredReadScope returns the Read rule of an entity that declares Access,
// bound to the caller (administrators pass, through access.ScopeFor), or nil
// when the entity has no Access. An Access entity without a Read rule has no
// mounted read route; should one be reached, it hides every row.
func declaredReadScope(ctx *gin.Context, entityName string) filters.ReadScope {
	return declaredReadScopeFor(callerOf(ctx), entityName)
}

func declaredReadScopeFor(caller access.Caller, entityName string) filters.ReadScope {
	declared := ems.GlobalEntityRegistrationService.GetDeclaredAccess(entityName)
	if declared == nil {
		return nil
	}
	read := declared.Read
	if read == nil {
		return func(q *gorm.DB) *gorm.DB { return q.Where("1 = 0") }
	}
	return func(q *gorm.DB) *gorm.DB { return access.ScopeFor(read, q, caller) }
}

// declaredReadAdmits holds GET /:id to the list's read scope, so a row can be
// read by ID exactly when the caller could find it in the list.
func (genericController genericController) declaredReadAdmits(ctx *gin.Context, entityName string, id uuid.UUID, entity any) (bool, error) {
	return genericController.scopeAdmitsRow(declaredReadScope(ctx, entityName), id, entity)
}

// scopeAdmitsRow reports whether the row id of entity's table passes scope; a
// nil scope admits it.
func (genericController genericController) scopeAdmitsRow(scope filters.ReadScope, id uuid.UUID, entity any) (bool, error) {
	if scope == nil {
		return true, nil
	}
	statement := &gorm.Statement{DB: genericController.db}
	if err := statement.Parse(entity); err != nil {
		return false, err
	}
	var matches int64
	err := scope(genericController.db.Model(entity).Where(statement.Table+".id = ?", id)).Count(&matches).Error
	return matches > 0, err
}
