package scenarioRegistration

import (
	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
)

// RegisterMachineTemplateCategory lets platform administrators keep the
// library's categories and every member read them, as the feature flags.
func RegisterMachineTemplateCategory(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.MachineTemplateCategory, dto.CreateMachineTemplateCategoryInput, dto.EditMachineTemplateCategoryInput, dto.MachineTemplateCategoryOutput](
		service,
		"MachineTemplateCategory",
		entityManagementInterfaces.TypedEntityRegistration[models.MachineTemplateCategory, dto.CreateMachineTemplateCategoryInput, dto.EditMachineTemplateCategoryInput, dto.MachineTemplateCategoryOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.MachineTemplateCategory, dto.CreateMachineTemplateCategoryInput, dto.EditMachineTemplateCategoryInput, dto.MachineTemplateCategoryOutput]{
				DtoToMap: entityManagementInterfaces.DefaultDtoToMap[dto.EditMachineTemplateCategoryInput, models.MachineTemplateCategory](),
			},
			Access: &access.EntityAccess{
				Read:  rules.AnyMember(),
				Write: rules.AdminOnly(),
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "machine-template-categories",
				EntityName: "MachineTemplateCategory",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List machine template categories", Description: "The categories the template library is filed under", Tags: []string{"machine-template-categories"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a machine template category", Tags: []string{"machine-template-categories"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a machine template category", Description: "Name required, at most 40 characters", Tags: []string{"machine-template-categories"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Edit a machine template category", Tags: []string{"machine-template-categories"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a machine template category", Description: "Its templates keep no category", Tags: []string{"machine-template-categories"}, Security: true},
			},
		},
	)
}
