package entityManagement_tests

import (
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"

	"github.com/stretchr/testify/assert"
)

// A rule naming a field its model lacks, or one of the wrong type, stops the
// boot rather than fail closed, or open, at the first request.
func TestFieldRules_FieldTheModelLacksOrMistypes_RefuseToBoot(t *testing.T) {
	for name, rule := range map[string]access.Rule{
		"flag, unknown field":           rules.Flag("Missing"),
		"flag, not a bool":              rules.Flag("Label"),
		"org role, unknown field":       rules.OrgRoleAtLeast("Missing", access.RoleTeacher),
		"org role, not an organization": rules.OrgRoleAtLeast("Label", access.RoleTeacher),
	} {
		assert.Panics(t, func() { registerReadRuleNote(t, rule) }, name)
	}
}
