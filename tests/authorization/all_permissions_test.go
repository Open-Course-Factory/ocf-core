package authorization_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"

	adminUsersController "soli/formations/src/admin/routes/adminUsersRoutes"
	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/mocks"
	securityAdminController "soli/formations/src/auth/routes/securityAdminRoutes"
	userController "soli/formations/src/auth/routes/usersRoutes"
	brandingRoutes "soli/formations/src/configuration/routes/brandingRoutes"
	courseController "soli/formations/src/courses/routes/courseRoutes"
	organizationRoutes "soli/formations/src/organizations/routes"
	paymentController "soli/formations/src/payment/routes"
	scenarioController "soli/formations/src/scenarios/routes"
	terminalController "soli/formations/src/terminalTrainer/routes"
)

// policySet collects all policies added by a Setup function for easy assertion.
type policySet struct {
	policies []policy
}

type policy struct {
	role   string
	path   string
	method string
}

func collectPolicies(mock *mocks.MockEnforcer) policySet {
	var ps policySet
	for _, call := range mock.AddPolicyCalls {
		if len(call) >= 3 {
			role, _ := call[0].(string)
			path, _ := call[1].(string)
			method, _ := call[2].(string)
			ps.policies = append(ps.policies, policy{role: role, path: path, method: method})
		}
	}
	return ps
}

func (ps policySet) has(role, path, method string) bool {
	for _, p := range ps.policies {
		if p.role == role && p.path == path && p.method == method {
			return true
		}
	}
	return false
}

func assertPolicy(t *testing.T, ps policySet, role, path, method string) {
	t.Helper()
	assert.True(t, ps.has(role, path, method),
		"missing Casbin policy: role=%q path=%q method=%q", role, path, method)
}

// ---------------------------------------------------------------------------
// Auth permissions
// ---------------------------------------------------------------------------

func TestSetupAuthPermissions_ExistingPolicies(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	userController.RegisterAuthPermissions(mock)
	ps := collectPolicies(mock)

	// Users/:id GET should be registered for each Casdoor role that maps to member
	// At minimum, the "member" equivalent roles should get these:
	expectedPaths := []struct {
		path   string
		method string
	}{
		{"/api/v1/users/:id", "GET"},
		// /api/v1/users/me/* is now registered as concrete per-method Casbin rows
		// (MR N derives Layer 1 from the RouteRegistry, which splits the old
		// "(GET|POST|PATCH|DELETE)" regex method into one row per method). The
		// keyMatch2 wildcard path /api/v1/users/me/* is preserved; only the method
		// shape changed. Security property: a member policy covers all four methods
		// on that path — assert every one is present.
		{"/api/v1/users/me/*", "GET"},
		{"/api/v1/users/me/*", "POST"},
		{"/api/v1/users/me/*", "PATCH"},
		{"/api/v1/users/me/*", "DELETE"},
		{"/api/v1/auth/permissions", "GET"},
		{"/api/v1/auth/me", "GET"},
		{"/api/v1/auth/verify-status", "GET"},
	}

	for _, ep := range expectedPaths {
		t.Run(ep.method+" "+ep.path, func(t *testing.T) {
			found := false
			for _, p := range ps.policies {
				if p.path == ep.path && p.method == ep.method {
					found = true
					break
				}
			}
			assert.True(t, found, "missing auth policy for %s %s", ep.method, ep.path)
		})
	}
}

// ---------------------------------------------------------------------------
// Terminal permissions (existing + newly added in #171)
// ---------------------------------------------------------------------------

