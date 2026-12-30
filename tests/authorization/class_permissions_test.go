package authorization_tests

import (
	"encoding/json"
	"net/http"
	"testing"

	"soli/formations/src/auth/access"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A class's output says what the caller may do with it, from the declared
// rules, so the front reads permissions instead of mirroring the rule.
func TestClassOutput_Permissions_FollowTheDeclaredRules(t *testing.T) {
	stack := newProductionMatrixStack(t)
	w := stack.freshRightsWorld(t)
	permissionsOf := func(actor, path string) []access.RowPermissions {
		code, body := stack.do(t, actor, matrixRequest{http.MethodGet, path, nil})
		require.Equal(t, http.StatusOK, code, body)
		var one struct {
			Permissions access.RowPermissions `json:"permissions"`
		}
		var many []struct {
			ID          string                `json:"id"`
			Permissions access.RowPermissions `json:"permissions"`
		}
		if json.Unmarshal([]byte(body), &many) == nil {
			out := []access.RowPermissions{}
			for _, class := range many {
				if class.ID == w.classA.String() {
					out = append(out, class.Permissions)
				}
			}
			return out
		}
		require.NoError(t, json.Unmarshal([]byte(body), &one))
		return []access.RowPermissions{one.Permissions}
	}

	for _, path := range []string{rowPath("ClassGroup", w.classA), "/api/v1/organizations/" + w.ecole.String() + "/groups"} {
		assert.Equal(t, []access.RowPermissions{{Update: true, Delete: true}}, permissionsOf(mxTeacherA, path), "creator, %s", path)
		assert.Equal(t, []access.RowPermissions{{Update: true, Delete: false}}, permissionsOf(mxCoTrainer, path), "co-trainer, %s", path)
	}
}
