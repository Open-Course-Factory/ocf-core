package scenarioRegistration

import (
	"net/http"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
)

func RegisterLabPreparation(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.LabPreparation, dto.CreateLabPreparationInput, dto.EditLabPreparationInput, dto.LabPreparationOutput](
		service,
		"LabPreparation",
		entityManagementInterfaces.TypedEntityRegistration[models.LabPreparation, dto.CreateLabPreparationInput, dto.EditLabPreparationInput, dto.LabPreparationOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.LabPreparation, dto.CreateLabPreparationInput, dto.EditLabPreparationInput, dto.LabPreparationOutput]{
				ModelToDto: func(model *models.LabPreparation) (dto.LabPreparationOutput, error) {
					return LabPreparationOutput(*model), nil
				},
				DtoToModel: func(input dto.CreateLabPreparationInput) *models.LabPreparation {
					return &models.LabPreparation{GroupID: input.GroupID, ScenarioID: input.ScenarioID, UserID: input.UserID,
						RequestedBy: input.RequestedBy, OrganizationID: input.OrganizationID, Backend: input.Backend,
						Status: input.Status, Reason: input.Reason, Message: input.Message,
						ScenarioSessionID: input.ScenarioSessionID, StartedAt: input.StartedAt, FinishedAt: input.FinishedAt}
				},
				DtoToMap: func(dto.EditLabPreparationInput) map[string]any {
					return map[string]any{}
				},
			},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Admin): "(" + http.MethodGet + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "lab-preparations",
				EntityName: "LabPreparation",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List all lab preparations", Description: "Every class's lab preparations (admin only)", Tags: []string{"lab-preparations"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a lab preparation", Description: "A learner's preparation by ID (admin only)", Tags: []string{"lab-preparations"}, Security: true},
			},
		},
	)
}

// LabPreparationOutput is a preparation as every route answers it, the
// class's own and the generic one alike.
func LabPreparationOutput(model models.LabPreparation) dto.LabPreparationOutput {
	return dto.LabPreparationOutput{
		ID: model.ID,
		CreateLabPreparationInput: dto.CreateLabPreparationInput{GroupID: model.GroupID, ScenarioID: model.ScenarioID,
			UserID: model.UserID, RequestedBy: model.RequestedBy, OrganizationID: model.OrganizationID, Backend: model.Backend,
			Status: model.Status, Reason: model.Reason, Message: model.Message, ScenarioSessionID: model.ScenarioSessionID,
			StartedAt: model.StartedAt, FinishedAt: model.FinishedAt},
		CreatedAt: model.CreatedAt,
	}
}
