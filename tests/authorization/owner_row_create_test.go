package authorization_tests

import (
	"net/http"
	"testing"

	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// refuseInserts makes the database refuse every insert into table, as a
// failing write of the creator's owner row would.
func refuseInserts(t *testing.T, db *gorm.DB, table string) {
	t.Helper()
	require.NoError(t, db.Exec("CREATE TRIGGER refuse_"+table+" BEFORE INSERT ON "+table+" BEGIN SELECT RAISE(ABORT, 'refused'); END").Error)
	t.Cleanup(func() { db.Exec("DROP TRIGGER IF EXISTS refuse_" + table) })
}

// The creator's owner row is the one truth for who owns a class: a create
// whose owner row cannot be written leaves no class behind.
func TestCreateClass_OwnerRowNotWritten_NoClassLeft(t *testing.T) {
	stack := newProductionMatrixStack(t)
	w := stack.freshRightsWorld(t)
	refuseInserts(t, stack.db, "group_members")

	code, body := stack.do(t, mxOrgOwner, matrixRequest{http.MethodPost, "/api/v1/class-groups",
		map[string]any{"name": "orphan-class", "display_name": "Orphan", "organization_id": w.ecole, "max_members": 10}})

	assert.GreaterOrEqual(t, code, http.StatusBadRequest, body)
	var classes int64
	require.NoError(t, stack.db.Model(&groupModels.ClassGroup{}).Where("name = ?", "orphan-class").Count(&classes).Error)
	assert.Zero(t, classes)
}

// The same holds for an organization and its owner's membership row.
func TestCreateOrganization_OwnerRowNotWritten_NoOrganizationLeft(t *testing.T) {
	stack := newProductionMatrixStack(t)
	stack.freshRightsWorld(t)
	refuseInserts(t, stack.db, "organization_members")

	// The platform administrator: the only actor whose plan creates one here.
	code, body := stack.do(t, mxAdmin, matrixRequest{http.MethodPost, "/api/v1/organizations",
		map[string]any{"name": "orphan-org", "display_name": "Orphan org", "organization_type": "team"}})

	assert.GreaterOrEqual(t, code, http.StatusBadRequest, body)
	var organizations int64
	require.NoError(t, stack.db.Model(&orgModels.Organization{}).Where("name = ?", "orphan-org").Count(&organizations).Error)
	assert.Zero(t, organizations)
}

// A create writes the creator's owner row once, with the class.
func TestCreateClass_WritesOneActiveOwnerRow(t *testing.T) {
	stack := newProductionMatrixStack(t)
	w := stack.freshRightsWorld(t)

	code, body := stack.do(t, mxOrgOwner, matrixRequest{http.MethodPost, "/api/v1/class-groups",
		map[string]any{"name": "new-class", "display_name": "New", "organization_id": w.ecole, "max_members": 10}})
	require.Equal(t, http.StatusCreated, code, body)

	var rows []groupModels.GroupMember
	require.NoError(t, stack.db.Joins("JOIN class_groups ON class_groups.id = group_members.group_id").
		Where("class_groups.name = ?", "new-class").Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, mxOrgOwner, rows[0].UserID)
	assert.Equal(t, groupModels.GroupMemberRoleOwner, rows[0].Role)
	assert.True(t, rows[0].IsActive)
}
