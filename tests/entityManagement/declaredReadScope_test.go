package entityManagement_tests

import (
	"encoding/json"
	"net/http"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	controller "soli/formations/src/entityManagement/routes"

	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// ReadRuleNote is read through a declared Access rule rather than an
// OwnershipConfig: its owner is either the BaseModel.OwnerIDs array or the
// scalar AuthorID, depending on the rule each test declares.
type ReadRuleNote struct {
	entityManagementModels.BaseModel
	AuthorID string `json:"author_id"`
	Label    string `json:"label"`
}

type readRuleNoteDto struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type noteInput struct {
	AuthorID string `json:"author_id" mapstructure:"author_id"`
	Label    string `json:"label" mapstructure:"label"`
}

type noteEdit struct {
	Label *string `json:"label"`
}

// registerRuleNote registers ReadRuleNote with the given Access and output
// DTO, and wires its generated hooks the way main.go does. It restores the
// global registry and hooks when the test ends.
func registerRuleNote[O any](t *testing.T, declared access.EntityAccess, toOutput func(*ReadRuleNote) O) *gorm.DB {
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

	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, "ReadRuleNote", ruleNoteRegistration(declared, toOutput))

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ReadRuleNote{}))
	ems.RegisterOwnershipHooks(db)
	return db
}

// ruleNoteRegistration is ReadRuleNote's registration under declared.
func ruleNoteRegistration[O any](declared access.EntityAccess, toOutput func(*ReadRuleNote) O) entityManagementInterfaces.TypedEntityRegistration[ReadRuleNote, noteInput, noteEdit, O] {
	return entityManagementInterfaces.TypedEntityRegistration[ReadRuleNote, noteInput, noteEdit, O]{
		Converters: entityManagementInterfaces.TypedEntityConverters[ReadRuleNote, noteInput, noteEdit, O]{
			ModelToDto: func(e *ReadRuleNote) (O, error) { return toOutput(e), nil },
			DtoToModel: func(in noteInput) *ReadRuleNote { return &ReadRuleNote{AuthorID: in.AuthorID, Label: in.Label} },
			DtoToMap: func(in noteEdit) map[string]any {
				updates := map[string]any{}
				if in.Label != nil {
					updates["label"] = *in.Label
				}
				return updates
			},
		},
		Access: &declared,
	}
}

func readRuleNoteOutput(e *ReadRuleNote) readRuleNoteDto {
	return readRuleNoteDto{ID: e.ID.String(), Label: e.Label}
}

func registerReadRuleNote(t *testing.T, read access.Rule) *gorm.DB {
	t.Helper()
	return registerRuleNote(t, access.EntityAccess{Read: read}, readRuleNoteOutput)
}

func seedReadRuleNote(t *testing.T, db *gorm.DB, owner, label string) ReadRuleNote {
	t.Helper()
	note := ReadRuleNote{
		BaseModel: entityManagementModels.BaseModel{OwnerIDs: pq.StringArray{owner}},
		AuthorID:  owner,
		Label:     label,
	}
	require.NoError(t, db.Create(&note).Error)
	return note
}

// readRuleNoteRouter mounts the real generic handlers of ReadRuleNote behind the
// identity the auth middleware would stamp.
func readRuleNoteRouter(db *gorm.DB, userID string, roles ...string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	gc := controller.NewGenericController(db, nil)
	r := gin.New()
	r.Use(injectIdentity(userID, roles))
	r.GET("/api/v1/read-rule-notes", gc.GetEntities)
	r.GET("/api/v1/read-rule-notes/:id", gc.GetEntity)
	r.POST("/api/v1/read-rule-notes", gc.AddEntity)
	r.PATCH("/api/v1/read-rule-notes/:id", gc.EditEntity)
	r.DELETE("/api/v1/read-rule-notes/:id", func(c *gin.Context) { gc.DeleteEntity(c, true) })
	return r
}

