package entityManagement_tests

import (
	"sort"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	sqldb "soli/formations/src/db"
	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// OrgRuleNote is a row of an organization, public or not, for the rules that
// read a flag or the caller's role in the row's organization.
type OrgRuleNote struct {
	entityManagementModels.BaseModel
	OrganizationID *uuid.UUID
	IsPublic       bool
	Label          string
}

var (
	orgRuleOrgA = uuid.MustParse("0190a000-0000-7000-8000-00000000000a")
	orgRuleOrgB = uuid.MustParse("0190a000-0000-7000-8000-00000000000b")
)

// The callers of every org rule table: who they are in organization A.
var (
	orgRuleAnonymous = access.Caller{}
	orgRuleMember    = access.Caller{UserID: "member-A", Roles: []string{"member"}}
	orgRuleTeacher   = access.Caller{UserID: "teacher-A", Roles: []string{"member"}}
	orgRuleManager   = access.Caller{UserID: "manager-A", Roles: []string{"member"}}
	orgRuleOther     = access.Caller{UserID: "teacher-B", Roles: []string{"member"}} // a teacher of B only
	orgRuleAdmin     = access.Caller{UserID: "admin-1", Roles: []string{"administrator"}}
)

// newOrgRuleDB stores three notes, A's private one, A's public one and one of
// no organization, with the memberships the callers above hold.
func newOrgRuleDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&OrgRuleNote{}))
	require.NoError(t, db.Exec(`CREATE TABLE organizations (id TEXT PRIMARY KEY, deleted_at DATETIME)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE organization_members (organization_id TEXT, user_id TEXT, role TEXT, is_active BOOLEAN, deleted_at DATETIME)`).Error)
	for _, org := range []uuid.UUID{orgRuleOrgA, orgRuleOrgB} {
		require.NoError(t, db.Exec(`INSERT INTO organizations (id) VALUES (?)`, org).Error)
	}
	for _, m := range []struct {
		org        uuid.UUID
		user, role string
	}{
		{orgRuleOrgA, "member-A", access.RoleMember},
		{orgRuleOrgA, "teacher-A", access.RoleTeacher},
		{orgRuleOrgA, "manager-A", access.RoleManager},
		{orgRuleOrgB, "teacher-B", access.RoleTeacher},
	} {
		require.NoError(t, db.Exec(`INSERT INTO organization_members (organization_id, user_id, role, is_active) VALUES (?, ?, ?, ?)`, m.org, m.user, m.role, true).Error)
	}
	for _, note := range []OrgRuleNote{
		{OrganizationID: &orgRuleOrgA, Label: "A private"},
		{OrganizationID: &orgRuleOrgA, IsPublic: true, Label: "A public"},
		{Label: "no organization"},
	} {
		require.NoError(t, db.Create(&note).Error)
	}
	return db
}

// assertRuleReads checks that rule's two forms agree for caller on every
// note, and admit exactly the labels want.
func assertRuleReads(t *testing.T, db *gorm.DB, rule access.Rule, caller access.Caller, want ...string) {
	t.Helper()
	var scoped []OrgRuleNote
	require.NoError(t, access.ScopeFor(rule, db.Model(&OrgRuleNote{}), caller).Find(&scoped).Error)
	var inScope []string
	for _, note := range scoped {
		inScope = append(inScope, note.Label)
	}

	var notes []OrgRuleNote
	require.NoError(t, db.Find(&notes).Error)
	loaded := make([]any, len(notes))
	for i := range notes {
		loaded[i] = &notes[i]
	}
	allowed, err := access.Admits(rule, caller, loaded)
	require.NoError(t, err)
	var admitted []string
	for i, note := range notes {
		if allowed[i] {
			admitted = append(admitted, note.Label)
		}
	}

	sort.Strings(inScope)
	sort.Strings(admitted)
	sort.Strings(want)
	assert.Equal(t, want, inScope, "Scope, caller %q", caller.UserID)
	assert.Equal(t, want, admitted, "Allows, caller %q", caller.UserID)
}

