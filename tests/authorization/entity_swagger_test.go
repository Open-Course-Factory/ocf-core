package authorization_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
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
