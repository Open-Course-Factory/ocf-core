package organizations_tests

import (
	"errors"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/mocks"
	sqldb "soli/formations/src/db"
	entityErrors "soli/formations/src/entityManagement/errors"
	groupHooks "soli/formations/src/groups/hooks"
	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/organizations/dto"
	"soli/formations/src/organizations/models"
	"soli/formations/src/organizations/services"
	testTools "soli/formations/tests/testTools"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// importDB is the offboarding database with the Casbin mock installed, able to
// store the classes an import creates.
func importDB(t *testing.T) (*gorm.DB, *mocks.MockEnforcer) {
	t.Helper()
	enforcer := installMockEnforcer(t)
	db := newOffboardingDB(t)
	// SQLite cannot bind the jsonb Metadata map that a created class carries.
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:omit_metadata", func(tx *gorm.DB) {
		tx.Statement.Omits = append(tx.Statement.Omits, "Metadata")
	}))
	return db, enforcer
}

// importOneLearnerAndTwoClasses runs importerID's import of one new account and
// two classes; the fake identity is returned to tell which accounts it created.
func importOneLearnerAndTwoClasses(t *testing.T, db *gorm.DB, orgID uuid.UUID, importerID string, dryRun bool) (*fakeIdentity, *dto.ImportOrganizationDataResponse, error) {
	t.Helper()
	identity := newFakeIdentity()
	resp, err := services.NewImportService(db, identity, newOffboardingService(db, identity), newDeletionService(db, identity)).ImportOrganizationData(orgID, importerID,
		usersCSV(t, "new@example.com,Grace,Hopper,member\n"),
		csvFile(t, "groups", "group_name,display_name\nclass-a,Class A\nclass-b,Class B\n"),
		nil, dryRun, false, "", true)
	return identity, resp, err
}

func classCount(t *testing.T, db *gorm.DB, orgID uuid.UUID) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&groupModels.ClassGroup{}).Where("organization_id = ?", orgID).Count(&n).Error)
	return n
}

func orgMemberCount(t *testing.T, db *gorm.DB, orgID uuid.UUID) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&models.OrganizationMember{}).Where("organization_id = ?", orgID).Count(&n).Error)
	return n
}

func makePersonal(t *testing.T, db *gorm.DB, orgID uuid.UUID) {
	t.Helper()
	require.NoError(t, db.Model(&models.Organization{}).Where("id = ?", orgID).
		Update("organization_type", models.OrgTypePersonal).Error)
}

// requireRefusedWhole holds a refused import to nothing written: no class, no
// account, no membership beyond the owner's.
func requireRefusedWhole(t *testing.T, db *gorm.DB, orgID uuid.UUID, identity *fakeIdentity, resp *dto.ImportOrganizationDataResponse, err error) {
	t.Helper()
	require.Error(t, err)
	require.Len(t, resp.Errors, 1)
	assert.Equal(t, "groups", resp.Errors[0].File)
	assert.Zero(t, classCount(t, db, orgID))
	assert.Empty(t, identity.created, "no account is created")
	assert.Equal(t, int64(1), orgMemberCount(t, db, orgID), "nobody joins but the owner")
}

// #725: the import wrote its classes directly, past the class create path's
// CanRunClassrooms, so an organization refused classrooms got them anyway.
func TestCsvImport_OrganizationWithoutClassrooms_IsRefusedWhole(t *testing.T) {
	db, _ := importDB(t)
	orgID := seedTeamOrg(t, db, "owner-1", nil)

	identity, resp, err := importOneLearnerAndTwoClasses(t, db, orgID, "owner-1", false)

	requireRefusedWhole(t, db, orgID, identity, resp, err)
	assert.Contains(t, resp.Errors[0].Message, "no active subscription plan allows managing groups")
}

// A dry run previews the same refusal.
func TestCsvImport_DryRun_OrganizationWithoutClassrooms_IsRefused(t *testing.T) {
	db, _ := importDB(t)
	orgID := seedTeamOrg(t, db, "owner-1", nil)

	identity, resp, err := importOneLearnerAndTwoClasses(t, db, orgID, "owner-1", true)

	requireRefusedWhole(t, db, orgID, identity, resp, err)
}

func TestCsvImport_OrganizationWithClassrooms_CreatesTheClasses(t *testing.T) {
	db, _ := importDB(t)
	orgID := seedTeamOrg(t, db, "owner-1", nil)
	testTools.GrantOrgClassrooms(t, db, orgID)

	identity, resp, err := importOneLearnerAndTwoClasses(t, db, orgID, "owner-1", false)

	require.NoError(t, err, "errors=%+v", resp.Errors)
	assert.Equal(t, int64(2), classCount(t, db, orgID))
	assert.Len(t, identity.created, 1)
}

// A platform administrator is not asked for a plan, as on the class create hook.
func TestCsvImport_Administrator_CreatesClassesWithoutClassrooms(t *testing.T) {
	db, enforcer := importDB(t)
	enforcer.GetRolesForUserFunc = adminRoleFor("admin-1")
	orgID := seedTeamOrg(t, db, "owner-1", nil)

	_, resp, err := importOneLearnerAndTwoClasses(t, db, orgID, "admin-1", false)

	require.NoError(t, err, "errors=%+v", resp.Errors)
	assert.Equal(t, int64(2), classCount(t, db, orgID))
}

// A personal organization holds no class, whoever imports: the hook calls it
// structural, not a privilege.
func TestCsvImport_Administrator_PersonalOrganization_IsRefusedWhole(t *testing.T) {
	db, enforcer := importDB(t)
	enforcer.GetRolesForUserFunc = adminRoleFor("admin-1")
	orgID := seedTeamOrg(t, db, "owner-1", nil)
	makePersonal(t, db, orgID)

	identity, resp, err := importOneLearnerAndTwoClasses(t, db, orgID, "admin-1", false)

	requireRefusedWhole(t, db, orgID, identity, resp, err)
	assert.Contains(t, resp.Errors[0].Message, "a personal organization cannot hold groups")
}

// The import and the class create rule word one refusal the same way
// (ClassCreationRefusal): two copies of the sentences would drift.
func TestCsvImport_Refusal_SaysWhatTheClassCreateRuleSays(t *testing.T) {
	db, _ := importDB(t)
	previous := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = previous })
	orgID := seedTeamOrg(t, db, "owner-1", nil)

	_, resp, _ := importOneLearnerAndTwoClasses(t, db, orgID, "owner-1", false)
	hookErr := groupHooks.ClassCreators.(access.Refusal).RefusalFor(access.Caller{UserID: "owner-1"},
		&groupModels.ClassGroup{Name: "class-c", DisplayName: "Class C", OrganizationID: &orgID})

	entityErr, ok := errors.AsType[*entityErrors.EntityError](hookErr)
	require.True(t, ok, "the rule refuses with an entity error, got %v", hookErr)
	require.Len(t, resp.Errors, 1)
	assert.Equal(t, "Classes cannot be imported: "+entityErr.Message, resp.Errors[0].Message)
}