func TestSetupTerminalPermissions_MemberRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	terminalController.RegisterTerminalPermissions(mock)
	ps := collectPolicies(mock)

	memberRoutes := []struct {
		path   string
		method string
	}{
		// Existing (pre-#171)
		{"/api/v1/terminals/user-sessions", "GET"},
		{"/api/v1/terminals/sync-all", "POST"},
		{"/api/v1/terminals/metrics", "GET"},
		{"/api/v1/terminals/:id/console", "GET"},
		// NOTE: {"/api/v1/terminals/:id/stop", "POST"} was removed here in pilot
		// MR-F. The stop route is no longer registered by RegisterTerminalPermissions;
		// it migrated to a declarative ActionConfig on the Terminal entity
		// registration. Its Layer 1 policy + Layer 2 RoutePermission are now pinned
		// by terminal_stop_action_test.go, and its ABSENCE from this module
		// registration is asserted by TestTerminalPermissions_NoLongerOwnsStopRoute.
		// Added in MR-E (#305)
		{"/api/v1/terminals/:id/start", "POST"},
		{"/api/v1/terminals/:id", "DELETE"},
		{"/api/v1/terminals/:id/sync", "POST"},
		{"/api/v1/terminals/:id/status", "GET"},
		{"/api/v1/terminals/:id/history", "GET"},
		{"/api/v1/terminals/:id/history", "DELETE"},
		{"/api/v1/terminals/my-history", "DELETE"},
		// Added in #171
		{"/api/v1/terminals/:id/access-status", "GET"},
		{"/api/v1/terminals/consent-status", "GET"},
		{"/api/v1/terminals/backends", "GET"},
		{"/api/v1/terminals/distributions", "GET"},
		{"/api/v1/terminals/sizes", "GET"},
		{"/api/v1/terminals/session-options", "GET"},
		{"/api/v1/terminals/start-composed-session", "POST"},
		{"/api/v1/terminals/capacity-check", "GET"},
		// Exposed ports (opt-in public URL publication via Traefik).
		{"/api/v1/terminals/:id/exposed-ports", "POST"},
		{"/api/v1/terminals/:id/exposed-ports", "GET"},
		{"/api/v1/terminals/:id/exposed-ports/:portId", "DELETE"},
		// User terminal keys
		{"/api/v1/user-terminal-keys/regenerate", "POST"},
		{"/api/v1/user-terminal-keys/my-key", "GET"},
		// Group terminal routes
		{"/api/v1/class-groups/:id/bulk-create-terminals", "POST"},
		{"/api/v1/class-groups/:id/command-history", "GET"},
		{"/api/v1/class-groups/:id/command-history-stats", "GET"},
		// NOTE: the class archiving routes (/api/v1/class-groups/:id/archive,
		// /unarchive, /archive-preview) are entity actions on the ClassGroup
		// registration, not terminal-module routes; they are pinned by
		// class_archive_actions_test.go.
		// Supervision (#425) — group-scoped session list (GroupRole manager,
		// declared in the terminal module's permissions.go) + per-session
		// supervise WS broker (SelfScoped: controller derives the group from
		// the session record and enforces manager+ authorization itself).
		{"/api/v1/class-groups/:id/terminal-sessions", "GET"},
		{"/api/v1/terminals/:id/supervise", "GET"},
		// Trainer controls on class participants (#580) — GroupRole manager on :id.
		{"/api/v1/class-groups/:id/participant-controls", "GET"},
		{"/api/v1/class-groups/:id/participants/:userId/stop-sessions", "POST"},
		{"/api/v1/class-groups/:id/participants/:userId/network", "PUT"},
		{"/api/v1/class-groups/:id/participants/:userId/session-block", "PUT"},
		// Organization terminal routes
		{"/api/v1/organizations/:id/terminal-sessions", "GET"},
		// Incus UI proxy — MR N derives Layer 1 from the RouteRegistry, so the old
		// single "(GET|POST|PUT|PATCH|DELETE)" regex row becomes five concrete
		// per-method Casbin rows. The CasbinPath override keeps the keyMatch2 path
		// /api/v1/incus-ui/:backendId/* (NOT the registry's /*path form). Security
		// property: every proxied method is policy-covered for members on that path.
		{"/api/v1/incus-ui/:backendId/*", "GET"},
		{"/api/v1/incus-ui/:backendId/*", "POST"},
		{"/api/v1/incus-ui/:backendId/*", "PUT"},
		{"/api/v1/incus-ui/:backendId/*", "PATCH"},
		{"/api/v1/incus-ui/:backendId/*", "DELETE"},
	}

	for _, r := range memberRoutes {
		t.Run("member "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "member", r.path, r.method)
		})
	}
}

func TestSetupTerminalPermissions_AdminRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	terminalController.RegisterTerminalPermissions(mock)
	ps := collectPolicies(mock)

	adminRoutes := []struct {
		path   string
		method string
	}{
		{"/api/v1/terminals/backends/:backendId/set-default", "PATCH"},
		{"/api/v1/terminals/catalog-sizes", "GET"},
		{"/api/v1/terminals/catalog-features", "GET"},
		{"/api/v1/terminals/enums/status", "GET"},
		{"/api/v1/terminals/enums/refresh", "POST"},
		// Exposed ports: the abuse handle.
		{"/api/v1/terminals/admin/exposed-ports", "GET"},
		{"/api/v1/terminals/admin/exposed-ports/:portId", "DELETE"},
	}

	for _, r := range adminRoutes {
		t.Run("admin "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "administrator", r.path, r.method)
		})
	}
}

