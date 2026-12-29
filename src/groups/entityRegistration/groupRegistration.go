package groupRegistration

import (
	"net/http"
	access "soli/formations/src/auth/access"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/groups/dto"
	groupHooks "soli/formations/src/groups/hooks"
	"soli/formations/src/groups/models"
	groupRoutes "soli/formations/src/groups/routes"

	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
	"gorm.io/gorm"
)

func RegisterGroup(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.ClassGroup, dto.CreateGroupInput, dto.EditGroupInput, dto.GroupOutput](
		service,
		"ClassGroup",
		entityManagementInterfaces.TypedEntityRegistration[models.ClassGroup, dto.CreateGroupInput, dto.EditGroupInput, dto.GroupOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.ClassGroup, dto.CreateGroupInput, dto.EditGroupInput, dto.GroupOutput]{
				ModelToDto: func(model *models.ClassGroup) (dto.GroupOutput, error) {
					output := dto.GroupModelToGroupOutput(model)
					return *output, nil
				},
				DtoToModel: func(input dto.CreateGroupInput) *models.ClassGroup {
					maxMembers := input.MaxMembers
					if maxMembers == 0 {
						maxMembers = 50
					}
					return &models.ClassGroup{
						Name:               input.Name,
						DisplayName:        input.DisplayName,
						Description:        input.Description,
						OrganizationID:     &input.OrganizationID,
						ParentGroupID:      input.ParentGroupID,
						SubscriptionPlanID: input.SubscriptionPlanID,
						MaxMembers:         maxMembers,
						ExpiresAt:          input.ExpiresAt,
						Metadata:           input.Metadata,
					}
				},
				DtoToMap: func(input dto.EditGroupInput) map[string]any {
					updates := make(map[string]any)
					if input.DisplayName != nil {
						updates["display_name"] = *input.DisplayName
					}
					if input.Description != nil {
						updates["description"] = *input.Description
					}
					if input.OrganizationID != nil {
						updates["organization_id"] = *input.OrganizationID
					}
					if input.ParentGroupID != nil {
						updates["parent_group_id"] = *input.ParentGroupID
					}
					if input.SubscriptionPlanID != nil {
						updates["subscription_plan_id"] = *input.SubscriptionPlanID
					}
					if input.MaxMembers != nil {
						updates["max_members"] = *input.MaxMembers
					}
					if input.ExpiresAt != nil {
						updates["expires_at"] = *input.ExpiresAt
					}
					if input.Metadata != nil {
						updates["metadata"] = *input.Metadata
					}
					if input.CourseDays != nil {
						updates["course_days"] = pq.StringArray(*input.CourseDays)
					}
					if input.ConventionReference != nil {
						updates["convention_reference"] = *input.ConventionReference
					}
					return updates
				},
			},
			// Who may do what with a class. Archive and unarchive follow Update.
			Access: &access.EntityAccess{
				Read:   models.ClassReaders,
				Create: groupHooks.ClassCreators,
				Update: models.ClassManagers,
				Delete: models.ClassDeleters,
			},
			// Read by /users/me/permissions only: reads follow ClassReaders.
			MembershipConfig: &entityManagementInterfaces.MembershipConfig{
				MemberTable:    "group_members",
				EntityIDColumn: "group_id",
				UserIDColumn:   "user_id",
				RoleColumn:     "role",
				IsActiveColumn: "is_active",
			},
			DefaultIncludes: []string{"Members"},
			// Archiving (#491): archived_at is deliberately absent from
			// EditGroupInput: the archive actions are its only writers.
			Archivable: true,
			Actions: []entityManagementInterfaces.ActionConfig{
				{
					Name:   "archive-preview",
					Method: http.MethodGet,
					Scope:  entityManagementInterfaces.ActionScopeItem,
					Handler: func(db *gorm.DB) gin.HandlerFunc {
						return groupRoutes.NewArchivePreviewController(db).Preview
					},
					Role: string(authModels.Member),
					// SelfScoped like PATCH: the handler itself checks
					// GroupService.CanUserManageGroup, the one owner of "may this
					// caller act on this class".
					Access:      access.AccessRule{Type: access.SelfScoped},
					Description: "Preview what archiving this class means for its members (group owner, manager or organization manager)",
					ResponseDTO: dto.ArchivePreviewOutput{},
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "class-groups",
				EntityName: "ClassGroup",
				GetAll: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Récupérer tous les groupes",
					Description: "Retourne la liste de tous les groupes (classes, équipes, etc.)",
					Tags:        []string{"class-groups"},
					Security:    true,
				},
				GetOne: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Récupérer un groupe",
					Description: "Retourne les détails complets d'un groupe spécifique",
					Tags:        []string{"class-groups"},
					Security:    true,
				},
				Create: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Créer un groupe",
					Description: "Crée un nouveau groupe (classe, équipe, etc.)",
					Tags:        []string{"class-groups"},
					Security:    true,
				},
				Update: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Mettre à jour un groupe",
					Description: "Met à jour les informations d'un groupe",
					Tags:        []string{"class-groups"},
					Security:    true,
				},
				Delete: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Supprimer un groupe",
					Description: "Supprime un groupe (les membres sont également retirés)",
					Tags:        []string{"class-groups"},
					Security:    true,
				},
			},
		},
	)
}
