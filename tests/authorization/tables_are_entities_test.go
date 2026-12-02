package authorization_tests

import (
	"fmt"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/initialization"
)

// tablesOutsideEntityManagement are the only tables that are not a registered
// entity. A new table goes through entity registration, with its access
// restricted (admin-only reads, say) when it is internal; it joins this list
// only when the generic CRUD must never expose it, with the reason.
var tablesOutsideEntityManagement = map[string]string{
	// Security state: listing or editing it through CRUD would be a hole.
	"blocked_accounts":          "account lockouts, written by the auth service",
	"token_blacklists":          "revoked tokens, written at logout",
	"password_reset_tokens":     "single-use secrets",
	"email_verification_tokens": "single-use secrets",
	"impersonation_sessions":    "admin impersonation, driven by its own routes",
	"audit_logs":                "append-only trail, written by the audit service",
	"organization_ai_configs":   "holds the organization's AI API key",
	// Written by a workflow, served by its own routes with their own rules.
	"brandings":                  "platform singleton, served by the branding routes",
	"organization_subscriptions": "changed only through Stripe checkout and its webhooks",
	"subscription_batches":       "bulk licenses, served by the bulk license routes",
	"stripe_syncs":               "Stripe webhook bookkeeping",
	"exposed_ports":              "terminal runtime state, served by the terminal routes",
	"session_blocks":             "terminal runtime state, served by the participant controls",
	"participant_network_cuts":   "terminal runtime state, served by the participant controls",
	"participation_archives":     "snapshots, served by the participation archive routes",
	"scenario_lexicon_entries":   "edited with its scenario, through the lexicon routes",
	"scenario_lexicon_names":     "edited with its scenario, through the lexicon routes",
}

// TestTables_AllMigrated_BelongToRegisteredEntities keeps new tables on the
// house pattern: the generic entity framework gives routes, permissions,
// hooks and Swagger, and a hand-rolled model drifts from the rest.
func TestTables_AllMigrated_BelongToRegisteredEntities(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	// AutoMigrateAll ends with Casdoor syncs; an unreachable endpoint makes them log and return.
	casdoorsdk.InitConfig("http://localhost:0", "dummy", "dummy", "dummy", "dummy", "dummy")
	prev := log.Writer()
	log.SetOutput(io.Discard)
	initialization.AutoMigrateAll(db)
	log.SetOutput(prev)

	entityTables := map[string]bool{}
	for _, model := range ems.GlobalEntityRegistrationService.EntityModels() {
		stmt := &gorm.Statement{DB: db}
		require.NoError(t, stmt.Parse(model))
		entityTables[stmt.Schema.Table] = true
		for _, rel := range stmt.Schema.Relationships.Relations {
			if rel.JoinTable != nil {
				entityTables[rel.JoinTable.Table] = true
			}
		}
	}
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)

	migrated := map[string]bool{}
	for _, table := range tables {
		if strings.HasPrefix(table, "sqlite_") {
			continue
		}
		migrated[table] = true
		_, listed := tablesOutsideEntityManagement[table]
		assert.True(t, entityTables[table] || listed,
			"table %q is not a registered entity: register its model (see src/*/entityRegistration), or list it in tablesOutsideEntityManagement with the reason", table)
	}
	for table := range tablesOutsideEntityManagement {
		assert.True(t, migrated[table] && !entityTables[table],
			"%q is listed in tablesOutsideEntityManagement but is gone or now registered: remove it from the list", table)
	}
}
