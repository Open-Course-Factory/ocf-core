package authorization_tests

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/entityManagement/swagger"
)

// documentedOperations returns each documented operation of the spec, keyed
// "method path".
func documentedOperations() map[string]map[string]any {
	operations := map[string]map[string]any{}
	for path, item := range swagger.NewDocumentationGenerator().GenerateOpenAPISpec()["paths"].(map[string]any) {
		for method, op := range item.(map[string]any) {
			operations[method+" "+path] = op.(map[string]any)
		}
	}
	return operations
}

func TestGenerateOpenAPISpec_AccessWithoutSwaggerConfig_WritesSummariesAndTagFromTheName(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember(), Write: rules.AdminOnly()},
	})

	summaries := map[string]any{}
	for key, op := range documentedOperations() {
		summaries[key] = op["summary"]
		assert.Equal(t, []string{"access-things"}, op["tags"], key)
	}
	assert.Equal(t, map[string]any{
		"get /access-things":         "List access things",
		"get /access-things/{id}":    "Get an access thing",
		"post /access-things":        "Create an access thing",
		"patch /access-things/{id}":  "Edit an access thing",
		"delete /access-things/{id}": "Delete an access thing",
	}, summaries)
}

func TestGenerateOpenAPISpec_AccessWithoutSwaggerConfig_DescribesTheEntityWhoMayCallAndTheNotes(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember(), Write: rules.AdminOnly()},
		Doc:    "Things the tests register.",
		Notes:  entityManagementInterfaces.OperationNotes{Update: "Refused while archived."},
	})

	operations := documentedOperations()
	assert.Equal(t, "Things the tests register.\n\nWho may read a row: Any logged-in user.", operations["get /access-things"]["description"])
	assert.Equal(t, "Things the tests register.\n\nWho may call: Platform administrators only.\n\nRefused while archived.", operations["patch /access-things/{id}"]["description"])
}

func TestGenerateOpenAPISpec_Access_DocumentsTheRefusalsTheRulesCanGive(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.Public(), Create: rules.AnyMember(), Update: rules.AdminOnly()},
	})

	codes := map[string][]string{}
	for key, op := range documentedOperations() {
		codes[key] = slices.Sorted(maps.Keys(op["responses"].(map[string]any)))
	}
	assert.Equal(t, map[string][]string{
		"get /access-things":        {"200"},
		"get /access-things/{id}":   {"200", "404"},
		"post /access-things":       {"201", "400", "401", "403"},
		"patch /access-things/{id}": {"204", "400", "401", "403", "404"},
	}, codes)
}

func TestGenerateOpenAPISpec_AccessReadForMembers_RefusesAnonymousOnly(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember()},
	})

	responses := documentedOperations()["get /access-things"]["responses"].(map[string]any)
	assert.Equal(t, []string{"200", "401"}, slices.Sorted(maps.Keys(responses)))
}

func TestGenerateOpenAPISpec_AccessList_DocumentsIncludePaginationAndFilters(t *testing.T) {
	noCondition := func(q *gorm.DB, _ string, _ *gin.Context) *gorm.DB { return q }
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember()},
		Filters: map[string]entityManagementInterfaces.Filter{
			"unused": {Doc: "Things nothing uses", Scope: noCondition},
			"mine":   {Doc: "Things the caller made", Scope: noCondition},
		},
	})

	var params []string
	for _, p := range documentedOperations()["get /access-things"]["parameters"].([]map[string]any) {
		params = append(params, fmt.Sprintf("%v %v: %v", p["in"], p["name"], p["description"]))
	}
	assert.Equal(t, []string{
		"query include: Comma-separated list of relations to preload (case-insensitive, e.g., 'chapters' or 'Chapters', nested: 'chapters.sections')",
		"query page: Page number (offset pagination, default: 1)",
		"query size: Page size (offset pagination, default: 20, max: 100)",
		"query cursor: Cursor for cursor-based pagination (use empty string for first page)",
		"query limit: Limit for cursor pagination (default: 20, max: 100)",
		"query mine: Things the caller made",
		"query unused: Things nothing uses",
	}, params)
}

func TestGenerateOpenAPISpec_AccessWithSwaggerConfig_WrittenTextsAndTagWinButNotSecurity(t *testing.T) {
	registerAccessThing(t, accessThingRegistration{
		Access: &access.EntityAccess{Read: rules.AnyMember()},
		Doc:    "Generated, then overridden.",
		SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
			Tag:    "things",
			GetAll: &entityManagementInterfaces.SwaggerOperation{Summary: "Browse things", Description: "Written by hand.", Security: false},
		},
	})

	operations := documentedOperations()
	list := operations["get /access-things"]
	assert.Equal(t, "Browse things", list["summary"])
	assert.Equal(t, "Written by hand.", list["description"])
	assert.Equal(t, []string{"things"}, list["tags"])
	assert.Contains(t, list, "security", "the rule asks for a login, whatever SwaggerConfig says")
	assert.Equal(t, "Get an access thing", operations["get /access-things/{id}"]["summary"])
}
