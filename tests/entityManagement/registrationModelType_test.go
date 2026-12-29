package entityManagement_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"

	ems "soli/formations/src/entityManagement/entityManagementService"
)

// An include finds its entity from the relation's model type, so one type
// must name one entity.
func TestRegisterTypedEntity_SecondNameForTheSameModel_PanicsAtBoot(t *testing.T) {
	stubGlobalEnforcer(t)
	service := ems.NewEntityRegistrationService()
	ems.RegisterTypedEntity(service, plainEntityName, plainThingRegistration())

	assert.NotPanics(t, func() { ems.RegisterTypedEntity(service, plainEntityName, plainThingRegistration()) }, "registering the same name again stays allowed")
	assert.Panics(t, func() { ems.RegisterTypedEntity(service, "PlainThingAlias", plainThingRegistration()) })
}

// A request path finds its entity from the base path, so one base path must
// name one entity: "UsageMetric" and "UsageMetrics" both mount /usage-metrics.
func TestRegisterEntityInterface_SecondNameForTheSameBasePath_PanicsAtBoot(t *testing.T) {
	service := ems.NewEntityRegistrationService()
	service.RegisterEntityInterface("UsageMetrics", struct{}{})

	assert.NotPanics(t, func() { service.RegisterEntityInterface("UsageMetrics", struct{}{}) }, "registering the same name again stays allowed")
	assert.Panics(t, func() { service.RegisterEntityInterface("UsageMetric", struct{}{}) })
}
