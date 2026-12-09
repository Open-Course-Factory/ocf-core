package scenarioRegistration

import (
	"net/http"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/models"
)

// RegisterMachineTemplateBoot lets platform administrators read every
// template machine's setup. Its starter and the template's authors read one
// through GET /machine-templates/:id/boots/:bootId.
func RegisterMachineTemplateBoot(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.MachineTemplateBoot, struct{}, struct{}, models.MachineTemplateBoot](
		service,
		"MachineTemplateBoot",
		entityManagementInterfaces.TypedEntityRegistration[models.MachineTemplateBoot, struct{}, struct{}, models.MachineTemplateBoot]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.MachineTemplateBoot, struct{}, struct{}, models.MachineTemplateBoot]{
				ModelToDto: func(model *models.MachineTemplateBoot) (models.MachineTemplateBoot, error) { return *model, nil },
			},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{string(authModels.Admin): "(" + http.MethodGet + ")"},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "machine-template-boots",
				EntityName: "MachineTemplateBoot",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List machine template boots", Description: "Every test boot's and template session's setup (administrators only)", Tags: []string{"machine-template-boots"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a machine template boot", Description: "One test boot's or template session's setup (administrators only)", Tags: []string{"machine-template-boots"}, Security: true},
			},
		},
	)
}
