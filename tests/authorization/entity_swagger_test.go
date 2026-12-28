package authorization_tests

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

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
