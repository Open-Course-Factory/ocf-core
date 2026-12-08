package authorization_tests

// A platform administrator opens and plays a challenge before it is out; for
// anyone else it does not exist yet, and a preview never counts.

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scenarioModels "soli/formations/src/scenarios/models"
)

func publicRequest(t *testing.T, stack *matrixStack, method, path, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "203.0.113.50:4000"
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	stack.router.ServeHTTP(rec, req)
	return rec
}

func TestPublicChallenge_Unpublished_OnlyAnAdministratorReadsIt_NeverCached(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 7, scenarioModels.ScenarioMachineLocal, time.Now().Add(48*time.Hour))
	path := "/api/v1/public/challenges/7"

	for _, bearer := range []string{"", mxLearner, "not-a-known-user"} {
		assert.Equal(t, http.StatusNotFound, publicRequest(t, stack, http.MethodGet, path, bearer).Code, "caller %q", bearer)
	}
	rec := publicRequest(t, stack, http.MethodGet, path, mxAdmin)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"title_fr":"Le serveur"`)
	assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"), "a shared cache must not hand the preview to visitors")
}
