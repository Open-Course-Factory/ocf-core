package services

import (
	"errors"
	"fmt"
	"time"

	authModels "soli/formations/src/auth/models"
	auditModels "soli/formations/src/audit/models"
	groupModels "soli/formations/src/groups/models"
	organizationModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	scenarioModels "soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	"soli/formations/src/utils"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Sentinel errors for account deletion
var (
	ErrOwnsOrganizations = errors.New("user owns non-personal organizations; transfer ownership first")
	ErrOwnsGroups        = errors.New("user owns groups; transfer ownership first")
	ErrDeletionFailed    = errors.New("account deletion failed")
	// ErrStillActiveElsewhere blocks an organization-triggered erasure: the
	// user is an active member of another team organization or holds a paid
	// subscription of their own, so the departing organization does not own
	// the whole account.
	ErrStillActiveElsewhere = errors.New("user is still active in another organization or holds a personal paid subscription")
	// ErrNotCreatedByOrganization blocks an organization-triggered erasure of
	// an account the organization did not create; only a platform
	// administrator erases it, through DELETE /users/:id.
	ErrNotCreatedByOrganization = errors.New("this account was not created by this organization; it cannot be erased by it")
)

// UserDeletionService handles RGPD right-to-erasure account deletion.
//
// EraseUser is the single erasure flow; every entry point (self-service,
// admin DELETE /users/:id, org-owner erase-now and the daily erasure job) goes
// through it so the pre-flight, the identity/billing teardown and the OCF
// cascade can never drift apart.
type UserDeletionService interface {
	EraseUser(userID string) error
	DeleteMyAccount(userID string) error
	// EraseDepartedMember is EraseUser for a member an organization offboarded:
	// it adds the cross-organization pre-flight (ErrStillActiveElsewhere) that
	// self-service and admin deletion deliberately do not have.
	// byAdministrator (a platform administrator asked) skips the provenance
	// check only; the nightly job passes false.
	EraseDepartedMember(orgID uuid.UUID, userID string, byAdministrator bool) error
	// CheckDepartedMemberErasable runs every pre-flight EraseDepartedMember
	// would, without erasing. The members list uses it to report why an
	// erasure is blocked — one owner for the rule and its explanation.
	CheckDepartedMemberErasable(orgID uuid.UUID, userID string, byAdministrator bool) error
	// CheckBelongsToOrganizationAlone refuses, with the erasure errors, a user
	// still tied to anything outside orgID: an active membership in another team
	// organization, a paid personal subscription, or an organization or group
	// owned outside orgID.
	CheckBelongsToOrganizationAlone(orgID uuid.UUID, userID string) error
	// CheckNoPersonalTies refuses, with the erasure errors, a user who holds a
	// paid personal subscription or owns an organization or group outside orgID.
	CheckNoPersonalTies(orgID uuid.UUID, userID string) error
}

// TerminalKeyRevoker is the one call erasure needs from the terminal service:
// deactivating the user's API key on tt-backend, where the credential lives.
// terminalTrainerService satisfies it; tests substitute a recorder.
type TerminalKeyRevoker interface {
	DisableUserKey(userID string) error
}

// TrainingEvidenceArchiver saves what a departed member's erasure would remove.
// scenarios/services' ParticipationArchiver satisfies it.
type TrainingEvidenceArchiver interface {
	ArchiveClassesOfMember(organizationID uuid.UUID, userID string, now time.Time) error
}

type userDeletionService struct {
	db          *gorm.DB
	userService UserService
	keyRevoker  TerminalKeyRevoker
	evidence    TrainingEvidenceArchiver
}

// NewUserDeletionService creates a new UserDeletionService.
//
// userSvc is the canonical user-deletion service (Stripe cancel →
// pseudonymize → Casdoor delete → RBAC removal). DeleteMyAccount composes it
// rather than re-implementing the identity/billing cascade, so there is a
// single source of truth for that security-critical ordering.
func NewUserDeletionService(db *gorm.DB, userSvc UserService, keyRevoker TerminalKeyRevoker, evidence TrainingEvidenceArchiver) UserDeletionService {
	return &userDeletionService{db: db, userService: userSvc, keyRevoker: keyRevoker, evidence: evidence}
}

// DeleteMyAccount performs the self-service RGPD right-to-erasure flow for the
// authenticated user. The self-service specifics (confirmation body,
// impersonation guard) live in the handler; the erasure itself is EraseUser.
func (s *userDeletionService) DeleteMyAccount(userID string) error {
	return s.EraseUser(userID)
}

// EraseUser permanently erases a user, whoever asks for it.
//
// Ordering is load-bearing:
//  1. Pre-flight 409 gates: refuse if the user still owns a non-personal org or
//     a group. No mutation happens before these pass.
//  2. Delegate to the canonical userService.DeleteUser FIRST. That cancels every
//     active Stripe subscription (ABORTING on failure), pseudonymizes billing
//     PII, deletes the Casdoor identity, and removes RBAC policies. Delegating
//     first means a Stripe-cancel failure aborts the whole flow with ZERO
//     OCF-side mutation, so the user can safely retry.
//  3. OCF-side cascade: tear down terminals, delete scenario sessions, remove
//     memberships, delete the personal org, anonymize authorship and audit logs,
//     and delete auth tokens / settings / SSH keys.
func (s *userDeletionService) EraseUser(userID string) error {
	if err := s.assertNoOwnedOrgsOrGroups(userID, uuid.Nil); err != nil {
		return err
	}

	// Delegate identity + billing teardown BEFORE any OCF-side mutation so a
	// Stripe-cancel failure is fully retryable.
	if err := s.userService.DeleteUser(userID); err != nil {
		return err
	}

	s.revokeTerminalKey(userID)

	return s.db.Transaction(func(tx *gorm.DB) error {
		return s.cascadeOCFData(tx, userID)
	})
}

// revokeTerminalKey deactivates the user's API key on tt-backend, where the
// credential actually lives; the cascade then deletes the local row. It runs
// outside the cascade transaction because the revoker reads and updates the
// key through its own connection. Best-effort: erasure is a right, and an
// unreachable tt-backend must not withhold it — the key then falls back to
// tt-backend's own expiry, so the miss is logged loudly.
func (s *userDeletionService) revokeTerminalKey(userID string) {
	if err := s.keyRevoker.DisableUserKey(userID); err != nil {
		utils.Warn("Erasure of user %s: could not revoke the terminal key on tt-backend, it will lapse on its own expiry: %v", userID, err)
	}
}

// EraseDepartedMember erases a member that orgID offboarded, refusing while the
// user is still active somewhere the organization does not control.
func (s *userDeletionService) EraseDepartedMember(orgID uuid.UUID, userID string, byAdministrator bool) error {
	if err := s.assertCreatedByOrganization(orgID, userID, byAdministrator); err != nil {
		return err
	}
	if err := s.assertNotActiveElsewhere(orgID, userID); err != nil {
		return err
	}
	// Before anything is erased: evidence once erased cannot be archived, whereas
	// a refused erasure only waits for the next run.
	if err := s.evidence.ArchiveClassesOfMember(orgID, userID, time.Now()); err != nil {
		return fmt.Errorf("archive participation before erasure: %w", err)
	}
	return s.EraseUser(userID)
}

// CheckDepartedMemberErasable is the read-only twin of EraseDepartedMember.
func (s *userDeletionService) CheckDepartedMemberErasable(orgID uuid.UUID, userID string, byAdministrator bool) error {
	if err := s.assertCreatedByOrganization(orgID, userID, byAdministrator); err != nil {
		return err
	}
	if err := s.assertNotActiveElsewhere(orgID, userID); err != nil {
		return err
	}
	return s.assertNoOwnedOrgsOrGroups(userID, uuid.Nil)
}

func (s *userDeletionService) CheckBelongsToOrganizationAlone(orgID uuid.UUID, userID string) error {
	if err := s.assertNotActiveElsewhere(orgID, userID); err != nil {
		return err
	}
	return s.assertNoOwnedOrgsOrGroups(userID, orgID)
}

func (s *userDeletionService) CheckNoPersonalTies(orgID uuid.UUID, userID string) error {
	if err := s.assertNoPaidPersonalSubscription(userID); err != nil {
		return err
	}
	return s.assertNoOwnedOrgsOrGroups(userID, orgID)
}

// assertCreatedByOrganization refuses unless orgID's membership of userID
// records that orgID created the account; a platform administrator passes.
func (s *userDeletionService) assertCreatedByOrganization(orgID uuid.UUID, userID string, byAdministrator bool) error {
	if byAdministrator {
		return nil
	}
	var created int64
	if err := s.db.Model(&organizationModels.OrganizationMember{}).
		Where("organization_id = ? AND user_id = ? AND account_created_by_organization = ?", orgID, userID, true).
		Count(&created).Error; err != nil {
		return fmt.Errorf("%w: failed to check account provenance: %v", ErrDeletionFailed, err)
	}
	if created == 0 {
		return ErrNotCreatedByOrganization
	}
	return nil
}

// assertNotActiveElsewhere refuses when the user holds an active membership in
// a team organization other than orgID, or an entitling subscription they
// bought themselves (batch seats belong to the purchaser, not the user).
func (s *userDeletionService) assertNotActiveElsewhere(orgID uuid.UUID, userID string) error {
	var activeElsewhere int64
	if err := s.db.Model(&organizationModels.OrganizationMember{}).
		Joins("JOIN organizations ON organizations.id = organization_members.organization_id").
		Where("organization_members.user_id = ? AND organization_members.is_active = ? AND organization_members.organization_id <> ? AND organizations.organization_type = ?",
			userID, true, orgID, organizationModels.OrgTypeTeam).
		Count(&activeElsewhere).Error; err != nil {
		return fmt.Errorf("%w: failed to check other memberships: %v", ErrDeletionFailed, err)
	}
	if activeElsewhere > 0 {
		return ErrStillActiveElsewhere
	}
	return s.assertNoPaidPersonalSubscription(userID)
}

// assertNoPaidPersonalSubscription refuses a user holding an entitling paid
// subscription they bought themselves.
func (s *userDeletionService) assertNoPaidPersonalSubscription(userID string) error {
	var paidSubscriptions int64
	if err := s.db.Model(&paymentModels.UserSubscription{}).
		Joins("JOIN subscription_plans ON subscription_plans.id = user_subscriptions.subscription_plan_id").
		Scopes(paymentModels.ScopeEntitling).
		Where("user_subscriptions.user_id = ? AND user_subscriptions.subscription_batch_id IS NULL AND subscription_plans.price_amount > 0", userID).
		Count(&paidSubscriptions).Error; err != nil {
		return fmt.Errorf("%w: failed to check personal subscriptions: %v", ErrDeletionFailed, err)
	}
	if paidSubscriptions > 0 {
		return ErrStillActiveElsewhere
	}
	return nil
}

// assertNoOwnedOrgsOrGroups blocks deletion while the user still owns shared
// resources others depend on (a non-personal org or a group). The personal org
// is excluded — it is deleted as part of the cascade. A non-nil exceptOrgID
// also leaves out that organization and its groups. Owning is the recorded
// owner or an active owner row: a protection, so it takes both.
func (s *userDeletionService) assertNoOwnedOrgsOrGroups(userID string, exceptOrgID uuid.UUID) error {
	ownerRowOrgs := s.db.Model(&organizationModels.OrganizationMember{}).Select("organization_id").
		Where("user_id = ? AND role = ? AND is_active = ?", userID, organizationModels.OrgRoleOwner, true)
	orgs := s.db.Model(&organizationModels.Organization{}).
		Where("(owner_user_id = ? OR id IN (?)) AND organization_type != ?", userID, ownerRowOrgs, organizationModels.OrgTypePersonal)
	ownerRowGroups := s.db.Model(&groupModels.GroupMember{}).Select("group_id").
		Where("user_id = ? AND role = ? AND is_active = ?", userID, groupModels.GroupMemberRoleOwner, true)
	groups := s.db.Model(&groupModels.ClassGroup{}).Where("(owner_user_id = ? OR id IN (?))", userID, ownerRowGroups)
	if exceptOrgID != uuid.Nil {
		orgs = orgs.Where("id <> ?", exceptOrgID)
		groups = groups.Where("(organization_id IS NULL OR organization_id <> ?)", exceptOrgID)
	}

	var ownedOrgCount int64
	if err := orgs.Count(&ownedOrgCount).Error; err != nil {
		return fmt.Errorf("%w: failed to check org ownership: %v", ErrDeletionFailed, err)
	}
	if ownedOrgCount > 0 {
		return ErrOwnsOrganizations
	}

	var ownedGroupCount int64
	if err := groups.Count(&ownedGroupCount).Error; err != nil {
		return fmt.Errorf("%w: failed to check group ownership: %v", ErrDeletionFailed, err)
	}
	if ownedGroupCount > 0 {
		return ErrOwnsGroups
	}

	return nil
}

// cascadeOCFData removes/anonymizes all OCF-side data for the user inside the
// caller's transaction. Each step is a named helper so the sequence reads as a
// checklist rather than one long block.
func (s *userDeletionService) cascadeOCFData(tx *gorm.DB, userID string) error {
	if err := s.terminateTerminals(tx, userID); err != nil {
		return err
	}
	if err := s.deleteUserTerminalKeys(tx, userID); err != nil {
		return err
	}
	if err := s.eraseSessionBlocks(tx, userID); err != nil {
		return err
	}
	if err := s.deleteScenarioSessions(tx, userID); err != nil {
		return err
	}
	if err := s.deleteLearningPathFollows(tx, userID); err != nil {
		return err
	}
	if err := s.removeMemberships(tx, userID); err != nil {
		return err
	}
	if err := s.deletePersonalOrganization(tx, userID); err != nil {
		return err
	}
	if err := s.anonymizeScenarioAuthorship(tx, userID); err != nil {
		return err
	}
	if err := s.anonymizeAuditLogs(tx, userID); err != nil {
		return err
	}
	if err := s.deleteAuthTokens(tx, userID); err != nil {
		return err
	}
	if err := s.deleteUserSettings(tx, userID); err != nil {
		return err
	}
	s.deleteSSHKeys(tx, userID)

	// Runs LAST: the steps above filter terminal rows by user_id, so the raw id
	// must survive until they have all run. This empties it on the retained
	// (State=StateDeleted) audit rows so no terminal row links to the erased user.
	if err := s.anonymizeTerminalUserID(tx, userID); err != nil {
		return err
	}
	return nil
}

// terminateTerminals performs the real terminal teardown (State -> StateDeleted).
// It first runs the canonical payment-side helper (so the running-terminal path
// stays identical to subscription cancellation), then releases EVERY remaining
// non-deleted terminal — stopped/hibernating sessions still hold disk, so
// erasure must free them too. TerminateUserTerminals is shared with the
// license/Stripe cancel paths and intentionally only releases running terminals;
// widening it there would wipe stopped sessions on a mere sub-cancel, so the
// extra scope is applied here in the erasure cascade only. Runs on the cascade
// tx so it is rolled back atomically if a later step fails.
//
// End state is StateDeleted, NOT StateRevoked: erasure is not revocation. The
// shared helper now marks running terminals StateRevoked (billing-lapse label),
// but an RGPD erasure removes the account entirely, so the second pass below
// (state <> StateDeleted) deliberately normalizes those just-revoked rows — and
// every other non-deleted row — back to the generic terminal-delete state. No
// "revoked" copy should survive an account that no longer exists.
func (s *userDeletionService) terminateTerminals(tx *gorm.DB, userID string) error {
	if err := paymentServices.TerminateUserTerminals(tx, userID, nil); err != nil {
		return fmt.Errorf("failed to terminate terminals: %w", err)
	}
	if err := tx.Model(&terminalModels.Terminal{}).
		Where("user_id = ? AND state <> ?", userID, terminalModels.StateDeleted).
		Update("state", terminalModels.StateDeleted).Error; err != nil {
		return fmt.Errorf("failed to release non-running terminals: %w", err)
	}
	return nil
}

// deleteUserTerminalKeys deletes the user's terminal API keys. Each
// UserTerminalKey row holds a live tt-backend credential (APIKey) keyed by
// UserID; leaving it behind would keep a usable credential for an erased user.
func (s *userDeletionService) deleteUserTerminalKeys(tx *gorm.DB, userID string) error {
	if err := tx.Where("user_id = ?", userID).Delete(&terminalModels.UserTerminalKey{}).Error; err != nil {
		return fmt.Errorf("failed to delete user terminal keys: %w", err)
	}
	return nil
}

// eraseSessionBlocks deletes every session block and sticky internet cut on
// the user, and blanks the author on those the user placed on others: those
// stay, the link to the erased identity does not.
func (s *userDeletionService) eraseSessionBlocks(tx *gorm.DB, userID string) error {
	if err := tx.Where("user_id = ?", userID).Delete(&terminalModels.SessionBlock{}).Error; err != nil {
		return fmt.Errorf("failed to delete session blocks: %w", err)
	}
	if err := tx.Model(&terminalModels.SessionBlock{}).
		Where("blocked_by = ?", userID).
		Update("blocked_by", "").Error; err != nil {
		return fmt.Errorf("failed to anonymize session block authors: %w", err)
	}
	// Sticky internet cuts, the same way: those on the user go, those the
	// user placed on others stay without their author.
	if err := tx.Where("user_id = ?", userID).Delete(&terminalModels.ParticipantNetworkCut{}).Error; err != nil {
		return fmt.Errorf("failed to delete network cuts: %w", err)
	}
	if err := tx.Model(&terminalModels.ParticipantNetworkCut{}).
		Where("cut_by = ?", userID).
		Update("cut_by", "").Error; err != nil {
		return fmt.Errorf("failed to anonymize network cut authors: %w", err)
	}
	return nil
}

// anonymizeTerminalUserID empties user_id on the user's retained terminal rows.
// The rows are kept (State=StateDeleted) for audit, but must not retain a link
// to the erased identity — matching the empty-string convention used for
// scenario authorship. Must run after the user_id-filtered terminal steps.
func (s *userDeletionService) anonymizeTerminalUserID(tx *gorm.DB, userID string) error {
	if err := tx.Model(&terminalModels.Terminal{}).
		Where("user_id = ?", userID).
		Update("user_id", "").Error; err != nil {
		return fmt.Errorf("failed to anonymize terminal user id: %w", err)
	}
	return nil
}

// deleteScenarioSessions deletes the user's scenario sessions together with
// their step-progress and flag rows. Children are removed explicitly rather
// than relying on the DB-level OnDelete:CASCADE, because SQLite only enforces
// foreign keys when `PRAGMA foreign_keys = ON` is active on the executing
// connection — doing it in code keeps the behavior identical across dialects.
func (s *userDeletionService) deleteScenarioSessions(tx *gorm.DB, userID string) error {
	var sessionIDs []uuid.UUID
	if err := tx.Model(&scenarioModels.ScenarioSession{}).
		Where("user_id = ?", userID).
		Pluck("id", &sessionIDs).Error; err != nil {
		return fmt.Errorf("failed to list scenario sessions: %w", err)
	}
	if len(sessionIDs) == 0 {
		return nil
	}

	if err := tx.Where("session_id IN ?", sessionIDs).Delete(&scenarioModels.ScenarioStepProgress{}).Error; err != nil {
		return fmt.Errorf("failed to delete scenario step progress: %w", err)
	}
	if err := tx.Where("session_id IN ?", sessionIDs).Delete(&scenarioModels.ScenarioFlag{}).Error; err != nil {
		return fmt.Errorf("failed to delete scenario flags: %w", err)
	}
	if err := tx.Where("id IN ?", sessionIDs).Delete(&scenarioModels.ScenarioSession{}).Error; err != nil {
		return fmt.Errorf("failed to delete scenario sessions: %w", err)
	}
	return nil
}

// deleteLearningPathFollows erases the paths the user follows, the
// unfollowed ones included: which paths a person followed is theirs.
func (s *userDeletionService) deleteLearningPathFollows(tx *gorm.DB, userID string) error {
	if err := tx.Unscoped().Where("user_id = ?", userID).Delete(&scenarioModels.LearningPathFollow{}).Error; err != nil {
		return fmt.Errorf("failed to delete learning path follows: %w", err)
	}
	return nil
}

// removeMemberships removes the user's org and group memberships.
func (s *userDeletionService) removeMemberships(tx *gorm.DB, userID string) error {
	if err := tx.Where("user_id = ?", userID).Delete(&organizationModels.OrganizationMember{}).Error; err != nil {
		return fmt.Errorf("failed to delete organization memberships: %w", err)
	}
	if err := tx.Where("user_id = ?", userID).Delete(&groupModels.GroupMember{}).Error; err != nil {
		return fmt.Errorf("failed to delete group memberships: %w", err)
	}
	return nil
}

// deletePersonalOrganization deletes the user's personal org (CASCADE removes
// its members and subscription).
func (s *userDeletionService) deletePersonalOrganization(tx *gorm.DB, userID string) error {
	if err := tx.Where("owner_user_id = ? AND organization_type = ?", userID, organizationModels.OrgTypePersonal).
		Delete(&organizationModels.Organization{}).Error; err != nil {
		return fmt.Errorf("failed to delete personal organization: %w", err)
	}
	return nil
}

// anonymizeScenarioAuthorship empties created_by_id on scenarios, their machine
// templates, scenario assignments and learning paths so the content survives
// but no longer points at the deleted user.
func (s *userDeletionService) anonymizeScenarioAuthorship(tx *gorm.DB, userID string) error {
	if err := tx.Model(&scenarioModels.Scenario{}).
		Where("created_by_id = ?", userID).
		Update("created_by_id", "").Error; err != nil {
		return fmt.Errorf("failed to anonymize scenarios: %w", err)
	}
	// Unscoped: a deleted lab's template is soft-deleted, and still names its
	// author until erased.
	if err := tx.Unscoped().Model(&scenarioModels.MachineTemplate{}).
		Where("created_by_id = ?", userID).
		Update("created_by_id", "").Error; err != nil {
		return fmt.Errorf("failed to anonymize machine templates: %w", err)
	}
	if err := tx.Model(&scenarioModels.ScenarioAssignment{}).
		Where("created_by_id = ?", userID).
		Update("created_by_id", "").Error; err != nil {
		return fmt.Errorf("failed to anonymize scenario assignments: %w", err)
	}
	// Unscoped: a deleted path still names its author until erased.
	if err := tx.Unscoped().Model(&scenarioModels.LearningPath{}).
		Where("created_by_id = ?", userID).
		Update("created_by_id", "").Error; err != nil {
		return fmt.Errorf("failed to anonymize learning paths: %w", err)
	}
	return nil
}

// anonymizeAuditLogs clears the actor identity and PII (actor_id, actor_email,
// actor_ip) on the user's audit rows while preserving the events themselves.
// AuditLog.ActorID is a uuid-typed column written via uuid.Parse(userId); the
// Casdoor user-id IS that UUID, so the WHERE is built against the parsed UUID
// (a raw string compare silently no-ops in PostgreSQL).
func (s *userDeletionService) anonymizeAuditLogs(tx *gorm.DB, userID string) error {
	parsedUUID, err := uuid.Parse(userID)
	if err != nil {
		// Non-UUID userID can never match the uuid-typed actor_id column.
		utils.Warn("Skipping audit-log anonymization for non-UUID user %s: %v", userID, err)
		return nil
	}
	if err := tx.Model(&auditModels.AuditLog{}).
		Where("actor_id = ?", parsedUUID).
		Updates(map[string]any{"actor_id": nil, "actor_email": "", "actor_ip": ""}).Error; err != nil {
		return fmt.Errorf("failed to anonymize audit logs: %w", err)
	}
	// Rows about the user (a block, a cut, a stop) keep the event, not who it
	// was about.
	if err := tx.Model(&auditModels.AuditLog{}).
		Where("target_id = ?", parsedUUID).
		Updates(map[string]any{"target_id": nil, "target_name": ""}).Error; err != nil {
		return fmt.Errorf("failed to anonymize audit log targets: %w", err)
	}
	return nil
}

// deleteAuthTokens deletes the user's blacklist, account block,
// email-verification and password-reset tokens.
func (s *userDeletionService) deleteAuthTokens(tx *gorm.DB, userID string) error {
	if err := tx.Where("user_id = ?", userID).Delete(&authModels.TokenBlacklist{}).Error; err != nil {
		return fmt.Errorf("failed to delete token blacklist: %w", err)
	}
	if err := tx.Where("user_id = ?", userID).Delete(&authModels.BlockedAccount{}).Error; err != nil {
		return fmt.Errorf("failed to delete account block: %w", err)
	}
	if err := tx.Unscoped().Where("user_id = ?", userID).Delete(&authModels.EmailVerificationToken{}).Error; err != nil {
		return fmt.Errorf("failed to delete email verification tokens: %w", err)
	}
	if err := tx.Unscoped().Where("user_id = ?", userID).Delete(&authModels.PasswordResetToken{}).Error; err != nil {
		return fmt.Errorf("failed to delete password reset tokens: %w", err)
	}
	return nil
}

// deleteUserSettings erases the user's settings row (hard delete, like the tokens).
func (s *userDeletionService) deleteUserSettings(tx *gorm.DB, userID string) error {
	if err := tx.Unscoped().Where("user_id = ?", userID).Delete(&authModels.UserSettings{}).Error; err != nil {
		return fmt.Errorf("failed to delete user settings: %w", err)
	}
	return nil
}

// deleteSSHKeys deletes SSH keys owned by the user. SshKey has no UserID column
// — ownership is the entity-management BaseModel.OwnerIDs array (text[]). The
// membership test differs per dialect, so detect it. Best-effort: a failure is
// logged but does not abort the deletion.
func (s *userDeletionService) deleteSSHKeys(tx *gorm.DB, userID string) {
	var err error
	switch tx.Dialector.Name() {
	case "postgres":
		err = tx.Exec("DELETE FROM ssh_keys WHERE owner_ids && ARRAY[?]", userID).Error
	default:
		// SQLite stores text[] as a serialized string; match the user id substring.
		err = tx.Exec("DELETE FROM ssh_keys WHERE owner_ids LIKE ?", "%"+userID+"%").Error
	}
	if err != nil {
		utils.Warn("Failed to delete SSH keys for user %s: %v (continuing)", userID, err)
	}
}
