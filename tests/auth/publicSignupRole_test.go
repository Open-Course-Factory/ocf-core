package auth_tests

import (
	"encoding/json"
	"testing"

	"soli/formations/src/auth/dto"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPublicSignup_RoleInBody_IsIgnored: the public POST /users must never let
// a visitor pick a platform role. A body naming one decodes to an input that
// carries no role at all, so ProvisionNewUser grants "member" only.
func TestPublicSignup_RoleInBody_IsIgnored(t *testing.T) {
	var input dto.CreateUserInput
	require.NoError(t, json.Unmarshal([]byte(`{"email":"x@example.com","defaultRole":"administrator","default_role":"administrator"}`), &input))

	encoded, err := json.Marshal(input)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "administrator", "the public signup input must not carry a role")
}
