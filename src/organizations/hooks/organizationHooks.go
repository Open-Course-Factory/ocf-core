package organizationHooks

import (
	"errors"
	entityErrors "soli/formations/src/entityManagement/errors"
	entityServices "soli/formations/src/entityManagement/services"
	"fmt"
	access "soli/formations/src/auth/access"
	"soli/formations/src/entityManagement/hooks"
	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/organizations/models"
	"soli/formations/src/organizations/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	"soli/formations/src/utils"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// adminOnlyOrganizationFields are the columns of an organization the platform
// sets, not its owner or managers, who may PATCH the rest of it (managers hold
// a Casbin PATCH grant on their organization):
//   - subscription_plan_id: a paid plan injected into the body skips payment;
//   - max_groups, max_members: the capacity the organization is sold;
//   - allowed_backends, default_backend: which servers it may run on, set from
//     the admin organizations page (the owner's front never sends them);
//   - incus_ui_enabled: access to the infrastructure UI;
//   - is_active: only the admin side may switch an organization off;
//   - extra_disk_quota_gb: the extra-disk quota, an entitlement like the plan.
var adminOnlyOrganizationFields = []string{
	"subscription_plan_id", "max_groups", "max_members",
	"allowed_backends", "default_backend", "incus_ui_enabled", "is_active",
	"extra_disk_quota_gb",
}

// OrganizationAdminOnlyFieldsHook drops adminOnlyOrganizationFields from a
// non-administrator's create or update, silently: the owner's edit form
// sends the limits back unchanged, and the rest of its edit must still apply.
// An extra-disk quota is checked whoever sets it.
type OrganizationAdminOnlyFieldsHook struct {
	hooks.BaseHook
}

func NewOrganizationAdminOnlyFieldsHook() hooks.Hook {
	return &OrganizationAdminOnlyFieldsHook{
		BaseHook: hooks.BaseHook{
			Name:       "organization_admin_only_fields",
			EntityName: "Organization",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
			Enabled:    true,
			Priority:   5, // Run before owner setup (priority 10)
		},
	}
}

func (h *OrganizationAdminOnlyFieldsHook) Execute(ctx *hooks.HookContext) error {
	if updateMap, ok := ctx.NewEntity.(map[string]any); ok {
		if quota, ok := updateMap["extra_disk_quota_gb"].(int); ok && quota < 0 {
			return entityErrors.NewValidationError("extra_disk_quota_gb", "must be 0 or more, or -1 for the platform default")
		}
	}
	if ctx.IsAdmin() {
		return nil
	}
	switch ctx.HookType {
	case hooks.BeforeCreate:
		org, ok := ctx.NewEntity.(*models.Organization)
		if !ok {
			return fmt.Errorf("expected *models.Organization, got %T", ctx.NewEntity)
		}
		resetAdminOnlyFieldsOnCreate(org)
	case hooks.BeforeUpdate:
		updateMap, ok := ctx.NewEntity.(map[string]any)
		if !ok {
			return fmt.Errorf("expected map[string]any for BeforeUpdate, got %T", ctx.NewEntity)
		}
		for _, field := range adminOnlyOrganizationFields {
			delete(updateMap, field)
		}
	}
	return nil
}

// resetAdminOnlyFieldsOnCreate gives a member's new organization what the
// platform gives every team organization, whatever the body asked for. The
// create input carries only the plan and the two limits of the admin-only fields.
func resetAdminOnlyFieldsOnCreate(org *models.Organization) {
	org.SubscriptionPlanID = nil
	org.MaxGroups = models.DefaultTeamMaxGroups
	org.MaxMembers = models.DefaultTeamMaxMembers
}

// OrganizationOwnerSetupHook sets the owner and creates the owner member when an organization is created
type OrganizationOwnerSetupHook struct {
	db                  *gorm.DB
	organizationService services.OrganizationService
	hooks.BaseHook
}

func NewOrganizationOwnerSetupHook(db *gorm.DB) hooks.Hook {
	return &OrganizationOwnerSetupHook{
		db:                  db,
		organizationService: services.NewOrganizationService(db),
		BaseHook: hooks.BaseHook{
			Name:       "organization_owner_setup",
			EntityName: "Organization",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.AfterCreate},
			Enabled:    true,
			Priority:   10,
		},
	}
}

