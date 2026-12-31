package entityRegistration

import (
	"encoding/json"

	access "soli/formations/src/auth/access"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/organizations/dto"
	organizationHooks "soli/formations/src/organizations/hooks"
	"soli/formations/src/organizations/models"
	"soli/formations/src/organizations/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func RegisterOrganization(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.Organization, dto.CreateOrganizationInput, dto.EditOrganizationInput, dto.OrganizationOutput](
		service,
		"Organization",
		entityManagementInterfaces.TypedEntityRegistration[models.Organization, dto.CreateOrganizationInput, dto.EditOrganizationInput, dto.OrganizationOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.Organization, dto.CreateOrganizationInput, dto.EditOrganizationInput, dto.OrganizationOutput]{
				ModelToDto: func(org *models.Organization) (dto.OrganizationOutput, error) {
					output := dto.OrganizationOutput{
						ID:                          org.ID,
						Name:                        org.Name,
						DisplayName:                 org.DisplayName,
						Description:                 org.Description,
						OwnerUserID:                 org.OwnerUserID,
						SubscriptionPlanID:          org.SubscriptionPlanID,
						IsPersonal:                  org.IsPersonal,
						OrganizationType:            string(org.OrganizationType),
						MaxGroups:                   org.MaxGroups,
						MaxMembers:                  org.MaxMembers,
						IsActive:                    org.IsActive,
						IncusUIEnabled:              org.IncusUIEnabled,
						RequireServerRuns:           org.RequireServerRuns,
						Metadata:                    org.Metadata,
						AllowedBackends:             org.AllowedBackends,
						DefaultBackend:              org.DefaultBackend,
						IdleWindowEphemeralSeconds:  org.IdleWindowEphemeralSeconds,
						IdleWindowPersistentSeconds: org.IdleWindowPersistentSeconds,
						IdleWindowHardCapSeconds:    org.IdleWindowHardCapSeconds,
						RetentionDays:               org.RetentionDays,
						ReportArchiveYears:          org.ReportArchiveYears,
						ExtraDiskQuotaGB:            org.ExtraDiskQuotaGB,
						Siret:                       org.Siret,
						TrainingDeclarationNumber:   org.TrainingDeclarationNumber,
						CreatedAt:                   org.CreatedAt,
						UpdatedAt:                   org.UpdatedAt,
					}

					// Include members if loaded
					if len(org.Members) > 0 {
						members := make([]dto.OrganizationMemberOutput, 0, len(org.Members))
						for _, member := range org.Members {
							members = append(members, dto.OrganizationMemberOutput{
								ID:             member.ID,
								OrganizationID: member.OrganizationID,
								UserID:         member.UserID,
								Role:           member.Role,
								InvitedBy:      member.InvitedBy,
								JoinedAt:       member.JoinedAt,
								IsActive:       member.IsActive,
								Metadata:       member.Metadata,
								CreatedAt:      member.CreatedAt,
								UpdatedAt:      member.UpdatedAt,
							})
						}
						output.Members = &members
					}

					// Include groups if loaded
					if len(org.Groups) > 0 {
						groups := make([]dto.GroupSummary, 0, len(org.Groups))
						for _, group := range org.Groups {
							groups = append(groups, dto.GroupSummary{
								ID:          group.ID,
								Name:        group.Name,
								DisplayName: group.DisplayName,
								MemberCount: group.GetMemberCount(),
								IsActive:    !group.IsArchived(),
							})
						}
						output.Groups = &groups
					}

					// member_count needs the caller: organizationMemberCounts fills it.
					groupCount := 0
					if len(org.Groups) > 0 {
						groupCount = len(org.Groups)
					} else {
						var count int64
						sqldb.DB.Model(&groupModels.ClassGroup{}).Where("organization_id = ?", org.ID).Count(&count)
						groupCount = int(count)
					}

					output.GroupCount = &groupCount

					return output, nil
				},
				DtoToModel: func(input dto.CreateOrganizationInput) *models.Organization {
					org := &models.Organization{
						Name:               input.Name,
						DisplayName:        input.DisplayName,
						Description:        input.Description,
						SubscriptionPlanID: input.SubscriptionPlanID,
						MaxGroups:          input.MaxGroups,
						MaxMembers:         input.MaxMembers,
						Metadata:           input.Metadata,
						IsActive:           true,
					}
					if org.MaxGroups == 0 {
						org.MaxGroups = models.DefaultTeamMaxGroups
					}
					if org.MaxMembers == 0 {
						// Was 50 here while the model and ConvertToTeam used 100, so
						// the limit an organization got depended on which endpoint
						// created it (#458).
						org.MaxMembers = models.DefaultTeamMaxMembers
					}
					return org
				},
				DtoToMap: func(input dto.EditOrganizationInput) map[string]any {
					updates := make(map[string]any)
					if input.Name != nil {
						updates["name"] = *input.Name
					}
					if input.DisplayName != nil {
						updates["display_name"] = *input.DisplayName
					}
					if input.Description != nil {
						updates["description"] = *input.Description
					}
					if input.SubscriptionPlanID != nil {
						updates["subscription_plan_id"] = *input.SubscriptionPlanID
					}
					if input.MaxGroups != nil {
						updates["max_groups"] = *input.MaxGroups
					}
					if input.MaxMembers != nil {
						updates["max_members"] = *input.MaxMembers
					}
					if input.IsActive != nil {
						updates["is_active"] = *input.IsActive
					}
					if input.IncusUIEnabled != nil {
						updates["incus_ui_enabled"] = *input.IncusUIEnabled
					}
					if input.RequireServerRuns != nil {
						updates["require_server_runs"] = *input.RequireServerRuns
					}
					if input.Metadata != nil {
						updates["metadata"] = *input.Metadata
					}
					if input.AllowedBackends != nil {
						jsonBytes, err := json.Marshal(*input.AllowedBackends)
						if err == nil {
							updates["allowed_backends"] = string(jsonBytes)
						}
					}
					if input.DefaultBackend != nil {
						updates["default_backend"] = *input.DefaultBackend
					}
					if input.IdleWindowEphemeralSeconds != nil {
						updates["idle_window_ephemeral_seconds"] = *input.IdleWindowEphemeralSeconds
					}
					if input.IdleWindowPersistentSeconds != nil {
						updates["idle_window_persistent_seconds"] = *input.IdleWindowPersistentSeconds
					}
					if input.IdleWindowHardCapSeconds != nil {
						updates["idle_window_hard_cap_seconds"] = *input.IdleWindowHardCapSeconds
					}
					if input.RetentionDays != nil {
						updates["retention_days"] = *input.RetentionDays
					}
					if input.ReportArchiveYears != nil {
						updates["report_archive_years"] = *input.ReportArchiveYears
					}
					if input.ExtraDiskQuotaGB != nil {
						updates["extra_disk_quota_gb"] = extraDiskQuotaUpdate(*input.ExtraDiskQuotaGB)
					}
					if input.Siret != nil {
						updates["siret"] = *input.Siret
					}
					if input.TrainingDeclarationNumber != nil {
						updates["training_declaration_number"] = *input.TrainingDeclarationNumber
					}
					return updates
				},
			},
			Computed: organizationMemberCounts,
			Access: &access.EntityAccess{
				Read:   models.OrganizationReaders,
				Create: organizationHooks.OrganizationCreators,
				Update: models.OrganizationManagers,
				Delete: models.OrganizationOwners,
			},
			// Read by /users/me/permissions only: reads follow OrganizationReaders.
			MembershipConfig: &entityManagementInterfaces.MembershipConfig{
				MemberTable:     "organization_members",
				EntityIDColumn:  "organization_id",
				UserIDColumn:    "user_id",
				RoleColumn:      "role",
				IsActiveColumn:  "is_active",
				FeatureProvider: services.NewOrganizationFeatureProvider(sqldb.DB),
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "organizations",
				EntityName: "Organization",
				GetAll: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "List all organizations",
					Description: "Retrieve all organizations (system admin only) or organizations the user is a member of",
					Security:    true,
				},
				GetOne: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Get organization details",
					Description: "Retrieve a specific organization by ID",
					Security:    true,
				},
				Create: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Create a new organization",
					Description: "Create a new organization. The creator becomes the organization owner.",
					Security:    true,
				},
				Update: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Update an organization",
					Description: "Update organization details (owner or manager only)",
					Security:    true,
				},
				Delete: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Delete an organization",
					Description: "Delete an organization (owner only, cannot delete personal organizations)",
					Security:    true,
				},
			},
		},
	)
}

// organizationMemberCounts fills member_count on a page of organizations,
// with or without their members included: models.ActiveMemberCountsReadBy.
func organizationMemberCounts(c *gin.Context, items []*dto.OrganizationOutput) error {
	ids := make([]uuid.UUID, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	caller := access.Caller{UserID: c.GetString("userId"), Roles: c.GetStringSlice("userRoles")}
	counts, err := models.ActiveMemberCountsReadBy(sqldb.DB, caller, ids)
	if err != nil {
		return err
	}
	for _, item := range items {
		count := counts[item.ID]
		item.MemberCount = &count
	}
	return nil
}

// extraDiskQuotaUpdate is the column value of an edited extra-disk quota:
// ExtraDiskQuotaPlatformDefault clears it (a PATCH cannot carry a null).
func extraDiskQuotaUpdate(quotaGB int) any {
	if quotaGB == models.ExtraDiskQuotaPlatformDefault {
		return nil
	}
	return quotaGB
}
