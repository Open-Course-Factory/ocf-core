package terminalTrainer_tests

import (
	"time"
	"testing"

	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// --- Test cases for group owner implicit terminal access ---

// TestGroupOwnerAccess_OwnerGetsOwnerAccess verifies that the owner of a group
// gets implicit access to terminals of group members, even without an
// explicit delegation.
func TestGroupOwnerAccess_OwnerGetsOwnerAccess(t *testing.T) {
	db := setupTestDB(t)

	trainerUserID := "trainer-1"
	studentUserID := "student-1"

	// Create a terminal owned by the student
	userKey, err := createTestUserKey(db, studentUserID)
	require.NoError(t, err)
	terminal, err := createTestTerminal(db, studentUserID, "active", userKey.ID)
	require.NoError(t, err)

	// Create an active group owned by the trainer
	group := &groupModels.ClassGroup{
		Name:        "devops-class",
		DisplayName: "DevOps Class",
		OwnerUserID: trainerUserID,
		MaxMembers:  50,
	}
	err = db.Omit("Metadata").Create(group).Error
	require.NoError(t, err)

	// Add student as an active member of the group
	createTestGroupMember(t, db, group.ID, studentUserID, groupModels.GroupMemberRoleMember)

	// The trainer's owner row, as the class create hook writes it
	createTestGroupMember(t, db, group.ID, trainerUserID, groupModels.GroupMemberRoleOwner)

	// Service-level check: trainer (group owner) should have access
	svc := services.NewTerminalTrainerService(db)
	hasAccess, err := svc.HasTerminalAccess(terminal.ID.String(), trainerUserID)
	assert.NoError(t, err)
	assert.True(t, hasAccess, "group owner should have implicit access to member's terminal")
}

// TestGroupOwnerAccess_OwnerAlsoGetsGroupAccess verifies that the owner of a group
// also gets implicit access when looking up via terminal UUID (different lookup path).
func TestGroupOwnerAccess_OwnerAlsoGetsGroupAccess(t *testing.T) {
	db := setupTestDB(t)

	trainerUserID := "trainer-1"
	studentUserID := "student-1"

	// Create a terminal owned by the student
	userKey, err := createTestUserKey(db, studentUserID)
	require.NoError(t, err)
	terminal, err := createTestTerminal(db, studentUserID, "active", userKey.ID)
	require.NoError(t, err)

	// Create an active group owned by the trainer
	group := &groupModels.ClassGroup{
		Name:        "devops-class",
		DisplayName: "DevOps Class",
		OwnerUserID: trainerUserID,
		MaxMembers:  50,
	}
	err = db.Omit("Metadata").Create(group).Error
	require.NoError(t, err)

	// Add student as an active member
	createTestGroupMember(t, db, group.ID, studentUserID, groupModels.GroupMemberRoleMember)

	// The trainer's owner row, as the class create hook writes it
	createTestGroupMember(t, db, group.ID, trainerUserID, groupModels.GroupMemberRoleOwner)

	// Service-level check: trainer (group owner) should have access
	svc := services.NewTerminalTrainerService(db)
	hasAccess, err := svc.HasTerminalAccess(terminal.ID.String(), trainerUserID)
	assert.NoError(t, err)
	assert.True(t, hasAccess, "group owner should have implicit access to member's terminal")
}

// TestGroupOwnerAccess_RegularMemberNoAccess verifies that a regular group member
// does NOT get implicit access to another member's terminal (only the owner does).
func TestGroupOwnerAccess_RegularMemberNoAccess(t *testing.T) {
	db := setupTestDB(t)

	trainerUserID := "trainer-1"
	studentUserID := "student-1"
	otherStudentID := "student-2"

	// Create a terminal owned by student-1
	userKey, err := createTestUserKey(db, studentUserID)
	require.NoError(t, err)
	terminal, err := createTestTerminal(db, studentUserID, "active", userKey.ID)
	require.NoError(t, err)

	// Create an active group owned by the trainer
	group := &groupModels.ClassGroup{
		Name:        "devops-class",
		DisplayName: "DevOps Class",
		OwnerUserID: trainerUserID,
		MaxMembers:  50,
	}
	err = db.Omit("Metadata").Create(group).Error
	require.NoError(t, err)

	// Add both students as members
	createTestGroupMember(t, db, group.ID, studentUserID, groupModels.GroupMemberRoleMember)
	createTestGroupMember(t, db, group.ID, otherStudentID, groupModels.GroupMemberRoleMember)

	// student-2 should NOT get implicit access to student-1's terminal
	svc := services.NewTerminalTrainerService(db)
	hasAccess, err := svc.HasTerminalAccess(terminal.ID.String(), otherStudentID)
	assert.NoError(t, err)
	assert.False(t, hasAccess, "regular group member should NOT have implicit access to another member's terminal")
}

// TestGroupOwnerAccess_InactiveGroup_NoAccess verifies that an inactive group
// does NOT grant implicit access to the group owner.
func TestGroupOwnerAccess_InactiveGroup_NoAccess(t *testing.T) {
	db := setupTestDB(t)

	trainerUserID := "trainer-1"
	studentUserID := "student-1"

	// Create a terminal owned by the student
	userKey, err := createTestUserKey(db, studentUserID)
	require.NoError(t, err)
	terminal, err := createTestTerminal(db, studentUserID, "active", userKey.ID)
	require.NoError(t, err)

	// Create a group then deactivate it (GORM skips false zero-value for bool with default:true)
	group := &groupModels.ClassGroup{
		Name:        "archived-class",
		DisplayName: "Archived Class",
		OwnerUserID: trainerUserID,
		MaxMembers:  50,
	}
	err = db.Omit("Metadata").Create(group).Error
	require.NoError(t, err)
	err = db.Model(group).Update("archived_at", time.Now()).Error
	require.NoError(t, err)

	// Add student as an active member of the inactive group
	createTestGroupMember(t, db, group.ID, studentUserID, groupModels.GroupMemberRoleMember)

	// Group owner should NOT have access because the group is inactive
	svc := services.NewTerminalTrainerService(db)
	hasAccess, err := svc.HasTerminalAccess(terminal.ID.String(), trainerUserID)
	assert.NoError(t, err)
	assert.False(t, hasAccess, "inactive group should NOT grant implicit terminal access")
}

// TestGroupOwnerAccess_UserNotInGroup_NoAccess verifies that if the terminal owner
// is NOT a member of the group, the group owner does NOT get access.
func TestGroupOwnerAccess_UserNotInGroup_NoAccess(t *testing.T) {
	db := setupTestDB(t)

	trainerUserID := "trainer-1"
	studentUserID := "student-1"
	otherStudentID := "student-2"

	// Create a terminal owned by student-1 (who is NOT in the group)
	userKey, err := createTestUserKey(db, studentUserID)
	require.NoError(t, err)
	terminal, err := createTestTerminal(db, studentUserID, "active", userKey.ID)
	require.NoError(t, err)

	// Create an active group owned by the trainer
	group := &groupModels.ClassGroup{
		Name:        "devops-class",
		DisplayName: "DevOps Class",
		OwnerUserID: trainerUserID,
		MaxMembers:  50,
	}
	err = db.Omit("Metadata").Create(group).Error
	require.NoError(t, err)

	// Only add student-2, NOT student-1 (the terminal owner)
	createTestGroupMember(t, db, group.ID, otherStudentID, groupModels.GroupMemberRoleMember)

	// Group owner should NOT have access because the terminal owner is not in the group
	svc := services.NewTerminalTrainerService(db)
	hasAccess, err := svc.HasTerminalAccess(terminal.ID.String(), trainerUserID)
	assert.NoError(t, err)
	assert.False(t, hasAccess, "group owner should NOT have access when terminal owner is not in the group")
}

// The creator's authority over a class ends with its organization: once an
// administrator has reopened such a class and its roster is active again, the
// creator must still not reach its members' terminals.
func TestGroupOwnerAccess_ClassOfDeletedOrganization_NoAccess(t *testing.T) {
	db := setupTestDB(t)
	trainerUserID, studentUserID := "trainer-1", "student-1"
	userKey, err := createTestUserKey(db, studentUserID)
	require.NoError(t, err)
	terminal, err := createTestTerminal(db, studentUserID, "active", userKey.ID)
	require.NoError(t, err)

	org := createTestOrgForHistory(t, db, "org-owner")
	group := createTestGroupForHistory(t, db, trainerUserID, &org.ID)
	createTestGroupMember(t, db, group.ID, trainerUserID, groupModels.GroupMemberRoleOwner)
	createTestGroupMember(t, db, group.ID, studentUserID, groupModels.GroupMemberRoleMember)
	require.NoError(t, db.Delete(&orgModels.Organization{}, "id = ?", org.ID).Error)

	svc := services.NewTerminalTrainerService(db)
	hasAccess, err := svc.HasTerminalAccess(terminal.ID.String(), trainerUserID)
	assert.NoError(t, err)
	assert.False(t, hasAccess, "the creator of a class of a deleted organization must not reach its members' terminals")
}

// A student removed from the class (soft-deleted roster row) is no longer the
// owner's to reach: the owner loses implicit access to their terminal.
func TestGroupOwnerAccess_RemovedMember_NoAccess(t *testing.T) {
	db := setupTestDB(t)
	userKey, err := createTestUserKey(db, "student-1")
	require.NoError(t, err)
	terminal, err := createTestTerminal(db, "student-1", "active", userKey.ID)
	require.NoError(t, err)
	group := &groupModels.ClassGroup{Name: "devops-class", DisplayName: "DevOps Class", OwnerUserID: "trainer-1", MaxMembers: 50}
	require.NoError(t, db.Omit("Metadata").Create(group).Error)
	createTestGroupMember(t, db, group.ID, "trainer-1", groupModels.GroupMemberRoleOwner)
	member := createTestGroupMember(t, db, group.ID, "student-1", groupModels.GroupMemberRoleMember)
	require.NoError(t, db.Delete(member).Error)

	hasAccess, err := services.NewTerminalTrainerService(db).HasTerminalAccess(terminal.ID.String(), "trainer-1")
	assert.NoError(t, err)
	assert.False(t, hasAccess, "a removed member's terminal is no longer the class owner's to reach")
}

// owner_user_id alone, without an active owner row, reaches no member's
// terminal: the roster row is the one truth.
func TestGroupOwnerAccess_OwnerColumnWithoutRosterRow_NoAccess(t *testing.T) {
	db := setupTestDB(t)
	userKey, err := createTestUserKey(db, "student-1")
	require.NoError(t, err)
	terminal, err := createTestTerminal(db, "student-1", "active", userKey.ID)
	require.NoError(t, err)
	group := &groupModels.ClassGroup{Name: "devops-class", DisplayName: "DevOps Class", OwnerUserID: "trainer-1", MaxMembers: 50}
	require.NoError(t, db.Omit("Metadata").Create(group).Error)
	createTestGroupMember(t, db, group.ID, "student-1", groupModels.GroupMemberRoleMember)

	hasAccess, err := services.NewTerminalTrainerService(db).HasTerminalAccess(terminal.ID.String(), "trainer-1")
	assert.NoError(t, err)
	assert.False(t, hasAccess)
}

// The organization's owner reaches its sessions through an active owner row,
// not through owner_user_id.
func TestIsUserAuthorizedForSession_OrgOwner_NeedsAnActiveOwnerRow(t *testing.T) {
	db := setupTestDB(t)
	org := createTestOrgForHistory(t, db, "org-owner")
	userKey, err := createTestUserKey(db, "student-1")
	require.NoError(t, err)
	terminal, err := createTestTerminal(db, "student-1", "active", userKey.ID)
	require.NoError(t, err)
	terminal.OrganizationID = &org.ID
	svc := services.NewTerminalTrainerService(db)

	assert.False(t, svc.IsUserAuthorizedForSession("org-owner", terminal, false), "owner_user_id alone")

	createTestOrgMember(t, db, org.ID, "org-owner", orgModels.OrgRoleOwner)
	assert.True(t, svc.IsUserAuthorizedForSession("org-owner", terminal, false), "with the owner row")
}

// classInOrgWithLearner seeds a class of a live organization, its manager on
// the roster and a learner, and a terminal of the learner in sessionOrg (nil:
// a personal session).
func classInOrgWithLearner(t *testing.T, sessionOrg func(org *orgModels.Organization) *uuid.UUID) (*gorm.DB, string) {
	t.Helper()
	db := setupTestDB(t)
	org := createTestOrgForHistory(t, db, "org-owner")
	group := createTestGroupForHistory(t, db, "trainer-1", &org.ID)
	createTestGroupMember(t, db, group.ID, "co-trainer-1", groupModels.GroupMemberRoleManager)
	createTestGroupMember(t, db, group.ID, "student-1", groupModels.GroupMemberRoleMember)
	userKey, err := createTestUserKey(db, "student-1")
	require.NoError(t, err)
	terminal, err := createTestTerminal(db, "student-1", "active", userKey.ID)
	require.NoError(t, err)
	require.NoError(t, db.Model(terminal).Update("organization_id", sessionOrg(org)).Error)
	return db, terminal.ID.String()
}

// A class's manager reaches a learner's session in the class's organization,
// as supervision does.
func TestGroupOwnerAccess_ClassManager_SessionInTheClassOrganization_Allowed(t *testing.T) {
	db, terminalID := classInOrgWithLearner(t, func(org *orgModels.Organization) *uuid.UUID { return &org.ID })

	hasAccess, err := services.NewTerminalTrainerService(db).HasTerminalAccess(terminalID, "co-trainer-1")
	assert.NoError(t, err)
	assert.True(t, hasAccess)
}

// ... but not the learner's personal session, nor one in another
// organization: the class grants nothing outside its own organization.
func TestGroupOwnerAccess_ClassManager_LearnersPersonalSession_Refused(t *testing.T) {
	db, terminalID := classInOrgWithLearner(t, func(*orgModels.Organization) *uuid.UUID { return nil })

	hasAccess, err := services.NewTerminalTrainerService(db).HasTerminalAccess(terminalID, "co-trainer-1")
	assert.NoError(t, err)
	assert.False(t, hasAccess)
}
