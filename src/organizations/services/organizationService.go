package services

import (
	"errors"
	"fmt"
	"time"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/organizations/dto"
	"soli/formations/src/organizations/models"
	"soli/formations/src/organizations/repositories"
	orgUtils "soli/formations/src/organizations/utils"
	paymentServices "soli/formations/src/payment/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	"soli/formations/src/utils"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type OrganizationService interface {
	// Organization management.
	//
	// There is deliberately no CreateOrganization here. Team organizations are
	// created through the generic entity route, and the creation gates —
	// entitlement, owner membership, permissions — live in the organization
	// hooks, on the path that actually runs (#477, same shape as #452 for groups).
	CreatePersonalOrganization(userID string, userDisplayName string) (*models.Organization, error)
	ConvertToTeam(orgID uuid.UUID, requestingUserID string, newName string) (*models.Organization, error)
	GetOrganization(orgID uuid.UUID, includeRelations bool) (*models.Organization, error)
	GetUserOrganizations(userID string) (*[]models.Organization, error)
	GetUserPersonalOrganization(userID string) (*models.Organization, error)
	GetOrganizationsByOwner(ownerUserID string) (*[]models.Organization, error)
	UpdateOrganization(orgID uuid.UUID, requestingUserID string, updates map[string]any) (*models.Organization, error)

	// Member management
	AddMemberToOrganization(orgID uuid.UUID, requestingUserID string, userID string, role models.OrganizationMemberRole) error
	AddMembersToOrganization(orgID uuid.UUID, requestingUserID string, userIDs []string, role models.OrganizationMemberRole) error
	RemoveMemberFromOrganization(orgID uuid.UUID, requestingUserID string, userID string) error
	UpdateMemberRole(orgID uuid.UUID, requestingUserID string, userID string, newRole models.OrganizationMemberRole) error
	GetOrganizationMembers(orgID uuid.UUID, includes []string, caller access.Caller) (*[]models.OrganizationMember, error)
	IsUserInOrganization(orgID uuid.UUID, userID string) (bool, error)
	GetUserOrganizationRole(orgID uuid.UUID, userID string) (models.OrganizationMemberRole, error)

	// Group access
	GetOrganizationGroups(orgID uuid.UUID) (*[]groupModels.ClassGroup, error)
	CanUserAccessGroupViaOrg(groupID uuid.UUID, userID string) (bool, error)

	// Password management
	RegenerateGroupMemberPasswords(orgID, groupID uuid.UUID, requestingUserID string, userIDs []string) (*dto.RegeneratePasswordsResponse, error)

	// Permissions
	CanUserManageOrganization(orgID uuid.UUID, userID string) (bool, error)
	GrantOrganizationPermissions(userID string, orgID uuid.UUID) error
	RevokeOrganizationPermissions(userID string, orgID uuid.UUID) error
	GrantOrganizationManagerPermissions(userID string, orgID uuid.UUID) error
	RevokeOrganizationManagerPermissions(userID string, orgID uuid.UUID) error
	// GrantMemberRoles and RevokeMemberRoles are the one pair every way of
	// joining and leaving goes through: the member role, plus the manager role
	// for owners and managers. Failures are logged, never returned.
	GrantMemberRoles(member *models.OrganizationMember)
	RevokeMemberRoles(userID string, orgID uuid.UUID)
}

type organizationService struct {
	repository repositories.OrganizationRepository
	db         *gorm.DB
	identity   PasswordRegenerationIdentity
	alone      OrganizationAloneChecker
}

var errOffboarded = errors.New("offboarded")

// PasswordRegenerationIdentity is the slice of the identity provider password
// regeneration needs. auth/services' CasdoorUserClient satisfies it; this
// package cannot import it (auth/services imports organizations).
type PasswordRegenerationIdentity interface {
	GetUserByUserId(userID string) (*casdoorsdk.User, error)
	// SetPassword is Casdoor's dedicated password call, the only one that
	// hashes; the password column of an update is stored raw.
	SetPassword(user *casdoorsdk.User, newPassword string) error
	// UpdateUserForColumns writes only the named DB columns. Never a bare
	// UpdateUser: its default whitelist silently drops columns such as
	// email_verified.
	UpdateUserForColumns(user *casdoorsdk.User, columns []string) (bool, error)
}

