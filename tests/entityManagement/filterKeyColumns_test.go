// tests/entityManagement/filterKeyColumns_test.go
//
// The generic list turns every unknown query parameter into a filter. Only a
// parameter whose name maps to a real column of the entity may reach the SQL:
// any other name is ignored, the way unknown filters always were.
package entityManagement_tests

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func listOwnerScopeEntities(t *testing.T, query url.Values) ownerScopeListResponse {
	t.Helper()
	registerOwnerScopeEntity(t)
	db := setupOwnerScopeDB(t)
	seedOwnerScopeRow(t, db, "user-A", "A one")
	seedOwnerScopeRow(t, db, "user-A", "A two")
	seedOwnerScopeRow(t, db, "user-B", "B one")

	r := ownerScopeRouter(db, "user-A", []string{"member"})
	w := doGET(r, "/api/v1/owner-scope-entities/?"+query.Encode())
	require.Equal(t, http.StatusOK, w.Code, "list should succeed; body=%s", w.Body.String())

	var resp ownerScopeListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp
}

func TestGenericList_FilterKeyWithSQLText_IsIgnored(t *testing.T) {
	resp := listOwnerScopeEntities(t, url.Values{"label --": {"B one"}})

	for _, d := range resp.Data {
		assert.Equal(t, "user-A", d.UserID, "a parameter name must never widen the owner scope")
	}
	assert.Equal(t, int64(2), resp.Total, "an unknown parameter name leaves the list unfiltered")
}
