package groups_tests

// #701: a class holds groups, and a group holds none. The parent of a group is
// a class of the same organization.

import (
	"testing"

	"soli/formations/src/entityManagement/hooks"
	groupHooks "soli/formations/src/groups/hooks"
	groupModels "soli/formations/src/groups/models"
	organizationModels "soli/formations/src/organizations/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedClassIn(t *testing.T, db *gorm.DB, orgID uuid.UUID, parentID *uuid.UUID) groupModels.ClassGroup {
	t.Helper()
	class := groupModels.ClassGroup{
		Name:           "class-" + uuid.NewString()[:8],
		DisplayName:    "Linux B3",
		OwnerUserID:    "trainer",
		MaxMembers:     20,
		OrganizationID: &orgID,
		ParentGroupID:  parentID,
	}
	require.NoError(t, db.Omit("Metadata", "Members", "SubGroups", "ParentGroup").Create(&class).Error)
	return class
}

func createUnder(db *gorm.DB, orgID uuid.UUID, parentID uuid.UUID) error {
	hook := groupHooks.NewGroupNestingValidationHook(db)
	return hook.Execute(&hooks.HookContext{
		HookType:  hooks.BeforeCreate,
		NewEntity: &groupModels.ClassGroup{Name: "new", OrganizationID: &orgID, ParentGroupID: &parentID},
	})
}

func TestGroupNesting_RejectsAGroupInsideAGroup(t *testing.T) {
	db := freshTestDB(t)
	orgID := seedOrg(t, db, organizationModels.OrgTypeTeam, 0, "trainer", organizationModels.OrgRoleOwner)
	class := seedClassIn(t, db, orgID, nil)
	groupA := seedClassIn(t, db, orgID, &class.ID)

	assert.Error(t, createUnder(db, orgID, groupA.ID), "Groupe A is a group: it cannot hold another group")
	require.NoError(t, createUnder(db, orgID, class.ID), "Linux B3 is a class: it can hold a group")
}

func TestGroupNesting_RejectsAClassOfAnotherOrganization(t *testing.T) {
	db := freshTestDB(t)
	ours := seedOrg(t, db, organizationModels.OrgTypeTeam, 0, "trainer", organizationModels.OrgRoleOwner)
	theirs := seedOrg(t, db, organizationModels.OrgTypeTeam, 0, "other", organizationModels.OrgRoleOwner)
	theirClass := seedClassIn(t, db, theirs, nil)

	assert.Error(t, createUnder(db, ours, theirClass.ID), "a group cannot sit in another organization's class")
}

func updateWith(db *gorm.DB, groupID uuid.UUID, updates map[string]any) error {
	hook := groupHooks.NewGroupNestingValidationHook(db)
	return hook.Execute(&hooks.HookContext{HookType: hooks.BeforeUpdate, EntityID: groupID, NewEntity: updates})
}

func TestGroupNesting_RejectsMakingAClassWithGroupsAGroup(t *testing.T) {
	db := freshTestDB(t)
	orgID := seedOrg(t, db, organizationModels.OrgTypeTeam, 0, "trainer", organizationModels.OrgRoleOwner)
	linuxB3 := seedClassIn(t, db, orgID, nil)
	seedClassIn(t, db, orgID, &linuxB3.ID)
	dockerM2 := seedClassIn(t, db, orgID, nil)

	assert.Error(t, updateWith(db, linuxB3.ID, map[string]any{"parent_group_id": dockerM2.ID}),
		"Linux B3 has groups: putting it inside Docker M2 would make three levels")
	require.NoError(t, updateWith(db, dockerM2.ID, map[string]any{"parent_group_id": linuxB3.ID}),
		"Docker M2 has no groups: it can become a group of Linux B3")
}

func createUnderAs(db *gorm.DB, userID string, orgID uuid.UUID, parentID uuid.UUID) error {
	hook := groupHooks.NewGroupNestingValidationHook(db)
	return hook.Execute(&hooks.HookContext{
		HookType:  hooks.BeforeCreate,
		UserID:    userID,
		UserRoles: []string{"member"},
		NewEntity: &groupModels.ClassGroup{Name: "new", OrganizationID: &orgID, ParentGroupID: &parentID},
	})
}

