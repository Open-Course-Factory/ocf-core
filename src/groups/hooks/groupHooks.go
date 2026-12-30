package groupHooks

import (
	"errors"
	"fmt"
	"log"
	"strings"

	access "soli/formations/src/auth/access"
	authServices "soli/formations/src/auth/services"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/groups/models"
	"soli/formations/src/groups/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	"soli/formations/src/utils"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// GroupOwnerSetupHook sets the owner and creates the owner member when a group is created
type GroupOwnerSetupHook struct {
	db           *gorm.DB
	groupService services.GroupService
	hooks.BaseHook
}

func NewGroupOwnerSetupHook(db *gorm.DB) hooks.Hook {
	return &GroupOwnerSetupHook{
		db:           db,
		groupService: services.NewGroupService(db),
		BaseHook: hooks.BaseHook{
			Name:       "group_owner_setup",
			EntityName: "ClassGroup",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.AfterCreate},
			Enabled:    true,
			Priority:   10,
		},
	}
}

func (h *GroupOwnerSetupHook) Execute(ctx *hooks.HookContext) error {
	switch ctx.HookType {
	case hooks.BeforeCreate:
		// BeforeCreate receives the model (already converted from DTO)
		group, ok := ctx.NewEntity.(*models.ClassGroup)
		if !ok {
			return fmt.Errorf("expected *models.ClassGroup, got %T", ctx.NewEntity)
		}

		// Set the owner from the authenticated user context
		if ctx.UserID != "" {
			group.OwnerUserID = ctx.UserID
			utils.Debug("Setting group owner to %s", ctx.UserID)
		}

	case hooks.AfterCreate:
		group, ok := ctx.NewEntity.(*models.ClassGroup)
		if !ok {
			return fmt.Errorf("expected *models.ClassGroup, got %T", ctx.NewEntity)
		}
		// Add owner as member and grant permissions
		userID := group.OwnerUserID

		// Add owner as a member with owner role, through the one function that
		// knows a membership is a row plus a grant.
		if err := h.groupService.EnrolMember(
			group.ID, userID, models.GroupMemberRoleOwner, userID,
		); err != nil {
			utils.Error("Failed to add owner as member: %v", err)
			return fmt.Errorf("failed to add owner as member: %w", err)
		}

		utils.Info("Group created: %s (ID: %s) by user %s", group.Name, group.ID, userID)
	}

	return nil
}

// GroupCleanupHook revokes permissions when a group is deleted
type GroupCleanupHook struct {
	db           *gorm.DB
	groupService services.GroupService
	hooks.BaseHook
}

func NewGroupCleanupHook(db *gorm.DB) hooks.Hook {
	return &GroupCleanupHook{
		db:           db,
		groupService: services.NewGroupService(db),
		BaseHook: hooks.BaseHook{
			Name:       "group_cleanup",
			EntityName: "ClassGroup",
			HookTypes:  []hooks.HookType{hooks.BeforeDelete},
			Enabled:    true,
			Priority:   10,
		},
	}
}

func (h *GroupCleanupHook) Execute(ctx *hooks.HookContext) error {
	group, ok := ctx.NewEntity.(*models.ClassGroup)
	if !ok {
		return fmt.Errorf("expected Group, got %T", ctx.NewEntity)
	}

	// Get all members and revoke their permissions
	var members []models.GroupMember
	err := h.db.Where("group_id = ?", group.ID).Find(&members).Error
	if err == nil {
		for _, member := range members {
			err = h.groupService.RevokeGroupPermissionsFromUser(member.UserID, group.ID)
			if err != nil {
				utils.Warn("Failed to revoke permissions from user %s: %v", member.UserID, err)
			}
		}
	}

	log.Printf("Group deleted: %s (ID: %s)", group.Name, group.ID)
	return nil
}

// GroupMemberValidationHook validates business rules when adding a member
type GroupMemberValidationHook struct {
	db           *gorm.DB
	groupService services.GroupService
	accounts     authServices.AccountsByEmail
	hooks.BaseHook
}

func NewGroupMemberValidationHook(db *gorm.DB, accounts authServices.AccountsByEmail) hooks.Hook {
	return &GroupMemberValidationHook{
		db:           db,
		groupService: services.NewGroupService(db),
		accounts:     accounts,
		BaseHook: hooks.BaseHook{
			Name:       "group_member_validation",
			EntityName: "GroupMember",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate},
			Enabled:    true,
			Priority:   10, // Run before creation
		},
	}
}

