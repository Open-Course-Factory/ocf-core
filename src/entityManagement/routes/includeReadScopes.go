package controller

import (
	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/entityManagement/repositories"
	"soli/formations/src/entityManagement/repositories/filters"

	"gorm.io/gorm"
)

// IncludeReadScopes holds each ?include= association to the rows the caller's
// direct GET of that entity admits (#698): the declared Read rule and the
// membership rule, the two gates GET /:id applies to every row it serves.
// Owner, visibility and id-list read scopes are not applied to includes yet:
// those entities move to a declared Read rule, which includes then follow.
func IncludeReadScopes(caller access.Caller) repositories.IncludeScopes {
	return func(entityName string) filters.ReadScope {
		var scopes []filters.ReadScope
		if scope := declaredReadScopeFor(caller, entityName); scope != nil {
			scopes = append(scopes, scope)
		}
		if config := ems.GlobalEntityRegistrationService.GetMembershipConfig(entityName); config != nil {
			if scope := membershipReadScope(caller, config); scope != nil {
				scopes = append(scopes, scope)
			}
		}
		return chainReadScopes(scopes)
	}
}

// membershipReadScope keeps the rows the caller reaches through the entity's
// membership table, or nil for an administrator, who reads every row.
func membershipReadScope(caller access.Caller, config *entityManagementInterfaces.MembershipConfig) filters.ReadScope {
	if access.IsAdmin(caller.Roles) {
		return nil
	}
	return func(q *gorm.DB) *gorm.DB {
		if caller.UserID == "" {
			return q.Where("1 = 0")
		}
		statement := &gorm.Statement{DB: q}
		if err := statement.Parse(q.Statement.Model); err != nil {
			_ = q.AddError(err)
			return q
		}
		return filters.NewGenericMembershipFilter(config).Apply(q, "user_member_id", caller.UserID, statement.Table)
	}
}

// chainReadScopes requires every scope; nil when there is none.
func chainReadScopes(scopes []filters.ReadScope) filters.ReadScope {
	if len(scopes) == 0 {
		return nil
	}
	return func(q *gorm.DB) *gorm.DB {
		for _, scope := range scopes {
			q = scope(q)
		}
		return q
	}
}