// ---------------------------------------------------------------------------
// Security admin permissions (existing)
// ---------------------------------------------------------------------------

func TestSetupSecurityAdminPermissions(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	securityAdminController.RegisterSecurityAdminPermissions(mock)
	ps := collectPolicies(mock)

	routes := []struct {
		path   string
		method string
	}{
		{"/api/v1/admin/security/policies", "GET"},
		{"/api/v1/admin/security/user-permissions", "GET"},
		{"/api/v1/admin/security/entity-roles", "GET"},
		{"/api/v1/admin/security/health-checks", "GET"},
	}

	for _, r := range routes {
		t.Run("admin "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "administrator", r.path, r.method)
		})
	}
}

// ---------------------------------------------------------------------------
// Admin users management permissions (password reset, admin role, block)
// ---------------------------------------------------------------------------

func TestSetupAdminUsersPermissions(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	adminUsersController.RegisterPermissions(mock)
	ps := collectPolicies(mock)

	routes := []struct {
		path   string
		method string
	}{
		{"/api/v1/admin/users-with-memberships", "GET"},
		{"/api/v1/admin/users/:id/send-password-reset-email", "POST"},
		{"/api/v1/admin/users/:id/admin-role", "POST"},
		{"/api/v1/admin/users/:id/admin-role", "DELETE"},
		{"/api/v1/admin/users/:id/forbidden", "PUT"},
		{"/api/v1/admin/users", "POST"},
		{"/api/v1/admin/users/:id/verify-email", "POST"},
		{"/api/v1/admin/users/:id/password", "PUT"},
		{"/api/v1/admin/users/:id/session-block", "PUT"},
	}

	for _, r := range routes {
		t.Run("admin "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "administrator", r.path, r.method)
		})
	}
}

// ---------------------------------------------------------------------------
// Payment permissions (existing + all missing routes)
// ---------------------------------------------------------------------------

func TestSetupPaymentPermissions_MemberRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	paymentController.RegisterPaymentPermissions(mock)
	ps := collectPolicies(mock)

	memberRoutes := []struct {
		path   string
		method string
	}{
		// Existing
		{"/api/v1/user-subscriptions/current", "GET"},
		{"/api/v1/user-subscriptions/portal", "POST"},
		{"/api/v1/invoices/user", "GET"},
		{"/api/v1/payment-methods/user", "GET"},
		// Subscription batches (existing)
		{"/api/v1/subscription-batches", "GET"},
		{"/api/v1/subscription-batches/:id", "GET"},
		{"/api/v1/subscription-batches/:id/licenses", "GET"},
		{"/api/v1/subscription-batches/:id/assign", "POST"},
		{"/api/v1/subscription-batches/:id/licenses/:license_id/revoke", "DELETE"},
		{"/api/v1/subscription-batches/:id/quantity", "PATCH"},
		{"/api/v1/subscription-batches/:id/permanent", "DELETE"},
		{"/api/v1/subscription-batches/create-checkout-session", "POST"},
		// NEW: User subscription routes
		{"/api/v1/user-subscriptions/all", "GET"},
		{"/api/v1/user-subscriptions/usage", "GET"},
		{"/api/v1/user-subscriptions/checkout", "POST"},
		{"/api/v1/user-subscriptions/:id/cancel", "POST"},
		{"/api/v1/user-subscriptions/:id/reactivate", "POST"},
		{"/api/v1/user-subscriptions/upgrade", "POST"},
		{"/api/v1/user-subscriptions/sync-usage-limits", "POST"},
		{"/api/v1/user-subscriptions/purchase-bulk", "POST"},
		// NEW: Organization subscription routes
		{"/api/v1/organizations/:id/subscribe", "POST"},
		{"/api/v1/organizations/:id/subscription", "GET"},
		{"/api/v1/organizations/:id/subscription", "DELETE"},
		{"/api/v1/organizations/:id/features", "GET"},
		{"/api/v1/organizations/:id/usage-limits", "GET"},
		{"/api/v1/users/me/features", "GET"},
		// NEW: Invoice routes
		{"/api/v1/invoices/sync", "POST"},
		{"/api/v1/invoices/:id/download", "GET"},
		// NEW: Payment method routes
		{"/api/v1/payment-methods/sync", "POST"},
		{"/api/v1/payment-methods/:id/set-default", "POST"},
		// NEW: Billing address routes
		{"/api/v1/billing-addresses/user", "GET"},
		{"/api/v1/billing-addresses/:id/set-default", "POST"},
		// NEW: Usage metrics routes (read-only for members)
		{"/api/v1/usage-metrics/user", "GET"},
	}

	for _, r := range memberRoutes {
		t.Run("member "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "member", r.path, r.method)
		})
	}
}

