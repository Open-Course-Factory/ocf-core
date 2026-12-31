package services

import (
	"errors"
	"fmt"
	"mime/multipart"
	"slices"
	"strconv"
	"strings"
	"time"

	"soli/formations/src/auth/casdoor"
	groupModels "soli/formations/src/groups/models"
	groupServices "soli/formations/src/groups/services"
	"soli/formations/src/organizations/dto"
	organizationModels "soli/formations/src/organizations/models"
	orgUtils "soli/formations/src/organizations/utils"
	paymentServices "soli/formations/src/payment/services"
	ttServices "soli/formations/src/terminalTrainer/services"
	"soli/formations/src/utils"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type ImportService interface {
	ImportOrganizationData(
		orgID uuid.UUID,
		ownerUserID string,
		usersFile *multipart.FileHeader,
		groupsFile *multipart.FileHeader,
		membershipsFile *multipart.FileHeader,
		dryRun bool,
		updateExisting bool,
		targetGroup string,
		verifyEmails bool,
	) (*dto.ImportOrganizationDataResponse, error)
}

// ImportIdentityClient is the slice of the identity provider the import needs.
// auth/services' CasdoorUserClient satisfies it. New accounts go through it too,
// so a test can see the exact account the import asks Casdoor to create.
type ImportIdentityClient interface {
	GetUserByEmail(email string) (*casdoorsdk.User, error)
	UpdateUserForColumns(user *casdoorsdk.User, columns []string) (bool, error)
	AddUser(user *casdoorsdk.User) error
	// SetPassword is Casdoor's dedicated password call, the only one that
	// hashes. Writing the password column through UpdateUserForColumns stores
	// the value raw, and every login on it fails.
	SetPassword(user *casdoorsdk.User, newPassword string) error
}

type importService struct {
	db              *gorm.DB
	identity        ImportIdentityClient
	members         MemberOffboardingService
	alone           OrganizationAloneChecker
	terminalService ttServices.TerminalTrainerService
	groupService    groupServices.GroupService
}

func NewImportService(db *gorm.DB, identity ImportIdentityClient, members MemberOffboardingService, alone OrganizationAloneChecker) ImportService {
	return &importService{
		db:              db,
		identity:        identity,
		members:         members,
		alone:           alone,
		terminalService: ttServices.NewTerminalTrainerService(db),
		groupService:    groupServices.NewGroupService(db),
	}
}

// ImportOrganizationData handles the bulk import of users, groups, and memberships
func (s *importService) ImportOrganizationData(
	orgID uuid.UUID,
	ownerUserID string,
	usersFile *multipart.FileHeader,
	groupsFile *multipart.FileHeader,
	membershipsFile *multipart.FileHeader,
	dryRun bool,
	updateExisting bool,
	targetGroup string,
	verifyEmails bool,
) (importResponse *dto.ImportOrganizationDataResponse, importErr error) {

	startTime := time.Now()
	response := &dto.ImportOrganizationDataResponse{
		Success: false,
		DryRun:  dryRun,
		Summary: dto.ImportSummary{
			StartTime: startTime,
		},
		Errors:      []dto.ImportError{},
		Warnings:    []dto.ImportWarning{},
		Credentials: []dto.UserCredential{},
	}

	// 1. Load organization
	var org organizationModels.Organization
	if err := s.db.Preload("Members").Preload("Groups").First(&org, orgID).Error; err != nil {
		response.Errors = append(response.Errors, dto.ImportError{
			Row:     0,
			File:    "organization",
			Message: fmt.Sprintf("Organization not found: %v", err),
			Code:    dto.ErrCodeNotFound,
		})
		return response, fmt.Errorf("organization not found: %w", err)
	}

	// 2. Parse CSV files
	users, userErrors, userWarnings := orgUtils.ParseUsersCSV(usersFile)
	response.Errors = append(response.Errors, userErrors...)
	response.Warnings = append(response.Warnings, userWarnings...)

	var groups []dto.GroupImportRow
	var groupErrors []dto.ImportError
	if groupsFile != nil {
		groups, groupErrors = orgUtils.ParseGroupsCSV(groupsFile)
		response.Errors = append(response.Errors, groupErrors...)
	}

	var memberships []dto.MembershipImportRow
	var membershipErrors []dto.ImportError
	if membershipsFile != nil {
		memberships, membershipErrors = orgUtils.ParseMembershipsCSV(membershipsFile)
		response.Errors = append(response.Errors, membershipErrors...)
	}

	// Stop if parsing errors
	if len(response.Errors) > 0 {
		return response, fmt.Errorf("CSV parsing errors: %d errors found", len(response.Errors))
	}

	// 3. Validate organization limits
	limitErrors := s.validateOrganizationLimits(&org, users, groups)
	if len(limitErrors) > 0 {
		response.Errors = append(response.Errors, limitErrors...)
		return response, fmt.Errorf("organization limits exceeded")
	}

	if refusal := s.refuseClassesWithoutClassrooms(&org, ownerUserID, groups); refusal != nil {
		response.Errors = append(response.Errors, *refusal)
		return response, fmt.Errorf("classes refused in this organization")
	}

	// Built once: the importer's rank does not change between rows.
	var checkRank func(targetID string) (*organizationModels.OrganizationMember, error)
	if updateExisting && !dryRun {
		var err error
		if checkRank, err = newRankCheck(s.db, s.alone, &org, ownerUserID); err != nil {
			response.Errors = append(response.Errors, dto.ImportError{
				Row:     0,
				File:    "users",
				Message: fmt.Sprintf("Could not resolve the importer's rank: %v", err),
				Code:    dto.ErrCodeValidation,
			})
			return response, err
		}
	}

	// 4. Start transaction (or dry-run simulation)
	tx := s.db.Begin()
	if tx.Error != nil {
		response.Errors = append(response.Errors, dto.ImportError{
			Row:     0,
			File:    "transaction",
			Message: fmt.Sprintf("Could not start transaction: %v", tx.Error),
			Code:    dto.ErrCodeValidation,
		})
		return response, tx.Error
	}

	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
			response.Errors = append(response.Errors, dto.ImportError{
				Row:     0,
				File:    "transaction",
				Message: fmt.Sprintf("Panic during import: %v", r),
				Code:    dto.ErrCodeValidation,
			})
			// Never (nil, nil): the caller would report success on a rolled-back import.
			importResponse, importErr = response, fmt.Errorf("import aborted and rolled back: %v", r)
		}
	}()

	// 5. Process users
	emailToUserID := make(map[string]string)
	for i := range users {
		user := &users[i]

		// Default role if not provided
		if user.Role == "" {
			user.Role = "member"
		}

		// A password is generated only for an account that gets created, inside
		// processUser. Generating one here for every row reset the password of
		// every account that already existed, and handed the teacher a list of
		// credentials that did not work.
		userID, created, err := s.processUser(user, org.ID, checkRank, updateExisting, dryRun, verifyEmails)
		if isRankSkip(err) {
			// The other rows were written: a row out of the importer's reach is a skip.
			response.Warnings = append(response.Warnings, dto.ImportWarning{
				Row:     i + 2,
				File:    "users",
				Message: fmt.Sprintf("User %s not updated: %v", user.Email, err),
			})
			response.Summary.UsersSkipped++
			continue
		}
		if err != nil {
			response.Errors = append(response.Errors, dto.ImportError{
				Row:     i + 2, // +2 for header and 0-index
				File:    "users",
				Message: fmt.Sprintf("Failed to process user %s: %v", user.Email, err),
				Code:    dto.ErrCodeValidation,
			})
			continue
		}

		if userID != "" {
			emailToUserID[user.Email] = userID
			if created {
				response.Summary.UsersCreated++
			} else {
				response.Summary.UsersUpdated++
			}

			// Collect generated credentials (skip during dry-run — passwords would differ on real import)
			if !dryRun && user.GeneratedPassword != "" {
				response.Credentials = append(response.Credentials, dto.UserCredential{
					Email:    user.Email,
					Password: user.GeneratedPassword,
					Name:     fmt.Sprintf("%s %s", user.FirstName, user.LastName),
				})
			}
		} else {
			response.Summary.UsersSkipped++
		}
	}

	// 6. Process groups (with nested support)
	groupNameToID := make(map[string]uuid.UUID)
	if groupsFile != nil {
		// First pass: create all groups without parent references
		for i, group := range groups {
			groupID, err := s.processGroup(group, orgID, ownerUserID, nil, dryRun)
			if err != nil {
				response.Errors = append(response.Errors, dto.ImportError{
					Row:     i + 2,
					File:    "groups",
					Message: fmt.Sprintf("Failed to process group %s: %v", group.GroupName, err),
					Code:    dto.ErrCodeValidation,
				})
				continue
			}

			if groupID != uuid.Nil {
				groupNameToID[group.GroupName] = groupID
				response.Summary.GroupsCreated++
			}
		}

		// Second pass: update parent references for nested groups
		for i, group := range groups {
			if group.ParentGroup != "" {
				parentID, exists := groupNameToID[group.ParentGroup]
				if !exists {
					response.Errors = append(response.Errors, dto.ImportError{
						Row:     i + 2,
						File:    "groups",
						Field:   "parent_group",
						Message: fmt.Sprintf("Parent group '%s' not found for group '%s'", group.ParentGroup, group.GroupName),
						Code:    dto.ErrCodeNotFound,
					})
					continue
				}

				groupID := groupNameToID[group.GroupName]
				if !dryRun {
					if err := groupServices.ValidateParentClass(tx, groupID, &orgID, parentID); err != nil {
						response.Errors = append(response.Errors, dto.ImportError{
							Row:     i + 2,
							File:    "groups",
							Field:   "parent_group",
							Message: fmt.Sprintf("Group '%s' cannot be placed in '%s': %v", group.GroupName, group.ParentGroup, err),
							Code:    dto.ErrCodeValidation,
						})
						continue
					}
					if err := tx.Model(&groupModels.ClassGroup{}).Where("id = ?", groupID).Update("parent_group_id", parentID).Error; err != nil {
						response.Errors = append(response.Errors, dto.ImportError{
							Row:     i + 2,
							File:    "groups",
							Message: fmt.Sprintf("Failed to set parent for group %s: %v", group.GroupName, err),
							Code:    dto.ErrCodeValidation,
						})
					}
				}
			}
		}
	}

	// 6.5 Target group: assign all imported users to a specific group
	if targetGroup != "" {
		var group groupModels.ClassGroup
		result := s.db.Where("(id::text = ? OR name = ?) AND organization_id = ?", targetGroup, targetGroup, orgID).First(&group)
		if result.Error != nil {
			response.Errors = append(response.Errors, dto.ImportError{
				Row:     0,
				File:    "users",
				Field:   "target_group",
				Message: fmt.Sprintf("Target group '%s' not found in organization", targetGroup),
				Code:    dto.ErrCodeNotFound,
			})
		} else {
			for email, userID := range emailToUserID {
				if dryRun {
					utils.Debug("[DRY-RUN] Would add user %s to target group %s", email, targetGroup)
					response.Summary.MembershipsCreated++
					continue
				}

				// Check if membership already exists
				var existingMember groupModels.GroupMember
				memberResult := s.db.Where("group_id = ? AND user_id = ?", group.ID, userID).First(&existingMember)
				if memberResult.Error == nil {
					continue // Already a member
				}

				// EnrolMember, not a bare row: the learner needs the group's
				// permissions. A group's learners are its class's (#701).
				if err := s.enrolLearner(group.ID, userID, ownerUserID); err != nil {
					response.Warnings = append(response.Warnings, dto.ImportWarning{
						Row:     0,
						File:    "users",
						Message: fmt.Sprintf("Failed to add user %s to target group: %v", email, err),
					})
					continue
				}

				response.Summary.MembershipsCreated++
			}
		}
	}

	// 7. Process memberships
	if membershipsFile != nil {
		for i, membership := range memberships {
			err := s.processMembership(membership, emailToUserID, groupNameToID, ownerUserID, dryRun)
			if err != nil {
				response.Errors = append(response.Errors, dto.ImportError{
					Row:     i + 2,
					File:    "memberships",
					Message: fmt.Sprintf("Failed to process membership %s -> %s: %v", membership.UserEmail, membership.GroupName, err),
					Code:    dto.ErrCodeValidation,
				})
				continue
			}

			response.Summary.MembershipsCreated++
		}
	}

	// 8. Commit or rollback
	if dryRun {
		tx.Rollback()
		utils.Info("Dry-run mode: All changes rolled back")
	} else {
		if err := tx.Commit().Error; err != nil {
			tx.Rollback()
			response.Errors = append(response.Errors, dto.ImportError{
				Row:     0,
				File:    "transaction",
				Message: fmt.Sprintf("Failed to commit transaction: %v", err),
				Code:    dto.ErrCodeValidation,
			})
			return response, err
		}
		utils.Info("Import committed successfully")
	}

	// 9. Calculate summary
	response.Summary.TotalProcessed = response.Summary.UsersCreated + response.Summary.UsersUpdated +
		response.Summary.UsersSkipped + response.Summary.GroupsCreated + response.Summary.MembershipsCreated
	response.Summary.ProcessingTime = time.Since(startTime).Round(time.Millisecond).String()
	response.Success = len(response.Errors) == 0

	return response, nil
}