func (h *OrganizationOwnerSetupHook) Execute(ctx *hooks.HookContext) error {
	switch ctx.HookType {
	case hooks.BeforeCreate:
		// BeforeCreate receives the model (already converted from DTO)
		org, ok := ctx.NewEntity.(*models.Organization)
		if !ok {
			return fmt.Errorf("expected *models.Organization, got %T", ctx.NewEntity)
		}

		// Set the owner from the authenticated user context
		if ctx.UserID != "" {
			org.OwnerUserID = ctx.UserID
			utils.Debug("Setting organization owner to %s", ctx.UserID)
		}

	case hooks.AfterCreate:
		org, ok := ctx.NewEntity.(*models.Organization)
		if !ok {
			return fmt.Errorf("expected *models.Organization, got %T", ctx.NewEntity)
		}

		// Add owner as member and grant permissions
		// Use ctx.UserID as org.OwnerUserID is not set yet (it's set in addOwnerIDs after the hook runs)
		userID := ctx.UserID

		// Add owner as a member with owner role
		member := &models.OrganizationMember{
			OrganizationID: org.ID,
			UserID:         userID,
			Role:           models.OrgRoleOwner,
			InvitedBy:      userID,
			JoinedAt:       org.CreatedAt,
			IsActive:       true,
		}

		err := h.db.Create(member).Error
		if err != nil {
			utils.Error("Failed to add owner as member: %v", err)
			return fmt.Errorf("failed to add owner as member: %w", err)
		}

		// Grant permissions to the owner (both member and manager permissions)
		err = h.organizationService.GrantOrganizationPermissions(userID, org.ID)
		if err != nil {
			utils.Warn("Failed to grant member permissions to organization owner: %v", err)
		}

		err = h.organizationService.GrantOrganizationManagerPermissions(userID, org.ID)
		if err != nil {
			utils.Warn("Failed to grant manager permissions to organization owner: %v", err)
		}

		utils.Info("Organization created: %s (ID: %s) by user %s", org.Name, org.ID, userID)
	}

	return nil
}

// OrganizationDeleteAuthorizationHook keeps deleting an organization to its
// owners and platform administrators. Managers hold a Casbin DELETE grant on
// their organization (GrantManagerPermissions grants GET|PATCH|DELETE for
// editing), so without this hook any manager could delete it, classes and all.
type OrganizationDeleteAuthorizationHook struct {
	organizationService services.OrganizationService
	hooks.BaseHook
}

func NewOrganizationDeleteAuthorizationHook(db *gorm.DB) hooks.Hook {
	return &OrganizationDeleteAuthorizationHook{
		organizationService: services.NewOrganizationService(db),
		// Before OrganizationCleanupHook (10): nothing is torn down for a
		// caller who may not delete.
		BaseHook: hooks.BaseHook{
			Name:       "organization_delete_authorization",
			EntityName: "Organization",
			HookTypes:  []hooks.HookType{hooks.BeforeDelete},
			Enabled:    true,
			Priority:   5,
		},
	}
}

func (h *OrganizationDeleteAuthorizationHook) Execute(ctx *hooks.HookContext) error {
	// No authenticated caller: an internal deletion, nobody to authorize.
	if ctx.UserID == "" || ctx.IsAdmin() {
		return nil
	}
	org, ok := ctx.NewEntity.(*models.Organization)
	if !ok {
		return fmt.Errorf("expected Organization, got %T", ctx.NewEntity)
	}
	if org.OwnerUserID == ctx.UserID {
		return nil
	}
	role, err := h.organizationService.GetUserOrganizationRole(org.ID, ctx.UserID)
	if err == nil && role == models.OrgRoleOwner {
		return nil
	}
	return utils.PermissionDeniedError("delete", "organization")
}

// OrganizationUpdateAuthorizationHook keeps PATCH /organizations/:id to the
// owner, an active manager and platform administrators, whatever Casbin grants
// (the CSV import used to grant members PATCH, #716).
type OrganizationUpdateAuthorizationHook struct {
	organizationService services.OrganizationService
	hooks.BaseHook
}