// casdoorPasswordIdentity forwards PasswordRegenerationIdentity to the
// casdoorsdk package functions.
type casdoorPasswordIdentity struct{}

func (casdoorPasswordIdentity) GetUserByUserId(userID string) (*casdoorsdk.User, error) {
	return casdoorsdk.GetUserByUserId(userID)
}

func (casdoorPasswordIdentity) SetPassword(user *casdoorsdk.User, newPassword string) error {
	_, err := casdoorsdk.SetPassword(user.Owner, user.Name, "", newPassword)
	return err
}

func (casdoorPasswordIdentity) UpdateUserForColumns(user *casdoorsdk.User, columns []string) (bool, error) {
	return casdoorsdk.UpdateUserForColumns(user, columns)
}

// classroomEntitlement builds the entitlement service on demand.
//
// Built here rather than injected because organizations is constructed in many
// places (hooks, controller, import) and threading a payment dependency through
// all of them buys nothing: the service is stateless over the same *gorm.DB.
func (os *organizationService) classroomEntitlement() paymentServices.EffectivePlanService {
	return paymentServices.NewEffectivePlanService(os.db)
}

func NewOrganizationService(db *gorm.DB) OrganizationService {
	return NewOrganizationServiceWithIdentity(db, casdoorPasswordIdentity{}, nil)
}

// NewOrganizationServiceWithIdentity builds the service on an explicit identity
// provider, so password regeneration can be exercised against a fake.
func NewOrganizationServiceWithIdentity(db *gorm.DB, identity PasswordRegenerationIdentity, alone OrganizationAloneChecker) OrganizationService {
	return &organizationService{
		repository: repositories.NewOrganizationRepository(db),
		db:         db,
		identity:   identity,
		alone:      alone,
	}
}

// CreatePersonalOrganization creates a personal organization for a user
func (os *organizationService) CreatePersonalOrganization(userID string, userDisplayName string) (*models.Organization, error) {
	// Check if personal org already exists
	existingOrg, err := os.repository.GetPersonalOrganization(userID)
	if err == nil && existingOrg != nil {
		return existingOrg, nil
	}

	// Build display name including the user's name
	displayName := "Personal Organization"
	if userDisplayName != "" {
		displayName = fmt.Sprintf("%s - Personal Organization", userDisplayName)
	}

	// Create personal organization
	org := &models.Organization{
		Name:             fmt.Sprintf("personal_%s", userID),
		DisplayName:      displayName,
		Description:      "Your personal workspace",
		OwnerUserID:      userID,
		OrganizationType: models.OrgTypePersonal,
		MaxGroups:        models.PersonalMaxGroups,
		MaxMembers:       models.PersonalMaxMembers,
		IsActive:         true,
	}

	createdOrg, err := os.repository.CreateOrganization(org)
	if err != nil {
		return nil, fmt.Errorf("failed to create personal organization: %w", err)
	}

	// Add user as owner
	ownerMember := &models.OrganizationMember{
		OrganizationID: createdOrg.ID,
		UserID:         userID,
		Role:           models.OrgRoleOwner,
		InvitedBy:      userID,
		JoinedAt:       time.Now(),
		IsActive:       true,
	}

	err = os.repository.AddOrganizationMember(ownerMember)
	if err != nil {
		os.repository.DeleteOrganization(createdOrg.ID)
		return nil, fmt.Errorf("failed to add owner to personal organization: %w", err)
	}

	os.GrantMemberRoles(ownerMember)

	utils.Info("Personal organization created for user %s", userID)
	return createdOrg, nil
}

