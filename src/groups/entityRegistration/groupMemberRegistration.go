package groupRegistration

import (
	"net/http"
	"sync"
	"time"

	"soli/formations/src/auth/access"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/groups/dto"
	"soli/formations/src/groups/models"
	"soli/formations/src/groups/services"
	"soli/formations/src/utils"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// casdoorUserCacheTTL is the duration cached user entries remain valid.
const casdoorUserCacheTTL = 30 * time.Second

// userCache caches Casdoor users to prevent redundant HTTP calls during
// group member DTO conversion. The entity management framework calls
// ModelToDto per item, so without a cache every list request triggers
// N sequential HTTP calls (one per member). On the first cache miss the
// cache bulk-loads ALL users with a single GetUsers() call, turning the
// N+1 problem into a single HTTP round-trip.
var userCache = &casdoorUserCache{
	fetchAllUsers: casdoorsdk.GetUsers,
	fetchUserByID: casdoorsdk.GetUserByUserId,
}

type casdoorUserCache struct {
	mu        sync.Mutex
	users     map[string]*casdoorsdk.User // keyed by Casdoor user ID (e.g. "abc123/username")
	fetchedAt time.Time
	// Injected fetchers for testability — default to Casdoor SDK functions
	fetchAllUsers func() ([]*casdoorsdk.User, error)
	fetchUserByID func(string) (*casdoorsdk.User, error)
}

// get returns a Casdoor user from cache, bulk-loading all users on the
// first miss or when the cache has expired.
func (c *casdoorUserCache) get(userID string) (*casdoorsdk.User, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Return from cache if still fresh
	if c.users != nil && time.Since(c.fetchedAt) < casdoorUserCacheTTL {
		return c.users[userID], nil
	}

	// Bulk-load all users with a single HTTP call
	allUsers, err := c.fetchAllUsers()
	if err != nil {
		// Fallback: fetch just this one user
		user, err := c.fetchUserByID(userID)
		return user, err
	}

	c.users = make(map[string]*casdoorsdk.User, len(allUsers))
	for _, u := range allUsers {
		c.users[u.Id] = u
	}
	c.fetchedAt = time.Now()

	return c.users[userID], nil
}

func enrichGroupMemberWithUser(output *dto.GroupMemberOutput) *dto.GroupMemberOutput {
	if output.UserID == "" {
		return output
	}

	user, err := userCache.get(output.UserID)
	if err != nil {
		utils.Debug("Failed to fetch user %s from Casdoor: %v", output.UserID, err)
		return output
	}

	if user == nil {
		utils.Debug("User %s not found in Casdoor", output.UserID)
		return output
	}

	output.User = &dto.UserSummary{
		ID:          user.Id,
		Name:        user.Name,
		DisplayName: user.DisplayName,
		Email:       user.Email,
		Username:    user.Name,
	}

	if output.User.DisplayName == "" {
		output.User.DisplayName = user.Name
	}

	return output
}

// rosterEmailRedactor keeps a roster row's email for the user themselves,
// platform administrators (access.CanSeeContactDetails) and whoever manages
// the class (GroupService.CanUserManageGroup, the rule that lets them add and
// remove its members). Classmates keep the name and the role. It fails
// closed: no caller or a failed check strips the email.
func rosterEmailRedactor(c *gin.Context, dtoPtr any, db *gorm.DB) error {
	wrapper, ok := dtoPtr.(*any)
	if !ok {
		return nil
	}
	output, ok := (*wrapper).(dto.GroupMemberOutput)
	if !ok || output.User == nil || access.CanSeeContactDetails(c, output.UserID) {
		return nil
	}
	if callerManagesClass(c, db, output.GroupID) {
		return nil
	}
	user := *output.User
	user.Email = ""
	output.User = &user
	*wrapper = output
	return nil
}

// callerManagesClass memoizes the answer per class on the request: a roster
// list asks it once per row, and an unfiltered list spans several classes.
func callerManagesClass(c *gin.Context, db *gorm.DB, groupID uuid.UUID) bool {
	callerID := c.GetString("userId")
	if callerID == "" || db == nil {
		return false
	}
	key := "rosterManagesClass:" + groupID.String()
	if known, ok := c.Get(key); ok {
		return known.(bool)
	}
	manages, err := services.NewGroupService(db).CanUserManageGroup(groupID, callerID)
	if err != nil {
		utils.Warn("rosterEmailRedactor: manage check for class %s failed: %v", groupID, err)
	}
	manages = manages && err == nil
	c.Set(key, manages)
	return manages
}

func RegisterGroupMember(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.GroupMember, dto.CreateGroupMemberInput, dto.UpdateGroupMemberRoleInput, dto.GroupMemberOutput](
		service,
		"GroupMember",
		entityManagementInterfaces.TypedEntityRegistration[models.GroupMember, dto.CreateGroupMemberInput, dto.UpdateGroupMemberRoleInput, dto.GroupMemberOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.GroupMember, dto.CreateGroupMemberInput, dto.UpdateGroupMemberRoleInput, dto.GroupMemberOutput]{
				ModelToDto: func(model *models.GroupMember) (dto.GroupMemberOutput, error) {
					output := dto.GroupMemberModelToGroupMemberOutput(model)
					output = enrichGroupMemberWithUser(output)
					return *output, nil
				},
				DtoToModel: func(input dto.CreateGroupMemberInput) *models.GroupMember {
					role := input.Role
					if role == "" {
						role = models.GroupMemberRoleMember
					}
					return &models.GroupMember{
						GroupID:   input.GroupID,
						UserID:    input.UserID,
						UserEmail: input.UserEmail,
						Role:      role,
						InvitedBy: input.InvitedBy,
						JoinedAt:  time.Now(),
						IsActive:  true,
					}
				},
				// A role is the only field a PATCH may change; GroupMemberRoleChangeHook
				// authorizes it.
				DtoToMap: func(input dto.UpdateGroupMemberRoleInput) map[string]any {
					updates := make(map[string]any)
					if input.Role != "" {
						updates["role"] = input.Role
					}
					return updates
				},
			},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Member): "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
					string(authModels.Admin):  "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			MembershipConfig: &entityManagementInterfaces.MembershipConfig{
				MemberTable:      "group_members",
				EntityIDColumn:   "group_id",
				UserIDColumn:     "user_id",
				RoleColumn:       "role",
				IsActiveColumn:   "is_active",
				OrgAccessEnabled: true,
				ManagerRoles:     []string{"owner", "manager"},
				ReadableAlso:     models.MemberOfSubClassOfClassManagedBy,
				// group_members has no organization_id column of its own;
				// the org id lives on the parent class_groups row, so the
				// filter must join through class_groups to enforce org
				// owner/manager visibility (issue #288).
				OrgIDViaParent: &entityManagementInterfaces.OrgIDViaParent{
					ParentTable:       "class_groups",
					ParentJoinColumn:  "id",
					ParentOrgIDColumn: "organization_id",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "group-members",
				EntityName: "GroupMember",
				GetAll: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Récupérer tous les membres de groupe",
					Description: "Retourne la liste de tous les membres de groupes",
					Tags:        []string{"group-members"},
					Security:    true,
				},
				GetOne: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Récupérer un membre de groupe",
					Description: "Retourne les détails d'un membre de groupe spécifique",
					Tags:        []string{"group-members"},
					Security:    true,
				},
				Create: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Ajouter un membre à un groupe",
					Description: "Ajoute un utilisateur à un groupe avec un rôle spécifique",
					Tags:        []string{"group-members"},
					Security:    true,
				},
				Update: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Changer le rôle d'un membre de groupe",
					Description: "Change le rôle d'un membre (gestionnaires de la classe ou de son organisation)",
					Tags:        []string{"group-members"},
					Security:    true,
				},
				Delete: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Retirer un membre d'un groupe",
					Description: "Retire un membre d'un groupe",
					Tags:        []string{"group-members"},
					Security:    true,
				},
			},
		},
	)
	service.RegisterDtoRedactor("GroupMember", rosterEmailRedactor)
}
