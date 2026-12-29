// tests/entityManagement/computedFields_test.go
//
// Contract for the page-wide extension points of a typed registration:
// Computed fills output fields once per page (or once for GET /:id), and
// Filters claims query parameters and turns them into SQL on the list query.
package entityManagement_tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	access "soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	"soli/formations/src/entityManagement/swagger"
	testTools "soli/formations/tests/testTools"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type ComputedThing struct {
	entityManagementModels.BaseModel
	Name    string `json:"name"`
	OwnerID string `json:"owner_id"`
}

type ComputedThingInput struct {
	Name string `json:"name"`
}

type ComputedThingOutput struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Label string `json:"label"`
}

const (
	computedEntityName = "ComputedThing"
	computedBasePath   = "/api/v1/computed-things"
)

type computedTestEnv struct {
	db     *gorm.DB
	engine *gin.Engine
}

func setupComputedEnv(t *testing.T, edit func(*entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput])) *computedTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService.UnregisterEntity(computedEntityName) })

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ComputedThing{}))

	swaggerCfg := testTools.CRUDSwaggerConfig("computed-things")
	reg := entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]{
		Converters: entityManagementInterfaces.TypedEntityConverters[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]{
			ModelToDto: func(e *ComputedThing) (ComputedThingOutput, error) {
				return ComputedThingOutput{ID: e.ID.String(), Name: e.Name}, nil
			},
			DtoToModel: func(in ComputedThingInput) *ComputedThing { return &ComputedThing{Name: in.Name} },
		},
		Roles: entityManagementInterfaces.EntityRoles{
			Roles: map[string]string{access.RoleMember: "(GET)"},
		},
		SwaggerConfig: &swaggerCfg,
	}
	edit(&reg)
	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, computedEntityName, reg)

	engine := gin.New()
	engine.Use(injectIdentity("user-1", []string{access.RoleMember}))
	permissive := func(c *gin.Context) { c.Next() }
	swagger.NewSwaggerRouteGenerator(db).RegisterDocumentedRoutes(engine.Group("/api/v1"), permissive, permissive)
	return &computedTestEnv{db: db, engine: engine}
}

func (env *computedTestEnv) create(t *testing.T, names ...string) []ComputedThing {
	t.Helper()
	things := make([]ComputedThing, 0, len(names))
	for _, name := range names {
		thing := ComputedThing{Name: name}
		require.NoError(t, env.db.Create(&thing).Error)
		things = append(things, thing)
	}
	return things
}

func (env *computedTestEnv) get(t *testing.T, path string, out any) {
	t.Helper()
	rec := httptest.NewRecorder()
	env.engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out))
}

type computedPage struct {
	Data  []ComputedThingOutput `json:"data"`
	Total int64                 `json:"total"`
}

func TestComputed_ListPage_RunsOnceWithEveryItemAndFillsTheResponse(t *testing.T) {
	var calls []int
	env := setupComputedEnv(t, func(reg *entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]) {
		reg.Computed = labelEveryItem(&calls)
	})
	env.create(t, "a", "b", "c")

	var page computedPage
	env.get(t, computedBasePath, &page)

	assert.Equal(t, []int{3}, calls)
	require.Len(t, page.Data, 3)
	for _, item := range page.Data {
		assert.Equal(t, "label of "+item.Name, item.Label)
	}
}

func labelEveryItem(calls *[]int) func(c *gin.Context, items []*ComputedThingOutput) error {
	return func(c *gin.Context, items []*ComputedThingOutput) error {
		*calls = append(*calls, len(items))
		for _, item := range items {
			item.Label = "label of " + item.Name
		}
		return nil
	}
}

func TestComputed_GetByID_RunsWithTheOneItem(t *testing.T) {
	var calls []int
	env := setupComputedEnv(t, func(reg *entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]) {
		reg.Computed = labelEveryItem(&calls)
	})
	thing := env.create(t, "solo")[0]

	var item ComputedThingOutput
	env.get(t, computedBasePath+"/"+thing.ID.String(), &item)

	assert.Equal(t, []int{1}, calls)
	assert.Equal(t, "label of solo", item.Label)
}

func TestComputed_RunsBeforeTheRedactor_SoARedactedFieldStaysHidden(t *testing.T) {
	var calls []int
	env := setupComputedEnv(t, func(reg *entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]) {
		reg.Computed = labelEveryItem(&calls)
	})
	ems.GlobalEntityRegistrationService.RegisterDtoRedactor(computedEntityName, func(c *gin.Context, dto any, db *gorm.DB) error {
		wrapper := dto.(*any)
		output := (*wrapper).(ComputedThingOutput)
		output.Label = ""
		*wrapper = output
		return nil
	})
	thing := env.create(t, "secret")[0]

	var page computedPage
	env.get(t, computedBasePath, &page)
	var item ComputedThingOutput
	env.get(t, computedBasePath+"/"+thing.ID.String(), &item)

	assert.Equal(t, []int{1, 1}, calls)
	require.Len(t, page.Data, 1)
	assert.Empty(t, page.Data[0].Label)
	assert.Empty(t, item.Label)
}

