package groups_tests

// #701: a class can be divided into groups, and a group's learners are chosen
// among the class's learners. A lab assigned to the class therefore reaches
// every group, and the class's roster, live page and results count them all.

import (
	"testing"
	"time"

	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	"soli/formations/src/entityManagement/hooks"
	groupHooks "soli/formations/src/groups/hooks"
	groupModels "soli/formations/src/groups/models"
	groupServices "soli/formations/src/groups/services"
	terminalModels "soli/formations/src/terminalTrainer/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedChildGroup(t *testing.T, db *gorm.DB, ownerUserID string, parentID uuid.UUID) groupModels.ClassGroup {
	t.Helper()
	group := groupModels.ClassGroup{
		Name:          "group-" + uuid.NewString()[:8],
		DisplayName:   "Groupe A",
		OwnerUserID:   ownerUserID,
		MaxMembers:    20,
		ParentGroupID: &parentID,
	}
	require.NoError(t, db.Omit("Metadata", "Members", "SubGroups", "ParentGroup").Create(&group).Error)
	return group
}

func seedMembership(t *testing.T, db *gorm.DB, groupID uuid.UUID, userID string, role groupModels.GroupMemberRole) {
	t.Helper()
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{GroupID: groupID, UserID: userID, Role: role, IsActive: true}).Error)
}

func validateNewGroupMember(db *gorm.DB, groupID uuid.UUID, userID string, role groupModels.GroupMemberRole) error {
	member := &groupModels.GroupMember{GroupID: groupID, UserID: userID, Role: role, IsActive: true}
	return groupHooks.NewGroupMemberValidationHook(db).Execute(&hooks.HookContext{NewEntity: member, HookType: hooks.BeforeCreate})
}

func TestGroupMemberValidation_TakesGroupLearnersFromTheClassOnly(t *testing.T) {
	db := freshTestDB(t)
	trainer := uuid.NewString()
	learner := uuid.NewString()
	class := seedGroup(t, db, trainer)
	groupA := seedChildGroup(t, db, trainer, class.ID)

	assert.Error(t, validateNewGroupMember(db, groupA.ID, learner, groupModels.GroupMemberRoleMember),
		"the learner is not in Linux B3: add them to the class first")

	seedMembership(t, db, class.ID, learner, groupModels.GroupMemberRoleMember)
	require.NoError(t, validateNewGroupMember(db, groupA.ID, learner, groupModels.GroupMemberRoleMember))

	require.NoError(t, validateNewGroupMember(db, groupA.ID, uuid.NewString(), groupModels.GroupMemberRoleManager),
		"staff may run a group without being on the class roster: an organization manager often is not")
}

// A learner removed from Linux B3 leaves its groups too, with what a removal
// clears; the trainer running Groupe A off the class roster keeps it.
func TestRemovingAClassLearner_TakesThemOutOfItsGroups(t *testing.T) {
	db := newGroupRoleCapDB(t)
	orig := casdoor.Enforcer
	casdoor.Enforcer = authMocks.NewMockEnforcer()
	t.Cleanup(func() { casdoor.Enforcer = orig })
	trainer := uuid.NewString()
	learner := uuid.NewString()
	class := seedGroup(t, db, trainer)
	groupA := seedChildGroup(t, db, trainer, class.ID)
	seedMembership(t, db, class.ID, learner, groupModels.GroupMemberRoleMember)
	seedMembership(t, db, groupA.ID, learner, groupModels.GroupMemberRoleMember)
	seedMembership(t, db, class.ID, trainer, groupModels.GroupMemberRoleManager)
	seedMembership(t, db, groupA.ID, trainer, groupModels.GroupMemberRoleOwner)
	require.NoError(t, db.Create(&terminalModels.ParticipantNetworkCut{UserID: learner, GroupID: groupA.ID}).Error)

	require.NoError(t, removeFromClass(t, db, class.ID, learner))
	require.NoError(t, removeFromClass(t, db, class.ID, trainer))

	var learnerRows, trainerRows, cuts int64
	require.NoError(t, db.Model(&groupModels.GroupMember{}).Where("group_id = ? AND user_id = ?", groupA.ID, learner).Count(&learnerRows).Error)
	require.NoError(t, db.Model(&groupModels.GroupMember{}).Where("group_id = ? AND user_id = ?", groupA.ID, trainer).Count(&trainerRows).Error)
	require.NoError(t, db.Model(&terminalModels.ParticipantNetworkCut{}).Where("group_id = ?", groupA.ID).Count(&cuts).Error)
	assert.Zero(t, learnerRows, "a learner removed from Linux B3 leaves Groupe A")
	assert.Zero(t, cuts, "leaving Groupe A clears the learner's internet cut there, as any removal does")
	assert.Equal(t, int64(1), trainerRows, "the trainer keeps running Groupe A")
}

