package entityRegistration

import (
	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	"soli/formations/src/configuration/dto"
	"soli/formations/src/configuration/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
)

func RegisterFeature(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.Feature, dto.CreateFeatureInput, dto.UpdateFeatureInput, dto.FeatureOutput](
		service,
		"Feature",
		entityManagementInterfaces.TypedEntityRegistration[models.Feature, dto.CreateFeatureInput, dto.UpdateFeatureInput, dto.FeatureOutput]{
			Access: &access.EntityAccess{
				Read:  rules.Public(),
				Write: rules.AdminOnly(),
			},
			Doc: "A feature flag: a part of the platform, such as course_conception, labs or terminals, switched on or off.",
		},
	)
}
