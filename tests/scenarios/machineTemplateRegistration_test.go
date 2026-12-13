package scenarios_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
)

// Until teachers get templates of their own, only platform administrators
// reach the entity, and only to read it: no Member route, so no Layer 2 hook
// is missing, and no write can bypass the lab (a PATCH unchecked by the
// machine hooks, or a delete of a template a live lab runs on).
// Members edit and delete through the template hooks; only administrators use
// the generic POST (members create through their organization's route).
func TestMachineTemplateRegistration_MembersWriteThroughTheHooks(t *testing.T) {
	service := ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterMachineTemplate(service)

	roles, ok := service.GetAllEntityRoles()["MachineTemplate"]
	require.True(t, ok, "MachineTemplate must be registered")
	assert.Equal(t, "(GET|POST|PATCH|DELETE)", roles.Roles[string(authModels.Member)], "members create through the creators rule, on either route")
	assert.Equal(t, "(GET|POST|PATCH|DELETE)", roles.Roles[string(authModels.Admin)])
	declared := service.GetDeclaredAccess("MachineTemplate")
	require.NotNil(t, declared, "the list and GET /:id are held to the declared read rule")
	assert.Equal(t, scenarioHooks.MachineTemplateReaders, declared.Read)
}
