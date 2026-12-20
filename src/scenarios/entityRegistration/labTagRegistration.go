package scenarioRegistration

import (
	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
)

// RegisterLabTag lets platform administrators keep the lab tags and every
// member read them, as the template categories.
func RegisterLabTag(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.LabTag, dto.CreateLabTagInput, dto.EditLabTagInput, dto.LabTagOutput](
		service,
		"LabTag",
		entityManagementInterfaces.TypedEntityRegistration[models.LabTag, dto.CreateLabTagInput, dto.EditLabTagInput, dto.LabTagOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.LabTag, dto.CreateLabTagInput, dto.EditLabTagInput, dto.LabTagOutput]{
				DtoToMap: entityManagementInterfaces.DefaultDtoToMap[dto.EditLabTagInput, models.LabTag](),
			},
			Access: &access.EntityAccess{
				Read:  rules.AnyMember(),
				Write: rules.AdminOnly(),
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "lab-tags",
				EntityName: "LabTag",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List lab tags", Description: "The tags a lab may carry, with their French and English names and their colour", Tags: []string{"lab-tags"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a lab tag", Tags: []string{"lab-tags"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a lab tag", Description: "A slug key, French and English names, a colour of the palette (green, blue, violet, teal, yellow, rose, magenta, navy)", Tags: []string{"lab-tags"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Edit a lab tag", Description: "Its key never changes", Tags: []string{"lab-tags"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a lab tag", Description: "Refused while a lab carries it", Tags: []string{"lab-tags"}, Security: true},
			},
		},
	)
}
