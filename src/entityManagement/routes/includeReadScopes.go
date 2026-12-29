package controller

import (
	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/repositories"
	"soli/formations/src/entityManagement/repositories/filters"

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
// direct GET of its entity admits (#698), through readScopeFor. The relations
// in IncludesReadWhole are loaded whole.
func IncludeReadScopes(caller access.Caller) repositories.IncludeScopes {
	return func(relation *schema.Relationship) filters.ReadScope {
		if _, whole := IncludesReadWhole[relation.Schema.Name+"."+relation.Name]; whole {
			return nil
		}
		entityName, registered := ems.GlobalEntityRegistrationService.EntityNameOfModel(relation.FieldSchema.ModelType)
		if !registered {
			return nil
		}
		return ReadScopeFor(caller, entityName)
	}
}