func TestSetupPaymentPermissions_AdminRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	paymentController.RegisterPaymentPermissions(mock)
	ps := collectPolicies(mock)

	adminRoutes := []struct {
		path   string
		method string
	}{
		// NEW: Admin subscription routes
		{"/api/v1/user-subscriptions/analytics", "GET"},
		{"/api/v1/user-subscriptions/admin-assign", "POST"},
		{"/api/v1/user-subscriptions/sync-existing", "POST"},
		{"/api/v1/user-subscriptions/users/:user_id/sync", "POST"},
		{"/api/v1/user-subscriptions/sync-missing-metadata", "POST"},
		{"/api/v1/user-subscriptions/link/:subscription_id", "POST"},
		// NEW: Admin org subscription overview
		{"/api/v1/admin/organizations/subscriptions", "GET"},
		// NEW: Admin invoice cleanup
		{"/api/v1/invoices/admin/cleanup", "POST"},
		// NEW: Subscription plan sync (admin-only)
		{"/api/v1/subscription-plans/:id/sync-stripe", "POST"},
		{"/api/v1/subscription-plans/sync-stripe", "POST"},
		{"/api/v1/subscription-plans/sync-stripe/mirror", "POST"},
		{"/api/v1/subscription-plans/import-stripe", "POST"},
		// Plan health report (admin-only)
		{"/api/v1/subscription-plans/health", "GET"},
		// NEW: Stripe hooks toggle
		{"/api/v1/hooks/stripe/toggle", "POST"},
		// NEW: Usage metrics admin routes (prevent subscription limit bypass)
		{"/api/v1/usage-metrics/increment", "POST"},
		{"/api/v1/usage-metrics/reset", "POST"},
	}

	for _, r := range adminRoutes {
		t.Run("admin "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "administrator", r.path, r.method)
		})
	}
}

// ---------------------------------------------------------------------------
// Feedback permissions (existing)
// ---------------------------------------------------------------------------

func TestSetupFeedbackPermissions(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	userController.RegisterFeedbackPermissions(mock)
	ps := collectPolicies(mock)

	assertPolicy(t, ps, "member", "/api/v1/feedback/*", "POST")
}

// ---------------------------------------------------------------------------
// Scenario permissions (existing + new routes)
// ---------------------------------------------------------------------------