// ConvertToTeam converts a personal organization to a team organization
func (os *organizationService) ConvertToTeam(orgID uuid.UUID, requestingUserID string, newName string) (*models.Organization, error) {
	// Get the organization
	org, err := os.repository.GetOrganizationByID(orgID, false)
	if err != nil {
		return nil, fmt.Errorf("organization not found")
	}

	// Only the owner can convert
	if org.OwnerUserID != requestingUserID {
		return nil, utils.OwnerOnlyError("organization", "convert to team")
	}

	// Check if already a team organization
	if org.IsTeamOrg() {
		return nil, fmt.Errorf("organization is already a team organization")
	}

	// The plan comes first. A team organization exists to run classes, so
	// converting without a plan that grants them produces an organization its
	// owner cannot use — which is precisely what the frontend's convert-to-team
	// banner was built to avoid, while the endpoint behind it checked nothing
	// (#458).
	//
	// Resolved with no org context: the question is whether a plan this user
	// holds grants classes, not what applies inside the personal org being converted —
	// personal orgs resolve to the personal subscription anyway, and asking in
	// their context would refuse on the personal-org rule itself.
	if verdict := os.classroomEntitlement().CanRunClassrooms(requestingUserID, nil); !verdict.Allowed {
		return nil, fmt.Errorf(
			"your subscription plan does not allow running classes, so converting to a "+
				"team organization would create one you cannot use")
	}

	// Prepare updates
	updates := make(map[string]any)
	updates["organization_type"] = models.OrgTypeTeam

	// Update name if provided
	if newName != "" && newName != org.Name {
		// Check if new name is unique for this owner
		existingOrg, _ := os.repository.GetOrganizationByNameAndOwner(newName, requestingUserID)
		if existingOrg != nil && existingOrg.ID != orgID {
			return nil, fmt.Errorf("you already have an organization with this name")
		}
		updates["name"] = newName
		updates["display_name"] = newName
	}

	// Update limits to team defaults
	updates["max_groups"] = models.DefaultTeamMaxGroups
	updates["max_members"] = models.DefaultTeamMaxMembers

	// Update is_personal for backward compatibility (since direct updates bypass BeforeSave hook)
	updates["is_personal"] = false

	// Perform the update
	updatedOrg, err := os.repository.UpdateOrganization(orgID, updates)
	if err != nil {
		return nil, fmt.Errorf("failed to convert organization to team: %w", err)
	}

	utils.Info("Organization %s converted to team by user %s", orgID, requestingUserID)
	return updatedOrg, nil
}

// GetOrganization retrieves an organization by ID
func (os *organizationService) GetOrganization(orgID uuid.UUID, includeRelations bool) (*models.Organization, error) {
	return os.repository.GetOrganizationByID(orgID, includeRelations)
}

// GetUserOrganizations returns all organizations a user is a member of
func (os *organizationService) GetUserOrganizations(userID string) (*[]models.Organization, error) {
	return os.repository.GetOrganizationsByUserID(userID)
}

// GetUserPersonalOrganization returns a user's personal organization
func (os *organizationService) GetUserPersonalOrganization(userID string) (*models.Organization, error) {
	return os.repository.GetPersonalOrganization(userID)
}

// GetOrganizationsByOwner returns all organizations owned by a user
func (os *organizationService) GetOrganizationsByOwner(ownerUserID string) (*[]models.Organization, error) {
	return os.repository.GetOrganizationsByOwner(ownerUserID)
}

// UpdateOrganization updates an organization (only owner or manager can update)
func (os *organizationService) UpdateOrganization(orgID uuid.UUID, requestingUserID string, updates map[string]any) (*models.Organization, error) {
	// Check if user can manage this organization
	canManage, err := os.CanUserManageOrganization(orgID, requestingUserID)
	if err != nil {
		return nil, err
	}
	if !canManage {
		return nil, utils.PermissionDeniedError("manage", "organization")
	}

	updatedOrg, err := os.repository.UpdateOrganization(orgID, updates)
	if err != nil {
		return nil, fmt.Errorf("failed to update organization: %w", err)
	}

	return updatedOrg, nil
}

// AddMemberToOrganization adds a single member to an organization
func (os *organizationService) AddMemberToOrganization(orgID uuid.UUID, requestingUserID string, userID string, role models.OrganizationMemberRole) error {
	return os.AddMembersToOrganization(orgID, requestingUserID, []string{userID}, role)
}

