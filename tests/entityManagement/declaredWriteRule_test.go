package entityManagement_tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/entityManagement/swagger"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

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
	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")}, readRuleNoteOutput)
	theirs := seedReadRuleNote(t, db, "user-B", "B one")

	w := sendRuleNote(readRuleNoteRouter(db, "user-A", "member"), "PATCH", "/api/v1/read-rule-notes/"+theirs.ID.String(), `{"label":"hijacked"}`)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	got, _ := reloadRuleNote(t, db, theirs)
	assert.Equal(t, "B one", got.Label)
}

func TestDeclaredWriteRule_DeleteOtherUsersRow_Returns403AndKeepsRow(t *testing.T) {
	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("OwnerIDs")}, readRuleNoteOutput)
	theirs := seedReadRuleNote(t, db, "user-B", "B one")

	w := sendRuleNote(readRuleNoteRouter(db, "user-A", "member"), "DELETE", "/api/v1/read-rule-notes/"+theirs.ID.String(), "")

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	_, kept := reloadRuleNote(t, db, theirs)
	assert.True(t, kept)
}

func TestDeclaredWriteRule_AnonymousPatchOfAnOwnerlessRow_Returns403(t *testing.T) {
	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")}, readRuleNoteOutput)
	ownerless := seedReadRuleNote(t, db, "", "nobody's")

	w := sendRuleNote(readRuleNoteRouter(db, ""), "PATCH", "/api/v1/read-rule-notes/"+ownerless.ID.String(), `{"label":"hijacked"}`)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	got, _ := reloadRuleNote(t, db, ownerless)
	assert.Equal(t, "nobody's", got.Label)
}

func TestDeclaredWriteRule_OwnerAndAdministrator_MayPatchAndDelete(t *testing.T) {
	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")}, readRuleNoteOutput)
	mine := seedReadRuleNote(t, db, "user-A", "A one")
	theirs := seedReadRuleNote(t, db, "user-B", "B one")

	owner := readRuleNoteRouter(db, "user-A", "member")
	assert.Equal(t, http.StatusNoContent, sendRuleNote(owner, "PATCH", "/api/v1/read-rule-notes/"+mine.ID.String(), `{"label":"edited"}`).Code)
	got, _ := reloadRuleNote(t, db, mine)
	assert.Equal(t, "edited", got.Label)

	admin := readRuleNoteRouter(db, "admin-1", "administrator")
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
	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")}, readRuleNoteOutput)

	author := createdRuleNoteAuthor(t, db, readRuleNoteRouter(db, "user-A", "member"), `{"author_id":"user-B","label":"forged"}`)

	assert.Equal(t, "user-A", author)
}

func TestDeclaredWriteRule_AdministratorCreate_KeepsANamedOwnerAndDefaultsToSelf(t *testing.T) {
	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")}, readRuleNoteOutput)
	admin := readRuleNoteRouter(db, "admin-1", "administrator")

	assert.Equal(t, "user-B", createdRuleNoteAuthor(t, db, admin, `{"author_id":"user-B","label":"for B"}`))
	assert.Equal(t, "admin-1", createdRuleNoteAuthor(t, db, admin, `{"label":"for me"}`))
}

// describedAs keeps a rule's behaviour but states it as another AccessRule.
type describedAs struct {
	access.Rule
	description access.AccessRule
}

func (d describedAs) Describe() access.AccessRule { return d.description }

// Whether a write gets its rule hook depends on what the rule does, not on
// how it describes itself: an owner rule stated as "public" still guards.
func TestDeclaredWriteRule_NarrowingRuleDescribedAsPublic_StillRefusesOtherUsers(t *testing.T) {
	custom := describedAs{Rule: rules.Owner("AuthorID"), description: access.AccessRule{Type: access.Public, Description: "custom"}}
	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: custom}, readRuleNoteOutput)
	theirs := seedReadRuleNote(t, db, "user-B", "B one")
	attacker := readRuleNoteRouter(db, "user-A", "member")

	assert.Equal(t, http.StatusForbidden, sendRuleNote(attacker, "PATCH", "/api/v1/read-rule-notes/"+theirs.ID.String(), `{"label":"hijacked"}`).Code)
	assert.Equal(t, http.StatusForbidden, sendRuleNote(attacker, "DELETE", "/api/v1/read-rule-notes/"+theirs.ID.String(), "").Code)
	got, kept := reloadRuleNote(t, db, theirs)
	assert.True(t, kept)
	assert.Equal(t, "B one", got.Label)
}

type ruleNoteWithPermissions struct {
	access.WithPermissions
	Label string `json:"label"`
}

