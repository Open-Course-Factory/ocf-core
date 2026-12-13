package entityManagement_tests

import (
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	"soli/formations/src/entityManagement/hooks"

	"github.com/stretchr/testify/assert"
)

// A custom route that enforced its own rule for a write (a create in the
// organization its path names) runs the entity's business hooks; the
// generated rule hook then stands aside for that write, and that write only.
func TestRuleHook_WriteARouteEnforced_StandsAside(t *testing.T) {
	hook := hooks.NewRuleHook("ReadRuleNote", access.EntityAccess{Read: rules.AnyMember(), Write: rules.AdminOnly()})
	member := func(enforced bool) *hooks.HookContext {
		return &hooks.HookContext{EntityName: "ReadRuleNote", HookType: hooks.BeforeCreate, NewEntity: &ReadRuleNote{},
			UserID: "member-A", UserRoles: []string{"member"}, RuleEnforcedByRoute: enforced}
	}

	assert.Error(t, hook.Execute(member(false)), "the generic create stays administrators'")
	assert.NoError(t, hook.Execute(member(true)))
}