func NewOrganizationUpdateAuthorizationHook(db *gorm.DB) hooks.Hook {
	return &OrganizationUpdateAuthorizationHook{
		organizationService: services.NewOrganizationService(db),
		BaseHook: hooks.BaseHook{
			Name:       "organization_update_authorization",
			EntityName: "Organization",
			HookTypes:  []hooks.HookType{hooks.BeforeUpdate},
			Enabled:    true,
			Priority:   1, // Refuse before any other hook reshapes the patch
		},
	}
}

func (h *OrganizationUpdateAuthorizationHook) Execute(ctx *hooks.HookContext) error {
	org, ok := ctx.OldEntity.(*models.Organization)
	if !ok {
		return fmt.Errorf("expected *models.Organization as OldEntity, got %T", ctx.OldEntity)
	}
	return authorizeMemberWrite(ctx, h.organizationService, org.ID, "update")
}

// OrganizationCleanupHook revokes permissions when an organization is deleted
// and lifts the offboarding blocks it set (accounts nil: no lift).
type OrganizationCleanupHook struct {
	db                  *gorm.DB
	organizationService services.OrganizationService
	accounts            services.AccountForbidder
	hooks.BaseHook
}

func NewOrganizationCleanupHook(db *gorm.DB, accounts services.AccountForbidder) hooks.Hook {
	return &OrganizationCleanupHook{
		db:                  db,
		organizationService: services.NewOrganizationService(db),
		accounts:            accounts,
		BaseHook: hooks.BaseHook{
			Name:       "organization_cleanup",
			EntityName: "Organization",
			HookTypes:  []hooks.HookType{hooks.BeforeDelete},
			Enabled:    true,
			Priority:   10,
		},
	}
}

func (h *OrganizationCleanupHook) Execute(ctx *hooks.HookContext) error {
	org, ok := ctx.NewEntity.(*models.Organization)
	if !ok {
		return fmt.Errorf("expected Organization, got %T", ctx.NewEntity)
	}

	// Prevent deletion of personal organizations
	if org.IsPersonalOrg() {
		return entityErrors.NewConflictError("cannot delete personal organization")
	}

	// Get all members and revoke their permissions
	var members []models.OrganizationMember
	err := h.db.Where("organization_id = ?", org.ID).Find(&members).Error
	if err == nil {
		for _, member := range members {
			h.liftOffboardingBlock(org.ID, member.UserID)

			err = h.organizationService.RevokeOrganizationPermissions(member.UserID, org.ID)
			if err != nil {
				utils.Warn("Failed to revoke member permissions from user %s: %v", member.UserID, err)
			}

			err = h.organizationService.RevokeOrganizationManagerPermissions(member.UserID, org.ID)
			if err != nil {
				utils.Warn("Failed to revoke manager permissions from user %s: %v", member.UserID, err)
			}
		}
	}

	if err := h.archiveOrganizationClasses(org.ID); err != nil {
		// The organization is going either way; a class left active is a
		// visibility problem to fix, not a reason to keep the organization.
		utils.Warn("Failed to archive classes of organization %s: %v", org.ID, err)
	}

	utils.Info("Organization deleted: %s (ID: %s)", org.Name, org.ID)
	return nil
}

// liftOffboardingBlock lifts the block this organization's offboarding set on
// userID: once it is deleted nobody can reinstate there, and a join elsewhere
// never lifts a creating organization's block. The delete runs no transaction
// of its own, so each lift gets one: a refused unblock keeps the stamp. A
// failure is logged and does not stop the deletion; an administrator can still
// unblock the account.
func (h *OrganizationCleanupHook) liftOffboardingBlock(orgID uuid.UUID, userID string) {
	if h.accounts == nil {
		return
	}
	if err := h.db.Transaction(func(tx *gorm.DB) error {
		return services.LiftDeletedOrganizationBlock(tx, h.accounts, orgID, userID)
	}); err != nil {
		utils.Warn("Failed to lift the offboarding block of %s when deleting organization %s: %v", userID, orgID, err)
	}
}

