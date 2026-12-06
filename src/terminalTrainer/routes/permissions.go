package terminalController

import (
	"log"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/interfaces"
)

// RegisterTerminalPermissions registers all Casbin policies for terminal routes.
func RegisterTerminalPermissions(enforcer interfaces.EnforcerInterface) {
	log.Println("=== Registering terminal module permissions ===")

	access.RegisterEnforced(enforcer, "Terminals",
		// Session management.
		//
		// user-sessions is self-scoped UNTIL a `group_id` query param is passed,
		// which widens it to that class-group's members for a manager+ of the group
		// (#464). GroupScopedSelf carries that conditional rule: the built-in
		// GroupRole cannot, because it reads a PATH parameter, and plain SelfScoped
		// would advertise a route that never reads another user's data. Its enforcer
		// (wired in TerminalRoutes) shares MayListGroupSessions with the handler.
		access.RoutePermission{Path: "/api/v1/terminals/user-sessions", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: GroupScopedSelf, Param: "group_id"}, Description: "List current user's terminal sessions, or a class-group's member sessions with ?group_id (manager+)"},
		access.RoutePermission{Path: "/api/v1/terminals/my-history", Method: "DELETE", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Delete all command history for current user"},
		access.RoutePermission{Path: "/api/v1/terminals/sync-all", Method: "POST", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Sync all terminal sessions for current user"},

		// Per-terminal operations.
		//
		// The URL parameter `:id` here is the tt-backend `session_id` (a
		// uniqueIndex on the Terminal model), NOT the Terminal row's primary
		// key. The controllers (`SyncSession`, `GetCommandHistory`, etc.)
		// look the row up via `WHERE session_id = ?` and then run an inline
		// ownership check (`hasTerminalAccess`).
		//
		// Layer 2's EntityOwner enforcer assumes `:id` is the primary key
		// (see GormEntityLoader.GetOwnerField — `WHERE id = ?`), so it
		// would 403 every legitimate caller because their `session_id`
		// never matches a row's `id`. Reclassify as SelfScoped — the
		// controllers retain authoritative ownership enforcement. Same
		// pattern as `/scenario-sessions/by-terminal/:terminalId` (#269).
		access.RoutePermission{Path: "/api/v1/terminals/:id/console", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Connect to terminal console via WebSocket (controller-enforced ownership)"},
		// POST /:id/stop migrated to a "stop" ActionConfig on the Terminal entity
		// registration (Layer 1 + Layer 2 now derived from that declaration).
		access.RoutePermission{Path: "/api/v1/terminals/:id/start", Method: "POST", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Resume a stopped terminal (controller-enforced ownership)"},
		access.RoutePermission{Path: "/api/v1/terminals/:id", Method: "DELETE", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Permanently delete a terminal session (controller-enforced ownership)"},
		access.RoutePermission{Path: "/api/v1/terminals/:id/sync", Method: "POST", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Sync terminal session state with backend (controller-enforced ownership)"},
		access.RoutePermission{Path: "/api/v1/terminals/:id/status", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Get terminal session status (controller-enforced ownership)"},
		access.RoutePermission{Path: "/api/v1/terminals/:id/history", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Get command history for a terminal session (controller-enforced ownership)"},
		access.RoutePermission{Path: "/api/v1/terminals/:id/history", Method: "DELETE", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Delete command history for a terminal session (controller-enforced ownership)"},

		// Exposed ports (opt-in public URL publication via Traefik). Same
		// SelfScoped-with-controller-enforcement pattern as the other
		// `:id`-scoped routes above: `:id` is the tt-backend session_id, and
		// RequireTerminalAccess (mounted in the route chain) is the real
		// ownership gate.
		access.RoutePermission{Path: "/api/v1/terminals/:id/exposed-ports", Method: "POST", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Publish a session port to a public URL (controller-enforced ownership + plan gate)"},
		access.RoutePermission{Path: "/api/v1/terminals/:id/exposed-ports", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "List a session's exposed ports (controller-enforced ownership)"},
		access.RoutePermission{Path: "/api/v1/terminals/:id/exposed-ports/:portId", Method: "DELETE", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Stop exposing a session port (controller-enforced ownership)"},
		access.RoutePermission{Path: "/api/v1/terminals/admin/exposed-ports", Method: "GET", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "List every active exposed port across users (abuse handling)"},
		access.RoutePermission{Path: "/api/v1/terminals/admin/exposed-ports/:portId", Method: "DELETE", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "Stop any exposed port, whoever owns it (abuse handling)"},

		// Access status (self-scoped - checks own access level)
		access.RoutePermission{Path: "/api/v1/terminals/:id/access-status", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Check current user's access level for a terminal"},

		// Public configuration routes
		access.RoutePermission{Path: "/api/v1/terminals/consent-status", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Get consent policy status for command recording"},
		access.RoutePermission{Path: "/api/v1/terminals/metrics", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Get terminal server metrics"},
		access.RoutePermission{Path: "/api/v1/terminals/backends", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "List available terminal backends"},
		access.RoutePermission{Path: "/api/v1/terminals/distributions", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "List available distributions"},
		access.RoutePermission{Path: "/api/v1/terminals/sizes", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "List available machine sizes catalog (for scenario editing UI)"},
		access.RoutePermission{Path: "/api/v1/terminals/session-options", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Get session composition options for a distribution"},
		access.RoutePermission{Path: "/api/v1/terminals/start-composed-session", Method: "POST", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Start a composed terminal session"},
		access.RoutePermission{Path: "/api/v1/terminals/capacity-check", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Check whether a session of the given size can be launched right now"},
		// My usage snapshot — read-only personal-or-org view powering the
		// dashboard "Utilisation Actuelle" panel. Layer 2 OrgRole enforcement
		// for ?organization_id is handled by the InjectOrgContext middleware
		// in the route chain (same pattern as session-options).
		access.RoutePermission{Path: "/api/v1/terminals/my-usage", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Get current user's live terminal usage snapshot (plan limits + used CPU/RAM + active sessions)"},

		// Admin routes
		access.RoutePermission{Path: "/api/v1/terminals/backends/:backendId/set-default", Method: "PATCH", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "Set the default terminal backend"},
		access.RoutePermission{Path: "/api/v1/terminals/admin/distribution-catalog", Method: "GET", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "List every distribution with its launcher visibility"},
		access.RoutePermission{Path: "/api/v1/terminals/admin/distribution-catalog", Method: "PUT", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "Set which distributions the launcher offers"},
		access.RoutePermission{Path: "/api/v1/terminals/catalog-sizes", Method: "GET", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "List full catalog of resource sizes (admin scenario editing)"},
		access.RoutePermission{Path: "/api/v1/terminals/catalog-features", Method: "GET", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "List full catalog of features (admin scenario editing)"},
		access.RoutePermission{Path: "/api/v1/terminals/enums/status", Method: "GET", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "Get enum cache status for diagnostics"},
		access.RoutePermission{Path: "/api/v1/terminals/enums/refresh", Method: "POST", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "Refresh enum caches from backend"},

		// Group terminal routes
		access.RoutePermission{Path: "/api/v1/class-groups/:id/bulk-create-terminals", Method: "POST", Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "id", MinRole: "manager"}, Description: "Bulk create terminals for all group members"},
		access.RoutePermission{Path: "/api/v1/class-groups/:id/command-history", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "id", MinRole: "manager"}, Description: "Get command history for all group members"},
		access.RoutePermission{Path: "/api/v1/class-groups/:id/command-history-stats", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "id", MinRole: "manager"}, Description: "Get command history statistics for a group"},

		// Supervision (#425): group-scoped active session listing (Layer 2 GroupRole
		// manager+). The supervise WS broker is SelfScoped — the controller derives
		// the learner's group from the session record and enforces manager+ itself
		// (HasSupervisionAccess), so no path :id maps to a group here.
		access.RoutePermission{Path: "/api/v1/class-groups/:id/terminal-sessions", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "id", MinRole: "manager"}, Description: "List a class-group's active terminal sessions for supervision (manager+)"},
		// Trainer controls on class participants (#580): manager+ of the class.
		access.RoutePermission{Path: "/api/v1/class-groups/:id/participant-controls", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "id", MinRole: "manager"}, Description: "List a class's participants with their session blocks and sessions (manager+)"},
		access.RoutePermission{Path: "/api/v1/class-groups/:id/participants/:userId/stop-sessions", Method: "POST", Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "id", MinRole: "manager"}, Description: "Stop a participant's sessions in the class (manager+)"},
		access.RoutePermission{Path: "/api/v1/class-groups/:id/participants/:userId/network", Method: "PUT", Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "id", MinRole: "manager"}, Description: "Cut or restore a participant's internet access in the class (manager+)"},
		access.RoutePermission{Path: "/api/v1/class-groups/:id/participants/:userId/session-block", Method: "PUT", Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "id", MinRole: "manager"}, Description: "Block or unblock a participant's session starts in the class (manager+)"},
		access.RoutePermission{Path: "/api/v1/terminals/:id/supervise", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Supervise a learner's terminal via WebSocket (controller-enforced group manager+ + plan gate)"},

		// Organization terminal routes
		access.RoutePermission{Path: "/api/v1/organizations/:id/terminal-sessions", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: "member"}, Description: "List terminal sessions for an organization"},
		access.RoutePermission{Path: "/api/v1/organizations/:id/terminal-usage", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: "manager"}, Description: "Get org-wide active terminal usage for managers/owners"},
		access.RoutePermission{Path: "/api/v1/organizations/:id/disk-quota", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: access.RoleMinimumForClassrooms}, Description: "Get the organization's extra-disk quota and what its runs hold (teachers and above)"},
		access.RoutePermission{Path: "/api/v1/organizations/:id/usage-export", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: "manager"}, Description: "Export org terminal usage as CSV for a billing window (managers/owners only)"},

		// Incus UI proxy — split into per-method entries because the Layer2
		// registry Lookup does exact-match on method+path; a regex-style
		// "(GET|POST|PUT|PATCH|DELETE)" method never matches concrete requests
		// and would silently bypass the declared rule.
		//
		// The registry path MUST match gin's ctx.FullPath() for the
		// `.Any("/:backendId/*path")` route (".../:backendId/*path"), otherwise
		// Lookup misses and the rule is dead. CasbinPath overrides ONLY the
		// Layer 1 policy path back to ".../:backendId/*": AuthManagement matches
		// that against the concrete request URL via keyMatch2, which treats "/*"
		// as a wildcard but "/*path" as a literal suffix (the bug MR B fixed).
		// The rule delegates to IsUserAuthorizedForBackend via IncusBackendAccess
		// rather than OrgRole, because backendId is a backend id, not an org UUID.
		access.RoutePermission{Path: "/api/v1/incus-ui/:backendId/*path", CasbinPath: "/api/v1/incus-ui/:backendId/*", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: IncusBackendAccess, Param: "backendId"}, Description: "Proxy requests to Incus UI for a backend"},
		access.RoutePermission{Path: "/api/v1/incus-ui/:backendId/*path", CasbinPath: "/api/v1/incus-ui/:backendId/*", Method: "POST", Role: access.RoleMember, Access: access.AccessRule{Type: IncusBackendAccess, Param: "backendId"}, Description: "Proxy requests to Incus UI for a backend"},
		access.RoutePermission{Path: "/api/v1/incus-ui/:backendId/*path", CasbinPath: "/api/v1/incus-ui/:backendId/*", Method: "PUT", Role: access.RoleMember, Access: access.AccessRule{Type: IncusBackendAccess, Param: "backendId"}, Description: "Proxy requests to Incus UI for a backend"},
		access.RoutePermission{Path: "/api/v1/incus-ui/:backendId/*path", CasbinPath: "/api/v1/incus-ui/:backendId/*", Method: "PATCH", Role: access.RoleMember, Access: access.AccessRule{Type: IncusBackendAccess, Param: "backendId"}, Description: "Proxy requests to Incus UI for a backend"},
		access.RoutePermission{Path: "/api/v1/incus-ui/:backendId/*path", CasbinPath: "/api/v1/incus-ui/:backendId/*", Method: "DELETE", Role: access.RoleMember, Access: access.AccessRule{Type: IncusBackendAccess, Param: "backendId"}, Description: "Proxy requests to Incus UI for a backend"},

		// User terminal keys
		access.RoutePermission{Path: "/api/v1/user-terminal-keys/regenerate", Method: "POST", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Regenerate terminal authentication key"},
		access.RoutePermission{Path: "/api/v1/user-terminal-keys/my-key", Method: "GET", Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped}, Description: "Get current user's terminal authentication key"},

		// Relays of machines in learners' browsers.
		access.RoutePermission{Path: "/api/v1/local-machine-relays/public-key", Method: "GET", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "Get the public key local machine relays verify their tokens with (platform operators)"},
		access.RoutePermission{Path: "/api/v1/local-machine-relays/:id/key", Method: "POST", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "Give a relay a new key and revoke the old one (platform operators)"},
		access.RoutePermission{Path: "/api/v1/local-machine-relays/logs", Method: "POST", Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "A relay pushes its connection logs (no user token: the handler checks the relay's X-Relay-Key)"},
	)

	log.Println("=== Terminal module permissions registered ===")
}
