package scenarioRegistration

import (
	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// RegisterLearningPath lets platform administrators publish learning paths
// (#713) and the members whose plan follows them read them, as MachineTemplate
// reads public and organization rows.
func RegisterLearningPath(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.LearningPath, dto.CreateLearningPathInput, dto.EditLearningPathInput, dto.LearningPathOutput](
		service,
		"LearningPath",
		entityManagementInterfaces.TypedEntityRegistration[models.LearningPath, dto.CreateLearningPathInput, dto.EditLearningPathInput, dto.LearningPathOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.LearningPath, dto.CreateLearningPathInput, dto.EditLearningPathInput, dto.LearningPathOutput]{
				DtoToMap: entityManagementInterfaces.DefaultDtoToMap[dto.EditLearningPathInput, models.LearningPath](),
			},
			Computed: labsStillOnPaths,
			Access: &access.EntityAccess{
				Read:   scenarioHooks.LearningPathReaders,
				Create: scenarioHooks.LearningPathAuthors,
				Update: scenarioHooks.LearningPathManagers,
				Delete: scenarioHooks.LearningPathManagers,
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "learning-paths",
				EntityName: "LearningPath",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List learning paths", Description: "The public paths, for a member whose plan follows paths; an organization's shared paths, for its members; the caller's own. scenario_ids holds only the labs that still resolve", Tags: []string{"learning-paths"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a learning path", Tags: []string{"learning-paths"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a learning path", Description: "Administrators only. scenario_ids is the ordered list of labs, each once; a public path holds public catalogue labs only", Tags: []string{"learning-paths"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Edit a learning path", Description: "Administrators only. scenario_ids, when sent, replaces the labs", Tags: []string{"learning-paths"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a learning path", Description: "Administrators only", Tags: []string{"learning-paths"}, Security: true},
			},
		},
	)
}

// labsStillOnPaths leaves on each path read only the labs that still resolve
// (models.ResolvingLabs), with one query for the page's public paths and one
// for the others.
func labsStillOnPaths(_ *gin.Context, items []*dto.LearningPathOutput) error {
	idsByPublicity := map[bool][]uuid.UUID{}
	for _, item := range items {
		idsByPublicity[item.IsPublic] = append(idsByPublicity[item.IsPublic], item.ScenarioIDs...)
	}
	resolvingByPublicity := map[bool]map[uuid.UUID]bool{}
	for public, ids := range idsByPublicity {
		resolving, err := models.ResolvingLabs(sqldb.DB, ids, public)
		if err != nil {
			return err
		}
		resolvingByPublicity[public] = resolving
	}
	for _, item := range items {
		item.ScenarioIDs = models.KeepResolvingInOrder(item.ScenarioIDs, resolvingByPublicity[item.IsPublic])
	}
	return nil
}

// RegisterLearningPathFollow lets a member follow paths for themselves, as
// BillingAddress keeps each row its owner's: they list and delete only their
// own follows, and following is creating one. A follow is never edited.
func RegisterLearningPathFollow(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.LearningPathFollow, dto.CreateLearningPathFollowInput, struct{}, dto.LearningPathFollowOutput](
		service,
		"LearningPathFollow",
		entityManagementInterfaces.TypedEntityRegistration[models.LearningPathFollow, dto.CreateLearningPathFollowInput, struct{}, dto.LearningPathFollowOutput]{
			Access: &access.EntityAccess{
				Read:   rules.Owner("UserID"),
				Create: rules.Owner("UserID"),
				Delete: rules.Owner("UserID"),
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "learning-path-follows",
				EntityName: "LearningPathFollow",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List the paths I follow", Tags: []string{"learning-path-follows"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get one of my follows", Tags: []string{"learning-path-follows"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Follow a learning path", Description: "A path the caller may read, once (409 when already followed). On a locked path, each of its labs then waits for the caller to complete the one before", Tags: []string{"learning-path-follows"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Unfollow a learning path", Description: "Lifts the path's order from the caller's launches", Tags: []string{"learning-path-follows"}, Security: true},
			},
		},
	)
}