// errNotAMember skips an existing account the organization does not hold.
var errNotAMember = errors.New("not a member of this organization; skipped")

// isRankSkip reports the refusals of the importer's rank check: a skipped row, not a failure.
func isRankSkip(err error) bool {
	return errors.Is(err, errNotAMember) || errors.Is(err, errOutranksActor) || errors.Is(err, errBelongsElsewhere) || errors.Is(err, errNotCreatedHere)
}

// processUser creates or updates a user in Casdoor and reports whether it
// created the account. checkRank is the importer's rank check, set whenever
// updateExisting is. With verifyEmails the address is marked verified as if the
// person had clicked the link: the organization holds the class list and
// vouches for it.
func (s *importService) processUser(user *dto.UserImportRow, orgID uuid.UUID, checkRank func(targetID string) (*organizationModels.OrganizationMember, error), updateExisting bool, dryRun bool, verifyEmails bool) (string, bool, error) {
	if dryRun {
		utils.Debug("[DRY-RUN] Would create/update user: %s", user.Email)
		// A dry run looks no account up: it counts the rows as the flag announces them.
		return "dry-run-user-id", !updateExisting, nil
	}

	// Check if user already exists
	existingUser, err := s.identity.GetUserByEmail(user.Email)
	if err != nil {
		// The provider could not say whether the email is taken: never create on that.
		return "", false, fmt.Errorf("failed to look up %s: %w", user.Email, err)
	}
	if existingUser != nil {
		// User exists
		if !updateExisting {
			utils.Debug("User %s already exists, skipping", user.Email)
			return "", false, nil
		}

		// An import may only update accounts already attached to this organization (active or offboarded).
		// An offboarded member is accepted: re-enrolling by email reinstates them.
		if _, err := checkRank(existingUser.Id); err != nil {
			if errors.Is(err, ErrMemberNotFound) {
				return "", false, errNotAMember
			}
			return "", false, err
		}

		if err := s.updateExistingUser(existingUser, *user, verifyEmails); err != nil {
			return "", false, err
		}

		// Re-enrolling by email: an offboarded member is reinstated here.
		if err := s.members.Enrol(orgID, existingUser.Id, false); err != nil {
			return "", false, err
		}

		return existingUser.Id, false, nil
	}

	// Create new user
	utils.Debug("Creating new user: %s", user.Email)

	// Auto-generate a password when the row states none. Only a created account
	// gets one: it is reported back as a credential the teacher hands over.
	if user.Password == "" {
		user.Password = orgUtils.GenerateSecurePassword(16)
		user.ForceReset = "true"
		user.GeneratedPassword = user.Password
	}

	// Generate ToS acceptance timestamp (current time for bulk import)
	tosTime := time.Now().Format(time.RFC3339)
	tosVersion := time.Now().Format("2006-01-02")

	// Prepare Casdoor user properties
	properties := make(map[string]string)
	properties["tos_accepted_at"] = tosTime
	properties["tos_version"] = tosVersion
	if strings.ToLower(user.ForceReset) == "true" {
		properties["force_password_reset"] = "true"
	}

	// Create user in Casdoor
	newUser := casdoorsdk.User{
		Name:              casdoor.NewUsername(user.FirstName, user.LastName, user.Email),
		DisplayName:       fmt.Sprintf("%s %s", user.FirstName, user.LastName),
		Email:             user.Email,
		Password:          user.Password,
		FirstName:         user.FirstName,
		LastName:          user.LastName,
		SignupApplication: "ocf",
		Properties:        properties,
		CreatedTime:       casdoorsdk.GetCurrentTime(),
	}

	if verifyEmails {
		casdoor.MarkEmailVerified(&newUser, time.Now())
	}

	if err := s.identity.AddUser(&newUser); err != nil {
		return "", false, fmt.Errorf("failed to create user in Casdoor: %w", err)
	}

	// Get the created user to get the actual ID
	createdUser, err := s.identity.GetUserByEmail(user.Email)
	if err != nil {
		return "", false, fmt.Errorf("failed to retrieve created user: %w", err)
	}
	if createdUser == nil {
		return "", false, fmt.Errorf("created user %s not found when read back", user.Email)
	}
	// Only the account this import just added is the organization's: another
	// account holding the email is an existing account without membership.
	if createdUser.Name != newUser.Name {
		return "", false, errNotAMember
	}

	// Add default roles
	s.addRolesToUser(createdUser.Id)

	if err := s.members.Enrol(orgID, createdUser.Id, true); err != nil {
		return "", false, err
	}

	// Personal organization (same as normal registration). An imported learner
	// is a user like any other: without this they own no workspace of their own
	// and belong to exactly one organization, which is not a state registration
	// can produce and not one the rest of the product expects.
	if _, err := NewOrganizationService(s.db).CreatePersonalOrganization(
		createdUser.Id, createdUser.DisplayName,
	); err != nil {
		utils.Warn("Could not create personal organization for imported user %s: %v", createdUser.Id, err)
	}

	// Assign free Trial plan (same as normal registration)
	if err := s.assignFreeTrialPlan(createdUser.Id); err != nil {
		utils.Warn("Could not assign Trial plan to imported user %s: %v", createdUser.Id, err)
	}

	// Create terminal trainer key (same as normal registration)
	if err := s.terminalService.CreateUserKey(createdUser.Id, createdUser.Name); err != nil {
		utils.Warn("Could not create terminal trainer key for imported user %s: %v", createdUser.Id, err)
	}

	return createdUser.Id, true, nil
}