func nameStartsWithFilter() map[string]entityManagementInterfaces.Filter {
	return map[string]entityManagementInterfaces.Filter{
		"name_starts": {
			Doc: "Rows whose name starts with the value",
			Scope: func(q *gorm.DB, value string, c *gin.Context) *gorm.DB {
				return q.Where("computed_things.name LIKE ?", value+"%")
			},
		},
	}
}

func TestFilters_ClaimedParameter_ScopesThePageAndTheTotal(t *testing.T) {
	env := setupComputedEnv(t, func(reg *entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]) {
		reg.Filters = nameStartsWithFilter()
	})
	env.create(t, "apple", "apricot", "banana")

	var page computedPage
	env.get(t, computedBasePath+"?name_starts=ap", &page)

	names := []string{}
	for _, item := range page.Data {
		names = append(names, item.Name)
	}
	assert.ElementsMatch(t, []string{"apple", "apricot"}, names)
	assert.Equal(t, int64(2), page.Total)
}

func TestFilters_Registration_ExposesEachFilterDoc(t *testing.T) {
	setupComputedEnv(t, func(reg *entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]) {
		reg.Filters = nameStartsWithFilter()
	})

	filters := ems.GlobalEntityRegistrationService.GetFilters(computedEntityName)

	require.Contains(t, filters, "name_starts")
	assert.Equal(t, "Rows whose name starts with the value", filters["name_starts"].Doc)
}

func TestFilters_EmptyParameter_IsIgnoredLikeAnEmptyColumnFilter(t *testing.T) {
	scoped := false
	env := setupComputedEnv(t, func(reg *entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]) {
		reg.Filters = map[string]entityManagementInterfaces.Filter{
			"name_starts": {Scope: func(q *gorm.DB, value string, c *gin.Context) *gorm.DB {
				scoped = true
				return q
			}},
		}
	})
	env.create(t, "apple")

	var page computedPage
	env.get(t, computedBasePath+"?name_starts=", &page)

	assert.False(t, scoped)
	assert.Equal(t, int64(1), page.Total)
}

func TestFilters_CursorPage_IsScopedToo(t *testing.T) {
	env := setupComputedEnv(t, func(reg *entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]) {
		reg.Filters = nameStartsWithFilter()
	})
	env.create(t, "apple", "apricot", "banana")

	var page computedPage
	env.get(t, computedBasePath+"?cursor=&name_starts=ap", &page)

	assert.Len(t, page.Data, 2)
	assert.Equal(t, int64(2), page.Total)
}

func TestFilters_WithoutScope_PanicsAtRegistration(t *testing.T) {
	assert.Panics(t, func() {
		setupComputedEnv(t, func(reg *entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]) {
			reg.Filters = map[string]entityManagementInterfaces.Filter{"name_starts": {Doc: "no scope"}}
		})
	})
}

// A filter scope that ORs its condition must not reach rows outside the read
// scope. The repository applies read scopes and filter scopes in map order,
// so the request is repeated until every order has been seen many times.
func TestFilters_OrScope_StaysInsideTheOwnerReadScope(t *testing.T) {
	env := setupComputedEnv(t, func(reg *entityManagementInterfaces.TypedEntityRegistration[ComputedThing, ComputedThingInput, ComputedThingInput, ComputedThingOutput]) {
		reg.OwnershipConfig = &access.OwnershipConfig{OwnerField: "OwnerID", Operations: []string{"read"}, AdminBypass: true}
		reg.Filters = map[string]entityManagementInterfaces.Filter{
			"or_name": {
				Doc: "Rows named after the value, or anything else in scope",
				Scope: func(q *gorm.DB, value string, c *gin.Context) *gorm.DB {
					return q.Or("computed_things.name = ?", value)
				},
			},
		}
	})
	require.NoError(t, env.db.Create(&ComputedThing{Name: "mine", OwnerID: "user-1"}).Error)
	require.NoError(t, env.db.Create(&ComputedThing{Name: "secret", OwnerID: "user-2"}).Error)

	for range 100 {
		var page computedPage
		env.get(t, computedBasePath+"?or_name=secret", &page)
		for _, item := range page.Data {
			require.NotEqual(t, "secret", item.Name, "user-1 read user-2's row")
		}
	}
}
