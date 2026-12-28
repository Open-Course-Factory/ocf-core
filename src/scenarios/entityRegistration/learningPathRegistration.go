package scenarioRegistration

import (
	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

// RegisterLearningPath lets platform administrators publish learning paths
// (#713) and the members whose plan follows them read them, as MachineTemplate
// reads public and organization rows.
func RegisterLearningPath(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.LearningPath, dto.CreateLearningPathInput, dto.EditLearningPathInput, dto.LearningPathOutput](
		service,
		"LearningPath",
		entityManagementInterfaces.TypedEntityRegistration[models.LearningPath, dto.CreateLearningPathInput, dto.EditLearningPathInput, dto.LearningPathOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.LearningPath, dto.CreateLearningPathInput, dto.EditLearningPathInput, dto.LearningPathOutput]{
				DtoToMap: entityManagementInterfaces.DefaultDtoToMap[dto.EditLearningPathInput, models.LearningPath](),
			},
			Access: &access.EntityAccess{
				Read:  scenarioHooks.LearningPathReaders,
				Write: rules.AdminOnly(),
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "learning-paths",
				EntityName: "LearningPath",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List learning paths", Description: "The public paths, for a member whose plan follows paths; an organization's shared paths, for its members; the caller's own. scenario_ids holds only the labs that still resolve", Tags: []string{"learning-paths"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a learning path", Tags: []string{"learning-paths"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a learning path", Description: "Administrators only. scenario_ids is the ordered list of labs, each once; a public path holds public catalogue labs only", Tags: []string{"learning-paths"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Edit a learning path", Description: "Administrators only. scenario_ids, when sent, replaces the labs", Tags: []string{"learning-paths"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a learning path", Description: "Administrators only", Tags: []string{"learning-paths"}, Security: true},
			},
		},
	)
}