// addRolesToUser adds the default roles to an imported user in Casbin.
// The csv role column is not written: an import must not assign roles.
func (s *importService) addRolesToUser(userID string) {
	rolesToAdd := []string{"student", "member"}

	opts := utils.DefaultPermissionOptions()
	opts.WarnOnError = true

	for _, role := range rolesToAdd {
		err := utils.AddGroupingPolicy(casdoor.Enforcer, userID, role, opts)
		if err != nil {
			utils.Warn("Could not add role %s to user %s: %v", role, userID, err)
		} else {
			utils.Debug("Added role '%s' to user %s", role, userID)
		}
	}
}

// processGroup creates a group
func (s *importService) processGroup(group dto.GroupImportRow, orgID uuid.UUID, ownerUserID string, parentID *uuid.UUID, dryRun bool) (uuid.UUID, error) {
	if dryRun {
		utils.Debug("[DRY-RUN] Would create group: %s", group.GroupName)
		return uuid.New(), nil
	}

	// Parse max members
	maxMembers := 50
	if group.MaxMembers != "" {
		parsed, err := strconv.Atoi(group.MaxMembers)
		if err == nil && parsed > 0 {
			maxMembers = parsed
		}
	}

	// Parse expiration date
	var expiresAt *time.Time
	if group.ExpiresAt != "" {
		parsed, err := time.Parse(time.RFC3339, group.ExpiresAt)
		if err == nil {
			expiresAt = &parsed
		}
	}

	newGroup := groupModels.ClassGroup{
		Name:           group.GroupName,
		DisplayName:    group.DisplayName,
		Description:    group.Description,
		OwnerUserID:    ownerUserID,
		OrganizationID: &orgID,
		ParentGroupID:  parentID,
		MaxMembers:     maxMembers,
		ExpiresAt:      expiresAt,
	}

	if err := s.db.Create(&newGroup).Error; err != nil {
		return uuid.Nil, fmt.Errorf("failed to create group: %w", err)
	}

	// Writing the row directly bypasses GroupOwnerSetupHook, which is what
	// normally enrols the creator. Setting OwnerUserID above is not enough:
	// CheckGroupRole reads group_members and never looks at owner_user_id, so
	// without this the importer fails every GroupRole gate on the class they
	// just created — they cannot list the scenarios they could assign to it,
	// assign one, bulk-start it, or read its results, and each refusal reads as
	// an empty list rather than an error.
	if err := s.groupService.EnrolMember(
		newGroup.ID, ownerUserID, groupModels.GroupMemberRoleOwner, ownerUserID,
	); err != nil {
		return uuid.Nil, fmt.Errorf("failed to enrol group owner: %w", err)
	}

	utils.Debug("Created group: %s (ID: %s)", group.GroupName, newGroup.ID)
	return newGroup.ID, nil
}