func TestSetupScenarioPermissions_MemberRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	scenarioController.RegisterScenarioPermissions(mock)
	ps := collectPolicies(mock)

	memberRoutes := []struct {
		path   string
		method string
	}{
		// Session routes (existing)
		{"/api/v1/scenarios/local-machine-apps", "GET"},
		{"/api/v1/scenario-sessions/my", "GET"},
		{"/api/v1/scenario-sessions/by-terminal/:terminalId", "GET"},
		{"/api/v1/scenario-sessions/:id/current-step", "GET"},
		{"/api/v1/scenario-sessions/:id/step/:stepOrder", "GET"},
		{"/api/v1/scenario-sessions/:id/verify", "POST"},
		{"/api/v1/scenario-sessions/:id/continue", "POST"},
		{"/api/v1/scenario-sessions/:id/test-verify", "POST"},
		{"/api/v1/scenario-sessions/:id/submit-flag", "POST"},
		{"/api/v1/scenario-sessions/:id/abandon", "POST"},
		{"/api/v1/scenario-sessions/:id/reprovision-step", "POST"},
		{"/api/v1/scenario-sessions/:id/machines/:name/ports/:port", "POST"},
		{"/api/v1/scenario-sessions/:id/skip-to-step", "POST"},
		{"/api/v1/scenario-sessions/:id/resume", "POST"},
		{"/api/v1/scenario-sessions/:id/continue-on-servers", "POST"},
		{"/api/v1/scenario-sessions/:id/agent", "GET"},
		// NEW: Missing session routes
		{"/api/v1/scenario-sessions/available", "GET"},
		{"/api/v1/scenario-sessions/:id/info", "GET"},
		{"/api/v1/scenario-sessions/:id/flags", "GET"},
		{"/api/v1/scenario-sessions/:id/steps/:stepOrder/hints/:level/reveal", "POST"},
		// Teacher dashboard (existing)
		{"/api/v1/teacher/groups", "GET"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/results", "GET"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/analytics", "GET"},
		{"/api/v1/teacher/groups/:groupId/sessions/:sessionId/detail", "GET"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/bulk-start", "POST"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/launch-check", "GET"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/prepare", "POST"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/prepare", "GET"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/prepare", "DELETE"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/reset-sessions", "POST"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/results/publish", "POST"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/results/publish", "DELETE"},
		{"/api/v1/teacher/groups/:groupId/sessions/:sessionId/allow-retake", "POST"},
		{"/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/step-gate", "PUT"},
		{"/api/v1/teacher/groups/:groupId/sessions/:sessionId/validate-step", "POST"},
		// Group scenario routes (existing)
		{"/api/v1/groups/:groupId/scenarios/upload", "POST"},
		{"/api/v1/groups/:groupId/scenarios/import-json", "POST"},
		{"/api/v1/groups/:groupId/scenarios/:scenarioId/export", "GET"},
		{"/api/v1/groups/:groupId/scenarios/:scenarioId/duplicate", "POST"},
		{"/api/v1/groups/:groupId/scenarios", "GET"},
		{"/api/v1/groups/:groupId/scenarios", "POST"},
		// Org scenario routes (existing)
		{"/api/v1/organizations/:id/scenarios", "GET"},
		{"/api/v1/organizations/:id/scenarios", "POST"},
		{"/api/v1/organizations/:id/scenarios/import-json", "POST"},
		{"/api/v1/organizations/:id/scenarios/upload", "POST"},
		{"/api/v1/organizations/:id/scenarios/:scenarioId/export", "GET"},
		{"/api/v1/organizations/:id/scenarios/:scenarioId", "DELETE"},
		{"/api/v1/organizations/:id/scenarios/:scenarioId/duplicate", "POST"},
		// Preview route
		{"/api/v1/scenarios/:id/preview", "POST"},
		// Project file routes — member-facing only.
		// NOTE: /project-files/by-scenario/:scenarioId is admin-only at Layer 1
		// and asserted in TestSetupScenarioPermissions_AdminRoutes.
		{"/api/v1/project-files/image/:scenarioId/*", "GET"},
	}

	for _, r := range memberRoutes {
		t.Run("member "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "member", r.path, r.method)
		})
	}
}

func TestSetupScenarioPermissions_AdminRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	scenarioController.RegisterScenarioPermissions(mock)
	ps := collectPolicies(mock)

	adminRoutes := []struct {
		path   string
		method string
	}{
		// Existing
		{"/api/v1/scenarios/import", "POST"},
		{"/api/v1/scenarios/seed", "POST"},
		// Admin scenario management.
		// NOTE: /scenarios/:id/export and /scenarios/export are intentionally
		// NOT in this list — they are member-allowed at Layer 1 and gated by
		// CanManageScenario in the controller. See
		// tests/authorization/scenario_export_permissions_test.go.
		{"/api/v1/scenarios/upload", "POST"},
		{"/api/v1/scenarios/import-json", "POST"},
		{"/api/v1/scenarios/:id/duplicate", "POST"},
		// Project file admin routes (AdminOnly at Layer 2, now administrator at Layer 1).
		{"/api/v1/project-files/by-scenario/:scenarioId", "GET"},
		{"/api/v1/local-machines/boot-defaults", "GET"},
		{"/api/v1/local-machines/boot-defaults", "PUT"},
	}

	for _, r := range adminRoutes {
		t.Run("admin "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "administrator", r.path, r.method)
		})
	}
}

// ---------------------------------------------------------------------------
// Course permissions (ALL NEW — no Setup function exists yet)
// ---------------------------------------------------------------------------