func removeFromClass(t *testing.T, db *gorm.DB, classID uuid.UUID, userID string) error {
	t.Helper()
	var classRow groupModels.GroupMember
	require.NoError(t, db.Where("group_id = ? AND user_id = ?", classID, userID).First(&classRow).Error)
	return groupHooks.NewGroupMemberCleanupHook(db).Execute(&hooks.HookContext{NewEntity: &classRow, HookType: hooks.BeforeDelete})
}

// Archiving Linux B3 archives its groups; bringing it back brings them back.
func TestArchivingAClass_ArchivesAndRestoresItsGroups(t *testing.T) {
	db := freshTestDB(t)
	trainer := uuid.NewString()
	class := seedGroup(t, db, trainer)
	groupA := seedChildGroup(t, db, trainer, class.ID)
	hook := groupHooks.NewClassArchiveCascadeHook(db)

	require.NoError(t, db.Model(&groupModels.ClassGroup{}).Where("id = ?", class.ID).Update("archived_at", time.Now()).Error)
	require.NoError(t, hook.Execute(&hooks.HookContext{HookType: hooks.AfterArchive, EntityID: class.ID}))
	var archived groupModels.ClassGroup
	require.NoError(t, db.First(&archived, "id = ?", groupA.ID).Error)
	assert.True(t, archived.IsArchived(), "Groupe A is archived with Linux B3")

	require.NoError(t, db.Model(&groupModels.ClassGroup{}).Where("id = ?", class.ID).Update("archived_at", nil).Error)
	require.NoError(t, hook.Execute(&hooks.HookContext{HookType: hooks.AfterUnarchive, EntityID: class.ID}))
	var back groupModels.ClassGroup
	require.NoError(t, db.First(&back, "id = ?", groupA.ID).Error)
	assert.False(t, back.IsArchived(), "Groupe A comes back with Linux B3")
}

func membershipRole(t *testing.T, db *gorm.DB, groupID uuid.UUID, userID string) (groupModels.GroupMemberRole, bool) {
	t.Helper()
	var rows []groupModels.GroupMember
	require.NoError(t, db.Where("group_id = ? AND user_id = ?", groupID, userID).Find(&rows).Error)
	if len(rows) == 0 {
		return "", false
	}
	require.Len(t, rows, 1)
	return rows[0].Role, true
}

// The import and the startup backfill bring learners into a group without
// passing through its class: they put them in the class first.
func TestEnrolInClassOf_AddsALearnerToTheGroupsClassOnce(t *testing.T) {
	db := freshTestDB(t)
	trainer := uuid.NewString()
	learner := uuid.NewString()
	class := seedGroup(t, db, trainer)
	groupA := seedChildGroup(t, db, trainer, class.ID)
	service := groupServices.NewGroupService(db)

	require.NoError(t, service.EnrolInClassOf(groupA.ID, learner, trainer))
	require.NoError(t, service.EnrolInClassOf(groupA.ID, learner, trainer))

	role, inClass := membershipRole(t, db, class.ID, learner)
	assert.True(t, inClass, "the learner is in Linux B3, once")
	assert.Equal(t, groupModels.GroupMemberRoleMember, role)
	require.NoError(t, service.EnrolInClassOf(class.ID, learner, trainer), "a class has no class above it")
}

// Groups created before #701 have learners their class never got. The startup
// backfill adds them, once, and leaves everyone else as they are.
func TestBackfillClassMembershipOfGroups_AddsMissingClassLearnersOnce(t *testing.T) {
	db := freshTestDB(t)
	trainer := uuid.NewString()
	learner := uuid.NewString()
	alreadyIn := uuid.NewString()
	staff := uuid.NewString()
	class := seedGroup(t, db, trainer)
	groupA := seedChildGroup(t, db, trainer, class.ID)
	seedMembership(t, db, groupA.ID, learner, groupModels.GroupMemberRoleMember)
	seedMembership(t, db, groupA.ID, alreadyIn, groupModels.GroupMemberRoleMember)
	seedMembership(t, db, class.ID, alreadyIn, groupModels.GroupMemberRoleManager)
	seedMembership(t, db, groupA.ID, staff, groupModels.GroupMemberRoleManager)

	groupServices.BackfillClassMembershipOfGroups(db)
	groupServices.BackfillClassMembershipOfGroups(db)

	role, inClass := membershipRole(t, db, class.ID, learner)
	assert.True(t, inClass, "the learner of Groupe A joins Linux B3, once")
	assert.Equal(t, groupModels.GroupMemberRoleMember, role)
	role, _ = membershipRole(t, db, class.ID, alreadyIn)
	assert.Equal(t, groupModels.GroupMemberRoleManager, role, "someone already in the class keeps their role")
	_, staffInClass := membershipRole(t, db, class.ID, staff)
	assert.False(t, staffInClass, "staff may run a group off the class roster")
}