// AddMembersToOrganization adds multiple members to an organization
func (os *organizationService) AddMembersToOrganization(orgID uuid.UUID, requestingUserID string, userIDs []string, role models.OrganizationMemberRole) error {
	// Check if user can manage this organization
	canManage, err := os.CanUserManageOrganization(orgID, requestingUserID)
	if err != nil {
		return err
	}
	if !canManage {
		return utils.PermissionDeniedError("add members to", "organization")
	}

	// Get organization to check limits
	org, err := os.repository.GetOrganizationByID(orgID, true)
	if err != nil {
		return err
	}

	// Check if organization is full
	if err := utils.ValidateLimitNotReached(len(org.Members)+len(userIDs), org.MaxMembers, "members"); err != nil {
		return err
	}

	// Add each member
	for _, userID := range userIDs {
		// Check if already a member
		isMember, _ := os.IsUserInOrganization(orgID, userID)
		if isMember {
			utils.Warn("User %s is already a member of organization %s", userID, orgID)
			continue
		}

		member := &models.OrganizationMember{
			OrganizationID: orgID,
			UserID:         userID,
			Role:           role,
			InvitedBy:      requestingUserID,
			JoinedAt:       time.Now(),
			IsActive:       true,
		}

		err = os.repository.AddOrganizationMember(member)
		if err != nil {
			utils.Error("Failed to add user %s to organization %s: %v", userID, orgID, err)
			continue
		}

		os.GrantMemberRoles(member)

		utils.Info("User %s added to organization %s with role %s", userID, orgID, role)
	}

	return nil
}

// RemoveMemberFromOrganization removes a member from an organization
func (os *organizationService) RemoveMemberFromOrganization(orgID uuid.UUID, requestingUserID string, userID string) error {
	// Check if user can manage this organization
	canManage, err := os.CanUserManageOrganization(orgID, requestingUserID)
	if err != nil {
		return err
	}
	if !canManage {
		return utils.PermissionDeniedError("remove members from", "organization")
	}

	// Get organization
	org, err := os.repository.GetOrganizationByID(orgID, false)
	if err != nil {
		return err
	}

	// Cannot remove the owner
	if err := utils.ValidateNotOwner(userID, org.OwnerUserID, "Organization"); err != nil {
		return err
	}

	// Remove member
	err = os.repository.RemoveOrganizationMember(orgID, userID)
	if err != nil {
		return fmt.Errorf("failed to remove member: %w", err)
	}
	// The member's block in the organization leaves with the membership.
	if err := terminalModels.DeleteOrgBlock(os.db, userID, orgID); err != nil {
		return fmt.Errorf("failed to remove the member's organization session block: %w", err)
	}

	os.RevokeMemberRoles(userID, orgID)

	utils.Info("User %s removed from organization %s", userID, orgID)
	return nil
}

// UpdateMemberRole updates a member's role in an organization
func (os *organizationService) UpdateMemberRole(orgID uuid.UUID, requestingUserID string, userID string, newRole models.OrganizationMemberRole) error {
	// Check if user can manage this organization
	canManage, err := os.CanUserManageOrganization(orgID, requestingUserID)
	if err != nil {
		return err
	}
	if !canManage {
		return utils.PermissionDeniedError("update roles in", "organization")
	}

	// Get organization
	org, err := os.repository.GetOrganizationByID(orgID, false)
	if err != nil {
		return err
	}

	// Cannot change owner role
	if newRole != models.OrgRoleOwner {
		if err := utils.ValidateNotOwner(userID, org.OwnerUserID, "Organization"); err != nil {
			return fmt.Errorf("cannot change the owner's role")
		}
	}

	// Cap the assigned role at the granter's own rank: a manager must not be able
	// to promote a member above themselves (e.g. mint an owner). The owner short-circuits
	// the check — GetUserOrganizationRole has no row for the owner and would otherwise deny.
	if requestingUserID != org.OwnerUserID {
		granterRole, err := os.GetUserOrganizationRole(orgID, requestingUserID)
		if err != nil {
			return utils.PermissionDeniedError("update roles in", "organization")
		}
		if !access.IsRoleAtLeast(string(granterRole), string(newRole)) {
			return utils.PermissionDeniedError("assign a role higher than your own in", "organization")
		}
	}

	// Update role
	err = os.repository.UpdateOrganizationMemberRole(orgID, userID, newRole)
	if err != nil {
		return fmt.Errorf("failed to update member role: %w", err)
	}

	// Update permissions based on new role
	if newRole == models.OrgRoleOwner || newRole == models.OrgRoleManager {
		// Grant manager permissions
		os.GrantOrganizationManagerPermissions(userID, orgID)
	} else {
		// Revoke manager permissions (keep member permissions)
		os.RevokeOrganizationManagerPermissions(userID, orgID)
	}

	utils.Info("User %s role updated to %s in organization %s", userID, newRole, orgID)
	return nil
}