func TestSetupCoursePermissions_MemberRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	courseController.RegisterCoursePermissions(mock)
	ps := collectPolicies(mock)

	memberRoutes := []struct {
		path   string
		method string
	}{
		{"/api/v1/courses/git", "POST"},
		{"/api/v1/courses/source", "POST"},
		{"/api/v1/courses/generate", "POST"},
		{"/api/v1/courses/versions", "GET"},
		{"/api/v1/courses/by-version", "GET"},
		{"/api/v1/generations/:id/status", "GET"},
		{"/api/v1/generations/:id/download", "GET"},
		{"/api/v1/generations/:id/retry", "POST"},
		{"/api/v1/generations", "GET"},
		{"/api/v1/generations", "POST"},
		{"/api/v1/generations/:id", "DELETE"},
	}

	for _, r := range memberRoutes {
		t.Run("member "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "member", r.path, r.method)
		})
	}
}

// ---------------------------------------------------------------------------
// User management permissions (ALL NEW — no Setup function exists yet)
// ---------------------------------------------------------------------------

func TestSetupUserManagementPermissions_MemberRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	userController.RegisterUserPermissions(mock)
	ps := collectPolicies(mock)

	memberRoutes := []struct {
		path   string
		method string
	}{
		{"/api/v1/users/batch", "POST"},
		{"/api/v1/users/search", "GET"},
	}

	for _, r := range memberRoutes {
		t.Run("member "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "member", r.path, r.method)
		})
	}

	// The full user list carries every account's email: administrators only.
	assert.False(t, ps.has("member", "/api/v1/users", "GET"), "member must not list every user")

	// The web SSH proxy dialled any host the caller named; it is gone and
	// must not come back as a member grant.
	assert.False(t, ps.has("member", "/api/v1/ssh", "GET"), "member must not be granted the removed web SSH proxy")
}

// TestAccessesRoutes_AreAdminOnlyOnLayer2 pins the Layer 2 half of the
// /accesses declaration; the Casbin half is pinned by the test below.
func TestAccessesRoutes_AreAdminOnlyOnLayer2(t *testing.T) {
	access.RouteRegistry.Reset()
	defer access.RouteRegistry.Reset()
	userController.RegisterUserPermissions(mocks.NewMockEnforcer())

	for _, method := range []string{"POST", "DELETE"} {
		permission, found := access.RouteRegistry.Lookup(method, "/api/v1/accesses")
		assert.True(t, found, method)
		assert.Equal(t, access.AdminOnly, permission.Access.Type, method)
		assert.Equal(t, access.RoleAdministrator, permission.Role, method)
	}
}

func TestSetupUserManagementPermissions_AdminRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	userController.RegisterUserPermissions(mock)
	ps := collectPolicies(mock)

	adminRoutes := []struct {
		path   string
		method string
	}{
		{"/api/v1/users/:id", "DELETE"},
		{"/api/v1/users", "GET"},
		// CRITICAL: accesses routes must be admin-only (manipulate RBAC policies)
		{"/api/v1/accesses", "POST"},
		{"/api/v1/accesses", "DELETE"},
		// Hook management
		{"/api/v1/hooks", "GET"},
		{"/api/v1/hooks/:hook_name/enable", "POST"},
		{"/api/v1/hooks/:hook_name/disable", "POST"},
		// NOTE: email-test (/api/v1/email-templates/:id/test POST) is no longer
		// owned by usersRoutes — it migrated to a declarative ActionConfig on the
		// EmailTemplate registration (see email_test_action_test.go). Asserting it
		// here would break once the dev removes the usersRoutes entry.
	}

	for _, r := range adminRoutes {
		t.Run("admin "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "administrator", r.path, r.method)
		})
	}
}

// ---------------------------------------------------------------------------
// Organization permissions (custom routes — migrated from organizationRoutes.go)
// ---------------------------------------------------------------------------

func TestRegisterOrganizationPermissions_MemberRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	organizationRoutes.RegisterOrganizationPermissions(mock)
	ps := collectPolicies(mock)

	memberRoutes := []struct {
		path   string
		method string
	}{
		{"/api/v1/organizations/:id/members", "GET"},
		{"/api/v1/organizations/:id/members/offboard", "POST"},
		{"/api/v1/organizations/:id/members/:userId/reinstate", "POST"},
		{"/api/v1/organizations/:id/members/:userId/erase", "POST"},
		{"/api/v1/organizations/:id/members/:userId/session-block", "PUT"},
		{"/api/v1/organizations/:id/groups", "GET"},
		{"/api/v1/organizations/:id/convert-to-team", "POST"},
		{"/api/v1/organizations/:id/backends", "GET"},
		{"/api/v1/organizations/:id/import", "POST"},
		{"/api/v1/organizations/:id/groups/:groupId/regenerate-passwords", "POST"},
		{"/api/v1/organizations/:id/ai-config", "GET"},
		{"/api/v1/organizations/:id/ai-config", "PUT"},
		{"/api/v1/organizations/:id/ai-config/generate", "POST"},
	}

	for _, r := range memberRoutes {
		t.Run("member "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "member", r.path, r.method)
		})
	}
}

