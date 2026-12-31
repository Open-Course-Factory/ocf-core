package entityManagement_tests

import (
	"net/http"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// withNoteMembership gives ReadRuleNote a MembershipConfig on top of its
// declared Access, with user-M a member of row.
func withNoteMembership(t *testing.T, db *gorm.DB, row ReadRuleNote) {
	t.Helper()
	ems.GlobalEntityRegistrationService.RegisterMembershipConfig("ReadRuleNote", &entityManagementInterfaces.MembershipConfig{
		MemberTable: "note_members", EntityIDColumn: "read_rule_note_id", UserIDColumn: "user_id", IsActiveColumn: "is_active",
	})
	require.NoError(t, db.Exec(`CREATE TABLE note_members (read_rule_note_id TEXT, user_id TEXT, is_active BOOLEAN, deleted_at DATETIME)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO note_members (read_rule_note_id, user_id, is_active) VALUES (?, 'user-M', true)`, row.ID).Error)
}

// noteOwnedByAWithMemberM is a row owned by user-A, under an owner Read rule,
// of which user-M is a member through the MembershipConfig.
func noteOwnedByAWithMemberM(t *testing.T) (*gorm.DB, ReadRuleNote) {
	t.Helper()
	db := registerReadRuleNote(t, rules.Owner("AuthorID"))
	row := seedReadRuleNote(t, db, "user-A", "A one")
	withNoteMembership(t, db, row)
	return db, row
}

func TestDeclaredReadRule_WithMembershipConfig_OwnerWhoIsNoMemberIsNotNarrowed(t *testing.T) {
	db, row := noteOwnedByAWithMemberM(t)
	owner := readRuleNoteRouter(db, "user-A", "member")

	assert.Equal(t, []string{"A one"}, listReadRuleNoteLabels(t, owner))
	assert.Equal(t, http.StatusOK, doArrayGET(owner, "/api/v1/read-rule-notes/"+row.ID.String()).Code)
}

func TestDeclaredReadRule_WithMembershipConfig_MemberTheRuleRefusesIsNotWidened(t *testing.T) {
	db, row := noteOwnedByAWithMemberM(t)
	member := readRuleNoteRouter(db, "user-M", "member")

	assert.Empty(t, listReadRuleNoteLabels(t, member))
	assert.Equal(t, http.StatusNotFound, doArrayGET(member, "/api/v1/read-rule-notes/"+row.ID.String()).Code)
}

// registerNoteWithMembership registers ReadRuleNote declaring both Access and
// membership, on a registry of its own.
func registerNoteWithMembership(t *testing.T, declared access.EntityAccess, membership entityManagementInterfaces.MembershipConfig) {
	t.Helper()
	t.Cleanup(access.RouteRegistry.Reset)
	reg := ruleNoteRegistration(declared, readRuleNoteOutput)
	reg.MembershipConfig = &membership
	ems.RegisterTypedEntity(ems.NewEntityRegistrationService(), "ReadRuleNote", reg)
}

var noteMembers = entityManagementInterfaces.MembershipConfig{MemberTable: "note_members"}

func TestRegisterTypedEntity_AccessAndMembershipConfigWithoutReadRule_RefusesToBoot(t *testing.T) {
	assert.PanicsWithValue(t,
		`entity "ReadRuleNote" declares Access and a MembershipConfig but no Read rule: Access replaces membership in the read scope, declare who reads in Read`,
		func() {
			registerNoteWithMembership(t, access.EntityAccess{Write: rules.Owner("AuthorID")}, noteMembers)
		})
}

func TestRegisterTypedEntity_AccessWithReadRuleAndMembershipConfig_Boots(t *testing.T) {
	assert.NotPanics(t, func() {
		registerNoteWithMembership(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")}, noteMembers)
	})
}

func TestRegisterTypedEntity_AccessAndAMembershipFieldOnlyReadsUse_RefusesToBoot(t *testing.T) {
	readsOnly := func(db *gorm.DB, userID, table string) (string, []any) { return "1 = 1", nil }
	for name, membership := range map[string]entityManagementInterfaces.MembershipConfig{
		"ReadableAlso":       {MemberTable: "note_members", ReadableAlso: readsOnly},
		"MemberRowsReadable": {MemberTable: "note_members", MemberRowsReadable: readsOnly},
		"OrgAccessEnabled":   {MemberTable: "note_members", OrgAccessEnabled: true},
		"ManagerRoles":       {MemberTable: "note_members", ManagerRoles: []string{"manager"}},
		"OrgIDViaParent":     {MemberTable: "note_members", OrgIDViaParent: &entityManagementInterfaces.OrgIDViaParent{}},
	} {
		assert.PanicsWithValue(t,
			`entity "ReadRuleNote" declares Access and a MembershipConfig that sets `+name+`: only the membership read scope reads it, and Access replaces that scope, so its Read rule must say it`,
			func() { registerNoteWithMembership(t, access.EntityAccess{Read: rules.AnyMember()}, membership) }, name)
	}
}
