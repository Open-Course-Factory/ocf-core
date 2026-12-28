package controller

import (
	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/entityManagement/repositories"
	"soli/formations/src/entityManagement/repositories/filters"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// IncludeReadScopes holds each ?include= association to the rows the caller's
// direct GET of that entity admits (#698): the declared Read rule, the
// membership rule and the owner read scope, as GET /:id applies them.
// Visibility and id-list read scopes are left out on purpose: a hidden plan
// stays shown on the subscription that uses it, and a lab's machines, switches
// and cables are read through the lab (tests/authorization/include_read_rule_test.go).
func IncludeReadScopes(caller access.Caller) repositories.IncludeScopes {
	return func(relation *schema.Relationship) filters.ReadScope {
		entityName, registered := ems.GlobalEntityRegistrationService.EntityNameOfModel(relation.FieldSchema.ModelType)
		if !registered {
			return nil
		}
		var scopes []filters.ReadScope
		if scope := declaredReadScopeFor(caller, entityName); scope != nil {
			scopes = append(scopes, scope)
		}
		if config := ems.GlobalEntityRegistrationService.GetMembershipConfig(entityName); config != nil {
			if scope := membershipReadScope(caller, config); scope != nil {
				scopes = append(scopes, scope)
			}
		}
		if config := ownerReadScopeFor(caller.Roles, entityName); config != nil {
			scopes = append(scopes, ownerOnlyScope(caller, config))
		}
		return chainReadScopes(scopes)
	}
}

// ownerOnlyScope keeps the rows the caller owns, as ownerMatchesCaller and
// ownerArrayContainsCaller decide for GET /:id.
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
