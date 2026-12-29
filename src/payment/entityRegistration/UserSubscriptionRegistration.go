package registration

import (
	"net/http"

	access "soli/formations/src/auth/access"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/payment/dto"
	"soli/formations/src/payment/models"
)

func RegisterUserSubscription(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.UserSubscription, dto.CreateUserSubscriptionInput, dto.UpdateUserSubscriptionInput, dto.UserSubscriptionOutput](
		service,
		"UserSubscription",
		entityManagementInterfaces.TypedEntityRegistration[models.UserSubscription, dto.CreateUserSubscriptionInput, dto.UpdateUserSubscriptionInput, dto.UserSubscriptionOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.UserSubscription, dto.CreateUserSubscriptionInput, dto.UpdateUserSubscriptionInput, dto.UserSubscriptionOutput]{
				ModelToDto: func(subscription *models.UserSubscription) (dto.UserSubscriptionOutput, error) {
					return dto.UserSubscriptionOutput{
						ID:                   subscription.ID,
						UserID:               subscription.UserID,
						SubscriptionPlanID:   subscription.SubscriptionPlanID,
						StripeSubscriptionID: subscription.StripeSubscriptionID,
						StripeCustomerID:     subscription.StripeCustomerID,
						Status:               subscription.Status,
						SubscriptionType:     subscription.SubscriptionType,
						CurrentPeriodStart:   subscription.CurrentPeriodStart,
						CurrentPeriodEnd:     subscription.CurrentPeriodEnd,
						CancelAtPeriodEnd:    subscription.CancelAtPeriodEnd,
						CancelledAt:          subscription.CancelledAt,
						ExpiresAt:            subscription.ExpiresAt,
						SubscriptionBatchID:  subscription.SubscriptionBatchID,
						AssignedByUserID:     subscription.AssignedByUserID,
						PaidDirectly:         subscription.PaidDirectly,
						CreatedAt:            subscription.CreatedAt,
						UpdatedAt:            subscription.UpdatedAt,
					}, nil
				},
				DtoToModel: func(input dto.CreateUserSubscriptionInput) *models.UserSubscription {
					return &models.UserSubscription{
						UserID:             input.UserID,
						SubscriptionPlanID: input.SubscriptionPlanID,
						Status:             "incomplete",
					}
				},
				DtoToMap: nil,
			},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					// Member has no generic CRUD access — use dedicated routes (/current, /all, /checkout, etc.)
					string(authModels.Admin): "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodDelete + "|" + http.MethodPatch + ")",
				},
			},
			OwnershipConfig: &access.OwnershipConfig{
				OwnerField:  "UserID",
				Operations:  []string{"create", "update", "delete"},
				AdminBypass: true,
			},
			SubEntities: []any{models.SubscriptionPlan{}},
			// Preload the belongs-to plan by its real (singular) field name.
			// Without this, the legacy getPreloadString path pluralizes the
			// sub-entity type to "SubscriptionPlans" — a relation that does not
			// exist on UserSubscription — so a generic GetEntity (e.g. the delete
			// pre-fetch) fails before any hook runs. DefaultIncludes routes both
			// GetEntity and GetAllEntities through the exact-field-name preload.
			DefaultIncludes: []string{"SubscriptionPlan"},
		},
	)
}