func (h *GroupMemberValidationHook) Execute(ctx *hooks.HookContext) error {
	member, ok := ctx.NewEntity.(*models.GroupMember)
	if !ok {
		return fmt.Errorf("expected *models.GroupMember, got %T", ctx.NewEntity)
	}

	// Binding tags are inert on the generic entity path (#390), so the keys
	// of the row are checked here. An empty user_id used to create a
	// membership nobody could ever resolve (#474).
	if member.GroupID == uuid.Nil {
		return entityErrors.NewValidationError("group_id", "must not be empty")
	}
	if strings.TrimSpace(member.UserID) == "" && strings.TrimSpace(member.UserEmail) == "" {
		return entityErrors.NewValidationError("user_email", "name the new member by user_email or user_id")
	}

	// Refuse anything that is not a role at all — before the cap, which an
	// administrator bypasses (#429). DtoToModel already defaults an empty role.
	if err := access.ValidateRole(string(member.Role)); err != nil {
		return err
	}

	// Authorization first: every check below reads the class or its roster, and
	// answering them to an outsider tells who is in it, or that it exists (#722).
	if err := h.authorizeAdd(ctx, member); err != nil {
		return err
	}
	// Who added the member is the caller, whatever the body claims.
	if ctx.UserID != "" {
		member.InvitedBy = ctx.UserID
	}

	var group models.ClassGroup
	err := h.db.Where("id = ?", member.GroupID).Preload("Members").First(&group).Error
	if err != nil {
		return fmt.Errorf("group not found")
	}

	if group.IsArchived() {
		// Structured so the generic create route answers 409, not a hook 500.
		return entityErrors.NewStateConflictError("ClassGroup", models.ErrClassArchived)
	}
	if group.IsExpired() {
		return entityErrors.NewConflictError("group has expired")
	}
	if group.MaxMembers > 0 && len(group.Members) >= group.MaxMembers {
		return utils.CapacityExceededError("group", len(group.Members), group.MaxMembers)
	}
	if err := h.identifyNewMember(ctx, &group, member); err != nil {
		return err
	}
	isMember, _ := h.groupService.IsUserInGroup(member.GroupID, member.UserID)
	if isMember {
		return entityErrors.NewConflictError("user is already a member of this group")
	}

	// A group's learners are chosen among its class's learners (#701).
	// Staff are not: an organization manager runs classes off their roster.
	if member.Role == models.GroupMemberRoleMember {
		if err := requireLearnerInClass(h.db, member.GroupID, member.UserID); err != nil {
			return err
		}
	}

	utils.Debug("Validated group member: user %s joining group %s", member.UserID, member.GroupID)
	return nil
}

// authorizeAdd lets the caller add a member only if they manage the group, and
// caps the role they grant at their own. Platform administrators hold no
// membership in it and bypass this, like the removal side
// (GroupMemberCleanupHook). An empty actor is an internal call.
func (h *GroupMemberValidationHook) authorizeAdd(ctx *hooks.HookContext, member *models.GroupMember) error {
	if bypassesClassRights(ctx) {
		return nil
	}

	canManage, err := h.groupService.CanUserManageGroup(member.GroupID, ctx.UserID)
	// Nobody manages a class that does not exist: refusing it like any other
	// class keeps an outsider from probing which ids exist.
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("permission check failed: %w", err)
	}
	if !canManage {
		return utils.PermissionDeniedError("add members to", "group")
	}

	// Cap the assigned role at the granter's own rank so a manager cannot mint a member
	// who outranks them (e.g. an owner). An org-based manager who manages via the org
	// holds no group_members row, so treat a GetUserGroupRole miss as manager-equivalent
	// rather than a denial.
	granterRole, err := h.groupService.GetUserGroupRole(member.GroupID, ctx.UserID)
	if err != nil {
		granterRole = models.GroupMemberRoleManager
	}
	if !access.IsRoleAtLeast(string(granterRole), string(member.Role)) {
		return utils.PermissionDeniedError("assign a role higher than your own in", "group")
	}
	return nil
}

// bypassesClassRights: platform administrators, and internal calls (no actor).
func bypassesClassRights(ctx *hooks.HookContext) bool {
	return ctx.UserID == "" || ctx.IsAdmin()
}

