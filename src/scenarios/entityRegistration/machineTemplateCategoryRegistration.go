package scenarioRegistration

import (
	"net/http"

	authModels "soli/formations/src/auth/models"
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
				ModelToDto: func(model *models.MachineTemplateCategory) (dto.MachineTemplateCategoryOutput, error) {
					return dto.MachineTemplateCategoryOutput{ID: model.ID, Name: model.Name, Description: model.Description,
						NameEn: model.NameEn, DescriptionEn: model.DescriptionEn, DisplayOrder: model.DisplayOrder}, nil
				},
				DtoToModel: func(input dto.CreateMachineTemplateCategoryInput) *models.MachineTemplateCategory {
					return &models.MachineTemplateCategory{Name: input.Name, Description: input.Description,
						NameEn: input.NameEn, DescriptionEn: input.DescriptionEn, DisplayOrder: input.DisplayOrder}
				},
				DtoToMap: func(input dto.EditMachineTemplateCategoryInput) map[string]any {
					updates := map[string]any{}
					setUpdate(updates, "name", input.Name)
					setUpdate(updates, "description", input.Description)
					setUpdate(updates, "name_en", input.NameEn)
					setUpdate(updates, "description_en", input.DescriptionEn)
					setUpdate(updates, "display_order", input.DisplayOrder)
					return updates
				},
			},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Member): "(" + http.MethodGet + ")",
					string(authModels.Admin):  "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "machine-template-categories",
				EntityName: "MachineTemplateCategory",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List machine template categories", Description: "The categories the template library is filed under", Tags: []string{"machine-template-categories"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a machine template category", Tags: []string{"machine-template-categories"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a machine template category", Description: "Administrators only; name required, at most 40 characters", Tags: []string{"machine-template-categories"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Edit a machine template category", Description: "Administrators only", Tags: []string{"machine-template-categories"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a machine template category", Description: "Administrators only; its templates keep no category", Tags: []string{"machine-template-categories"}, Security: true},
			},
		},
	)
}
