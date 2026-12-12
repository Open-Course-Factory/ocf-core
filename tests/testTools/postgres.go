package test_tools

import (
	"fmt"
	"os"
)

// PostgresDSN builds the DSN of the test PostgreSQL from the POSTGRES_*
// variables CI sets (test:auth), with local defaults.
func PostgresDSN() string {
	env := func(key, def string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return def
	}
	return fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s connect_timeout=5",
		env("POSTGRES_HOST", "localhost"),
		env("POSTGRES_PORT", "5432"),
		env("POSTGRES_USER", "postgres"),
		env("POSTGRES_PASSWORD", "postgres"),
		env("POSTGRES_DB", "ocf_test"),
		env("POSTGRES_SSLMODE", "disable"),
	)
}