// GetOrganizationMembers returns the members of an organization that caller
// reads: the rule of the generic member reads, models.MemberRowsReadableBy.
func (os *organizationService) GetOrganizationMembers(orgID uuid.UUID, includes []string, caller access.Caller) (*[]models.OrganizationMember, error) {
	if access.IsAdmin(caller.Roles) {
		return os.repository.GetOrganizationMembers(orgID, includes)
	}
	readable := func(q *gorm.DB) *gorm.DB {
		condition, args := models.MemberRowsReadableBy(q.Session(&gorm.Session{NewDB: true}), caller.UserID, "organization_members")
		return q.Where(condition, args...)
	}
	return os.repository.GetOrganizationMembers(orgID, includes, readable)
}

// IsUserInOrganization checks if a user is an active member of an organization
func (os *organizationService) IsUserInOrganization(orgID uuid.UUID, userID string) (bool, error) {
	member, err := os.repository.GetOrganizationMember(orgID, userID)
	return err == nil && member != nil, nil
}

// GetUserOrganizationRole returns the user's role in an organization
func (os *organizationService) GetUserOrganizationRole(orgID uuid.UUID, userID string) (models.OrganizationMemberRole, error) {
	member, err := os.repository.GetOrganizationMember(orgID, userID)
	if err != nil || member == nil {
		return "", fmt.Errorf("user is not a member of this organization")
	}
	return member.Role, nil
}

// GetOrganizationGroups returns all groups belonging to an organization
func (os *organizationService) GetOrganizationGroups(orgID uuid.UUID) (*[]groupModels.ClassGroup, error) {
	return os.repository.GetOrganizationGroups(orgID)
}

// CanUserAccessGroupViaOrg checks if a user can access a group through organization membership
func (os *organizationService) CanUserAccessGroupViaOrg(groupID uuid.UUID, userID string) (bool, error) {
	// Get the group's organization
	var group groupModels.ClassGroup
	result := os.db.Where("id = ?", groupID).First(&group)
	if result.Error != nil {
		return false, result.Error
	}

	// If group doesn't belong to an organization, no org-based access
	if group.OrganizationID == nil {
		return false, nil
	}

	// Check if user is a manager in the organization
	member, err := os.repository.GetOrganizationMember(*group.OrganizationID, userID)
	if err != nil || member == nil {
		return false, nil
	}

	// Only managers and owners have cascading access to all org groups
	return member.IsManager(), nil
}

// CanUserManageOrganization answers models.OrganizationManagers for userID, as
// a member: a platform administrator is the caller's to admit. An organization
// that does not exist is an error.
func (os *organizationService) CanUserManageOrganization(orgID uuid.UUID, userID string) (bool, error) {
	org, err := os.repository.GetOrganizationByID(orgID, false)
	if err != nil {
		return false, err
	}
	allowed, err := access.AllowsIn(os.db, models.OrganizationManagers, access.Caller{UserID: userID}, []any{org})
	if err != nil {
		return false, err
	}
	return allowed[0], nil
}

