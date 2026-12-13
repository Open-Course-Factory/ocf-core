package entityManagement_tests

import (
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"

	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
)

// joinNarrowed narrows with an INNER JOIN instead of a WHERE: to the
// organization notes of organization A only.
type joinNarrowed struct{ access.Rule }

func (joinNarrowed) Scope(q *gorm.DB, _ access.Caller) *gorm.DB {
	return q.Joins("JOIN org_rule_notes AS only_a ON only_a.id = org_rule_notes.id AND only_a.label = ?", "A private")
}

// errorNarrowed cannot build its condition and says so on the query.
type errorNarrowed struct{ access.Rule }

func (errorNarrowed) Scope(q *gorm.DB, _ access.Caller) *gorm.DB {
	_ = q.AddError(gorm.ErrInvalidField)
	return q
}

func scopedLabels(db *gorm.DB, rule access.Rule) ([]string, error) {
	var labels []string
	err := access.ScopeFor(rule, db.Model(&OrgRuleNote{}), orgRuleMember).Pluck("org_rule_notes.label", &labels).Error
	return labels, err
}

// A combined rule whose sub-rule narrows by anything but a WHERE, or fails,
// must not read that as "every row": it fails closed, and an error stays an
// error.
func TestCombinedRules_SubRuleNarrowingWithoutWhere_FailClosed(t *testing.T) {
	db := newOrgRuleDB(t)
	join, failing := joinNarrowed{rules.AdminOnly()}, errorNarrowed{rules.AdminOnly()}

	alone, err := scopedLabels(db, join)
	assert.NoError(t, err)
	assert.Equal(t, []string{"A private"}, alone)

	labels, err := scopedLabels(db, rules.AnyOf(join, rules.Flag("IsPublic")))
	assert.NoError(t, err)
	assert.NotContains(t, labels, "no organization", "AnyOf opened the rows its join kept out")

	labels, err = scopedLabels(db, rules.Not(join))
	assert.NoError(t, err)
	assert.Empty(t, labels, "Not of a rule it cannot negate admits nothing")

	labels, err = scopedLabels(db, rules.AllOf(rules.AnyMember(), join))
	assert.NoError(t, err)
	assert.Equal(t, []string{"A private"}, labels)

	for name, rule := range map[string]access.Rule{
		"any of": rules.AnyOf(failing, rules.Flag("IsPublic")),
		"not":    rules.Not(failing),
		"all of": rules.AllOf(rules.AnyMember(), failing),
	} {
		_, err := scopedLabels(db, rule)
		assert.Error(t, err, name)
	}
}
