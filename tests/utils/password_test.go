package utils_test

import (
	"testing"

	"soli/formations/src/utils"

	"github.com/stretchr/testify/assert"
)

func TestValidatePassword_FollowsTheSignInChecklist(t *testing.T) {
	cases := []struct {
		name     string
		password string
		valid    bool
	}{
		{"meets every rule", "Abcdefg1", true},
		{"empty", "", false},
		{"seven characters", "Abcdef1", false},
		{"no uppercase letter", "abcdefg1", false},
		{"no digit", "Abcdefgh", false},
		// The checklist counts characters, not bytes: five characters, eight
		// bytes, still too short.
		{"short in characters, long in bytes", "éééA1", false},
		// The checklist only knows A-Z and 0-9.
		{"accented uppercase only", "éééééé1É", false},
		{"non-ASCII digit only", "Abcdefg١", false},
		// JavaScript counts an emoji as two characters, so the checklist accepts
		// this one; the server must too.
		{"emoji counted as JavaScript does", "Ab1😀😀😀", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := utils.ValidatePassword(tc.password)
			if tc.valid {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, utils.ErrWeakPassword)
				assert.Equal(t, "password_too_weak", err.Error())
			}
		})
	}
}