// RegenerateGroupMemberPasswords regenerates passwords for selected group members
func (os *organizationService) RegenerateGroupMemberPasswords(orgID, groupID uuid.UUID, requestingUserID string, userIDs []string) (*dto.RegeneratePasswordsResponse, error) {
	if len(userIDs) > 100 {
		return nil, fmt.Errorf("cannot regenerate passwords for more than 100 users at once")
	}

	// Verify the requesting user can manage this organization
	canManage, err := os.CanUserManageOrganization(orgID, requestingUserID)
	if err != nil {
		return nil, err
	}
	if !canManage {
		return nil, utils.PermissionDeniedError("manage", "organization")
	}

	// Verify the group belongs to this organization
	var group groupModels.ClassGroup
	result := os.db.Where("id = ? AND organization_id = ?", groupID, orgID).First(&group)
	if result.Error != nil {
		return nil, fmt.Errorf("group not found in this organization")
	}

	org, err := os.repository.GetOrganizationByID(orgID, false)
	if err != nil {
		return nil, err
	}
	checkRank, err := newRankCheck(os.db, os.alone, org, requestingUserID)
	if err != nil {
		return nil, err
	}

	// Get group members to verify the requested users are actually members
	var groupMembers []groupModels.GroupMember
	os.db.Where("group_id = ? AND is_active = ?", groupID, true).Find(&groupMembers)

	memberSet := make(map[string]bool)
	for _, m := range groupMembers {
		memberSet[m.UserID] = true
	}

	response := &dto.RegeneratePasswordsResponse{
		Credentials: []dto.UserCredential{},
		Errors:      []dto.ImportError{},
		Summary: dto.RegeneratePasswordsSummary{
			Total: len(userIDs),
		},
	}

	for i, userID := range userIDs {
		// Verify user is a member of this group
		if !memberSet[userID] {
			response.Errors = append(response.Errors, dto.ImportError{
				Row:     i + 1,
				File:    "user_ids",
				Field:   "user_id",
				Message: fmt.Sprintf("user %s is not a member of this group", userID),
				Code:    dto.ErrCodeNotFound,
			})
			response.Summary.Failed++
			continue
		}

		// A caller must not reset the password of a member who outranks them.
		target, err := checkRank(userID)
		if err == nil && !target.IsActive {
			err = errOffboarded
		}
		if err != nil {
			message := fmt.Sprintf("could not check the rank of user %s: %v", userID, err)
			switch {
			case errors.Is(err, ErrMemberNotFound):
				message = fmt.Sprintf("user %s is not a member of this organization", userID)
			case errors.Is(err, errOffboarded):
				message = fmt.Sprintf("user %s is offboarded from this organization; skipped", userID)
			case errors.Is(err, errOutranksActor):
				message = fmt.Sprintf("user %s outranks the caller; skipped", userID)
			case errors.Is(err, errBelongsElsewhere):
				message = fmt.Sprintf("user %s also belongs elsewhere; skipped", userID)
			case errors.Is(err, errNotCreatedHere):
				message = fmt.Sprintf("user %s was not created by this organization; skipped", userID)
			}
			response.Errors = append(response.Errors, dto.ImportError{
				Row:     i + 1,
				File:    "user_ids",
				Field:   "user_id",
				Message: message,
				Code:    dto.ErrCodeNotFound,
			})
			response.Summary.Failed++
			continue
		}

		// Get user from Casdoor
		casdoorUser, err := os.identity.GetUserByUserId(userID)
		if err != nil || casdoorUser == nil {
			response.Errors = append(response.Errors, dto.ImportError{
				Row:     i + 1,
				File:    "user_ids",
				Field:   "user_id",
				Message: fmt.Sprintf("user %s not found in identity provider", userID),
				Code:    dto.ErrCodeNotFound,
			})
			response.Summary.Failed++
			continue
		}

		// Generate new password
		newPassword := orgUtils.GenerateSecurePassword(16)

		// Update password using Casdoor's dedicated SetPassword API
		err = os.identity.SetPassword(casdoorUser, newPassword)
		if err != nil {
			response.Errors = append(response.Errors, dto.ImportError{
				Row:     i + 1,
				File:    "user_ids",
				Field:   "user_id",
				Message: fmt.Sprintf("failed to update password for user %s: %v", userID, err),
				Code:    dto.ErrCodeValidation,
			})
			response.Summary.Failed++
			continue
		}

		// The password is already changed at this point, so a failure to set
		// the flag is reported next to the credential rather than failing the
		// row: the teacher still needs the password, and must know the learner
		// will not be forced to change it.
		if err := os.forcePasswordReset(casdoorUser); err != nil {
			utils.Warn("Could not set force_password_reset for user %s: %v", userID, err)
			response.Errors = append(response.Errors, dto.ImportError{
				Row:     i + 1,
				File:    "user_ids",
				Field:   "user_id",
				Message: fmt.Sprintf("password changed for user %s but force_password_reset could not be set: %v", userID, err),
				Code:    dto.ErrCodeValidation,
			})
		}

		// Collect credential
		response.Credentials = append(response.Credentials, dto.UserCredential{
			Email:    casdoorUser.Email,
			Password: newPassword,
			Name:     casdoorUser.DisplayName,
		})
		response.Summary.Succeeded++
	}

	response.Success = len(response.Errors) == 0

	utils.Info("Password regeneration for group %s: %d succeeded, %d failed out of %d",
		groupID, response.Summary.Succeeded, response.Summary.Failed, response.Summary.Total)

	return response, nil
}