func TestFlagRule_AdmitsTheRowsWhoseFlagIsSet_ToEveryCaller(t *testing.T) {
	db := newOrgRuleDB(t)
	public := rules.Flag("IsPublic")
	for _, caller := range []access.Caller{orgRuleAnonymous, orgRuleMember, orgRuleTeacher, orgRuleManager, orgRuleOther} {
		assertRuleReads(t, db, public, caller, "A public")
	}
	assertRuleReads(t, db, public, orgRuleAdmin, "A private", "A public", "no organization")
}

func TestOrgRoleAtLeastRule_AdmitsThatRoleOrMoreInTheRowsOrganization(t *testing.T) {
	db := newOrgRuleDB(t)
	useAsGlobalDB(t, db)
	teachers := rules.OrgRoleAtLeast("OrganizationID", access.RoleTeacher)
	for _, caller := range []access.Caller{orgRuleAnonymous, orgRuleMember, orgRuleOther} {
		assertRuleReads(t, db, teachers, caller)
	}
	for _, caller := range []access.Caller{orgRuleTeacher, orgRuleManager} {
		assertRuleReads(t, db, teachers, caller, "A private", "A public")
	}
	assertRuleReads(t, db, teachers, orgRuleAdmin, "A private", "A public", "no organization")

	managers := rules.OrgRoleAtLeast("OrganizationID", access.RoleManager)
	assertRuleReads(t, db, managers, orgRuleTeacher)
	assertRuleReads(t, db, managers, orgRuleManager, "A private", "A public")
}

// useAsGlobalDB points sqldb.DB, which rules read loaded rows through, at db
// for the test.
func useAsGlobalDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	previous := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = previous })
}

func TestAnyOfRule_AdmitsTheRowsAnyOfItsRulesAdmits(t *testing.T) {
	db := newOrgRuleDB(t)
	useAsGlobalDB(t, db)
	publicOrTeachers := rules.AnyOf(rules.Flag("IsPublic"), rules.OrgRoleAtLeast("OrganizationID", access.RoleTeacher))
	for _, caller := range []access.Caller{orgRuleAnonymous, orgRuleMember, orgRuleOther} {
		assertRuleReads(t, db, publicOrTeachers, caller, "A public")
	}
	for _, caller := range []access.Caller{orgRuleTeacher, orgRuleManager} {
		assertRuleReads(t, db, publicOrTeachers, caller, "A private", "A public")
	}
	assertRuleReads(t, db, publicOrTeachers, orgRuleAdmin, "A private", "A public", "no organization")

	// A rule that adds no condition for the caller admits every row.
	assertRuleReads(t, db, rules.AnyOf(rules.AnyMember(), rules.Flag("IsPublic")), orgRuleMember, "A private", "A public", "no organization")
	assertRuleReads(t, db, rules.AnyOf(rules.AnyMember(), rules.Flag("IsPublic")), orgRuleAnonymous, "A public")
}

func TestAllOfRule_AdmitsTheRowsEveryOneOfItsRulesAdmits(t *testing.T) {
	db := newOrgRuleDB(t)
	useAsGlobalDB(t, db)
	loggedInReaders := rules.AllOf(rules.AnyMember(),
		rules.AnyOf(rules.Flag("IsPublic"), rules.OrgRoleAtLeast("OrganizationID", access.RoleTeacher)))
	assert.False(t, loggedInReaders.AdmitsAnonymous())
	assertRuleReads(t, db, loggedInReaders, orgRuleAnonymous)
	for _, caller := range []access.Caller{orgRuleMember, orgRuleOther} {
		assertRuleReads(t, db, loggedInReaders, caller, "A public")
	}
	for _, caller := range []access.Caller{orgRuleTeacher, orgRuleManager} {
		assertRuleReads(t, db, loggedInReaders, caller, "A private", "A public")
	}
	assertRuleReads(t, db, loggedInReaders, orgRuleAdmin, "A private", "A public", "no organization")
}