func listReadRuleNoteLabels(t *testing.T, r *gin.Engine) []string {
	t.Helper()
	w := doArrayGET(r, "/api/v1/read-rule-notes")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data  []readRuleNoteDto `json:"data"`
		Total int64             `json:"total"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	labels := []string{}
	for _, note := range page.Data {
		labels = append(labels, note.Label)
	}
	require.EqualValues(t, len(labels), page.Total, "the count must be scoped like the page")
	return labels
}

func TestDeclaredReadScope_ArrayOwnerList_HidesOtherUsersRows(t *testing.T) {
	db := registerReadRuleNote(t, rules.Owner("OwnerIDs"))
	seedReadRuleNote(t, db, "user-A", "A one")
	seedReadRuleNote(t, db, "user-B", "B one")

	assert.Equal(t, []string{"A one"}, listReadRuleNoteLabels(t, readRuleNoteRouter(db, "user-A", "member")))
}

func TestDeclaredReadScope_GetOtherUsersRow_Returns404(t *testing.T) {
	db := registerReadRuleNote(t, rules.Owner("AuthorID"))
	mine := seedReadRuleNote(t, db, "user-A", "A one")
	theirs := seedReadRuleNote(t, db, "user-B", "B one")
	r := readRuleNoteRouter(db, "user-A", "member")

	other := doArrayGET(r, "/api/v1/read-rule-notes/"+theirs.ID.String())
	assert.Equal(t, http.StatusNotFound, other.Code)
	assert.NotContains(t, other.Body.String(), "B one")
	assert.Equal(t, http.StatusOK, doArrayGET(r, "/api/v1/read-rule-notes/"+mine.ID.String()).Code)
}

func TestDeclaredReadScope_EachBuiltinRule_ListsWhatItAdmits(t *testing.T) {
	cases := []struct {
		name   string
		read   access.Rule
		userID string
		roles  []string
		want   []string
	}{
		{"public, anonymous", rules.Public(), "", nil, []string{"A one", "B one"}},
		{"any member, anonymous", rules.AnyMember(), "", nil, []string{}},
		{"any member, member", rules.AnyMember(), "user-A", []string{"member"}, []string{"A one", "B one"}},
		{"admin only, member", rules.AdminOnly(), "user-A", []string{"member"}, []string{}},
		{"admin only, administrator", rules.AdminOnly(), "admin-1", []string{"administrator"}, []string{"A one", "B one"}},
		{"owner, anonymous", rules.Owner("AuthorID"), "", nil, []string{}},
		{"array owner, anonymous", rules.Owner("OwnerIDs"), "", nil, []string{}},
		{"owner, administrator", rules.Owner("AuthorID"), "admin-1", []string{"administrator"}, []string{"A one", "B one"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := registerReadRuleNote(t, c.read)
			seedReadRuleNote(t, db, "user-A", "A one")
			seedReadRuleNote(t, db, "user-B", "B one")

			assert.ElementsMatch(t, c.want, listReadRuleNoteLabels(t, readRuleNoteRouter(db, c.userID, c.roles...)))
		})
	}
}

func TestOwnerRule_QueryJoiningATableWithTheSameColumns_StaysUnambiguous(t *testing.T) {
	db := registerReadRuleNote(t, rules.AnyMember())
	seedReadRuleNote(t, db, "user-A", "A one")
	caller := access.Caller{UserID: "user-A", Roles: []string{"member"}}

	for _, field := range []string{"AuthorID", "OwnerIDs"} {
		joined := db.Model(&ReadRuleNote{}).Joins("JOIN read_rule_notes AS twin ON twin.id = read_rule_notes.id")
		var count int64
		require.NoError(t, rules.Owner(field).Scope(joined, caller).Count(&count).Error, field)
		assert.EqualValues(t, 1, count, field)
	}
}

func TestDeclaredReadScope_CursorList_HidesOtherUsersRows(t *testing.T) {
	db := registerReadRuleNote(t, rules.Owner("OwnerIDs"))
	seedReadRuleNote(t, db, "user-A", "A one")
	seedReadRuleNote(t, db, "user-B", "B one")

	w := doArrayGET(readRuleNoteRouter(db, "user-A", "member"), "/api/v1/read-rule-notes?cursor=")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data  []readRuleNoteDto `json:"data"`
		Total int64             `json:"total"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Len(t, page.Data, 1)
	assert.Equal(t, "A one", page.Data[0].Label)
	assert.EqualValues(t, 1, page.Total)
}

// An ID is matched whole and case-sensitively in an owner array: "user_A"
// is not a pattern for "user-A", and "USER-A" is another user.
func TestDeclaredReadScope_ArrayOwner_MatchesTheExactID(t *testing.T) {
	db := registerReadRuleNote(t, rules.Owner("OwnerIDs"))
	seedReadRuleNote(t, db, "user-A", "A one")
	seedReadRuleNote(t, db, "USER-A", "upper")

	assert.Equal(t, []string{"A one"}, listReadRuleNoteLabels(t, readRuleNoteRouter(db, "user-A", "member")))
	assert.Empty(t, listReadRuleNoteLabels(t, readRuleNoteRouter(db, "user_A", "member")))
}
