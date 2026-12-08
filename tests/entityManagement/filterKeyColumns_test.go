// tests/entityManagement/filterKeyColumns_test.go
//
// The generic list turns every unknown query parameter into a filter. Only a
// parameter whose name maps to a real column of the entity may reach the SQL:
// any other name is ignored, the way unknown filters always were.
package entityManagement_tests

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	access "soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	controller "soli/formations/src/entityManagement/routes"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func listOwnerScopeEntities(t *testing.T, query url.Values) ownerScopeListResponse {
	t.Helper()
	registerOwnerScopeEntity(t)
	db := setupOwnerScopeDB(t)
	seedOwnerScopeRow(t, db, "user-A", "A one")
	seedOwnerScopeRow(t, db, "user-A", "A two")
	seedOwnerScopeRow(t, db, "user-B", "B one")

	r := ownerScopeRouter(db, "user-A", []string{"member"})
	w := doGET(r, "/api/v1/owner-scope-entities/?"+query.Encode())
	require.Equal(t, http.StatusOK, w.Code, "list should succeed; body=%s", w.Body.String())

	var resp ownerScopeListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp
}

func TestGenericList_FilterKeyWithSQLText_IsIgnored(t *testing.T) {
	resp := listOwnerScopeEntities(t, url.Values{"label --": {"B one"}})

	for _, d := range resp.Data {
		assert.Equal(t, "user-A", d.UserID, "a parameter name must never widen the owner scope")
	}
	assert.Equal(t, int64(2), resp.Total, "an unknown parameter name leaves the list unfiltered")
}

// UnstoredScopeEntity has scope fields that are not database columns, the way
// a misconfigured registration would name them.
type UnstoredScopeEntity struct {
	entityManagementModels.BaseModel
	UserID    string `json:"userId"`
	Label     string `json:"label"`
	Unstored  string `json:"-" gorm:"-"`
	Published bool   `json:"-" gorm:"-"`
}

type UnstoredScopeEntityDto struct {
	Label string `json:"label"`
}

// listUnstoredScopeEntities registers UnstoredScopeEntity with the given read
// scopes, seeds two rows and lists them as a member.
func listUnstoredScopeEntities(t *testing.T, ownership *access.OwnershipConfig, visibility *access.VisibilityScopeConfig) ownerScopeListResponse {
	t.Helper()
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry.DisableAllHooks(true)
	type reg = entityManagementInterfaces.TypedEntityRegistration[UnstoredScopeEntity, UnstoredScopeEntityDto, UnstoredScopeEntityDto, UnstoredScopeEntityDto]
	ems.RegisterTypedEntity[UnstoredScopeEntity, UnstoredScopeEntityDto, UnstoredScopeEntityDto, UnstoredScopeEntityDto](
		ems.GlobalEntityRegistrationService, "UnstoredScopeEntity", reg{
			Converters: entityManagementInterfaces.TypedEntityConverters[UnstoredScopeEntity, UnstoredScopeEntityDto, UnstoredScopeEntityDto, UnstoredScopeEntityDto]{
				ModelToDto: func(e *UnstoredScopeEntity) (UnstoredScopeEntityDto, error) {
					return UnstoredScopeEntityDto{Label: e.Label}, nil
				},
				DtoToModel: func(dto UnstoredScopeEntityDto) *UnstoredScopeEntity { return &UnstoredScopeEntity{Label: dto.Label} },
			},
			OwnershipConfig: ownership,
			VisibilityScope: visibility,
		})
	t.Cleanup(func() { ems.GlobalEntityRegistrationService.UnregisterEntity("UnstoredScopeEntity") })

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&UnstoredScopeEntity{}))
	require.NoError(t, db.Create(&UnstoredScopeEntity{UserID: "user-A", Label: "A one"}).Error)
	require.NoError(t, db.Create(&UnstoredScopeEntity{UserID: "user-B", Label: "B one"}).Error)

	gin.SetMode(gin.TestMode)
	gc := controller.NewGenericController(db, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userId", "user-A")
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	r.GET("/api/v1/unstored-scope-entities/", func(c *gin.Context) { gc.GetEntities(c) })

	w := doGET(r, "/api/v1/unstored-scope-entities/")
	require.Equal(t, http.StatusOK, w.Code, "list should succeed; body=%s", w.Body.String())
	var resp ownerScopeListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp
}

func TestGenericList_OwnerScopeFieldNotAColumn_ReturnsNoRows(t *testing.T) {
	resp := listUnstoredScopeEntities(t,
		&access.OwnershipConfig{OwnerField: "Unstored", Operations: []string{"read"}, AdminBypass: true}, nil)

	assert.Empty(t, resp.Data, "an owner scope that cannot be applied must hide every row")
	assert.Equal(t, int64(0), resp.Total)
}

func TestGenericList_VisibilityScopeFieldNotAColumn_ReturnsNoRows(t *testing.T) {
	resp := listUnstoredScopeEntities(t, nil, &access.VisibilityScopeConfig{Field: "Published"})

	assert.Empty(t, resp.Data, "a visibility scope that cannot be applied must hide every row")
	assert.Equal(t, int64(0), resp.Total)
}
