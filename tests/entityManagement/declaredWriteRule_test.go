package entityManagement_tests

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	controller "soli/formations/src/entityManagement/routes"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type ruleNoteInput struct {
	AuthorID string `json:"author_id" mapstructure:"author_id"`
	Label    string `json:"label" mapstructure:"label"`
}

type ruleNoteEdit struct {
	Label *string `json:"label"`
}

// registerWriteRuleNote registers ReadRuleNote with the given Access and wires
// its generated hooks the way main.go does, with hooks enabled.
func registerWriteRuleNote(t *testing.T, declared access.EntityAccess) *gorm.DB {
	t.Helper()
	prev := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry.ClearAllHooks()
	hooks.GlobalHookRegistry.DisableAllHooks(false)
	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService = prev
		hooks.GlobalHookRegistry.ClearAllHooks()
		access.RouteRegistry.Reset()
	})

	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, "ReadRuleNote",
		entityManagementInterfaces.TypedEntityRegistration[ReadRuleNote, ruleNoteInput, ruleNoteEdit, readRuleNoteDto]{
			Converters: entityManagementInterfaces.TypedEntityConverters[ReadRuleNote, ruleNoteInput, ruleNoteEdit, readRuleNoteDto]{
				ModelToDto: func(e *ReadRuleNote) (readRuleNoteDto, error) {
					return readRuleNoteDto{ID: e.ID.String(), Label: e.Label}, nil
				},
				DtoToModel: func(in ruleNoteInput) *ReadRuleNote { return &ReadRuleNote{AuthorID: in.AuthorID, Label: in.Label} },
				DtoToMap: func(in ruleNoteEdit) map[string]any {
					updates := map[string]any{}
					if in.Label != nil {
						updates["label"] = *in.Label
					}
					return updates
				},
			},
			Access: &declared,
		})

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ReadRuleNote{}))
	ems.RegisterOwnershipHooks(db)
	return db
}

func writeRuleNoteRouter(db *gorm.DB, userID string, roles ...string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	gc := controller.NewGenericController(db, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if userID != "" {
			c.Set("userId", userID)
		}
		c.Set("userRoles", roles)
	})
	r.POST("/api/v1/read-rule-notes", gc.AddEntity)
	r.PATCH("/api/v1/read-rule-notes/:id", gc.EditEntity)
	r.DELETE("/api/v1/read-rule-notes/:id", func(c *gin.Context) { gc.DeleteEntity(c, true) })
	return r
}

func sendRuleNote(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func reloadRuleNote(t *testing.T, db *gorm.DB, note ReadRuleNote) (ReadRuleNote, bool) {
	t.Helper()
	var got ReadRuleNote
	err := db.Unscoped().First(&got, "id = ?", note.ID).Error
	return got, err == nil && got.DeletedAt.Time.IsZero()
}

func TestDeclaredWriteRule_PatchOtherUsersRow_Returns403AndKeepsRow(t *testing.T) {
	db := registerWriteRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")})
	theirs := seedReadRuleNote(t, db, "user-B", "B one")

	w := sendRuleNote(writeRuleNoteRouter(db, "user-A", "member"), "PATCH", "/api/v1/read-rule-notes/"+theirs.ID.String(), `{"label":"hijacked"}`)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	got, _ := reloadRuleNote(t, db, theirs)
	assert.Equal(t, "B one", got.Label)
}

func TestDeclaredWriteRule_DeleteOtherUsersRow_Returns403AndKeepsRow(t *testing.T) {
	db := registerWriteRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("OwnerIDs")})
	theirs := seedReadRuleNote(t, db, "user-B", "B one")

	w := sendRuleNote(writeRuleNoteRouter(db, "user-A", "member"), "DELETE", "/api/v1/read-rule-notes/"+theirs.ID.String(), "")

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	_, kept := reloadRuleNote(t, db, theirs)
	assert.True(t, kept)
}

func TestDeclaredWriteRule_AnonymousPatchOfAnOwnerlessRow_Returns403(t *testing.T) {
	db := registerWriteRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")})
	ownerless := seedReadRuleNote(t, db, "", "nobody's")

	w := sendRuleNote(writeRuleNoteRouter(db, ""), "PATCH", "/api/v1/read-rule-notes/"+ownerless.ID.String(), `{"label":"hijacked"}`)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	got, _ := reloadRuleNote(t, db, ownerless)
	assert.Equal(t, "nobody's", got.Label)
}

func TestDeclaredWriteRule_OwnerAndAdministrator_MayPatchAndDelete(t *testing.T) {
	db := registerWriteRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")})
	mine := seedReadRuleNote(t, db, "user-A", "A one")
	theirs := seedReadRuleNote(t, db, "user-B", "B one")

	owner := writeRuleNoteRouter(db, "user-A", "member")
	assert.Equal(t, http.StatusNoContent, sendRuleNote(owner, "PATCH", "/api/v1/read-rule-notes/"+mine.ID.String(), `{"label":"edited"}`).Code)
	got, _ := reloadRuleNote(t, db, mine)
	assert.Equal(t, "edited", got.Label)

	admin := writeRuleNoteRouter(db, "admin-1", "administrator")
	assert.Equal(t, http.StatusNoContent, sendRuleNote(admin, "DELETE", "/api/v1/read-rule-notes/"+theirs.ID.String(), "").Code)
	_, kept := reloadRuleNote(t, db, theirs)
	assert.False(t, kept)
}

func createdRuleNoteAuthor(t *testing.T, db *gorm.DB, r *gin.Engine, body string) string {
	t.Helper()
	w := sendRuleNote(r, "POST", "/api/v1/read-rule-notes", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created ReadRuleNote
	require.NoError(t, db.Last(&created).Error)
	return created.AuthorID
}

func TestDeclaredWriteRule_MemberCreateNamingAnotherOwner_IsStampedWithTheCaller(t *testing.T) {
	db := registerWriteRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")})

	author := createdRuleNoteAuthor(t, db, writeRuleNoteRouter(db, "user-A", "member"), `{"author_id":"user-B","label":"forged"}`)

	assert.Equal(t, "user-A", author)
}

func TestDeclaredWriteRule_AdministratorCreate_KeepsANamedOwnerAndDefaultsToSelf(t *testing.T) {
	db := registerWriteRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")})
	admin := writeRuleNoteRouter(db, "admin-1", "administrator")

	assert.Equal(t, "user-B", createdRuleNoteAuthor(t, db, admin, `{"author_id":"user-B","label":"for B"}`))
	assert.Equal(t, "admin-1", createdRuleNoteAuthor(t, db, admin, `{"label":"for me"}`))
}