// archiveOrganizationClasses retires the classes of an organization being
// deleted, instead of leaving them behind or destroying them.
//
// Deleting an organization soft-deletes its row and nothing else, so its
// class_groups stayed live: a class whose organization no longer exists went on
// appearing on its teacher's console, and every surface reading it went on
// answering. Deleting them outright is the other extreme — past results name the
// class they were earned in, and that has to keep resolving.
//
// Two things happen, and they are different rules:
//
//   - the class is archived through the generic service, the same path as a
//     teacher's click or the expiry cron, so the ClassGroup archive hooks run
//     and archived_at — the one flag meaning "archived" — is stamped;
//   - group_members.is_active = false stands the roster down, and that is what
//     makes the classes admin-only: CheckGroupRole only counts memberships with
//     is_active = true, so every non-administrator now fails the group gate,
//     while platform admins bypass Layer 2 entirely. The same flag drops the
//     class out of GetGroupsByUserID, so it also stops being listed. A plain
//     class archive does NOT do this — its roster stays evidence — but here
//     the organization the roster belonged to is gone.
//
// Nothing is deleted: the rows, the roster and the results all survive for the
// administrator who has to answer for them later.
func (h *OrganizationCleanupHook) archiveOrganizationClasses(orgID uuid.UUID) error {
	var groupIDs []uuid.UUID
	if err := h.db.Model(&groupModels.ClassGroup{}).
		Where("organization_id = ?", orgID).
		Pluck("id", &groupIDs).Error; err != nil {
		return fmt.Errorf("failed to list classes: %w", err)
	}
	if len(groupIDs) == 0 {
		return nil
	}

	now := time.Now()
	genericService := entityServices.NewGenericService(h.db, nil)
	for _, groupID := range groupIDs {
		// A cascade the platform makes, with no acting user: the class
		// authorization hook has nobody to refuse.
		if _, _, err := genericService.SetArchivedAsSystem("ClassGroup", groupID, &now); err != nil {
			return fmt.Errorf("failed to archive class %s: %w", groupID, err)
		}
	}

	// Deactivate rather than delete: who was in the class stays answerable.
	if err := h.db.Model(&groupModels.GroupMember{}).
		Where("group_id IN ?", groupIDs).
		Update("is_active", false).Error; err != nil {
		return fmt.Errorf("failed to stand down class rosters: %w", err)
	}

	utils.Info("Archived %d class(es) of organization %s", len(groupIDs), orgID)
	return nil
}

// OrganizationMemberValidationHook validates business rules when adding a member to an organization
type OrganizationMemberValidationHook struct {
	db                  *gorm.DB
	organizationService services.OrganizationService
	hooks.BaseHook
}

func NewOrganizationMemberValidationHook(db *gorm.DB) hooks.Hook {
	return &OrganizationMemberValidationHook{
		db:                  db,
		organizationService: services.NewOrganizationService(db),
		BaseHook: hooks.BaseHook{
			Name:       "organization_member_validation",
			EntityName: "OrganizationMember",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate},
			Enabled:    true,
			Priority:   10, // Run before creation
		},
	}
}