func TestRegisterOrganizationPermissions_AdminRoutes(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	organizationRoutes.RegisterOrganizationPermissions(mock)
	ps := collectPolicies(mock)

	adminRoutes := []struct {
		path   string
		method string
	}{
		{"/api/v1/organizations/:id/backends", "PUT"},
	}

	for _, r := range adminRoutes {
		t.Run("admin "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "administrator", r.path, r.method)
		})
	}
}

// ---------------------------------------------------------------------------
// Entity CRUD permission registration in RouteRegistry (Phase 3.5)
// ---------------------------------------------------------------------------

func TestRouteRegistry_RegisterEntity(t *testing.T) {
	// Reset registry to isolate this test
	access.RouteRegistry.Reset()

	entity := access.EntityCRUDPermissions{
		Entity: "TestWidget",
		Create: access.AccessRule{Type: access.SelfScoped},
		Read:   access.AccessRule{Type: access.Public},
		Update: access.AccessRule{Type: access.EntityOwner, Entity: "TestWidget", Field: "UserID"},
		Delete: access.AccessRule{Type: access.AdminOnly},
	}

	// RegisterEntity does not exist yet — this should fail to compile
	access.RouteRegistry.RegisterEntity(entity)

	ref := access.RouteRegistry.GetReference()
	assert.Len(t, ref.Entities, 1, "expected 1 entity in the registry after RegisterEntity")
	assert.Equal(t, "TestWidget", ref.Entities[0].Entity)
}

func TestEntityRegistration_PopulatesRegistry(t *testing.T) {
	// Reset registry to isolate this test
	access.RouteRegistry.Reset()

	entity := access.EntityCRUDPermissions{
		Entity: "TestWidget",
		Create: access.AccessRule{Type: access.SelfScoped},
		Read:   access.AccessRule{Type: access.Public},
		Update: access.AccessRule{Type: access.EntityOwner, Entity: "TestWidget", Field: "UserID"},
		Delete: access.AccessRule{Type: access.AdminOnly},
	}

	// RegisterEntity does not exist yet — this should fail to compile
	access.RouteRegistry.RegisterEntity(entity)

	ref := access.RouteRegistry.GetReference()

	// Verify the entity is present
	if assert.Len(t, ref.Entities, 1, "expected 1 registered entity") {
		registered := ref.Entities[0]

		// Verify entity name
		assert.Equal(t, "TestWidget", registered.Entity)

		// Verify all 4 CRUD AccessRules
		assert.Equal(t, access.SelfScoped, registered.Create.Type, "Create rule type")
		assert.Equal(t, access.Public, registered.Read.Type, "Read rule type")

		assert.Equal(t, access.EntityOwner, registered.Update.Type, "Update rule type")
		assert.Equal(t, "TestWidget", registered.Update.Entity, "Update rule entity")
		assert.Equal(t, "UserID", registered.Update.Field, "Update rule field")

		assert.Equal(t, access.AdminOnly, registered.Delete.Type, "Delete rule type")
	}
}

// ---------------------------------------------------------------------------
// Quiz submission permissions (#283)
//
// The new POST /api/v1/scenario-sessions/:id/submit-quiz route must be
// registered with the same shape as /verify and /submit-flag:
//   - Layer 1: Casbin policy for role "member" + POST
//   - Layer 2: SelfScoped (controller verifies session ownership) — see
//             scenarios_layer2_audit_test.go for the registry assertion.
// ---------------------------------------------------------------------------

func TestSetupScenarioPermissions_SubmitQuizMemberPolicy(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	scenarioController.RegisterScenarioPermissions(mock)
	ps := collectPolicies(mock)

	assertPolicy(t, ps, "member", "/api/v1/scenario-sessions/:id/submit-quiz", "POST")
}

// ---------------------------------------------------------------------------
// Scenario vocabulary: reachable by a platform operator
// ---------------------------------------------------------------------------

