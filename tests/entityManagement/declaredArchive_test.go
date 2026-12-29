package entityManagement_tests

import (
	"encoding/json"
	"net/http"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	"soli/formations/src/entityManagement/swagger"

	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type ArchivableRuleNote struct {
	entityManagementModels.BaseModel
	entityManagementModels.Archivable
	AuthorID string `json:"author_id"`
	Label    string `json:"label"`
}

type archivableRuleNoteDto struct {
	access.WithPermissions
	ID    string `json:"id"`
	Label string `json:"label"`
}

// registerArchivableRuleNote registers an archivable entity with the given
// Access and wires everything production wires: rule hooks and Layer 2.
func registerArchivableRuleNote(t *testing.T, declared access.EntityAccess) (*gorm.DB, string) {
	t.Helper()
	prevRegistry, prevEnforcer := ems.GlobalEntityRegistrationService, casdoor.Enforcer
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	casdoor.Enforcer = authMocks.NewMockEnforcer()
	access.RouteRegistry.Reset()
	hooks.GlobalHookRegistry.ClearAllHooks()
	hooks.GlobalHookRegistry.DisableAllHooks(false)
	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService, casdoor.Enforcer = prevRegistry, prevEnforcer
		hooks.GlobalHookRegistry.ClearAllHooks()
		access.RouteRegistry.Reset()
		access.ResetEnforcers()
	})
	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, "ArchivableRuleNote",
		entityManagementInterfaces.TypedEntityRegistration[ArchivableRuleNote, archivableRuleNoteDto, archivableRuleNoteDto, archivableRuleNoteDto]{
			Converters: entityManagementInterfaces.TypedEntityConverters[ArchivableRuleNote, archivableRuleNoteDto, archivableRuleNoteDto, archivableRuleNoteDto]{
				ModelToDto: func(e *ArchivableRuleNote) (archivableRuleNoteDto, error) {
					return archivableRuleNoteDto{ID: e.ID.String(), Label: e.Label}, nil
				},
				DtoToModel: func(d archivableRuleNoteDto) *ArchivableRuleNote { return &ArchivableRuleNote{Label: d.Label} },
			},
			Access:     &declared,
			Archivable: true,
		})
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ArchivableRuleNote{}))
	ems.RegisterOwnershipHooks(db)
	access.RegisterBuiltinEnforcers(access.NewGormEntityLoader(db), nil)
	return db, "/api/v1" + ems.ResourceBasePath("ArchivableRuleNote")
}

// archiveEngine mounts the generated routes as production does: Layer 2 on
// the group, the CRUD and action routes inside it.
func archiveEngine(db *gorm.DB, userID string, roles ...string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(injectIdentity(userID, roles))
	group := engine.Group("/api/v1")
	group.Use(access.Layer2Enforcement())
	loggedIn := func(c *gin.Context) { c.Next() }
	swagger.NewSwaggerRouteGenerator(db).RegisterDocumentedRoutes(group, loggedIn, loggedIn)
	return engine
}

func seedArchivableRuleNote(t *testing.T, db *gorm.DB, owner string) ArchivableRuleNote {
	t.Helper()
	note := ArchivableRuleNote{BaseModel: entityManagementModels.BaseModel{OwnerIDs: pq.StringArray{owner}}, AuthorID: owner, Label: owner}
	require.NoError(t, db.Create(&note).Error)
	return note
}

func isArchived(t *testing.T, db *gorm.DB, note ArchivableRuleNote) bool {
	t.Helper()
	var got ArchivableRuleNote
	require.NoError(t, db.First(&got, "id = ?", note.ID).Error)
	return got.ArchivedAt != nil
}

// Archive follows the update rule through the same rule hook as PATCH: an
// array owner may archive their row.
func TestDeclaredArchive_ArrayOwnerUpdateRule_OwnerArchivesOwnRow(t *testing.T) {
	db, base := registerArchivableRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("OwnerIDs")})
	mine := seedArchivableRuleNote(t, db, "user-A")

	w := sendRuleNote(archiveEngine(db, "user-A", "member"), "POST", base+"/"+mine.ID.String()+"/archive", "")

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.True(t, isArchived(t, db, mine))
}

// A custom update rule refuses archive to whoever it refuses PATCH, whatever
// its description: Layer 2 has no enforcer for an unknown type.
func TestDeclaredArchive_CustomUpdateRule_NonOwnerCannotArchive(t *testing.T) {
	custom := describedAs{Rule: rules.Owner("AuthorID"), description: access.AccessRule{Type: "org_flag", Description: "custom"}}
	db, base := registerArchivableRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: custom})
	theirs := seedArchivableRuleNote(t, db, "user-B")

	attacker := archiveEngine(db, "user-A", "member")

	w := sendRuleNote(attacker, "POST", base+"/"+theirs.ID.String()+"/archive", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.False(t, isArchived(t, db, theirs))

	require.Equal(t, http.StatusOK, sendRuleNote(archiveEngine(db, "admin-1", "administrator"), "POST", base+"/"+theirs.ID.String()+"/archive", "").Code)
	w = sendRuleNote(attacker, "POST", base+"/"+theirs.ID.String()+"/unarchive", "")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.True(t, isArchived(t, db, theirs))
}

// Archiving a row already archived changes nothing. When no Before hook
// refuses the caller (here every member may update), it must still not hand
// the row to a caller outside the read rule.
func TestDeclaredArchive_RowOutsideTheReadRule_Returns404(t *testing.T) {
	db, base := registerArchivableRuleNote(t, access.EntityAccess{Read: rules.Owner("AuthorID"), Update: rules.AnyMember(), Delete: rules.Owner("AuthorID")})
	theirs := seedArchivableRuleNote(t, db, "user-B")
	require.Equal(t, http.StatusOK, sendRuleNote(archiveEngine(db, "user-B", "member"), "POST", base+"/"+theirs.ID.String()+"/archive", "").Code)

	w := sendRuleNote(archiveEngine(db, "user-A", "member"), "POST", base+"/"+theirs.ID.String()+"/archive", "")

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.NotContains(t, w.Body.String(), "user-B")
}

func TestDeclaredArchive_Response_TellsTheRowsPermissions(t *testing.T) {
	db, base := registerArchivableRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Update: rules.Owner("AuthorID"), Delete: rules.AdminOnly()})
	mine := seedArchivableRuleNote(t, db, "user-A")

	w := sendRuleNote(archiveEngine(db, "user-A", "member"), "POST", base+"/"+mine.ID.String()+"/archive", "")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var archived archivableRuleNoteDto
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &archived))
	assert.Equal(t, access.RowPermissions{Update: true, Delete: false}, archived.Permissions)
}
