package authorization_tests

import (
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	filterStrategies "soli/formations/src/entityManagement/repositories/filters"
	entityManagementController "soli/formations/src/entityManagement/routes"
)

// FilteredThing declares one list filter, so the registry-wide check below
// always has at least one filter to walk, whether or not a production entity
// declares one yet.
type FilteredThing struct {
	entityManagementModels.BaseModel
	Name string `json:"name"`
}

type filteredThingDto struct {
	Name string `json:"name"`
}

func registerFilteredThing() {
	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, "FilteredThing",
		entityManagementInterfaces.TypedEntityRegistration[FilteredThing, filteredThingDto, filteredThingDto, filteredThingDto]{
			Converters: entityManagementInterfaces.TypedEntityConverters[FilteredThing, filteredThingDto, filteredThingDto, filteredThingDto]{
				ModelToDto: func(m *FilteredThing) (filteredThingDto, error) { return filteredThingDto{Name: m.Name}, nil },
				DtoToModel: func(d filteredThingDto) *FilteredThing { return &FilteredThing{Name: d.Name} },
			},
			Filters: map[string]entityManagementInterfaces.Filter{
				"name_starts": {
					Doc:   "Rows whose name starts with the value",
					Scope: func(q *gorm.DB, value string, c *gin.Context) *gorm.DB { return q.Where("name LIKE ?", value+"%") },
				},
			},
		})
}

// namesModelColumn reports whether param would otherwise be a column filter on
// the entity's model: a column filter key is the column name, or its camelCase.
func namesModelColumn(t *testing.T, entityName, param string) bool {
	t.Helper()
	model, ok := ems.GlobalEntityRegistrationService.GetEntityInterface(entityName)
	require.True(t, ok, entityName)
	naming := schema.NamingStrategy{}
	modelSchema, err := schema.Parse(model, &sync.Map{}, naming)
	require.NoError(t, err, entityName)
	_, isColumn := modelSchema.FieldsByDBName[naming.ColumnName("", param)]
	return isColumn
}

// reservedListParams are the parameters the generic list reads itself. Same
// list as excludedParams in GetEntities (src/entityManagement/routes/getEntities.go).
var reservedListParams = []string{"page", "size", "cursor", "limit", "include", "include_archived"}

func namesRelationshipFilter(entityName, param string) bool {
	for _, relationship := range ems.GlobalEntityRegistrationService.GetRelationshipFilters(entityName) {
		if relationship.FilterName == param {
			return true
		}
	}
	return false
}

// TestListFilters_RealRegistry_EveryDeclaredParameterIsClaimedAndDocumented
// walks every entity's declared list filters: the generic list must never
// take one of them for a column filter, each must be exposed with the Doc the
// API documentation reads, and none may share its name with a column, a
// relationship filter or a list parameter the framework reads.
func TestListFilters_RealRegistry_EveryDeclaredParameterIsClaimedAndDocumented(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	registerFilteredThing()

	walked := 0
	for entityName, filters := range ems.GlobalEntityRegistrationService.GetAllFilters() {
		for param, filter := range filters {
			walked++
			assert.NotEmpty(t, filter.Doc, "%s filter %q has no Doc", entityName, param)

			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("GET", "/?"+url.Values{param: {"value"}}.Encode(), nil)
			columnFilters := map[string]any{param: "value"}

			entityManagementController.ClaimRegisteredFilters(ctx, entityName, columnFilters)

			assert.NotContains(t, columnFilters, param, "%s filter %q is still taken as a column filter", entityName, param)
			require.Contains(t, columnFilters, filterStrategies.ScopesKey, "%s filter %q was not turned into a scope", entityName, param)
			assert.Contains(t, ems.GlobalEntityRegistrationService.GetFilters(entityName), param, "%s filter %q is not exposed by GetFilters", entityName, param)
			assert.False(t, namesModelColumn(t, entityName, param), "%s filter %q has the name of a column: it silently hides that column filter", entityName, param)
			assert.NotContains(t, reservedListParams, param, "%s filter %q has the name of a list parameter the framework reads", entityName, param)
			assert.False(t, namesRelationshipFilter(entityName, param), "%s filter %q has the name of one of its relationship filters", entityName, param)
		}
	}
	assert.Positive(t, walked)
}