// A platform operator holds `administrator` and not `member`, so a member-only
// policy shuts them out of the gateway entirely.
//
// This is the pairing that broke production: /scenarios/seed is an
// administrator route, and the vocabulary that a seeded scenario's scripts then
// read was member-only. The seed landed, the vocabulary was refused, and the
// scenario was left referencing names nothing defined — a world built from
// empty variables.
func TestSetupScenarioPermissions_OperatorCanWriteTheVocabulary(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	scenarioController.RegisterScenarioPermissions(mock)
	ps := collectPolicies(mock)

	// Whoever can seed a scenario must be able to write its vocabulary.
	assertPolicy(t, ps, "administrator", "/api/v1/scenarios/seed", "POST")

	operatorRoutes := []struct {
		path   string
		method string
	}{
		{"/api/v1/scenarios/:id/lexicon", "GET"},
		{"/api/v1/scenarios/:id/lexicon", "PUT"},
		{"/api/v1/scenarios/:id/translation-coverage", "GET"},
	}
	for _, r := range operatorRoutes {
		t.Run("administrator "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "administrator", r.path, r.method)
		})
		// The member grant stays: a trainer manages their own scenario's
		// vocabulary, and widening the gateway must not narrow that.
		t.Run("member "+r.method+" "+r.path, func(t *testing.T) {
			assertPolicy(t, ps, "member", r.path, r.method)
		})
	}
}

// A teacher reads their own scenario's health; the controller checks they may
// manage it. Operators keep the gateway too, as for translation coverage.
func TestSetupScenarioPermissions_ScenarioHealthForManagers(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	scenarioController.RegisterScenarioPermissions(mock)
	ps := collectPolicies(mock)

	assertPolicy(t, ps, "member", "/api/v1/scenarios/:id/health", "GET")
	assertPolicy(t, ps, "administrator", "/api/v1/scenarios/:id/health", "GET")
}

// A trainer checks whether a learner of theirs can launch a lab they manage;
// the controller checks both. Operators keep the gateway too.
func TestSetupScenarioPermissions_LaunchCheckForTrainers(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	scenarioController.RegisterScenarioPermissions(mock)
	ps := collectPolicies(mock)

	assertPolicy(t, ps, "member", "/api/v1/scenarios/:id/launch-check", "GET")
	assertPolicy(t, ps, "administrator", "/api/v1/scenarios/:id/launch-check", "GET")
}

// Authors read other scenarios' steps and copy them into their own; the
// controller checks visibility, authorship and the copy rule. Operators keep
// the gateway too.
func TestSetupScenarioPermissions_StepLibrary(t *testing.T) {
	mock := mocks.NewMockEnforcer()
	scenarioController.RegisterScenarioPermissions(mock)
	ps := collectPolicies(mock)

	for _, role := range []string{"member", "administrator"} {
		assertPolicy(t, ps, role, "/api/v1/scenarios/:id/steps/read-only", "GET")
		assertPolicy(t, ps, role, "/api/v1/scenarios/:id/steps/copy", "POST")
	}
}

// TestBrandingRoutes_ReadsArePublicAndWriteIsAdministratorOnly pins the
// branding declarations: the reads are public (login page, no Casbin row) and
// the write is AdminOnly on both layers.
func TestBrandingRoutes_ReadsArePublicAndWriteIsAdministratorOnly(t *testing.T) {
	access.RouteRegistry.Reset()
	defer access.RouteRegistry.Reset()
	mock := mocks.NewMockEnforcer()
	brandingRoutes.RegisterBrandingPermissions(mock)
	ps := collectPolicies(mock)

	assert.True(t, ps.has(access.RoleAdministrator, "/api/v1/branding", "PUT"))
	assert.False(t, ps.has(access.RoleMember, "/api/v1/branding", "PUT"))
	permission, found := access.RouteRegistry.Lookup("PUT", "/api/v1/branding")
	assert.True(t, found)
	assert.Equal(t, access.AdminOnly, permission.Access.Type)

	assert.Len(t, ps.policies, 1, "only the PUT may reach Casbin")
	for _, path := range []string{"/api/v1/branding", "/api/v1/branding/logo"} {
		permission, found := access.RouteRegistry.Lookup("GET", path)
		assert.True(t, found, path)
		assert.Equal(t, access.Public, permission.Access.Type, path)
		assert.True(t, permission.NoGateway, path)
	}
}
