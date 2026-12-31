package controller

import (
	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/entityManagement/repositories/filters"

	"gorm.io/gorm"
)

// ReadScopeFor is the row-level read rule of entityName for caller, the one
// the list, GET /:id and includes apply: the declared Read rule or the
// membership rule (MembershipScopingReads), and the owner read scope, all
// required. A caller with no user id reads nothing a membership or owner rule
// guards. nil means the rows are not scoped.
func ReadScopeFor(caller access.Caller, entityName string) filters.ReadScope {
	var scopes []filters.ReadScope
	if scope := declaredReadScopeFor(caller, entityName); scope != nil {
		scopes = append(scopes, scope)
	}
	if config := MembershipScopingReads(entityName); config != nil {
		if scope := membershipReadScope(caller, config); scope != nil {
			scopes = append(scopes, scope)
		}
	}
	if config := ownerReadScopeFor(caller.Roles, entityName); config != nil {
		scopes = append(scopes, ownerOnlyScope(caller, config))
	}
	return chainReadScopes(scopes)
}

// MembershipScopingReads is the MembershipConfig that scopes entityName's
// reads, or nil. An entity that declares Access says who reads in its Read
// rule alone: its MembershipConfig no longer scopes reads. /users/me/permissions
// still reads it, and so does the legacy user_member_id list filter until 6.4
// removes it.
func MembershipScopingReads(entityName string) *entityManagementInterfaces.MembershipConfig {
	if ems.GlobalEntityRegistrationService.GetDeclaredAccess(entityName) != nil {
		return nil
	}
	return ems.GlobalEntityRegistrationService.GetMembershipConfig(entityName)
}

// ownerOnlyScope keeps the rows the caller owns.
func ownerOnlyScope(caller access.Caller, config *access.OwnershipConfig) filters.ReadScope {
	return func(q *gorm.DB) *gorm.DB {
		if caller.UserID == "" {
			return q.Where("1 = 0")
		}
		if config.ArrayOwner {
			return filters.NewOwnerArrayFilter().Apply(q, filters.OwnerArrayContainsKey, caller.UserID, "")
		}
		return filters.NewFieldScopeFilter().Apply(q, filters.OwnerFieldScopeKey, filters.FieldScope{Field: config.OwnerField, Value: caller.UserID}, "")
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