func registerRuleNoteWithPermissions(t *testing.T, declared access.EntityAccess) *gorm.DB {
	t.Helper()
	return registerRuleNote(t, declared, func(e *ReadRuleNote) ruleNoteWithPermissions {
		return ruleNoteWithPermissions{Label: e.Label}
	})
}

func listedPermissions(t *testing.T, db *gorm.DB, path, userID string, roles ...string) map[string]access.RowPermissions {
	t.Helper()
	w := doArrayGET(readRuleNoteRouter(db, userID, roles...), path)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data []ruleNoteWithPermissions `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	byLabel := map[string]access.RowPermissions{}
	for _, note := range page.Data {
		byLabel[note.Label] = note.Permissions
	}
	return byLabel
}

func TestRowPermissions_List_TellEachRowsUpdateAndDeleteFromTheRules(t *testing.T) {
	db := registerRuleNoteWithPermissions(t, access.EntityAccess{Read: rules.AnyMember(), Update: rules.Owner("AuthorID"), Delete: rules.AdminOnly()})
	seedReadRuleNote(t, db, "user-A", "A one")
	seedReadRuleNote(t, db, "user-B", "B one")

	assert.Equal(t, map[string]access.RowPermissions{
		"A one": {Update: true, Delete: false},
		"B one": {Update: false, Delete: false},
	}, listedPermissions(t, db, "/api/v1/read-rule-notes", "user-A", "member"))
}

func TestRowPermissions_GetById_TellsTheRowsPermissions(t *testing.T) {
	db := registerRuleNoteWithPermissions(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")})
	mine := seedReadRuleNote(t, db, "user-A", "A one")
	theirs := seedReadRuleNote(t, db, "user-B", "B one")
	r := readRuleNoteRouter(db, "user-A", "member")

	for note, want := range map[string]access.RowPermissions{
		mine.ID.String():   {Update: true, Delete: true},
		theirs.ID.String(): {},
	} {
		w := doArrayGET(r, "/api/v1/read-rule-notes/"+note)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var got ruleNoteWithPermissions
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		assert.Equal(t, want, got.Permissions, note)
	}
}

func TestRowPermissions_OutputSchema_DocumentsThePermissionsField(t *testing.T) {
	registerRuleNoteWithPermissions(t, access.EntityAccess{Read: rules.AnyMember()})
	ems.GlobalEntityRegistrationService.RegisterSwaggerConfig("ReadRuleNote", &entityManagementInterfaces.EntitySwaggerConfig{Tag: "read-rule-notes"})

	schemas := swagger.NewDocumentationGenerator().GenerateOpenAPISpec()["components"].(map[string]any)["schemas"].(map[string]any)
	properties := schemas["ReadRuleNoteOutput"].(map[string]any)["properties"].(map[string]any)

	assert.Contains(t, properties, "permissions")
	assert.NotContains(t, properties, "WithPermissions")
}

// countingRule admits every member and counts its Allows calls.
type countingRule struct{ calls *int }

func (countingRule) AdmitsMembers() bool                        { return true }
func (countingRule) AdmitsAnonymous() bool                      { return false }
func (countingRule) Describe() access.AccessRule                { return access.AccessRule{Type: access.Public} }
func (countingRule) Scope(q *gorm.DB, _ access.Caller) *gorm.DB { return q }
func (r countingRule) Allows(_ access.Caller, rows []any) ([]bool, error) {
	*r.calls++
	return make([]bool, len(rows)), nil
}

func TestRowPermissions_List_AsksEachRuleOncePerPage(t *testing.T) {
	updates, deletes := 0, 0
	db := registerRuleNoteWithPermissions(t, access.EntityAccess{
		Read: rules.AnyMember(), Update: countingRule{&updates}, Delete: countingRule{&deletes},
	})
	for _, label := range []string{"one", "two", "three"} {
		seedReadRuleNote(t, db, "user-A", label)
	}

	assert.Len(t, listedPermissions(t, db, "/api/v1/read-rule-notes", "user-A", "member"), 3)
	assert.Equal(t, 1, updates)
	assert.Equal(t, 1, deletes)
}

func TestRowPermissions_CreateResponse_TellsTheNewRowsPermissions(t *testing.T) {
	db := registerRuleNoteWithPermissions(t, access.EntityAccess{Read: rules.AnyMember(), Create: rules.AnyMember(), Update: rules.Owner("AuthorID"), Delete: rules.AdminOnly()})

	w := sendRuleNote(readRuleNoteRouter(db, "user-A", "member"), "POST", "/api/v1/read-rule-notes", `{"author_id":"user-A","label":"mine"}`)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created ruleNoteWithPermissions
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	assert.Equal(t, access.RowPermissions{Update: true, Delete: false}, created.Permissions)
}
