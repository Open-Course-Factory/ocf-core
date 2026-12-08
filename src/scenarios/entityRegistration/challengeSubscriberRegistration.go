package scenarioRegistration

import (
	"net/http"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
)

// adminReadOnly mounts only the generic read routes, for administrators: the
// mailing list is written by its public routes alone.
var adminReadOnly = entityManagementInterfaces.EntityRoles{
	Roles: map[string]string{
		string(authModels.Admin): "(" + http.MethodGet + ")",
	},
}

// RegisterChallengeSubscriber: administrators read the mailing list's
// addresses, never their token seed or hash.
func RegisterChallengeSubscriber(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.ChallengeSubscriber, dto.NoChallengeSubscriberInput, dto.NoChallengeSubscriberInput, dto.ChallengeSubscriberOutput](
		service,
		"ChallengeSubscriber",
		entityManagementInterfaces.TypedEntityRegistration[models.ChallengeSubscriber, dto.NoChallengeSubscriberInput, dto.NoChallengeSubscriberInput, dto.ChallengeSubscriberOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.ChallengeSubscriber, dto.NoChallengeSubscriberInput, dto.NoChallengeSubscriberInput, dto.ChallengeSubscriberOutput]{
				ModelToDto: func(model *models.ChallengeSubscriber) (dto.ChallengeSubscriberOutput, error) {
					return dto.ChallengeSubscriberOutput{
						ID:             model.ID,
						Email:          model.Email,
						Lang:           model.Lang,
						ConfirmedAt:    model.ConfirmedAt,
						LastSentNumber: model.LastSentNumber,
						CreatedAt:      model.CreatedAt,
					}, nil
				},
				DtoToModel: func(dto.NoChallengeSubscriberInput) *models.ChallengeSubscriber { return &models.ChallengeSubscriber{} },
				DtoToMap:   func(dto.NoChallengeSubscriberInput) map[string]any { return map[string]any{} },
			},
			Roles: adminReadOnly,
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "challenge-subscribers",
				EntityName: "ChallengeSubscriber",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List the challenge mailing list", Description: "Every address of the public challenges' mailing list, without its tokens (admin only)", Tags: []string{"challenge-subscribers"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a challenge mailing-list address", Description: "An address of the mailing list by ID, without its tokens (admin only)", Tags: []string{"challenge-subscribers"}, Security: true},
			},
		},
	)
}

// RegisterChallengeSubscriberResult: administrators read the times the
// mailing list's addresses kept.
func RegisterChallengeSubscriberResult(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.ChallengeSubscriberResult, dto.NoChallengeSubscriberInput, dto.NoChallengeSubscriberInput, dto.ChallengeSubscriberKeptResultOutput](
		service,
		"ChallengeSubscriberResult",
		entityManagementInterfaces.TypedEntityRegistration[models.ChallengeSubscriberResult, dto.NoChallengeSubscriberInput, dto.NoChallengeSubscriberInput, dto.ChallengeSubscriberKeptResultOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.ChallengeSubscriberResult, dto.NoChallengeSubscriberInput, dto.NoChallengeSubscriberInput, dto.ChallengeSubscriberKeptResultOutput]{
				ModelToDto: func(model *models.ChallengeSubscriberResult) (dto.ChallengeSubscriberKeptResultOutput, error) {
					return dto.ChallengeSubscriberKeptResultOutput{
						ID:              model.ID,
						SubscriberID:    model.SubscriberID,
						Number:          model.Number,
						Level:           model.Level,
						DurationSeconds: model.DurationSeconds,
						HintsUsed:       model.HintsUsed,
						Plausible:       model.Plausible,
						CompletedAt:     model.CompletedAt,
					}, nil
				},
				DtoToModel: func(dto.NoChallengeSubscriberInput) *models.ChallengeSubscriberResult {
					return &models.ChallengeSubscriberResult{}
				},
				DtoToMap: func(dto.NoChallengeSubscriberInput) map[string]any { return map[string]any{} },
			},
			Roles: adminReadOnly,
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "challenge-subscribers",
				EntityName: "ChallengeSubscriberResult",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List the times the mailing list kept", Description: "Every challenge time kept by a mailing-list address (admin only)", Tags: []string{"challenge-subscribers"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a kept challenge time", Description: "A challenge time kept by a mailing-list address, by ID (admin only)", Tags: []string{"challenge-subscribers"}, Security: true},
			},
		},
	)
}

// RegisterChallengeMailing: administrators read what each challenge's weekly
// mail reached; only SendWeekly writes it.
func RegisterChallengeMailing(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.ChallengeMailing, dto.NoChallengeSubscriberInput, dto.NoChallengeSubscriberInput, dto.ChallengeMailingOutput](
		service,
		"ChallengeMailing",
		entityManagementInterfaces.TypedEntityRegistration[models.ChallengeMailing, dto.NoChallengeSubscriberInput, dto.NoChallengeSubscriberInput, dto.ChallengeMailingOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.ChallengeMailing, dto.NoChallengeSubscriberInput, dto.NoChallengeSubscriberInput, dto.ChallengeMailingOutput]{
				ModelToDto: func(model *models.ChallengeMailing) (dto.ChallengeMailingOutput, error) {
					return dto.ChallengeMailingOutput{
						ID:         model.ID,
						Number:     model.Number,
						StartedAt:  model.StartedAt,
						LastSentAt: model.LastSentAt,
						Recipients: model.Recipients,
						Failed:     model.Failed,
					}, nil
				},
				DtoToModel: func(dto.NoChallengeSubscriberInput) *models.ChallengeMailing { return &models.ChallengeMailing{} },
				DtoToMap:   func(dto.NoChallengeSubscriberInput) map[string]any { return map[string]any{} },
			},
			Roles: adminReadOnly,
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "challenge-subscribers",
				EntityName: "ChallengeMailing",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List the challenges' weekly mails", Description: "Per challenge: when its weekly mail first and last left, how many addresses got it, how many sends failed (admin only)", Tags: []string{"challenge-subscribers"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a challenge's weekly mail", Description: "A challenge's weekly mail counts, by ID (admin only)", Tags: []string{"challenge-subscribers"}, Security: true},
			},
		},
	)
}