// processMembership adds a user to a group
func (s *importService) processMembership(
	membership dto.MembershipImportRow,
	emailToUserID map[string]string,
	groupNameToID map[string]uuid.UUID,
	inviterID string,
	dryRun bool,
) error {
	userID, userExists := emailToUserID[membership.UserEmail]
	if !userExists {
		return fmt.Errorf("user %s not found in import", membership.UserEmail)
	}

	groupID, groupExists := groupNameToID[membership.GroupName]
	if !groupExists {
		return fmt.Errorf("group %s not found in import", membership.GroupName)
	}

	if dryRun {
		utils.Debug("[DRY-RUN] Would add user %s to group %s", membership.UserEmail, membership.GroupName)
		return nil
	}

	// Check if membership already exists
	var existingMember groupModels.GroupMember
	result := s.db.Where("group_id = ? AND user_id = ?", groupID, userID).First(&existingMember)
	if result.Error == nil {
		utils.Debug("Membership already exists: %s -> %s", membership.UserEmail, membership.GroupName)
		return nil
	}

	// Through the service, not db.Create: a membership is the row AND the Casbin
	// grant, and writing only the row leaves an imported learner without the
	// group permissions the same person would have had if a teacher had added
	// them by hand.
	role := groupModels.GroupMemberRole(strings.ToLower(membership.Role))
	if role == groupModels.GroupMemberRoleMember {
		if err := s.enrolLearner(groupID, userID, inviterID); err != nil {
			return fmt.Errorf("failed to create membership: %w", err)
		}
	} else if err := s.groupService.EnrolMember(groupID, userID, role, inviterID); err != nil {
		return fmt.Errorf("failed to create membership: %w", err)
	}

	utils.Debug("Added user %s to group %s", membership.UserEmail, membership.GroupName)
	return nil
}

