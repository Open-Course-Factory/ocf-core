package scenarioRegistration

import (
	"net/http"

	access "soli/formations/src/auth/access"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/routes/challengeMailRoutes"

	"github.com/google/uuid"
)

// RegisterChallenge: administrators only. Visitors read published challenges
// through /public/challenges.
func RegisterChallenge(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.Challenge, dto.CreateChallengeInput, dto.EditChallengeInput, dto.ChallengeOutput](
		service,
		"Challenge",
		entityManagementInterfaces.TypedEntityRegistration[models.Challenge, dto.CreateChallengeInput, dto.EditChallengeInput, dto.ChallengeOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.Challenge, dto.CreateChallengeInput, dto.EditChallengeInput, dto.ChallengeOutput]{
				ModelToDto: func(model *models.Challenge) (dto.ChallengeOutput, error) {
					return dto.ChallengeOutput{
						ID: model.ID,
						CreateChallengeInput: dto.CreateChallengeInput{
							Number:                 model.Number,
							ScenarioID:             model.ScenarioID,
							PublishAt:              model.PublishAt,
							TitleFr:                model.TitleFr,
							TitleEn:                model.TitleEn,
							HookFr:                 model.HookFr,
							HookEn:                 model.HookEn,
							EstimatedMinutes:       model.EstimatedMinutes,
							OgImageURL:             model.OgImageURL,
							MinStepSeconds:         model.MinStepSeconds,
							ExpertScenarioID:       model.ExpertScenarioID,
							ExpertEstimatedMinutes: model.ExpertEstimatedMinutes,
						},
						// ponytail: the generic read loads the picture to answer this
						// (SELECT *, as it always did); a select hook in entity
						// management, or the picture in its own table, if the list grows.
						HasCardBackground: len(model.CardBackground) > 0,
						CreatedAt:         model.CreatedAt,
						UpdatedAt:         model.UpdatedAt,
					}, nil
				},
				DtoToModel: func(input dto.CreateChallengeInput) *models.Challenge {
					return &models.Challenge{
						Number:                 input.Number,
						ScenarioID:             input.ScenarioID,
						PublishAt:              input.PublishAt,
						TitleFr:                input.TitleFr,
						TitleEn:                input.TitleEn,
						HookFr:                 input.HookFr,
						HookEn:                 input.HookEn,
						EstimatedMinutes:       input.EstimatedMinutes,
						OgImageURL:             input.OgImageURL,
						MinStepSeconds:         input.MinStepSeconds,
						ExpertScenarioID:       expertScenarioOf(input.ExpertScenarioID),
						ExpertEstimatedMinutes: input.ExpertEstimatedMinutes,
					}
				},
				DtoToMap: func(input dto.EditChallengeInput) map[string]any {
					updates := make(map[string]any)
					if input.Number != nil {
						updates["number"] = *input.Number
					}
					if input.ScenarioID != nil {
						updates["scenario_id"] = *input.ScenarioID
					}
					if input.PublishAt != nil {
						updates["publish_at"] = *input.PublishAt
					}
					if input.TitleFr != nil {
						updates["title_fr"] = *input.TitleFr
					}
					if input.TitleEn != nil {
						updates["title_en"] = *input.TitleEn
					}
					if input.HookFr != nil {
						updates["hook_fr"] = *input.HookFr
					}
					if input.HookEn != nil {
						updates["hook_en"] = *input.HookEn
					}
					if input.EstimatedMinutes != nil {
						updates["estimated_minutes"] = *input.EstimatedMinutes
					}
					if input.OgImageURL != nil {
						updates["og_image_url"] = *input.OgImageURL
					}
					if input.MinStepSeconds != nil {
						updates["min_step_seconds"] = *input.MinStepSeconds
					}
					if input.ExpertScenarioID != nil {
						updates["expert_scenario_id"] = expertScenarioUpdate(*input.ExpertScenarioID)
					}
					if input.ExpertEstimatedMinutes != nil {
						updates["expert_estimated_minutes"] = *input.ExpertEstimatedMinutes
					}
					return updates
				},
			},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Admin): "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			Actions: []entityManagementInterfaces.ActionConfig{
				{
					Name:        "weekly-mail-preview",
					Method:      http.MethodGet,
					Scope:       entityManagementInterfaces.ActionScopeItem,
					Handler:     challengeMailRoutes.PreviewHandler,
					Role:        access.RoleAdministrator,
					Access:      access.AccessRule{Type: access.AdminOnly},
					Description: "Preview this challenge's weekly mail in ?lang=fr|en, its personal links carrying a placeholder (admin only)",
					ResponseDTO: dto.ChallengeMailPreviewOutput{},
				},
				{
					Name:        "weekly-mail-test",
					Method:      http.MethodPost,
					Scope:       entityManagementInterfaces.ActionScopeItem,
					Handler:     challengeMailRoutes.TestHandler,
					Role:        access.RoleAdministrator,
					Access:      access.AccessRule{Type: access.AdminOnly},
					Description: "Mail this challenge's weekly mail to the calling administrator's own address; nothing is recorded (admin only)",
					RequestDTO:  dto.ChallengeMailTestInput{},
					ResponseDTO: dto.ChallengeMailTestOutput{},
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "challenges",
				EntityName: "Challenge",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List all challenges", Description: "Every challenge, published or not (admin only)", Tags: []string{"challenges"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a challenge", Description: "A challenge by ID (admin only)", Tags: []string{"challenges"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a challenge", Description: "Schedule a public challenge (admin only)", Tags: []string{"challenges"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Update a challenge", Description: "Update a public challenge (admin only)", Tags: []string{"challenges"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a challenge", Description: "Delete a public challenge (admin only)", Tags: []string{"challenges"}, Security: true},
			},
		},
	)
}

// expertScenarioUpdate is the expert_scenario_id an edit writes: the nil UUID
// writes NULL, which a pointer field could not otherwise say.
func expertScenarioUpdate(id uuid.UUID) *uuid.UUID {
	return expertScenarioOf(&id)
}

// expertScenarioOf reads the nil UUID as no expert level.
func expertScenarioOf(id *uuid.UUID) *uuid.UUID {
	if id == nil || *id == uuid.Nil {
		return nil
	}
	return id
}
