package registration

import (
	"net/http"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/dto"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
)

func RegisterSshKey(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[authModels.SshKey, dto.CreateSshKeyInput, dto.EditSshKeyInput, dto.SshKeyOutput](
		service,
		"SshKey",
		entityManagementInterfaces.TypedEntityRegistration[authModels.SshKey, dto.CreateSshKeyInput, dto.EditSshKeyInput, dto.SshKeyOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[authModels.SshKey, dto.CreateSshKeyInput, dto.EditSshKeyInput, dto.SshKeyOutput]{
				DtoToMap: entityManagementInterfaces.DefaultDtoToMap[dto.EditSshKeyInput, authModels.SshKey](),
				// An empty name has always been ignored rather than saved.
				Extra: func(input dto.EditSshKeyInput, updates map[string]any) {
					if input.KeyName != nil && *input.KeyName == "" {
						delete(updates, "key_name")
					}
				},
			},
			// owner_ids is populated on create by the generic AddEntity controller;
			// a future non-generic create path that skips it would make rows
			// admin-only-visible. Scopes the member GET list to keys the caller owns.
			OwnershipConfig: &access.OwnershipConfig{
				OwnerField:  "OwnerIDs",
				Operations:  []string{"read"},
				AdminBypass: true,
				ArrayOwner:  true,
			},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Member): "(" + http.MethodGet + ")",
					string(authModels.Admin):  "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "ssh-keys",
				EntityName: "SshKey",
				GetAll: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Get SSH Keys",
					Description: "Retrieves all available SSH keys",
					Security:    true,
				},
				Create: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Create SSH Key",
					Description: "Adds a new SSH key to the database",
					Security:    true,
				},
				Update: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Update SSH Key",
					Description: "Updates an SSH key in the database",
					Security:    true,
				},
				Delete: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Delete SSH Key",
					Description: "Deletes an SSH key from the database",
					Security:    true,
				},
			},
		},
	)
}
