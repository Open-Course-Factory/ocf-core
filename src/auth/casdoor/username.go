package casdoor

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"soli/formations/src/utils"
)

var (
	nonAlnum      = regexp.MustCompile("[^a-z0-9]+")
	validUsername = regexp.MustCompile(`^[A-Za-z0-9]+([-_][A-Za-z0-9]+)*$`)
)

// UsernameFrom lowercases and de-accents the parts and joins every run of
// anything else with one hyphen: "Élodie  DUPONT-Martin" → "elodie-dupont-martin".
func UsernameFrom(parts ...string) string {
	ascii := strings.ToLower(utils.RemoveAccents(strings.Join(parts, " ")))
	return strings.Trim(nonAlnum.ReplaceAllString(ascii, "-"), "-")
}

// IsValidUsername accepts what casdoor accepts: alphanumerics with single
// "-" or "_" separators, none at either end.
func IsValidUsername(name string) bool {
	return validUsername.MatchString(name)
}

// NewUsername names an account the platform creates without asking for a
// username (self-signup, import): the name, else the email's local part, else
// "user", then the creation's unix seconds, which keep homonyms apart.
func NewUsername(firstName, lastName, email string) string {
	base := UsernameFrom(firstName, lastName)
	if base == "" {
		base = UsernameFrom(strings.SplitN(email, "@", 2)[0])
	}
	if base == "" {
		base = "user"
	}
	return fmt.Sprintf("%s-%d", base, time.Now().Unix())
}
