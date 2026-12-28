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
// (#713), the trainers of an organization write its own, and the members whose
// plan follows them read the public ones, as MachineTemplate reads public and
// organization rows.
func RegisterLearningPath(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.LearningPath, dto.CreateLearningPathInput, dto.EditLearningPathInput, dto.LearningPathOutput](
		service,
		"LearningPath",
		entityManagementInterfaces.TypedEntityRegistration[models.LearningPath, dto.CreateLearningPathInput, dto.EditLearningPathInput, dto.LearningPathOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.LearningPath, dto.CreateLearningPathInput, dto.EditLearningPathInput, dto.LearningPathOutput]{
				DtoToMap: entityManagementInterfaces.DefaultDtoToMap[dto.EditLearningPathInput, models.LearningPath](),
			},
			Computed: learningPathComputed,
			Access: &access.EntityAccess{
				Read:   scenarioHooks.LearningPathReaders,
				Create: scenarioHooks.LearningPathAuthors,
				Update: scenarioHooks.LearningPathManagers,
				Delete: scenarioHooks.LearningPathManagers,
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "learning-paths",
				EntityName: "LearningPath",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List learning paths", Description: "The public paths, for a member whose plan follows paths; an organization's shared paths, for those who teach there, and all its paths, for its managers; the caller's own, while they teach in its organization. scenario_ids holds only the labs that still resolve; permissions tells whether the caller may edit and delete each path", Tags: []string{"learning-paths"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a learning path", Tags: []string{"learning-paths"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a learning path", Description: "A path of an organization where the caller teaches, with a plan that runs classrooms; a public or platform path, administrators only. The caller is its author. scenario_ids is the ordered list of labs, each once, that the caller may assign: the organization's own and the public catalogue's (GET /organizations/{id}/learning-path-labs); a public path holds public catalogue labs only. Title up to 200 characters, description up to 2000", Tags: []string{"learning-paths"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Edit a learning path", Description: "Its author while they teach in its organization, or a manager of it; administrators. scenario_ids, when sent, replaces the labs and is checked as on create", Tags: []string{"learning-paths"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a learning path", Description: "Its author while they teach in its organization, or a manager of it; administrators", Tags: []string{"learning-paths"}, Security: true},
			},
		},
	)
}

// learningPathComputed fills what a page of paths needs besides its rows.
func learningPathComputed(c *gin.Context, items []*dto.LearningPathOutput) error {
	if err := labsStillOnPaths(c, items); err != nil {
		return err
	}
	return countClassesOnPaths(items)
}

func countClassesOnPaths(items []*dto.LearningPathOutput) error {
	ids := make([]uuid.UUID, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	counts, err := models.ClassesUsingPaths(sqldb.DB, ids)
	for _, item := range items {
		item.ClassesCount = counts[item.ID]
	}
	return err
}

// labsStillOnPaths leaves on each path read only the labs that still resolve
// (models.ResolvingLabs), with one query per lab source on the page: the
// public paths, the platform's drafts, and each organization's paths.
func labsStillOnPaths(_ *gin.Context, items []*dto.LearningPathOutput) error {
	sourceOf := func(item *dto.LearningPathOutput) models.LabSource {
		return models.LabSourceOf(&models.LearningPath{IsPublic: item.IsPublic, OrganizationID: item.OrganizationID})
	}
	idsBySource := map[models.LabSource][]uuid.UUID{}
	for _, item := range items {
		source := sourceOf(item)
		idsBySource[source] = append(idsBySource[source], item.ScenarioIDs...)
	}
	resolvingBySource := map[models.LabSource]map[uuid.UUID]bool{}
	for source, ids := range idsBySource {
		resolving, err := models.ResolvingLabs(sqldb.DB, ids, source)
		if err != nil {
			return err
		}
		resolvingBySource[source] = resolving
	}
	for _, item := range items {
		item.ScenarioIDs = models.KeepResolvingInOrder(item.ScenarioIDs, resolvingBySource[sourceOf(item)])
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
