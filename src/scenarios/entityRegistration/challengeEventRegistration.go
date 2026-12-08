package scenarioRegistration

import (
	"net/http"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
)

// RegisterChallengeEvent: administrators read the raw counts; nobody writes
// them through the generic routes, only the server and the public events route
// do (services.RecordChallengeEvent), so only the read routes are mounted.
func RegisterChallengeEvent(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.ChallengeEvent, dto.CreateChallengeEventInput, dto.EditChallengeEventInput, dto.ChallengeEventOutput](
		service,
		"ChallengeEvent",
		entityManagementInterfaces.TypedEntityRegistration[models.ChallengeEvent, dto.CreateChallengeEventInput, dto.EditChallengeEventInput, dto.ChallengeEventOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.ChallengeEvent, dto.CreateChallengeEventInput, dto.EditChallengeEventInput, dto.ChallengeEventOutput]{
				ModelToDto: func(model *models.ChallengeEvent) (dto.ChallengeEventOutput, error) {
					return dto.ChallengeEventOutput{
						ID: model.ID,
						CreateChallengeEventInput: dto.CreateChallengeEventInput{
							ChallengeNumber: model.ChallengeNumber,
							Event:           model.Event,
							Detail:          model.Detail,
							Device:          model.Device,
							Level:           model.Level,
						},
						CreatedAt: model.CreatedAt,
					}, nil
				},
				DtoToModel: func(input dto.CreateChallengeEventInput) *models.ChallengeEvent {
					return &models.ChallengeEvent{
						ChallengeNumber: input.ChallengeNumber,
						Event:           input.Event,
						Detail:          input.Detail,
						Device:          input.Device,
						Level:           input.Level,
					}
				},
				DtoToMap: func(dto.EditChallengeEventInput) map[string]any {
					return map[string]any{}
				},
			},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Admin): "(" + http.MethodGet + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "challenge-events",
				EntityName: "ChallengeEvent",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List all challenge events", Description: "Every anonymous count of the public challenges (admin only)", Tags: []string{"challenge-events"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a challenge event", Description: "An anonymous count by ID (admin only)", Tags: []string{"challenge-events"}, Security: true},
			},
		},
	)
}
