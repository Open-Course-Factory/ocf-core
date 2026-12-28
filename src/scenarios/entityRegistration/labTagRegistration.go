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
			Doc: "The tags a lab may carry, with their French and English names and their colour.",
			Notes: entityManagementInterfaces.OperationNotes{
				Create: "A slug key, French and English names, a colour of the palette (green, blue, violet, teal, yellow, rose, magenta, navy).",
				Update: "Its key never changes.",
				Delete: "Refused while a lab carries it.",
			},
		},
	)
}