func TestNotRule_AdmitsTheRowsItsRuleRefuses(t *testing.T) {
	db := newOrgRuleDB(t)
	useAsGlobalDB(t, db)
	private := rules.Not(rules.Flag("IsPublic"))
	for _, caller := range []access.Caller{orgRuleAnonymous, orgRuleMember, orgRuleTeacher} {
		assertRuleReads(t, db, private, caller, "A private", "no organization")
	}
	assertRuleReads(t, db, private, orgRuleAdmin, "A private", "A public", "no organization")

	// A row of no organization is outside every organization, NULL in SQL.
	outsideTheirOrganizations := rules.Not(rules.OrgRoleAtLeast("OrganizationID", access.RoleTeacher))
	assertRuleReads(t, db, outsideTheirOrganizations, orgRuleTeacher, "no organization")
	assertRuleReads(t, db, outsideTheirOrganizations, orgRuleOther, "A private", "A public", "no organization")
	assertRuleReads(t, db, rules.Not(rules.AnyMember()), orgRuleMember)
}

// A caller that holds its own database, a transaction included, has the
// rules read it rather than sqldb.DB.
func TestAdmitsIn_ReadsTheGivenDatabase(t *testing.T) {
	db := newOrgRuleDB(t)
	useAsGlobalDB(t, nil)
	var notes []OrgRuleNote
	require.NoError(t, db.Order("label").Find(&notes).Error) // A private, A public, no organization
	rows := []any{&notes[0], &notes[1], &notes[2]}
	readers := rules.AllOf(rules.AnyMember(), rules.AnyOf(rules.Flag("IsPublic"), rules.OrgRoleAtLeast("OrganizationID", access.RoleTeacher)))

	allowed, err := access.AdmitsIn(db, readers, orgRuleTeacher, rows)
	require.NoError(t, err)
	assert.Equal(t, []bool{true, true, false}, allowed)

	allowed, err = access.AdmitsIn(db, rules.Not(rules.OrgRoleAtLeast("OrganizationID", access.RoleTeacher)), orgRuleOther, rows)
	require.NoError(t, err)
	assert.Equal(t, []bool{true, true, true}, allowed)
}

// A combined rule's conditions stay inside one group: they AND with the
// query's other conditions, never OR with them.
func TestCombinedRules_ScopeKeepsTheQuerysOtherConditions(t *testing.T) {
	db := newOrgRuleDB(t)
	useAsGlobalDB(t, db)
	teachers := rules.OrgRoleAtLeast("OrganizationID", access.RoleTeacher)
	for name, rule := range map[string]access.Rule{
		"any of one": rules.AnyOf(rules.Flag("IsPublic")),
		"any of two": rules.AnyOf(rules.Flag("IsPublic"), teachers),
		"not":        rules.Not(rules.Flag("IsPublic")),
		"all of":     rules.AllOf(rules.AnyMember(), rules.AnyOf(rules.Flag("IsPublic"), teachers)),
		"not any of": rules.Not(rules.AnyOf(rules.Flag("IsPublic"), teachers)),
		"any of all": rules.AnyOf(rules.AllOf(rules.Flag("IsPublic"), teachers)),
	} {
		var labels []string
		query := db.Model(&OrgRuleNote{}).Where("label = ?", "no organization")
		require.NoError(t, access.ScopeFor(rule, query, orgRuleTeacher).Pluck("label", &labels).Error)
		assert.Subset(t, []string{"no organization"}, labels, name)
	}
}

// switchGate holds administrators too, as a platform switch does.
type switchGate struct{ access.Rule }

func (switchGate) AdministratorsPassIn(*gorm.DB) (bool, error) { return false, nil }

// A gate under Not would admit administrators, and one of AnyOf's rules
// would release them: such a rule is refused when it is built.
func TestAdministratorGate_UnderNotOrAnyOf_RefusedWhenBuilt(t *testing.T) {
	gate := switchGate{Rule: rules.AnyMember()}
	assert.Panics(t, func() { rules.Not(gate) })
	assert.Panics(t, func() { rules.AnyOf(gate, rules.AnyMember()) })
	assert.Panics(t, func() { rules.AnyOf(rules.AllOf(rules.AnyMember(), gate)) })
	assert.NotPanics(t, func() { rules.AllOf(rules.AnyMember(), gate) })
}