func (h *OrganizationMemberValidationHook) Execute(ctx *hooks.HookContext) error {
	member, ok := ctx.NewEntity.(*models.OrganizationMember)
	if !ok {
		return fmt.Errorf("expected *models.OrganizationMember, got %T", ctx.NewEntity)
	}

	// 1. Check if organization exists
	var org models.Organization
	err := h.db.Where("id = ?", member.OrganizationID).Preload("Members").First(&org).Error
	if err != nil {
		return fmt.Errorf("organization not found")
	}

	// 2. Check if organization is full
	if org.MaxMembers > 0 && len(org.Members) >= org.MaxMembers {
		return utils.CapacityExceededError("organization", len(org.Members), org.MaxMembers)
	}

	// 3. Check if user is already a member. An offboarded member still has a
	// row: a BeforeCreate hook cannot turn this insert into an update, so it
	// refuses and points at the reinstate action instead of inserting a
	// second membership.
	offboarded, err := h.isOffboardedMember(org.ID, member.UserID)
	if err != nil {
		return fmt.Errorf("failed to check membership state: %w", err)
	}
	if offboarded {
		return models.ErrMemberOffboarded
	}
	isMember, _ := h.organizationService.IsUserInOrganization(org.ID, member.UserID)
	if isMember {
		return entityErrors.NewConflictError("user is already a member of this organization")
	}

	// 4. Check if requesting user can manage this organization. (Seeding the org
	// creator as owner goes through the AfterCreate OwnerSetupHook, not this
	// BeforeCreate hook, so it never reaches the fail-closed empty-actor check.)
	if err := authorizeMemberWrite(ctx, h.organizationService, org.ID, "add members to"); err != nil {
		return err
	}

	// Re-adding a removed member keeps the mark of the organization that created the account.
	created, err := services.RemovedMembershipWasCreatedHere(h.db, org.ID, member.UserID)
	if err != nil {
		return err
	}
	member.AccountCreatedByOrganization = created

	// Set InvitedBy if not already set
	if member.InvitedBy == "" {
		member.InvitedBy = ctx.UserID
	}

	// 5. Default role to "member" if not set, then refuse anything that is not
	// a role at all — before the cap, which an administrator bypasses (#429).
	if member.Role == "" {
		member.Role = models.OrgRoleMember
	}
	if err := access.ValidateRole(string(member.Role)); err != nil {
		return err
	}

	// 5b. Cap the assigned role at the granter's own role: a granter must not mint a
	// member who outranks them (e.g. a manager cannot create an owner). Platform
	// administrators bypass the cap. The cap lives in the same authenticated branch as
	// the step-4 manage check, so internal flows with an empty actor (e.g. seeding the
	// org creator as owner) are unaffected.
	if ctx.UserID != "" && !ctx.IsAdmin() {
		granterRole, err := h.organizationService.GetUserOrganizationRole(org.ID, ctx.UserID)
		if err != nil {
			return utils.PermissionDeniedError("add members to", "organization")
		}
		if !access.IsRoleAtLeast(string(granterRole), string(member.Role)) {
			return utils.PermissionDeniedError("assign a role higher than your own in", "organization")
		}
	}

	// 6. Set JoinedAt and IsActive
	if member.JoinedAt.IsZero() {
		member.JoinedAt = time.Now()
	}
	member.IsActive = true

	utils.Debug("Validated organization member: user %s joining organization %s", member.UserID, member.OrganizationID)
	return nil
}

func (h *OrganizationMemberValidationHook) isOffboardedMember(orgID uuid.UUID, userID string) (bool, error) {
	var offboarded int64
	err := h.db.Model(&models.OrganizationMember{}).
		Where("organization_id = ? AND user_id = ? AND left_at IS NOT NULL", orgID, userID).
		Count(&offboarded).Error
	return offboarded > 0, err
}

// authorizeMemberWrite is the manage check the organization update hook and the
// three member hooks (add, update, remove) share: the caller manages the
// organization, or is a platform administrator, who holds no membership in it.
// Fail-closed: an unknown actor (empty UserID) reaching these
// externally-triggered hooks is denied, never skipped. The role validation,
// role cap and owner protection stay with each hook.
func authorizeMemberWrite(ctx *hooks.HookContext, orgSvc services.OrganizationService, orgID uuid.UUID, action string) error {
	if ctx.UserID == "" {
		return utils.PermissionDeniedError(action, "organization")
	}
	if ctx.IsAdmin() {
		return nil
	}
	canManage, err := orgSvc.CanUserManageOrganization(orgID, ctx.UserID)
	if err != nil {
		return fmt.Errorf("permission check failed: %w", err)
	}
	if !canManage {
		return utils.PermissionDeniedError(action, "organization")
	}
	return nil
}

// authorizeMemberRank applies the shared rank rule to the target row: the
// caller must strictly outrank the member's current role. The hook's own answer on platform
// administrator is the actor's, so this check and authorizeMemberWrite agree.
func authorizeMemberRank(ctx *hooks.HookContext, db *gorm.DB, member *models.OrganizationMember, action string) error {
	var org models.Organization
	if err := db.First(&org, "id = ?", member.OrganizationID).Error; err != nil {
		return fmt.Errorf("organization not found: %w", err)
	}
	err := services.CheckActorOutranksMember(db, &org, ctx.UserID, ctx.IsAdmin(), member.UserID, services.ReachLowerRoles)
	if errors.Is(err, services.ErrOutranksCaller) {
		return utils.PermissionDeniedError(action, "organization")
	}
	return err
}