// identifyNewMember settles who is added (#722): the account an email names.
// A bare id is a platform administrator's, or a learner's of the class above
// the group (ChooseLearnersDialog picks among them, #701): a manager reading
// ids off other rosters cannot enrol strangers.
// A batch licence has its own bare-id rule (BulkLicenseService.MayAssignByID, #730).
func (h *GroupMemberValidationHook) identifyNewMember(ctx *hooks.HookContext, group *models.ClassGroup, member *models.GroupMember) error {
	if strings.TrimSpace(member.UserEmail) != "" {
		userID, err := authServices.AccountIDForEmail(h.accounts, member.UserEmail)
		if err != nil {
			return err
		}
		member.UserID = userID
		return nil
	}
	if bypassesClassRights(ctx) {
		return nil
	}
	if group.ParentGroupID == nil {
		return entityErrors.NewForbiddenError("add this person by their email")
	}
	// A group's learner is checked later, by #701's more helpful 409.
	if member.Role == models.GroupMemberRoleMember {
		return nil
	}
	inClass, err := services.IsClassMember(h.db, *group.ParentGroupID, member.UserID)
	if err != nil || inClass {
		return err
	}
	return entityErrors.NewForbiddenError("add this person by their email, or to the class first: they are not one of its members")
}

// GroupMemberRoleChangeHook authorizes PATCH /group-members/:id. The patch can
// only carry a role (see the registration's DtoToMap); the rule itself lives in
// GroupService.AuthorizeRoleChange.
// requireLearnerInClass holds #701 for one learner: a group's learners are
// chosen among its class's. A class, which has no class above it, takes anyone.
func requireLearnerInClass(db *gorm.DB, groupID uuid.UUID, userID string) error {
	var group models.ClassGroup
	if err := db.Select("id", "parent_group_id").Where("id = ?", groupID).First(&group).Error; err != nil {
		return fmt.Errorf("group not found")
	}
	if group.ParentGroupID == nil {
		return nil
	}
	inClass, err := services.IsClassMember(db, *group.ParentGroupID, userID)
	if err != nil {
		return fmt.Errorf("failed to read class membership: %w", err)
	}
	if !inClass {
		return entityErrors.NewConflictError("add this learner to the class before putting them in one of its groups")
	}
	return nil
}

type GroupMemberRoleChangeHook struct {
	db           *gorm.DB
	groupService services.GroupService
	hooks.BaseHook
}

func NewGroupMemberRoleChangeHook(db *gorm.DB) hooks.Hook {
	return &GroupMemberRoleChangeHook{
		db:           db,
		groupService: services.NewGroupService(db),
		BaseHook: hooks.BaseHook{
			Name:       "group_member_role_change",
			EntityName: "GroupMember",
			HookTypes:  []hooks.HookType{hooks.BeforeUpdate},
			Enabled:    true,
			Priority:   10,
		},
	}
}

func (h *GroupMemberRoleChangeHook) Execute(ctx *hooks.HookContext) error {
	// The loaded row is the truth for which class and which member; the patch
	// only supplies the requested role.
	current, ok := ctx.OldEntity.(*models.GroupMember)
	if !ok {
		return fmt.Errorf("expected *models.GroupMember for OldEntity, got %T", ctx.OldEntity)
	}
	patch, ok := ctx.NewEntity.(map[string]any)
	if !ok {
		return fmt.Errorf("expected map[string]any for BeforeUpdate patch, got %T", ctx.NewEntity)
	}
	if ctx.UserID == "" {
		return utils.PermissionDeniedError("update roles in", "group")
	}

	raw, present := patch["role"]
	if !present {
		if ctx.IsAdmin() {
			return nil
		}
		canManage, err := h.groupService.CanUserManageGroup(current.GroupID, ctx.UserID)
		if err != nil {
			return fmt.Errorf("permission check failed: %w", err)
		}
		if !canManage {
			return utils.PermissionDeniedError("update roles in", "group")
		}
		return nil
	}
	role, ok := raw.(models.GroupMemberRole)
	if !ok {
		return fmt.Errorf("unexpected role type in update payload: %T", raw)
	}
	// Refused before the authorization, which an administrator bypasses (#429).
	if err := access.ValidateRole(string(role)); err != nil {
		return err
	}
	if role == models.GroupMemberRoleMember && current.Role != role {
		if err := requireLearnerInClass(h.db, current.GroupID, current.UserID); err != nil {
			return err
		}
	}
	if ctx.IsAdmin() {
		return nil
	}
	return h.groupService.AuthorizeRoleChange(current.GroupID, ctx.UserID, current, role)
}

// GroupMemberPermissionHook grants permissions when a member is added
type GroupMemberPermissionHook struct {
	db           *gorm.DB
	groupService services.GroupService
	hooks.BaseHook
}

func NewGroupMemberPermissionHook(db *gorm.DB) hooks.Hook {
	return &GroupMemberPermissionHook{
		db:           db,
		groupService: services.NewGroupService(db),
		BaseHook: hooks.BaseHook{
			Name:       "group_member_permission",
			EntityName: "GroupMember",
			HookTypes:  []hooks.HookType{hooks.AfterCreate},
			Enabled:    true,
			Priority:   20, // Run after creation
		},
	}
}

