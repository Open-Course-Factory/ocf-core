package entityManagement_tests

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// listedTotalNamingMember is how many rows "member" lists when it names
// another user in ?user_member_id=.
func listedTotalNamingMember(t *testing.T, db *gorm.DB, named string) int64 {
	t.Helper()
	w := doGET(ownerScopeRouter(db, "member", []string{"member"}), "/api/v1/owner-scope-entities/?user_member_id="+named)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Total int64 `json:"total"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	return page.Total
}

func TestGetEntities_UserMemberIdQuery_DoesNotTellWhoElseIsAMember(t *testing.T) {
	db := setupOwnerScopeDB(t)
	row := registerMembershipScopedEntity(t, db)
	require.NoError(t, db.Exec(`INSERT INTO workspace_members (owner_scope_entity_id, user_id, is_active) VALUES (?, 'co-member', true)`, row.ID).Error)

	coMember := listedTotalNamingMember(t, db, "co-member")
	outsider := listedTotalNamingMember(t, db, "outsider")

	assert.Equal(t, outsider, coMember, "naming a co-member must answer as naming an outsider")
	assert.EqualValues(t, 1, outsider, "the caller still lists the row it is a member of")
}