// Staff may run Groupe A off the class roster, but once demoted to learner they
// fall under the learners' rule.
func TestGroupMemberRoleChange_RefusesALearnerOutsideTheClass(t *testing.T) {
	db := freshTestDB(t)
	trainer := uuid.NewString()
	assistant := uuid.NewString()
	class := seedGroup(t, db, trainer)
	groupA := seedChildGroup(t, db, trainer, class.ID)
	seedMembership(t, db, groupA.ID, assistant, groupModels.GroupMemberRoleManager)
	var row groupModels.GroupMember
	require.NoError(t, db.Where("group_id = ? AND user_id = ?", groupA.ID, assistant).First(&row).Error)

	err := groupHooks.NewGroupMemberRoleChangeHook(db).Execute(&hooks.HookContext{
		HookType: hooks.BeforeUpdate, UserID: trainer, UserRoles: []string{"administrator"},
		OldEntity: &row, NewEntity: map[string]any{"role": groupModels.GroupMemberRoleMember},
	})
	assert.Error(t, err, "the assistant is not in Linux B3: they cannot become a learner of Groupe A")
}

// "In the class" means an active class row, the same test the API applies.
// Someone deactivated in Linux B3 is not put back by an import: it says so.
func TestEnrolInClassOf_RefusesALearnerDeactivatedInTheClass(t *testing.T) {
	db := freshTestDB(t)
	trainer := uuid.NewString()
	learner := uuid.NewString()
	class := seedGroup(t, db, trainer)
	groupA := seedChildGroup(t, db, trainer, class.ID)
	seedMembership(t, db, class.ID, learner, groupModels.GroupMemberRoleMember)
	require.NoError(t, db.Model(&groupModels.GroupMember{}).Where("group_id = ? AND user_id = ?", class.ID, learner).Update("is_active", false).Error)

	assert.Error(t, groupServices.NewGroupService(db).EnrolInClassOf(groupA.ID, learner, trainer))
	_, inClass := membershipRole(t, db, class.ID, learner)
	assert.True(t, inClass, "the deactivated row stays the only one")
}

// A place bought for Groupe A puts its learner in the group through
// AddMembersToGroup, and so in Linux B3 first.
func TestAddMembersToGroup_PutsALearnerInTheClassFirst(t *testing.T) {
	db := freshTestDB(t)
	trainer := uuid.NewString()
	learner := uuid.NewString()
	class := seedGroup(t, db, trainer)
	groupA := seedChildGroup(t, db, trainer, class.ID)

	require.NoError(t, groupServices.NewGroupService(db).AddMembersToGroup(groupA.ID, trainer, []string{learner}, groupModels.GroupMemberRoleMember))

	_, inClass := membershipRole(t, db, class.ID, learner)
	_, inGroup := membershipRole(t, db, groupA.ID, learner)
	assert.True(t, inClass, "the learner is in Linux B3")
	assert.True(t, inGroup, "and in Groupe A")
}

// An archived class's roster is evidence: the backfill adds nobody to it.
func TestBackfillClassMembershipOfGroups_LeavesAnArchivedClassAlone(t *testing.T) {
	db := freshTestDB(t)
	trainer := uuid.NewString()
	learner := uuid.NewString()
	class := seedGroup(t, db, trainer)
	groupA := seedChildGroup(t, db, trainer, class.ID)
	seedMembership(t, db, groupA.ID, learner, groupModels.GroupMemberRoleMember)
	require.NoError(t, db.Model(&groupModels.ClassGroup{}).Where("id = ?", class.ID).Update("archived_at", time.Now()).Error)

	groupServices.BackfillClassMembershipOfGroups(db)

	_, inClass := membershipRole(t, db, class.ID, learner)
	assert.False(t, inClass)
}
