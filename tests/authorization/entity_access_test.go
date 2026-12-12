package authorization_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
)

type AccessThing struct {
	entityManagementModels.BaseModel
	Name string
}

type accessThingDto struct {
	Name string `json:"name"`
}

type accessThingRegistration = entityManagementInterfaces.TypedEntityRegistration[AccessThing, accessThingDto, accessThingDto, accessThingDto]

func registerAccessThing(t *testing.T, reg accessThingRegistration) *mocks.MockEnforcer {
	t.Helper()
	enforcer := mocks.NewMockEnforcer()
	prevEnforcer, prevRegistry := casdoor.Enforcer, ems.GlobalEntityRegistrationService
	t.Cleanup(func() {
		casdoor.Enforcer, ems.GlobalEntityRegistrationService = prevEnforcer, prevRegistry
		access.RouteRegistry.Reset()
	})
	casdoor.Enforcer = enforcer
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	access.RouteRegistry.Reset()

	reg.Converters = entityManagementInterfaces.TypedEntityConverters[AccessThing, accessThingDto, accessThingDto, accessThingDto]{
		ModelToDto: func(e *AccessThing) (accessThingDto, error) { return accessThingDto{Name: e.Name}, nil },
		DtoToModel: func(d accessThingDto) *AccessThing { return &AccessThing{Name: d.Name} },
	}
	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, "AccessThing", reg)
	return enforcer
}

func TestRegisterTypedEntity_AccessAndRoles_RefusesToBoot(t *testing.T) {
	assert.Panics(t, func() {
		registerAccessThing(t, accessThingRegistration{
			Access: &access.EntityAccess{Read: rules.AnyMember()},
			Roles:  entityManagementInterfaces.EntityRoles{Roles: map[string]string{access.RoleMember: "(GET)"}},
		})
	})
}
