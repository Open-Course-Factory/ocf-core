package utils

import (
	"errors"
	"strings"
	"unicode/utf16"
)

// ErrWeakPassword is the one error every password-setting path returns when
// the rule refuses a password. Its text is a stable code the front maps.
var ErrWeakPassword = errors.New("password_too_weak")

const minPasswordLength = 8

// ValidatePassword is the single owner of the password rule: at least 8
// characters, one uppercase letter, one digit. It mirrors the sign-in
// checklist in ocf-front, which tests /[A-Z]/, /\d/ and JavaScript's
// String.length, so length is counted in UTF-16 units and only ASCII
// letters and digits count. It applies when a password is set, never at login.
func ValidatePassword(password string) error {
	if len(utf16.Encode([]rune(password))) < minPasswordLength ||
		!strings.ContainsAny(password, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") ||
		!strings.ContainsAny(password, "0123456789") {
		return ErrWeakPassword
	}
	return nil
}
