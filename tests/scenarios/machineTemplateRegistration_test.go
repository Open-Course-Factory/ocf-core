package scenarios_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
)

// Until teachers get templates of their own, only platform administrators
// reach the entity: no Member route, so no Layer 2 hook is missing.
func TestMachineTemplateRegistration_AdministratorsOnly(t *testing.T) {
	service := ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterMachineTemplate(service)

	roles, ok := service.GetAllEntityRoles()["MachineTemplate"]
	require.True(t, ok, "MachineTemplate must be registered")
	assert.NotContains(t, roles.Roles, string(authModels.Member))
	assert.Equal(t, "(GET|POST|PATCH|DELETE)", roles.Roles[string(authModels.Admin)])
}
