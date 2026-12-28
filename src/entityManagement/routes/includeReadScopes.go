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

// IncludesReadWhole are the relations an include loads whole although their
// entity's direct GET refuses some rows, keyed "Model.Field", each with its
// reason. Only an entry whose target has a declared, membership or owner rule
// changes what is loaded (ScenarioMachine.MachineTemplate); the others record
// gates includes skip on purpose (visibility, id-list scopes), not rules they
// lift. tests/authorization/include_read_rule_test.go holds every other
// relation to its entity's direct read, and the entity rights golden file
// lists these keys so a new one shows in review.
var IncludesReadWhole = map[string]string{
	"ScenarioMachine.MachineTemplate":       "a lab's converter needs its main machine's template: the lab output shows its settings, and the lab redactor strips its setup script for anyone who may not run the lab",
	"UserSubscription.SubscriptionPlan":     "only administrators reach this include: members have no generic method on subscriptions",
	"OrganizationRolePlan.SubscriptionPlan": "only administrators reach this include: members have no generic method on role plans",
	"Scenario.Machines":                     "a lab's topology is read through the lab",
	"Scenario.Switches":                     "a lab's topology is read through the lab",
	"Scenario.Cables":                       "a lab's topology is read through the lab",
}

// IncludeReadScopes holds each ?include= relation to the rows the caller's
// direct GET of its entity admits (#698): the declared Read rule, the
// membership rule and the owner read scope, as GET /:id applies them. The
// relations in IncludesReadWhole are loaded whole.
func IncludeReadScopes(caller access.Caller) repositories.IncludeScopes {
	return func(relation *schema.Relationship) filters.ReadScope {
		if _, whole := IncludesReadWhole[relation.Schema.Name+"."+relation.Name]; whole {
			return nil
		}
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