// updateExistingUser writes the CSV row's name, force-reset flag and, when
// asked, the verified mark onto an existing account, and applies a password
// only when the row states one.
//
// UpdateUserForColumns, never UpdateUser: with no column list Casdoor applies
// a default whitelist that silently drops columns such as email_verified —
// the class of bug that locked 36 accounts out of billing.
// enrolLearner puts an imported learner in a group, and first in its class
// when the group belongs to one (#701).
func (s *importService) enrolLearner(groupID uuid.UUID, userID, invitedBy string) error {
	if err := s.groupService.EnrolInClassOf(groupID, userID, invitedBy); err != nil {
		return err
	}
	return s.groupService.EnrolMember(groupID, userID, groupModels.GroupMemberRoleMember, invitedBy)
}

func (s *importService) updateExistingUser(existingUser *casdoorsdk.User, row dto.UserImportRow, verifyEmails bool) error {
	utils.Debug("Updating existing user: %s", row.Email)
	existingUser.FirstName = row.FirstName
	existingUser.LastName = row.LastName
	existingUser.DisplayName = fmt.Sprintf("%s %s", row.FirstName, row.LastName)
	columns := []string{"first_name", "last_name", "display_name"}

	if strings.ToLower(row.ForceReset) == "true" {
		if existingUser.Properties == nil {
			existingUser.Properties = make(map[string]string)
		}
		existingUser.Properties["force_password_reset"] = "true"
		columns = append(columns, "properties")
	}

	if verifyEmails {
		casdoor.MarkEmailVerified(existingUser, time.Now())
		// force_reset and the verified mark both touch `properties`: add each column once.
		for _, column := range casdoor.EmailVerifiedColumns {
			if !slices.Contains(columns, column) {
				columns = append(columns, column)
			}
		}
	}

	// A password stated in the row is applied through Casdoor's set-password
	// call, which hashes it. It must never travel as a column of the update:
	// that stores it raw, and the account can no longer log in.
	if row.Password != "" {
		if err := s.identity.SetPassword(existingUser, row.Password); err != nil {
			return fmt.Errorf("failed to set password: %w", err)
		}
	}

	affected, err := s.identity.UpdateUserForColumns(existingUser, columns)
	if err != nil {
		return fmt.Errorf("failed to update user in Casdoor: %v", err)
	}
	if !affected {
		return fmt.Errorf("casdoor did not persist the update of %s", row.Email)
	}
	return nil
}

