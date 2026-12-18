package groups_tests

// #701: a class can be divided into groups, and a group's learners are chosen
// among the class's learners. A lab assigned to the class therefore reaches
// every group, and the class's roster, live page and results count them all.

import (
	"testing"

	"soli/formations/src/entityManagement/hooks"
	groupHooks "soli/formations/src/groups/hooks"
	groupModels "soli/formations/src/groups/models"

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