// refuseOffboardedRow keeps the generic PATCH and DELETE off an offboarded row,
// for everyone: the offboarding owns it, reinstate or erase are the ways out.
// Callers run it after the manage check, so a caller who cannot manage learns nothing.
func refuseOffboardedRow(member *models.OrganizationMember) error {
	if member.IsOffboarded() {
		return entityErrors.NewConflictError("an offboarded member is reinstated or erased, not changed or removed")
	}
	return nil
}

// OrganizationMemberUpdateAuthorizationHook authorizes a role/metadata change on an existing
// OrganizationMember via the generic PATCH route. It mirrors the create-side
// OrganizationMemberValidationHook (manage check + role cap) and the delete-side
// OrganizationMemberDeletionHook (owner protection, rank rule): only an org manager/owner may
// change a member they outrank, no one may raise a member above the granter's own role, and an owner's role may not
// be changed through this path. Platform administrators bypass the manage check and the
// role cap, not the owner protection.
type OrganizationMemberUpdateAuthorizationHook struct {
	db                  *gorm.DB
	organizationService services.OrganizationService
	hooks.BaseHook
}

func NewOrganizationMemberUpdateAuthorizationHook(db *gorm.DB) hooks.Hook {
	return &OrganizationMemberUpdateAuthorizationHook{
		db:                  db,
		organizationService: services.NewOrganizationService(db),
		BaseHook: hooks.BaseHook{
			Name:       "organization_member_update_authorization",
			EntityName: "OrganizationMember",
			HookTypes:  []hooks.HookType{hooks.BeforeUpdate},
			Enabled:    true,
			Priority:   10, // Run before write, alongside the create/delete validation hooks
		},
	}
}

func (h *OrganizationMemberUpdateAuthorizationHook) Execute(ctx *hooks.HookContext) error {
	// The loaded current row is the source of truth for org and target identity; never trust
	// the patch for those. The patch only supplies the requested new values.
	current, ok := ctx.OldEntity.(*models.OrganizationMember)
	if !ok {
		return fmt.Errorf("expected *models.OrganizationMember for OldEntity, got %T", ctx.OldEntity)
	}
	patch, ok := ctx.NewEntity.(map[string]any)
	if !ok {
		return fmt.Errorf("expected map[string]any for BeforeUpdate patch, got %T", ctx.NewEntity)
	}

	if err := authorizeMemberWrite(ctx, h.organizationService, current.OrganizationID, "update members of"); err != nil {
		return err
	}
	if err := refuseOffboardedRow(current); err != nil {
		return err
	}
	if err := authorizeMemberRank(ctx, h.db, current, "update members of"); err != nil {
		return err
	}

	requestedRole, roleChangeRequested, err := requestedRoleFromPatch(patch)
	if err != nil {
		return err
	}
	if !roleChangeRequested {
		// A metadata-only patch has no role transition to cap or owner role to protect.
		return nil
	}
	// Refused before the cap, which an administrator bypasses (#429).
	if err := access.ValidateRole(string(requestedRole)); err != nil {
		return err
	}

	// Owner protection: an owner's role may not be changed through this path, mirroring the
	// delete hook's cannot-remove-owner guard. Absolute, like that guard.
	if current.Role == models.OrgRoleOwner {
		return utils.PermissionDeniedError("change the role of the owner of", "organization")
	}

	// Role cap: a granter must not raise a member above the granter's own role (e.g. a manager
	// promoting to owner). Platform administrators bypass the cap, matching the create side.
	if !ctx.IsAdmin() {
		granterRole, err := h.organizationService.GetUserOrganizationRole(current.OrganizationID, ctx.UserID)
		if err != nil {
			return utils.PermissionDeniedError("update members of", "organization")
		}
		if !access.IsRoleAtLeast(string(granterRole), string(requestedRole)) {
			return utils.PermissionDeniedError("assign a role higher than your own in", "organization")
		}
	}

	utils.Debug("Authorized role change for member %s in organization %s by %s", current.UserID, current.OrganizationID, ctx.UserID)
	return nil
}