// forcePasswordReset marks the account so the next sign-in demands a new
// password. The flag lives in `properties`, written through an explicit column
// list; a write Casdoor reports as not persisted is an error, not a success.
func (os *organizationService) forcePasswordReset(user *casdoorsdk.User) error {
	if user.Properties == nil {
		user.Properties = make(map[string]string)
	}
	user.Properties["force_password_reset"] = "true"
	affected, err := os.identity.UpdateUserForColumns(user, []string{"properties"})
	if err != nil {
		return err
	}
	if !affected {
		return fmt.Errorf("identity provider did not persist the update")
	}
	return nil
}

// GrantOrganizationPermissions grants basic organization-related permissions to a user via Casbin
func (os *organizationService) GrantOrganizationPermissions(userID string, orgID uuid.UUID) error {
	opts := utils.DefaultPermissionOptions()
	opts.WarnOnError = true // Non-critical permissions log warnings instead of failing

	// Grant basic organization access (GET permission) with sub-resources (members, groups)
	err := utils.GrantCompleteEntityAccess(casdoor.Enforcer, userID, "organization", orgID.String(),
		[]string{"members", "groups"}, opts)
	if err != nil {
		return err
	}

	utils.Debug("Granted organization permissions to user %s for organization %s", userID, orgID)
	return nil
}

// RevokeOrganizationPermissions revokes organization permissions from a user
func (os *organizationService) RevokeOrganizationPermissions(userID string, orgID uuid.UUID) error {
	opts := utils.DefaultPermissionOptions()

	// Revoke entity access (removes user from organization role)
	err := utils.RevokeEntityAccess(casdoor.Enforcer, userID, "organization", orgID.String(), opts)
	if err != nil {
		return err
	}

	utils.Debug("Revoked organization permissions from user %s for organization %s", userID, orgID)
	return nil
}

// GrantOrganizationManagerPermissions grants manager-level permissions (manage org, members, groups)
func (os *organizationService) GrantOrganizationManagerPermissions(userID string, orgID uuid.UUID) error {
	opts := utils.DefaultPermissionOptions()
	opts.WarnOnError = true // Non-critical permissions log warnings instead of failing

	// Grant manager permissions with access to sub-resources (members, groups)
	err := utils.GrantManagerPermissions(casdoor.Enforcer, userID, "organization", orgID.String(),
		[]string{"members", "groups"}, opts)
	if err != nil {
		return err
	}

	utils.Debug("Granted organization manager permissions to user %s for organization %s", userID, orgID)
	return nil
}

// RevokeOrganizationManagerPermissions revokes manager permissions from a user
func (os *organizationService) RevokeOrganizationManagerPermissions(userID string, orgID uuid.UUID) error {
	opts := utils.DefaultPermissionOptions()

	// Revoke manager permissions (removes user from organization_manager role)
	err := utils.RevokeManagerPermissions(casdoor.Enforcer, userID, "organization", orgID.String(), opts)
	if err != nil {
		return err
	}

	utils.Debug("Revoked organization manager permissions from user %s for organization %s", userID, orgID)
	return nil
}

func (os *organizationService) GrantMemberRoles(member *models.OrganizationMember) {
	if err := os.GrantOrganizationPermissions(member.UserID, member.OrganizationID); err != nil {
		utils.Warn("Failed to grant organization permissions to user %s: %v", member.UserID, err)
	}
	if !member.IsManager() {
		return
	}
	if err := os.GrantOrganizationManagerPermissions(member.UserID, member.OrganizationID); err != nil {
		utils.Warn("Failed to grant organization manager permissions to user %s: %v", member.UserID, err)
	}
}

func (os *organizationService) RevokeMemberRoles(userID string, orgID uuid.UUID) {
	if err := os.RevokeOrganizationPermissions(userID, orgID); err != nil {
		utils.Warn("Failed to revoke organization permissions from user %s: %v", userID, err)
	}
	if err := os.RevokeOrganizationManagerPermissions(userID, orgID); err != nil {
		utils.Warn("Failed to revoke organization manager permissions from user %s: %v", userID, err)
	}
}
