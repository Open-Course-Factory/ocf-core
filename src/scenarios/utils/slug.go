package utils

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// GenerateSlug creates a URL-friendly name from a title: "Défi #1" is
// "defi-1". An accented letter keeps its base letter, then LegacySlug's rules
// apply.
func GenerateSlug(title string) string {
	return LegacySlug(withoutAccents(title))
}

// withoutAccents is text with its combining marks dropped: é is e.
func withoutAccents(text string) string {
	var plain strings.Builder
	for _, r := range norm.NFD.String(text) {
		if !unicode.Is(unicode.Mn, r) {
			plain.WriteRune(r)
		}
	}
	return plain.String()
}

// LegacySlug is the slug GenerateSlug made before it kept accented letters
// ("Défi" was "dfi"): the name labs imported then still carry.
// It lowercases the title, replaces spaces and underscores with dashes,
// removes non-alphanumeric characters, and deduplicates/trims dashes.
func LegacySlug(title string) string {
	var slug strings.Builder
	for _, c := range title {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			slug.WriteString(string(c))
		} else if c >= 'A' && c <= 'Z' {
			slug.WriteString(string(c - 'A' + 'a'))
		} else if c == ' ' || c == '_' {
			slug.WriteString("-")
		}
	}
	// Remove consecutive dashes
	result := ""
	prev := byte(0)
	for i := 0; i < len(slug.String()); i++ {
		if slug.String()[i] == '-' && prev == '-' {
			continue
		}
		result += string(slug.String()[i])
		prev = slug.String()[i]
	}
	// Trim leading/trailing dashes
	for len(result) > 0 && result[0] == '-' {
		result = result[1:]
	}
	for len(result) > 0 && result[len(result)-1] == '-' {
		result = result[:len(result)-1]
	}
	return result
}