// Creating a group in Linux B3 makes its creator a member of the class, with
// access to its learners and its places: only someone who manages the class may.
func TestGroupNesting_RefusesAGroupInAClassTheCallerDoesNotManage(t *testing.T) {
	db := freshTestDB(t)
	orgID := seedOrg(t, db, organizationModels.OrgTypeTeam, 0, "trainer", organizationModels.OrgRoleOwner)
	enrol(t, db, orgID, "other-intervenant", organizationModels.OrgRoleMember)
	class := seedClassIn(t, db, orgID, nil)

	assert.Error(t, createUnderAs(db, "other-intervenant", orgID, class.ID),
		"an intervenant who does not manage Linux B3 cannot add a group to it")
	require.NoError(t, createUnderAs(db, "trainer", orgID, class.ID), "the class's own trainer can")
}

func TestGroupNesting_RefusesMovingAClassUnderOneTheCallerDoesNotManage(t *testing.T) {
	db := freshTestDB(t)
	orgID := seedOrg(t, db, organizationModels.OrgTypeTeam, 0, "trainer", organizationModels.OrgRoleOwner)
	enrol(t, db, orgID, "other-intervenant", organizationModels.OrgRoleMember)
	linuxB3 := seedClassIn(t, db, orgID, nil)
	theirs := seedClassIn(t, db, orgID, nil)

	hook := groupHooks.NewGroupNestingValidationHook(db)
	err := hook.Execute(&hooks.HookContext{
		HookType: hooks.BeforeUpdate, EntityID: theirs.ID, UserID: "other-intervenant", UserRoles: []string{"member"},
		NewEntity: map[string]any{"parent_group_id": linuxB3.ID},
	})
	assert.Error(t, err, "moving a class under Linux B3 needs the right to manage Linux B3")
}

// Deleting Linux B3 would leave Groupe A pointing at a class that is gone:
// its groups are deleted or moved first.
func TestGroupNesting_RefusesDeletingAClassThatHasGroups(t *testing.T) {
	db := freshTestDB(t)
	orgID := seedOrg(t, db, organizationModels.OrgTypeTeam, 0, "trainer", organizationModels.OrgRoleOwner)
	class := seedClassIn(t, db, orgID, nil)
	groupA := seedClassIn(t, db, orgID, &class.ID)

	deleteClass := func(c groupModels.ClassGroup) error {
		return groupHooks.NewGroupNestingValidationHook(db).Execute(&hooks.HookContext{HookType: hooks.BeforeDelete, EntityID: c.ID, NewEntity: &c})
	}
	assert.Error(t, deleteClass(class), "Linux B3 still has Groupe A")
	require.NoError(t, deleteClass(groupA), "a group holds no groups and can go")
}

// A group's learners are learners of its class. Docker M2 can become a group of
// Linux B3 once its learners are in Linux B3; the trainer adds them there first.
func TestGroupNesting_RefusesMovingAClassWhoseLearnersAreNotInTheNewClass(t *testing.T) {
	db := freshTestDB(t)
	orgID := seedOrg(t, db, organizationModels.OrgTypeTeam, 0, "trainer", organizationModels.OrgRoleOwner)
	linuxB3 := seedClassIn(t, db, orgID, nil)
	dockerM2 := seedClassIn(t, db, orgID, nil)
	learner := uuid.NewString()
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{GroupID: dockerM2.ID, UserID: learner, Role: groupModels.GroupMemberRoleMember, IsActive: true}).Error)

	assert.Error(t, updateWith(db, dockerM2.ID, map[string]any{"parent_group_id": linuxB3.ID}),
		"the learner of Docker M2 is not in Linux B3")

	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{GroupID: linuxB3.ID, UserID: learner, Role: groupModels.GroupMemberRoleMember, IsActive: true}).Error)
	require.NoError(t, updateWith(db, dockerM2.ID, map[string]any{"parent_group_id": linuxB3.ID}),
		"now every learner of Docker M2 is in Linux B3")
}

// Edit forms send the whole class back. Re-sending its current parent is no
// move: the trainer of Groupe A renames it without managing Linux B3.
func TestGroupNesting_AcceptsAnUpdateThatKeepsTheParent(t *testing.T) {
	db := freshTestDB(t)
	orgID := seedOrg(t, db, organizationModels.OrgTypeTeam, 0, "trainer", organizationModels.OrgRoleOwner)
	enrol(t, db, orgID, "group-trainer", organizationModels.OrgRoleMember)
	class := seedClassIn(t, db, orgID, nil)
	groupA := seedClassIn(t, db, orgID, &class.ID)

	err := groupHooks.NewGroupNestingValidationHook(db).Execute(&hooks.HookContext{
		HookType: hooks.BeforeUpdate, EntityID: groupA.ID, UserID: "group-trainer", UserRoles: []string{"member"},
		NewEntity: map[string]any{"display_name": "Groupe A bis", "parent_group_id": class.ID},
	})
	require.NoError(t, err)
}