// requestedRoleFromPatch extracts the requested role from a generic update patch. The
// registration's DtoToMap stores the role under "role" as a models.OrganizationMemberRole
// value. Returns (role, true, nil) when a role change is requested, ("", false, nil) when the
// patch touches no role, and an error when the "role" value has an unexpected type.
func requestedRoleFromPatch(patch map[string]any) (models.OrganizationMemberRole, bool, error) {
	raw, present := patch["role"]
	if !present {
		return "", false, nil
	}
	role, ok := raw.(models.OrganizationMemberRole)
	if !ok {
		return "", false, fmt.Errorf("unexpected role type in update payload: %T", raw)
	}
	return role, true, nil
}

// OrganizationMemberPermissionHook keeps the Casbin grouping policies in sync with an
// OrganizationMember's role. On create it grants the base organization grouping and, for a
// manager-grade role, the manager grouping. On a role change it grants or revokes only the
// manager grouping, leaving base membership intact. Grant/revoke failures are logged and do
// not fail the write, mirroring GroupMemberPermissionHook.
type OrganizationMemberPermissionHook struct {
	db                  *gorm.DB
	organizationService services.OrganizationService
	accounts            services.AccountForbidder
	hooks.BaseHook
}

func NewOrganizationMemberPermissionHook(db *gorm.DB, accounts services.AccountForbidder) hooks.Hook {
	return &OrganizationMemberPermissionHook{
		db:                  db,
		organizationService: services.NewOrganizationService(db),
		accounts:            accounts,
		BaseHook: hooks.BaseHook{
			Name:       "organization_member_permission",
			EntityName: "OrganizationMember",
			HookTypes:  []hooks.HookType{hooks.AfterCreate, hooks.AfterUpdate},
			Enabled:    true,
			Priority:   20, // Run after creation/update
		},
	}
}

func (h *OrganizationMemberPermissionHook) Execute(ctx *hooks.HookContext) error {
	switch ctx.HookType {
	case hooks.AfterCreate:
		return h.grantForNewMember(ctx)
	case hooks.AfterUpdate:
		return h.syncManagerGroupingOnRoleChange(ctx)
	}
	return nil
}

// grantForNewMember grants the base organization grouping to a freshly created member and,
// for a manager-grade role (manager or owner), additionally grants the manager grouping. The
// account now belongs to another organization, so an offboarding block on it is lifted.
func (h *OrganizationMemberPermissionHook) grantForNewMember(ctx *hooks.HookContext) error {
	member, ok := ctx.NewEntity.(*models.OrganizationMember)
	if !ok {
		return fmt.Errorf("expected *models.OrganizationMember, got %T", ctx.NewEntity)
	}

	if err := h.organizationService.GrantOrganizationPermissions(member.UserID, member.OrganizationID); err != nil {
		utils.Warn("Failed to grant organization permissions to user %s: %v", member.UserID, err)
	}

	if member.IsManager() {
		if err := h.organizationService.GrantOrganizationManagerPermissions(member.UserID, member.OrganizationID); err != nil {
			utils.Warn("Failed to grant organization manager permissions to user %s: %v", member.UserID, err)
		}
	}

	if member.IsActive && h.accounts != nil {
		// A failed unblock rolls the stamps back so a later join can still lift the
		// block; the account stays blocked, the safe direction: warn, do not fail the write.
		if err := h.db.Transaction(func(tx *gorm.DB) error {
			return services.LiftOffboardingBlock(tx, h.accounts, member.OrganizationID, member.UserID)
		}); err != nil {
			utils.Warn("Failed to lift the offboarding block of new organization member %s: %v", member.UserID, err)
		}
	}

	utils.Info("Synced permissions for new organization member %s (role %s) in organization %s", member.UserID, member.Role, member.OrganizationID)
	return nil
}

