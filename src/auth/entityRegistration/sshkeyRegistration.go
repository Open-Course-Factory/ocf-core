package registration

import (
	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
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
			// admin-only-visible.
			Access: &access.EntityAccess{
				Read:  rules.Owner("OwnerIDs"),
				Write: rules.AdminOnly(),
			},
			Doc: "A named SSH private key, stored encrypted.",
			// The generated summaries would write "a ssh key".
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				GetAll: &entityManagementInterfaces.SwaggerOperation{Summary: "List SSH keys"},
				GetOne: &entityManagementInterfaces.SwaggerOperation{Summary: "Get an SSH key"},
				Create: &entityManagementInterfaces.SwaggerOperation{Summary: "Create an SSH key"},
				Update: &entityManagementInterfaces.SwaggerOperation{Summary: "Edit an SSH key"},
				Delete: &entityManagementInterfaces.SwaggerOperation{Summary: "Delete an SSH key"},
			},
		},
	)
}
