package groups_tests

import (
	"testing"

	groupModels "soli/formations/src/groups/models"
	groupServices "soli/formations/src/groups/services"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The creator ranks by their roster row, like everyone else: once their row
// is a manager's, they cannot hand out the owner role.
func TestAuthorizeRoleChange_CreatorDemotedToManager_CannotMintAnOwner(t *testing.T) {
	env := setupClassArchiveEnv(t)
	class := seedClass(t, env.db, "promo", "teacher", nil)
	require.NoError(t, env.db.Model(&groupModels.GroupMember{}).
		Where("group_id = ? AND user_id = ?", class.ID, "teacher").Update("role", groupModels.GroupMemberRoleManager).Error)
	seedClassMember(t, env.db, class.ID, "learner", groupModels.GroupMemberRoleMember)
	var learner groupModels.GroupMember
	require.NoError(t, env.db.First(&learner, "group_id = ? AND user_id = ?", class.ID, "learner").Error)

	err := groupServices.NewGroupService(env.db).AuthorizeRoleChange(class.ID, "teacher", &learner, groupModels.GroupMemberRoleOwner)

	assert.Error(t, err)
}