// syncManagerGroupingOnRoleChange grants or revokes the manager grouping when a member's
// role crosses the manager threshold. The base grouping is left untouched: a demoted manager
// remains an organization member.
func (h *OrganizationMemberPermissionHook) syncManagerGroupingOnRoleChange(ctx *hooks.HookContext) error {
	newMember, ok := ctx.NewEntity.(*models.OrganizationMember)
	if !ok {
		return fmt.Errorf("expected *models.OrganizationMember, got %T", ctx.NewEntity)
	}
	oldMember, ok := ctx.OldEntity.(*models.OrganizationMember)
	if !ok {
		// Without the pre-update row we cannot tell whether the role crossed the manager
		// threshold; skip rather than risk an incorrect grant or revoke.
		utils.Warn("Skipping organization member permission sync: missing pre-update member for user %s", newMember.UserID)
		return nil
	}

	if oldMember.IsManager() == newMember.IsManager() {
		return nil
	}

	if newMember.IsManager() {
		if err := h.organizationService.GrantOrganizationManagerPermissions(newMember.UserID, newMember.OrganizationID); err != nil {
			utils.Warn("Failed to grant organization manager permissions to user %s: %v", newMember.UserID, err)
		}
		utils.Info("Promoted organization member %s to manager in organization %s", newMember.UserID, newMember.OrganizationID)
		return nil
	}

	if err := h.organizationService.RevokeOrganizationManagerPermissions(newMember.UserID, newMember.OrganizationID); err != nil {
		utils.Warn("Failed to revoke organization manager permissions from user %s: %v", newMember.UserID, err)
	}
	utils.Info("Demoted organization member %s from manager in organization %s", newMember.UserID, newMember.OrganizationID)
	return nil
}

// OrganizationMemberDeletionHook validates business rules when removing a member from an organization
type OrganizationMemberDeletionHook struct {
	db                  *gorm.DB
	organizationService services.OrganizationService
	hooks.BaseHook
}

func NewOrganizationMemberDeletionHook(db *gorm.DB) hooks.Hook {
	return &OrganizationMemberDeletionHook{
		db:                  db,
		organizationService: services.NewOrganizationService(db),
		BaseHook: hooks.BaseHook{
			Name:       "organization_member_deletion",
			EntityName: "OrganizationMember",
			HookTypes:  []hooks.HookType{hooks.BeforeDelete},
			Enabled:    true,
			Priority:   10,
		},
	}
}

func (h *OrganizationMemberDeletionHook) Execute(ctx *hooks.HookContext) error {
	member, ok := ctx.NewEntity.(*models.OrganizationMember)
	if !ok {
		return fmt.Errorf("expected *models.OrganizationMember, got %T", ctx.NewEntity)
	}

	// 1. Prevent removing the organization owner
	if member.Role == models.OrgRoleOwner {
		return utils.ErrCannotRemoveOwner("organization")
	}

	// 2. Check if requesting user can manage this organization; first, so a caller who
	// cannot learns nothing about the row's state.
	if err := authorizeMemberWrite(ctx, h.organizationService, member.OrganizationID, "remove members from"); err != nil {
		return err
	}

	if err := refuseOffboardedRow(member); err != nil {
		return err
	}

	// The caller must outrank the member.
	if err := authorizeMemberRank(ctx, h.db, member, "remove members from"); err != nil {
		return err
	}

	// 3. The member's block in the organization leaves with the membership.
	if err := terminalModels.DeleteOrgBlock(h.db, member.UserID, member.OrganizationID); err != nil {
		return fmt.Errorf("failed to remove the member's organization session block: %w", err)
	}

	// 4. Revoke permissions from the member
	err := h.organizationService.RevokeOrganizationPermissions(member.UserID, member.OrganizationID)
	if err != nil {
		utils.Warn("Failed to revoke member permissions from user %s: %v", member.UserID, err)
	}

	err = h.organizationService.RevokeOrganizationManagerPermissions(member.UserID, member.OrganizationID)
	if err != nil {
		utils.Warn("Failed to revoke manager permissions from user %s: %v", member.UserID, err)
	}

	utils.Info("User %s removed from organization %s", member.UserID, member.OrganizationID)
	return nil
}
