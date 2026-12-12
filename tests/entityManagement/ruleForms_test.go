package entityManagement_tests

import (
	"fmt"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Each built-in rule answers in two forms, Scope (SQL, for reads) and Allows
// (loaded rows, for writes). Through the framework's entry points, which add
// the administrator bypass, they must agree on every row for every caller, or
// a caller could write a row they cannot read, or the reverse.
func TestBuiltinRules_ScopeAndAllows_AgreeOnTheSameRows(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ReadRuleNote{}))
	seedReadRuleNote(t, db, "user-A", "A one")
	seedReadRuleNote(t, db, "user-B", "B one")
	seedReadRuleNote(t, db, "", "nobody's")
	seedReadRuleNote(t, db, "USER-A", "upper")
	for _, owners := range []pq.StringArray{nil, {}, {"user-B", "user-A"}} {
		require.NoError(t, db.Create(&ReadRuleNote{BaseModel: entityManagementModels.BaseModel{OwnerIDs: owners}, Label: fmt.Sprint(owners)}).Error)
	}
	var rows []ReadRuleNote
	require.NoError(t, db.Find(&rows).Error)
	loaded := make([]any, len(rows))
	for i := range rows {
		loaded[i] = &rows[i]
	}

	builtins := map[string]access.Rule{
		"public": rules.Public(), "any member": rules.AnyMember(), "admin only": rules.AdminOnly(),
		"owner": rules.Owner("AuthorID"), "array owner": rules.Owner("OwnerIDs"),
	}
	for name, rule := range builtins {
		for _, caller := range []access.Caller{
			{}, // anonymous
			{UserID: "user-A", Roles: []string{"member"}}, // owns "A one"
			{UserID: "user-C", Roles: []string{"member"}}, // owns nothing
			{UserID: "user_A", Roles: []string{"member"}}, // a LIKE pattern for "user-A"
			{UserID: "admin-1", Roles: []string{"administrator"}},
		} {
			var scoped []ReadRuleNote
			require.NoError(t, access.ScopeFor(rule, db.Model(&ReadRuleNote{}), caller).Find(&scoped).Error)
			inScope := map[string]bool{}
			for _, row := range scoped {
				inScope[row.Label] = true
			}

			allowed, err := access.Admits(rule, caller, loaded)
			require.NoError(t, err)
			for i, row := range rows {
				assert.Equal(t, inScope[row.Label], allowed[i], "%s, caller %q, row %q", name, caller.UserID, row.Label)
			}
		}
	}
}
