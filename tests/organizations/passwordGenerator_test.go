package organizations_tests

import (
	"strings"
	"testing"

	orgUtils "soli/formations/src/organizations/utils"
	ocfUtils "soli/formations/src/utils"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateSecurePassword_Length(t *testing.T) {
	password := orgUtils.GenerateSecurePassword(16)
	assert.Len(t, password, 16)
}

func TestGenerateSecurePassword_CustomLength(t *testing.T) {
	password := orgUtils.GenerateSecurePassword(32)
	assert.Len(t, password, 32)
}

func TestGenerateSecurePassword_MinimumLength(t *testing.T) {
	password := orgUtils.GenerateSecurePassword(2)
	assert.Len(t, password, 8, "Should enforce the password rule's minimum length")
}

// Import and regenerate-passwords hand out generated passwords; each must
// pass the same rule a person's password does, whatever length is asked.
func TestGenerateSecurePassword_AlwaysPassesThePasswordRule(t *testing.T) {
	for range 200 {
		for _, length := range []int{2, 16} {
			password := orgUtils.GenerateSecurePassword(length)
			require.NoError(t, ocfUtils.ValidatePassword(password), "generated %q", password)
		}
	}
}

func TestGenerateSecurePassword_CharsetCoverage(t *testing.T) {
	password := orgUtils.GenerateSecurePassword(16)

	hasLower := false
	hasUpper := false
	hasDigit := false
	hasSpecial := false

	for _, c := range password {
		switch {
		case strings.ContainsRune("abcdefghjkmnpqrstuvwxyz", c):
			hasLower = true
		case strings.ContainsRune("ABCDEFGHJKMNPQRSTUVWXYZ", c):
			hasUpper = true
		case strings.ContainsRune("23456789", c):
			hasDigit = true
		case strings.ContainsRune("!@#$%&*", c):
			hasSpecial = true
		}
	}

	assert.True(t, hasLower, "Password should contain at least one lowercase letter")
	assert.True(t, hasUpper, "Password should contain at least one uppercase letter")
	assert.True(t, hasDigit, "Password should contain at least one digit")
	assert.True(t, hasSpecial, "Password should contain at least one special character")
}

func TestGenerateSecurePassword_NoAmbiguousChars(t *testing.T) {
	ambiguous := "lIO01"

	// Generate many passwords to increase coverage
	for range 100 {
		password := orgUtils.GenerateSecurePassword(16)
		for _, c := range password {
			assert.False(t, strings.ContainsRune(ambiguous, c),
				"Password should not contain ambiguous character '%c'", c)
		}
	}
}

func TestGenerateSecurePassword_Uniqueness(t *testing.T) {
	seen := make(map[string]bool)

	for range 100 {
		password := orgUtils.GenerateSecurePassword(16)
		assert.False(t, seen[password], "Generated duplicate password: %s", password)
		seen[password] = true
	}
}
