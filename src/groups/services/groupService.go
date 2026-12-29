package services

import (
	"errors"
	"fmt"
	"time"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	entityErrors "soli/formations/src/entityManagement/errors"
	emRepositories "soli/formations/src/entityManagement/repositories"
	"soli/formations/src/entityManagement/repositories/filters"
	"soli/formations/src/groups/models"
	"soli/formations/src/groups/repositories"
	"soli/formations/src/utils"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type GroupService interface {
	// Group management.
	//
	// There is deliberately no CreateGroup here. Groups are created through the
	// generic entity route, and the placement rules this service used to hold —
	// org membership, manager role, group limit — live in
	// GroupPlacementValidationHook, on the path that actually runs (#452).
	GetGroup(groupID uuid.UUID, includeMembers bool) (*models.ClassGroup, error)
	GetUserGroups(userID string) (*[]models.ClassGroup, error)
	GetGroupsByOwner(ownerUserID string) (*[]models.ClassGroup, error)
	GetGroupsByOrganization(organizationID uuid.UUID, includes []string, classes filters.ReadScope, related emRepositories.IncludeScopes) (*[]models.ClassGroup, error)
	UpdateGroup(groupID uuid.UUID, ownerUserID string, updates map[string]any) (*models.ClassGroup, error)
	DeleteGroup(groupID uuid.UUID, ownerUserID string) error

	// Member management
	//
	// EnrolMember is the single owner of "what it takes to be in a group": the
	// group_members row AND the Casbin grant that goes with it. Both are
	// required — CheckGroupRole reads the row and nothing else, so a caller that
	// writes only the row produces a member every GroupRole gate refuses.
	//
	// It deliberately performs no permission check of its own. Callers that need
	// one do it first (AddMembersToGroup), and the two callers that cannot are
	// exactly why this exists: a group's owner is enrolled before there is
	// anyone to authorise them, and the bulk import authorises at the
	// organization level before any group exists.
	EnrolMember(groupID uuid.UUID, userID string, role models.GroupMemberRole, invitedBy string) error
	// EnrolInClassOf enrols userID as a learner of the class above groupID,
	// unless they are in it already, and refuses one deactivated there (#701: a group's learners
	// are learners of its class). For the paths that fill a group without
	// passing through its class: AddMembersToGroup (places bought for a
	// group) and the organization import. A class, which has no class above it, is left alone.
	EnrolInClassOf(groupID uuid.UUID, userID string, invitedBy string) error
	AddMembersToGroup(groupID uuid.UUID, requestingUserID string, userIDs []string, role models.GroupMemberRole) error
	RemoveMemberFromGroup(groupID uuid.UUID, requestingUserID string, userID string) error
	UpdateMemberRole(groupID uuid.UUID, requestingUserID string, userID string, newRole models.GroupMemberRole) error
	AuthorizeRoleChange(groupID uuid.UUID, requestingUserID string, member *models.GroupMember, newRole models.GroupMemberRole) error
	GetGroupMembers(groupID uuid.UUID) (*[]models.GroupMember, error)
	IsUserInGroup(groupID uuid.UUID, userID string) (bool, error)
	GetUserGroupRole(groupID uuid.UUID, userID string) (models.GroupMemberRole, error)

	// Permissions
	CanUserManageGroup(groupID uuid.UUID, userID string) (bool, error)
	CanUserAccessGroupViaOrg(groupID uuid.UUID, userID string) (bool, error) // NEW: Check org-based access
	GrantGroupPermissionsToUser(userID string, groupID uuid.UUID) error
	RevokeGroupPermissionsFromUser(userID string, groupID uuid.UUID) error

	// Casdoor sync (optional)
	SyncGroupToCasdoor(groupID uuid.UUID) error
}

type groupService struct {
	repository repositories.GroupRepository
	db         *gorm.DB
}

func NewGroupService(db *gorm.DB) GroupService {
	return &groupService{
		repository: repositories.NewGroupRepository(db),
		db:         db,
	}
}

// GetGroup retrieves a group by ID
func (gs *groupService) GetGroup(groupID uuid.UUID, includeMembers bool) (*models.ClassGroup, error) {
	return gs.repository.GetGroupByID(groupID, includeMembers)
}

// GetUserGroups returns all groups a user is a member of
func (gs *groupService) GetUserGroups(userID string) (*[]models.ClassGroup, error) {
	return gs.repository.GetGroupsByUserID(userID)
}

// GetGroupsByOwner returns all groups owned by a user
func (gs *groupService) GetGroupsByOwner(ownerUserID string) (*[]models.ClassGroup, error) {
	return gs.repository.GetGroupsByOwner(ownerUserID)
}

// GetGroupsByOrganization returns the groups of an organization that classes
// admits, their relations preloaded under related (nil: every row).
func (gs *groupService) GetGroupsByOrganization(organizationID uuid.UUID, includes []string, classes filters.ReadScope, related emRepositories.IncludeScopes) (*[]models.ClassGroup, error) {
	return gs.repository.GetGroupsByOrganization(organizationID, includes, classes, related)
}

// UpdateGroup updates a group (only owner or manager can update)
func (gs *groupService) UpdateGroup(groupID uuid.UUID, requestingUserID string, updates map[string]any) (*models.ClassGroup, error) {
	// Check if user can manage this group
	canManage, err := gs.CanUserManageGroup(groupID, requestingUserID)
	if err != nil {
		return nil, err
	}
	if !canManage {
		return nil, utils.PermissionDeniedError("manage", "group")
	}

	updatedGroup, err := gs.repository.UpdateGroup(groupID, updates)
	if err != nil {
		return nil, fmt.Errorf("failed to update group: %w", err)
	}

	return updatedGroup, nil
}

// DeleteGroup deletes a group (only owner can delete)
func (gs *groupService) DeleteGroup(groupID uuid.UUID, requestingUserID string) error {
	group, err := gs.repository.GetGroupByID(groupID, false)
	if err != nil {
		return err
	}

	// Only owner can delete
	if group.OwnerUserID != requestingUserID {
		return utils.OwnerOnlyError("group", "delete")
	}

	// Revoke all member permissions
	members, err := gs.repository.GetGroupMembers(groupID)
	if err == nil && members != nil {
		for _, member := range *members {
			gs.RevokeGroupPermissionsFromUser(member.UserID, groupID)
		}
	}

	return gs.repository.DeleteGroup(groupID)
}

// AddMembersToGroup adds multiple members to a group
// EnrolMember writes the membership row and grants the matching Casbin
// permissions. See the interface for why it does not authorise the caller.
func (gs *groupService) EnrolMember(groupID uuid.UUID, userID string, role models.GroupMemberRole, invitedBy string) error {
	member := &models.GroupMember{
		GroupID:   groupID,
		UserID:    userID,
		Role:      role,
		InvitedBy: invitedBy,
		JoinedAt:  time.Now(),
		IsActive:  true,
	}

	if err := gs.repository.AddGroupMember(member); err != nil {
		return fmt.Errorf("failed to add user %s to group %s: %w", userID, groupID, err)
	}

	// A missing grant degrades what the member may reach; it does not undo the
	// membership, and the row is what authorization reads. Warn, don't fail.
	if err := gs.GrantGroupPermissionsToUser(userID, groupID); err != nil {
		utils.Warn("Failed to grant group permissions to user %s: %v", userID, err)
	}

	return nil
}

func (gs *groupService) EnrolInClassOf(groupID uuid.UUID, userID string, invitedBy string) error {
	group, err := gs.repository.GetGroupByID(groupID, false)
	if err != nil {
		return fmt.Errorf("failed to load group %s: %w", groupID, err)
	}
	if group.ParentGroupID == nil {
		return nil
	}
	var row models.GroupMember
	err = gs.db.Where("group_id = ? AND user_id = ?", *group.ParentGroupID, userID).First(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return gs.EnrolMember(*group.ParentGroupID, userID, models.GroupMemberRoleMember, invitedBy)
	case err != nil:
		return fmt.Errorf("failed to read class membership: %w", err)
	case !row.IsActive:
		// A manager deactivated them in the class; a group must not undo it.
		return entityErrors.NewConflictError("this learner is deactivated in the class")
	default:
		return nil
	}
}

func (gs *groupService) AddMembersToGroup(groupID uuid.UUID, requestingUserID string, userIDs []string, role models.GroupMemberRole) error {
	// Check if user can manage this group
	canManage, err := gs.CanUserManageGroup(groupID, requestingUserID)
	if err != nil {
		return err
	}
	if !canManage {
		return utils.PermissionDeniedError("add members to", "group")
	}

	// Get group to check limits
	group, err := gs.repository.GetGroupByID(groupID, true)
	if err != nil {
		return err
	}

	// Check if group is full
	if err := utils.ValidateLimitNotReached(len(group.Members)+len(userIDs), group.MaxMembers, "members"); err != nil {
		return err
	}

	// Check if group is expired. Asks the model, which is what
	// GroupMemberValidationHook asks too — one owner for "is this class over".
	//
	// This used to call utils.ValidateNotExpired, which type-asserted its `any`
	// argument to `*any`. A *time.Time can never match that, so the function
	// always returned nil and expiry was never enforced on this path at all.
	if group.IsExpired() {
		return utils.ErrEntityExpired("group", groupID)
	}

	// Add each member
	for _, userID := range userIDs {
		// Check if already a member
		isMember, _ := gs.IsUserInGroup(groupID, userID)
		if isMember {
			utils.Warn("User %s is already a member of group %s", userID, groupID)
			continue
		}

		// A group's learners are its class's (#701): the class comes first.
		if role == models.GroupMemberRoleMember {
			if err = gs.EnrolInClassOf(groupID, userID, requestingUserID); err != nil {
				utils.Error("%v", err)
				continue
			}
		}
		if err = gs.EnrolMember(groupID, userID, role, requestingUserID); err != nil {
			utils.Error("%v", err)
			continue
		}

		utils.Info("User %s added to group %s with role %s", userID, groupID, role)
	}

	return nil
}

// RemoveMemberFromGroup removes a member from a group
func (gs *groupService) RemoveMemberFromGroup(groupID uuid.UUID, requestingUserID string, userID string) error {
	// Check if user can manage this group
	canManage, err := gs.CanUserManageGroup(groupID, requestingUserID)
	if err != nil {
		return err
	}
	if !canManage {
		return utils.PermissionDeniedError("remove members from", "group")
	}

	// Get group
	group, err := gs.repository.GetGroupByID(groupID, false)
	if err != nil {
		return err
	}

	// Cannot remove the owner
	if err := utils.ValidateNotOwner(userID, group.OwnerUserID, "Group"); err != nil {
		return err
	}

	// Remove member
	err = gs.repository.RemoveGroupMember(groupID, userID)
	if err != nil {
		return fmt.Errorf("failed to remove member: %w", err)
	}

	// Revoke permissions
	err = gs.RevokeGroupPermissionsFromUser(userID, groupID)
	if err != nil {
		utils.Warn("Failed to revoke permissions from user %s: %v", userID, err)
	}

	utils.Info("User %s removed from group %s", userID, groupID)
	return nil
}

// UpdateMemberRole updates a member's role in a group
func (gs *groupService) UpdateMemberRole(groupID uuid.UUID, requestingUserID string, userID string, newRole models.GroupMemberRole) error {
	member, err := gs.repository.GetGroupMember(groupID, userID)
	if err != nil || member == nil {
		return fmt.Errorf("user is not a member of this group")
	}
	if err := gs.AuthorizeRoleChange(groupID, requestingUserID, member, newRole); err != nil {
		return err
	}

	err = gs.repository.UpdateGroupMemberRole(groupID, userID, newRole)
	if err != nil {
		return fmt.Errorf("failed to update member role: %w", err)
	}

	utils.Info("User %s role updated to %s in group %s", userID, newRole, groupID)
	return nil
}

// AuthorizeRoleChange is the one owner of "may this user move this member to
// newRole". Shared by UpdateMemberRole and the GroupMember BeforeUpdate hook
// (PATCH /group-members/:id), so the two doors cannot drift.
//
// The requester must manage the class (CanUserManageGroup). The class
// creator's role is fixed. The requester may neither grant a role above their
// own rank nor touch a member who outranks them. The creator and the
// organisation's managers rank as owner: they hand a class over when its
// teacher leaves. Platform administrators are handled by the callers.
func (gs *groupService) AuthorizeRoleChange(groupID uuid.UUID, requestingUserID string, member *models.GroupMember, newRole models.GroupMemberRole) error {
	canManage, err := gs.CanUserManageGroup(groupID, requestingUserID)
	if err != nil {
		return err
	}
	if !canManage {
		return utils.PermissionDeniedError("update roles in", "group")
	}

	group, err := gs.repository.GetGroupByID(groupID, false)
	if err != nil {
		return err
	}
	if member.UserID == group.OwnerUserID && newRole != models.GroupMemberRoleOwner {
		return utils.PermissionDeniedError("change the role of the creator of", "group")
	}

	granterRole := gs.roleChangeRank(group, requestingUserID)
	if !access.IsRoleAtLeast(string(granterRole), string(newRole)) ||
		!access.IsRoleAtLeast(string(granterRole), string(member.Role)) {
		return utils.PermissionDeniedError("assign a role higher than your own in", "group")
	}
	return nil
}

// roleChangeRank is the rank a requester grants roles with: owner for the
// class creator and the organisation's managers, otherwise their own class role.
func (gs *groupService) roleChangeRank(group *models.ClassGroup, userID string) models.GroupMemberRole {
	if userID == group.OwnerUserID {
		return models.GroupMemberRoleOwner
	}
	if viaOrg, _ := gs.CanUserAccessGroupViaOrg(group.ID, userID); viaOrg {
		return models.GroupMemberRoleOwner
	}
	role, err := gs.GetUserGroupRole(group.ID, userID)
	if err != nil {
		return ""
	}
	return role
}

// GetGroupMembers returns all members of a group
func (gs *groupService) GetGroupMembers(groupID uuid.UUID) (*[]models.GroupMember, error) {
	return gs.repository.GetGroupMembers(groupID)
}

// IsUserInGroup checks if a user is a member of a group
func (gs *groupService) IsUserInGroup(groupID uuid.UUID, userID string) (bool, error) {
	member, err := gs.repository.GetGroupMember(groupID, userID)
	if err != nil || member == nil {
		return false, nil
	}
	return member.IsActive, nil
}

// GetUserGroupRole returns the user's role in a group
func (gs *groupService) GetUserGroupRole(groupID uuid.UUID, userID string) (models.GroupMemberRole, error) {
	member, err := gs.repository.GetGroupMember(groupID, userID)
	if err != nil || member == nil {
		return "", fmt.Errorf("user is not a member of this group")
	}
	return member.Role, nil
}

// CanUserManageGroup checks if a user can manage a group (owner or manager)
func (gs *groupService) CanUserManageGroup(groupID uuid.UUID, userID string) (bool, error) {
	group, err := gs.repository.GetGroupByID(groupID, false)
	if err != nil {
		return false, err
	}

	if group.OwnerUserID == userID {
		keeps, err := access.NewGormMembershipChecker(gs.db).CreatorKeepsAuthority(group.OrganizationID)
		if err != nil {
			return false, err
		}
		if keeps {
			return true, nil
		}
	}

	// A manager on the roster or through the organization: the Layer 2 GroupRole rule.
	return access.NewGormMembershipChecker(gs.db).CheckGroupRole(groupID.String(), userID, access.RoleManager)
}

// CanUserAccessGroupViaOrg reports whether the user manages the group as a
// manager or owner of its organization. The rule lives in
// access.GormMembershipChecker.ManagesGroupViaOrg, which the Layer 2 GroupRole
// gate uses too, so a page and its API cannot disagree.
func (gs *groupService) CanUserAccessGroupViaOrg(groupID uuid.UUID, userID string) (bool, error) {
	return access.NewGormMembershipChecker(gs.db).ManagesGroupViaOrg(groupID.String(), userID)
}

// GrantGroupPermissionsToUser grants group-related permissions to a user via Casbin
func (gs *groupService) GrantGroupPermissionsToUser(userID string, groupID uuid.UUID) error {
	opts := utils.DefaultPermissionOptions()
	opts.WarnOnError = true // Non-critical permissions log warnings instead of failing

	// Grant full access to the group (GET, PATCH, DELETE, PUT)
	// Use "class-group" as entity type to match the API route /api/v1/class-groups/{id}
	err := utils.GrantEntityAccess(casdoor.Enforcer, userID, "class-group", groupID.String(), "(GET|PATCH|DELETE|PUT)", opts)
	if err != nil {
		return err
	}

	// Grant access to view group members
	err = utils.GrantEntitySubResourceAccess(casdoor.Enforcer, fmt.Sprintf("class-group:%s", groupID.String()),
		"class-group", groupID.String(), "members", "GET", opts)
	if err != nil {
		utils.Warn("Failed to grant members access for group %s: %v", groupID, err)
	}

	utils.Debug("Granted group permissions to user %s for group %s", userID, groupID)
	return nil
}

// RevokeGroupPermissionsFromUser revokes group permissions from a user
func (gs *groupService) RevokeGroupPermissionsFromUser(userID string, groupID uuid.UUID) error {
	opts := utils.DefaultPermissionOptions()

	// Revoke entity access (removes user from group role)
	// Use "class-group" to match the API route /api/v1/class-groups/{id}
	err := utils.RevokeEntityAccess(casdoor.Enforcer, userID, "class-group", groupID.String(), opts)
	if err != nil {
		return err
	}

	utils.Debug("Revoked group permissions from user %s for group %s", userID, groupID)
	return nil
}

// SyncGroupToCasdoor syncs a group to Casdoor (optional feature)
func (gs *groupService) SyncGroupToCasdoor(groupID uuid.UUID) error {
	// TODO: Implement Casdoor group synchronization if needed
	// This is optional and can be implemented later
	return fmt.Errorf("casdoor sync not yet implemented")
}
