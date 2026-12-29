package test_tools

import (
	"slices"
	"testing"

	access "soli/formations/src/auth/access"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// RuleAgreement is a rule checked against loaded rows: query lists the rows
// (a fresh query per caller), idColumn is their table-qualified id column,
// and rows are the same rows loaded as model pointers, whose ids idOf reads.
type RuleAgreement struct {
	DB       *gorm.DB
	Query    func() *gorm.DB
	IDColumn string
	Rows     []any
	IDOf     func(row any) uuid.UUID
}

// AssertScopeAgreesWithAllows checks that rule's two forms, Scope (SQL, for
// reads) and AdmitsIn (loaded rows, for writes), admit the same rows for each
// caller, and that the rule admits someone, or the agreement would hold
// vacuously. It returns the ids each caller's scope kept, by user id.
func (a RuleAgreement) AssertScopeAgreesWithAllows(t *testing.T, name string, rule access.Rule, callers []access.Caller) map[string][]uuid.UUID {
	t.Helper()
	scopedBy := map[string][]uuid.UUID{}
	admittedSomeone := false
	for _, caller := range callers {
		var scoped []uuid.UUID
		require.NoError(t, access.ScopeFor(rule, a.Query(), caller).Pluck(a.IDColumn, &scoped).Error, "%s, caller %q", name, caller.UserID)
		allowed, err := access.AdmitsIn(a.DB, rule, caller, a.Rows)
		require.NoError(t, err, "%s, caller %q", name, caller.UserID)
		for i, row := range a.Rows {
			assert.Equal(t, slices.Contains(scoped, a.IDOf(row)), allowed[i], "%s, caller %q, row %s", name, caller.UserID, a.IDOf(row))
			admittedSomeone = admittedSomeone || allowed[i]
		}
		scopedBy[caller.UserID] = scoped
	}
	assert.True(t, admittedSomeone, "%s admits no caller at all: the agreement would hold vacuously", name)
	return scopedBy
}
