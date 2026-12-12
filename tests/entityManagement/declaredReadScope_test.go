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

func registerReadRuleNote(t *testing.T, read access.Rule) *gorm.DB {
	t.Helper()
	prev := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry.DisableAllHooks(true)
	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService = prev
		hooks.GlobalHookRegistry.DisableAllHooks(false)
		access.RouteRegistry.Reset()
	})

	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, "ReadRuleNote",
		entityManagementInterfaces.TypedEntityRegistration[ReadRuleNote, readRuleNoteDto, readRuleNoteDto, readRuleNoteDto]{
			Converters: entityManagementInterfaces.TypedEntityConverters[ReadRuleNote, readRuleNoteDto, readRuleNoteDto, readRuleNoteDto]{
				ModelToDto: func(e *ReadRuleNote) (readRuleNoteDto, error) {
					return readRuleNoteDto{ID: e.ID.String(), Label: e.Label}, nil
				},
				DtoToModel: func(d readRuleNoteDto) *ReadRuleNote { return &ReadRuleNote{Label: d.Label} },
			},
			Access: &access.EntityAccess{Read: read},
		})

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ReadRuleNote{}))
	return db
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

func readRuleNoteRouter(db *gorm.DB, userID string, roles ...string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	gc := controller.NewGenericController(db, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if userID != "" {
			c.Set("userId", userID)
		}
		c.Set("userRoles", roles)
	})
	r.GET("/api/v1/read-rule-notes", gc.GetEntities)
	r.GET("/api/v1/read-rule-notes/:id", gc.GetEntity)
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
