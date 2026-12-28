package authorization_tests

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"

	ems "soli/formations/src/entityManagement/entityManagementService"
)

// An include reaches its target through the relation's model type, so every
// registered entity must be found again from its model's type.
func TestEntityNameOfModel_EveryRegisteredEntity_ResolvesFromItsModelType(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	registry := ems.GlobalEntityRegistrationService
	for _, model := range registry.EntityModels() {
		name, ok := registry.EntityNameOfModel(reflect.Indirect(reflect.ValueOf(model)).Type())
		if assert.True(t, ok, "%T", model) {
			registered, _ := registry.GetEntityInterface(name)
			assert.Equal(t, reflect.TypeOf(model), reflect.TypeOf(registered), "%T resolves to %s", model, name)
		}
	}
}