func (h *GroupMemberPermissionHook) Execute(ctx *hooks.HookContext) error {
	member, ok := ctx.NewEntity.(*models.GroupMember)
	if !ok {
		return fmt.Errorf("expected *models.GroupMember, got %T", ctx.NewEntity)
	}

	// Grant group permissions to the new member
	err := h.groupService.GrantGroupPermissionsToUser(member.UserID, member.GroupID)
	if err != nil {
		utils.Warn("Failed to grant permissions to user %s: %v", member.UserID, err)
		// Don't fail the creation if permission grant fails
	}

	utils.Info("User %s added to group %s with role %s", member.UserID, member.GroupID, member.Role)
	return nil
}

// GroupMemberCleanupHook gates the removal of a member on the requester's
// right to manage the group, then revokes the member's permissions.
type GroupMemberCleanupHook struct {
	db           *gorm.DB
	groupService services.GroupService
	hooks.BaseHook
}

func NewGroupMemberCleanupHook(db *gorm.DB) hooks.Hook {
	return &GroupMemberCleanupHook{
		db:           db,
		groupService: services.NewGroupService(db),
		BaseHook: hooks.BaseHook{
			Name:       "group_member_cleanup",
			EntityName: "GroupMember",
			HookTypes:  []hooks.HookType{hooks.BeforeDelete},
			Enabled:    true,
			Priority:   10,
		},
	}
}

func (h *GroupMemberCleanupHook) Execute(ctx *hooks.HookContext) error {
	member, ok := ctx.NewEntity.(*models.GroupMember)
	if !ok {
		return fmt.Errorf("expected *models.GroupMember, got %T", ctx.NewEntity)
	}

	// Prevent removing the group owner
	if member.Role == models.GroupMemberRoleOwner {
		return utils.ErrCannotRemoveOwner("group")
	}

	// Same gate as the create path (GroupMemberValidationHook): the requester
	// must be able to manage the group. Platform administrators bypass it. An
	// empty UserID is an internal call (cascades, cleanup jobs), not a request.
	if ctx.UserID != "" && !ctx.IsAdmin() {
		canManage, err := h.groupService.CanUserManageGroup(member.GroupID, ctx.UserID)
		if err != nil {
			return fmt.Errorf("permission check failed: %w", err)
		}
		if !canManage {
			return utils.PermissionDeniedError("remove members from", "group")
		}
	}

	if err := h.release(member.UserID, member.GroupID); err != nil {
		return err
	}
	if err := h.leaveGroupsOfClass(member.UserID, member.GroupID); err != nil {
		return err
	}

	utils.Info("User %s removed from group %s", member.UserID, member.GroupID)
	return nil
}

// release undoes what a membership carried besides its row. Done before the
// delete because after-delete hooks run async and hooks get no transaction: if
// the membership delete then fails, the member stays in the class unblocked
// (trade-off accepted).
func (h *GroupMemberCleanupHook) release(userID string, groupID uuid.UUID) error {
	if err := terminalModels.DeleteClassBlock(h.db, userID, groupID); err != nil {
		return fmt.Errorf("failed to remove the member's class session block: %w", err)
	}
	// So does the member's sticky internet cut in the class.
	if err := terminalModels.DeleteNetworkCut(h.db, userID, groupID); err != nil {
		return fmt.Errorf("failed to remove the member's network cut in the class: %w", err)
	}
	if err := h.groupService.RevokeGroupPermissionsFromUser(userID, groupID); err != nil {
		utils.Warn("Failed to revoke permissions from user %s: %v", userID, err)
	}
	return nil
}

// leaveGroupsOfClass keeps a group's learners among its class's learners
// (#701): a learner leaving the class leaves its groups. Staff stay, as they
// may run a group off the class roster. For a group, which holds no groups,
// this finds nothing.
func (h *GroupMemberCleanupHook) leaveGroupsOfClass(userID string, classID uuid.UUID) error {
	var rows []models.GroupMember
	if err := h.db.Where("user_id = ? AND role = ?", userID, models.GroupMemberRoleMember).
		Where("group_id IN (?)", h.db.Model(&models.ClassGroup{}).Select("id").Where("parent_group_id = ?", classID)).
		Find(&rows).Error; err != nil {
		return fmt.Errorf("failed to list the learner's groups in the class: %w", err)
	}
	for _, row := range rows {
		if err := h.release(userID, row.GroupID); err != nil {
			return err
		}
		if err := h.db.Delete(&row).Error; err != nil {
			return fmt.Errorf("failed to remove the member from group %s: %w", row.GroupID, err)
		}
	}
	return nil
}