// assignFreeTrialPlan assigns the free Trial plan to a new user.
// NOTE: Duplicated from auth/services/userService.go:AssignFreeTrialPlan
// because importing auth/services creates a circular dependency.
// Keep in sync with the original.
func (s *importService) assignFreeTrialPlan(userID string) error {
	// Was a hand-maintained copy of auth/services.AssignFreeTrialPlan, kept because
	// importing auth/services from here is a cycle. The logic now lives in
	// payment/services, which both callers may import, so the copy is gone — along
	// with the drift it had already accumulated: it tested status='active' alone,
	// so a user in dunning was handed a second subscription on top.
	assigned, err := paymentServices.EnsureFreeTrialAssigned(s.db, userID)
	if err != nil {
		return err
	}
	if !assigned {
		utils.Info("User %s already has an entitling subscription, skipping Trial assignment", userID)
		return nil
	}

	utils.Info("Successfully assigned Trial plan to user %s", userID)
	return nil
}

// refuseClassesWithoutClassrooms asks the class create path's questions
// (#725): processGroup writes its rows directly, past the placement hook. The
// whole import is refused, as for a limit, before anything is written.
func (s *importService) refuseClassesWithoutClassrooms(org *organizationModels.Organization, importerID string, groups []dto.GroupImportRow) *dto.ImportError {
	if len(groups) == 0 {
		return nil
	}
	// Structural, not a privilege: the hook holds administrators to it too.
	if org.IsPersonalOrg() {
		return classImportRefusal(paymentServices.ClassroomDeniedPersonalOrg)
	}
	if IsPlatformAdmin(importerID) {
		return nil
	}
	verdict := paymentServices.NewEffectivePlanService(s.db).CanRunClassrooms(importerID, &org.ID)
	if verdict.Allowed {
		return nil
	}
	return classImportRefusal(verdict.Reason)
}

