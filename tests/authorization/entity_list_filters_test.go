package authorization_tests

import (
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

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
				"name": {
					Doc:   "Rows whose name starts with the value",
					Scope: func(q *gorm.DB, value string, c *gin.Context) *gorm.DB { return q.Where("name LIKE ?", value+"%") },
				},
			},
		})
}

// TestListFilters_RealRegistry_EveryDeclaredParameterIsClaimedAndDocumented
// walks every entity's declared list filters: the generic list must never
// take one of them for a column filter, and each must carry the Doc the API
// documentation reads.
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
		}
	}
	assert.Positive(t, walked)
}
