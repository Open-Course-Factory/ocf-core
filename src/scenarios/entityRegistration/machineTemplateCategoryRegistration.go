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
			Doc: "The categories the template library is filed under.",
			Notes: entityManagementInterfaces.OperationNotes{
				Create: "Name required, at most 40 characters.",
				Delete: "Its templates keep no category.",
			},
		},
	)
}
