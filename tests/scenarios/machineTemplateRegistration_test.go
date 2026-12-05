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
	assert.Equal(t, "(GET|PATCH|DELETE)", roles.Roles[string(authModels.Member)])
	assert.Equal(t, "(GET|POST|PATCH|DELETE)", roles.Roles[string(authModels.Admin)])
	_, scoped := service.ItemReadScope("MachineTemplate")
	assert.True(t, scoped, "GET /:id must be held to the read scope, not only the list")
}