func classImportRefusal(reason string) *dto.ImportError {
	return &dto.ImportError{
		File:    "groups",
		Message: "Classes cannot be imported: " + paymentServices.ClassCreationRefusal(reason),
		Code:    dto.ErrCodeValidation,
	}
}

// validateOrganizationLimits checks if the import would exceed organization limits

func (s *importService) validateOrganizationLimits(
	org *organizationModels.Organization,
	users []dto.UserImportRow,
	groups []dto.GroupImportRow,
) []dto.ImportError {
	var errors []dto.ImportError

	// Check member limit
	if org.MaxMembers > 0 {
		currentMembers := len(org.Members)
		newMembers := len(users)
		totalMembers := currentMembers + newMembers

		if err := utils.ValidateLimitNotReached(totalMembers, org.MaxMembers, "members"); err != nil {
			errors = append(errors, dto.ImportError{
				Row:     0,
				File:    "users",
				Message: fmt.Sprintf("Organization member limit exceeded: current %d + new %d = %d (max: %d)", currentMembers, newMembers, totalMembers, org.MaxMembers),
				Code:    dto.ErrCodeLimitExceeded,
			})
		}
	}

	// Check group limit
	if org.MaxGroups > 0 {
		currentGroups := len(org.Groups)
		newGroups := len(groups)
		totalGroups := currentGroups + newGroups

		if err := utils.ValidateLimitNotReached(totalGroups, org.MaxGroups, "groups"); err != nil {
			errors = append(errors, dto.ImportError{
				Row:     0,
				File:    "groups",
				Message: fmt.Sprintf("Organization group limit exceeded: current %d + new %d = %d (max: %d)", currentGroups, newGroups, totalGroups, org.MaxGroups),
				Code:    dto.ErrCodeLimitExceeded,
			})
		}
	}

	return errors
}
