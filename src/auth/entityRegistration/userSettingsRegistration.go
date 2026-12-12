package registration

import (
	"net/http"
	"time"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/dto"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
)

// RegisterUserSettings offers no generic create: the row is created by services.GetOrCreateUserSettings, with the defaults.
func RegisterUserSettings(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[authModels.UserSettings, struct{}, dto.EditUserSettingsInput, dto.UserSettingsOutput](
		service,
		"UserSetting",
		entityManagementInterfaces.TypedEntityRegistration[authModels.UserSettings, struct{}, dto.EditUserSettingsInput, dto.UserSettingsOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[authModels.UserSettings, struct{}, dto.EditUserSettingsInput, dto.UserSettingsOutput]{
				ModelToDto: func(model *authModels.UserSettings) (dto.UserSettingsOutput, error) {
					return UserSettingsToOutput(model), nil
				},
				DtoToMap: func(input dto.EditUserSettingsInput) map[string]any {
					updateMap := make(map[string]any)
					if input.DefaultLandingPage != nil {
						updateMap["default_landing_page"] = *input.DefaultLandingPage
					}
					if input.PreferredLanguage != nil {
						updateMap["preferred_language"] = *input.PreferredLanguage
					}
					if input.Timezone != nil {
						updateMap["timezone"] = *input.Timezone
					}
					if input.Theme != nil {
						updateMap["theme"] = *input.Theme
					}
					if input.CompactMode != nil {
						updateMap["compact_mode"] = *input.CompactMode
					}
					if input.EmailNotifications != nil {
						updateMap["email_notifications"] = *input.EmailNotifications
					}
					if input.DesktopNotifications != nil {
						updateMap["desktop_notifications"] = *input.DesktopNotifications
					}
					// The date is consent evidence (RGPD): the server stamps its own
					// time, never the client's. A null leaves it as it is, so a
					// user cannot erase their consent record.
					if input.RecordingAcknowledgedAt != nil {
						updateMap["recording_acknowledged_at"] = time.Now().UTC()
					}
					return updateMap
				},
			},
			OwnershipConfig: &access.OwnershipConfig{OwnerField: "UserID", Operations: []string{"read", "update"}, AdminBypass: true},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Member): "(" + http.MethodGet + "|" + http.MethodPatch + ")",
					string(authModels.Admin):  "(" + http.MethodGet + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "user-settings",
				EntityName: "UserSetting",
				GetAll: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Get all user settings",
					Description: "Returns all user settings (admin only)",
					Tags:        []string{"user-settings"},
					Security:    true,
				},
				GetOne: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Get user settings",
					Description: "Returns settings for a specific user",
					Tags:        []string{"user-settings"},
					Security:    true,
				},
				Update: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Update user settings",
					Description: "Updates user preferences and settings",
					Tags:        []string{"user-settings"},
					Security:    true,
				},
				Delete: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Delete user settings",
					Description: "Deletes user settings (admin only)",
					Tags:        []string{"user-settings"},
					Security:    true,
				},
			},
		},
	)
}

// UserSettingsToOutput is the one settings model-to-output mapping, shared with /auth/me.
func UserSettingsToOutput(model *authModels.UserSettings) dto.UserSettingsOutput {
	return dto.UserSettingsOutput{
		ID:                      model.ID,
		UserID:                  model.UserID,
		DefaultLandingPage:      model.DefaultLandingPage,
		PreferredLanguage:       model.PreferredLanguage,
		Timezone:                model.Timezone,
		Theme:                   model.Theme,
		CompactMode:             model.CompactMode,
		EmailNotifications:      model.EmailNotifications,
		DesktopNotifications:    model.DesktopNotifications,
		PasswordLastChanged:     model.PasswordLastChanged,
		TwoFactorEnabled:        model.TwoFactorEnabled,
		RecordingAcknowledgedAt: model.RecordingAcknowledgedAt,
		CreatedAt:               model.CreatedAt,
		UpdatedAt:               model.UpdatedAt,
	}
}
