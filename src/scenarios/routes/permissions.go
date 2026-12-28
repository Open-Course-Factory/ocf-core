package scenarioController

import (
	"log"
	"slices"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/interfaces"
)

// RegisterScenarioPermissions registers all Casbin policies for scenario routes.
// This includes session routes, teacher dashboard, group/org scenario management,
// project file routes, and admin-only scenario management routes.
func RegisterScenarioPermissions(enforcer interfaces.EnforcerInterface) {
	log.Println("=== Setting up scenario permissions (from routes package) ===")

	access.RegisterEnforced(enforcer, "Scenario Sessions", withGuestAccess(
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/my", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "List the authenticated user's scenario sessions",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/available", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "List scenarios available to the authenticated user",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/by-terminal/:terminalId", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Get session by terminal ID (controller verifies session.UserID == authenticated user)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/info", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Get session info (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/flags", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Get session flags (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/current-step", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Get current step of a session (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/step/:stepOrder", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Get a specific step of a session (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/verify", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Verify step completion (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/continue", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Move one's run past a released step gate (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/test-verify", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Test a candidate verify script on a preview session without changing it (must own the session; controller requires a preview and scenario management rights)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/submit-flag", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Submit a flag answer (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/submit-quiz", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Submit quiz answers for a scenario session step (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/steps/:stepOrder/hints/:level/reveal", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Reveal a hint for a step (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/abandon", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Abandon a session (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/machines/:name/ports/:port", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Cut or restore a cable of one's lab run, when the lab allows rewiring (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/reprovision-step", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Re-run the current step's setup script (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/skip-to-step", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Skip one's own run to a later step (must own the session; controller requires CanRunScenario)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/resume", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Resume a session: start its paused terminal, or rebuild its environment when the container is gone (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/continue-on-servers", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Move one's own run from the browser to the servers in the same attempt, keeping its progress (must own the session)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/:id/agent", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.EntityOwner, Entity: "ScenarioSession", Field: "UserID"},
			Description: "Connect the browser tab running one's own run's local machine (must own the session; controller refuses any other user, administrators included)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenario-sessions/launch", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Launch a scenario with auto-provisioned terminal",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/:id/preview", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Preview a scenario without group assignment (creator/org manager/admin)",
		},
	)...)
	registerGuestPolicies(enforcer)

	access.RegisterEnforced(enforcer, "Public Challenges",
		access.RoutePermission{Path: "/api/v1/public/challenges", Method: "GET", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "List the published challenges (no sign-in needed)"},
		access.RoutePermission{Path: "/api/v1/public/challenges/:number", Method: "GET", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Get a published challenge (no sign-in needed)"},
		access.RoutePermission{Path: "/api/v1/public/availability", Method: "GET", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Whether a visitor can start a challenge now (no sign-in needed)"},
		access.RoutePermission{Path: "/api/v1/public/challenges/:number/start", Method: "POST", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Start a challenge without an account; returns a guest token for that run only"},
		access.RoutePermission{Path: "/api/v1/public/challenges/:number/events", Method: "POST", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Count an anonymous event of a challenge's page: view, refusal, share or trainer link (no sign-in needed)"},
		access.RoutePermission{Path: "/api/v1/public/og", Method: "GET", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Open Graph tags of a public page, for the front's nginx"},
		access.RoutePermission{Path: "/api/v1/public/challenges/:number/result.png", Method: "GET", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Picture of a shared challenge result, for link previews; only for a result its run signed"},
		access.RoutePermission{Path: "/api/v1/public/challenges/:number/background.png", Method: "GET", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "A published challenge's theme picture, for its pages (no sign-in needed)"},
		access.RoutePermission{Path: "/api/v1/public/challenges/:number/card.png", Method: "GET", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Picture of a published challenge, for link previews when it has no picture of its own"},
		access.RoutePermission{Path: "/api/v1/public/challenge-subscribers", Method: "POST", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Sign up to the challenges' mailing list; mails a confirmation link (no sign-in needed)"},
		access.RoutePermission{Path: "/api/v1/public/challenge-subscribers/confirm", Method: "POST", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Confirm a mailing-list address with its mailed token (no sign-in needed)"},
		access.RoutePermission{Path: "/api/v1/public/challenge-subscribers/unsubscribe", Method: "POST", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "Delete a mailing-list address and its kept times with its mailed token (no sign-in needed)"},
		access.RoutePermission{Path: "/api/v1/public/challenge-subscribers/one-click", Method: "POST", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "A mail client's one-click unsubscribe (RFC 8058), the mailed token in the query (no sign-in needed)"},
		access.RoutePermission{Path: "/api/v1/public/challenge-subscribers/results", Method: "POST", NoGateway: true, Role: access.RoleMember, Access: access.AccessRule{Type: access.Public}, Description: "The times a mailing-list address kept, with its mailed token (no sign-in needed)"},
	)

	access.RegisterEnforced(enforcer, "Challenge Administration",
		access.RoutePermission{Path: "/api/v1/challenges/:id/background", Method: "PUT", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "Set a challenge's theme picture, a 1200x630 PNG (admin only)"},
		access.RoutePermission{Path: "/api/v1/challenges/mailing-status", Method: "GET", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "Whether the challenges' weekly mails can leave, and how often the mail job runs (admin only)"},
		access.RoutePermission{Path: "/api/v1/challenge-stats", Method: "GET", Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly}, Description: "Every public challenge's anonymous counts: views, refusals, starts, full, ready, finish, shares (admin only)"},
	)

	access.RegisterEnforced(enforcer, "Teacher Dashboard",
		access.RoutePermission{
			// Self-scoped rather than GroupRole: there is no :groupId to enforce on.
			// The handler derives the classes from the authenticated caller id, so
			// no client input can widen the scope.
			Path: "/api/v1/teacher/groups", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "List the classes the authenticated user owns or manages, with per-class aggregates",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/live-progress", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "View the merged per-learner live class view (presence + scenario position + results)",
		},
		access.RoutePermission{
			Path: "/api/v1/organizations/:id/participation-archives", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: "manager"},
			Description: "List an organization's archived participation reports",
		},
		access.RoutePermission{
			Path: "/api/v1/organizations/:id/participation-archives/:archiveId", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: "manager"},
			Description: "Read an archived participation report; each read is logged",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/participation-report", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "View a class's participation report over a period",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/assignments-progress", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "View per-scenario assignment progress for a group",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/results", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "View scenario results for a group",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/analytics", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "View scenario analytics for a group",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/sessions/:sessionId/detail", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "View detailed session info for a student",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/sessions/details", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Get session details for a group in bulk (CSV export)",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/sessions/:sessionId/commands", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "View terminal command history for a student's scenario session (proxies to tt-backend)",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/sessions/:sessionId/skip-to-step", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Move a learner's active scenario session forward to a later step",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/sessions/:sessionId/validate-step", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Pass a learner's current step by hand (not a quiz); the class's step gate still applies",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/bulk-start", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Bulk-start scenario sessions for group members",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/launch-check", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Check whether each learner of a class can launch a lab assigned to it",
		},
		access.RoutePermission{
			// Each learner's run is judged and paid on their own plan: the
			// dunning gate of a session-creation route is their launch's.
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/prepare", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Prepare a lab's runs for every learner of a class, a few at a time per server",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/prepare", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Follow each learner's preparation of a lab for a class",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/prepare", Method: "DELETE",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Cancel the preparations of a class's lab still waiting",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/reset-sessions", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Reset scenario sessions for group members",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/results/publish", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Release a class's exam grades on a scenario to its learners",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/results/publish", Method: "DELETE",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Withhold a class's exam grades on a scenario from its learners again",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/learning-paths", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Assign a learning path to a class: each of its labs, with the path's dates (manager+)",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/learning-paths/:pathId", Method: "PATCH",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Set a class's dates for one of its learning paths, on every lab of the path (manager+)",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/learning-paths/:pathId", Method: "DELETE",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Take a learning path off a class; its labs stay assigned on their own (manager+)",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/step-gate", Method: "PUT",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Lock a class's runs of a scenario at a step, or release them (null)",
		},
		access.RoutePermission{
			Path: "/api/v1/teacher/groups/:groupId/sessions/:sessionId/allow-retake", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Allow a learner of the class one more attempt at a submitted exam",
		},
	)

	access.RegisterEnforced(enforcer, "Scenario Management",
		// Group scenario routes
		access.RoutePermission{
			Path: "/api/v1/groups/:groupId/scenarios", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "List scenarios available to a group (manager+)",
		},
		access.RoutePermission{
			Path: "/api/v1/groups/:groupId/scenarios", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Create a blank scenario for a group (manager+, auto-assigns)",
		},
		access.RoutePermission{
			Path: "/api/v1/groups/:groupId/scenarios/upload", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Upload a scenario to a group",
		},
		access.RoutePermission{
			Path: "/api/v1/groups/:groupId/scenarios/import-json", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Import a scenario from JSON into a group",
		},
		access.RoutePermission{
			Path: "/api/v1/groups/:groupId/scenarios/:scenarioId/duplicate", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Copy a scenario the caller may see into the class's organisation and assign it to the class (manager+)",
		},
		access.RoutePermission{
			Path: "/api/v1/groups/:groupId/scenarios/:scenarioId/export", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.GroupRole, Param: "groupId", MinRole: "manager"},
			Description: "Export a scenario from a group",
		},
		// Organization scenario routes open at the rank that runs classes:
		// teachers write the labs their classes run. Replacing and deleting one
		// scenario stay with its author and the org's managers — the handlers
		// check CanManageScenario (CanRunScenario for export).
		access.RoutePermission{
			Path: "/api/v1/learning-path-labs", Method: "GET",
			Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly},
			Description: "List the labs an administrator may put on a public learning path: the public catalogue (admin only)",
		},
		access.RoutePermission{
			// The classroom rank is the role half of CanWriteLearningPathsIn,
			// which the handler asks whole, as creating a path does.
			Path: "/api/v1/organizations/:id/learning-path-labs", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: access.RoleMinimumForClassrooms},
			Description: "List the labs the caller may put on a learning path of an organization (who may create its paths)",
		},
		access.RoutePermission{
			Path: "/api/v1/organizations/:id/scenarios", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: access.RoleMinimumForClassrooms},
			Description: "List scenarios in an organization (teacher+)",
		},
		access.RoutePermission{
			Path: "/api/v1/organizations/:id/scenarios", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: access.RoleMinimumForClassrooms},
			Description: "Create a blank scenario in an organization (teacher+)",
		},
		access.RoutePermission{
			Path: "/api/v1/organizations/:id/scenarios/upload", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: access.RoleMinimumForClassrooms},
			Description: "Upload a scenario to an organization",
		},
		access.RoutePermission{
			Path: "/api/v1/organizations/:id/scenarios/import-json", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: access.RoleMinimumForClassrooms},
			Description: "Import a scenario from JSON into an organization",
		},
		access.RoutePermission{
			Path: "/api/v1/organizations/:id/scenarios/:scenarioId/export", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: access.RoleMinimumForClassrooms},
			Description: "Export a scenario from an organization (teacher+; controller verifies CanRunScenario)",
		},
		access.RoutePermission{
			Path: "/api/v1/organizations/:id/scenarios/:scenarioId", Method: "DELETE",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: access.RoleMinimumForClassrooms},
			Description: "Delete a scenario from an organization (teacher+; controller verifies CanManageScenario)",
		},
		access.RoutePermission{
			Path: "/api/v1/organizations/:id/scenarios/:scenarioId/duplicate", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Duplicate a scenario within an organization (controller verifies CanTeachInOrg on the organization, which counts class managers an OrgRole rank misses, and CanCopyScenarioInto on the source)",
		},
		// Admin scenario routes
		access.RoutePermission{
			Path: "/api/v1/scenarios/import", Method: "POST",
			Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly},
			Description: "Import scenarios (admin only)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/seed", Method: "POST",
			Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly},
			Description: "Seed default scenarios (admin only)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/upload", Method: "POST",
			Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly},
			Description: "Upload a scenario at platform level (admin only)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/:id/export", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Export a scenario at platform level (controller verifies CanRunScenario: creator, org manager, org teacher, or admin)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/export", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Bulk export scenarios at platform level (controller verifies CanRunScenario for every requested ID)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/import-json", Method: "POST",
			Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly},
			Description: "Import scenarios from JSON (admin only)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/:id/lexicon", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Read a scenario's world vocabulary (controller verifies CanManageScenario)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/:id/lexicon", Method: "PUT",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Replace a scenario's world vocabulary (controller verifies CanManageScenario)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/:id/launch-check", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Check whether a learner can launch a lab (controller verifies CanManageScenario and that the caller manages a class of the learner, or the lab's organization the learner is in)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/:id/translation-coverage", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Report translation coverage per locale (controller verifies CanManageScenario: creator, org manager, or admin)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/local-machine-apps", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.Public},
			Description: "List the apps a scenario may offer on a machine in the learner's browser (the same list for everyone)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/health", Method: "GET",
			Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly},
			Description: "Report what every scenario claims but cannot deliver (platform operators)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/:id/health", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Report what one scenario claims but cannot deliver (controller verifies CanManageScenario: creator, org manager, or admin)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/:id/steps/read-only", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Read a scenario's full steps without editing rights (controller verifies CanSeeScenario)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/:id/steps/copy", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Copy steps from other scenarios into this one (controller verifies CanManageScenario on the target and CanCopyScenarioInto on every source)",
		},
		access.RoutePermission{
			Path: "/api/v1/scenarios/:id/duplicate", Method: "POST",
			Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly},
			Description: "Duplicate a scenario at platform level (admin only)",
		},
		// Project file routes
		// This route is AdminOnly at Layer 2 and the handler self-enforces
		// isProjectFileAdmin; declaring Layer 1 as administrator makes Casbin deny
		// non-admins at the gateway too (defense-in-depth) and keeps the declaration
		// self-consistent with its access rule.
		access.RoutePermission{
			Path: "/api/v1/project-files/by-scenario/:scenarioId", Method: "GET",
			Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly},
			Description: "List project files for a scenario (admin only)",
		},
		access.RoutePermission{
			Path: "/api/v1/local-machines/mirror-access", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.Public},
			Description: "May a machine in a learner's browser use the Debian mirror (asked by the front's nginx; the handler checks the machine)",
		},
		access.RoutePermission{
			Path: "/api/v1/local-machines/boot-defaults", Method: "GET",
			Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly},
			Description: "Read how machines in learners' browsers boot unless their scenario says otherwise (platform operators)",
		},
		access.RoutePermission{
			Path: "/api/v1/local-machines/boot-defaults", Method: "PUT",
			Role: access.RoleAdministrator, Access: access.AccessRule{Type: access.AdminOnly},
			Description: "Set how machines in learners' browsers boot unless their scenario says otherwise (platform operators)",
		},
		access.RoutePermission{
			Path: "/api/v1/project-files/image/:scenarioId/*", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.Public},
			Description: "Get scenario image (the handler checks who may see the scenario)",
		},
	)

	// Machine templates. The handlers ask CanAuthorMachineTemplates (switch,
	// role, plan) through the template hooks, and the template reads through
	// CanReadMachineTemplate.
	access.RegisterEnforced(enforcer, "Machine Templates",
		access.RoutePermission{
			Path: "/api/v1/organizations/:id/machine-templates", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.OrgRole, Param: "id", MinRole: access.RoleMinimumForClassrooms},
			Description: "Create a machine template in an organization, or a copy of one (teacher+ whose plan allows templates)",
		},
		access.RoutePermission{
			Path: "/api/v1/machine-templates/:id/usage", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "List the labs running on a machine template (the handler checks the caller may read it)",
		},
		access.RoutePermission{
			Path: "/api/v1/machine-templates/:id/promote", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Move a lab's own machine template into the library (the handler checks the caller may manage it)",
		},
		access.RoutePermission{
			Path: "/api/v1/machine-templates/:id/history", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Read a machine template's change history (the handler checks the caller may manage it, as an edit does)",
		},
		access.RoutePermission{
			Path: "/api/v1/machine-templates/:id/builds", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Refresh a machine template's builds and read the setup script's output (the handler checks the caller may manage it)",
		},
		access.RoutePermission{
			Path: "/api/v1/machine-templates/:id/test-boot", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Start a terminal of a machine template on the caller's own plan (the handler checks the caller may author it)",
		},
		access.RoutePermission{
			Path: "/api/v1/machine-templates/:id/boots/:bootId", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Read how a test boot's or a template session's setup goes (the handler checks the caller started it or may author the template)",
		},
		access.RoutePermission{
			Path: "/api/v1/machine-templates/start-options", Method: "GET",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "What each machine template the caller may start would start as, and whether a start would be allowed (scoped to the caller by the handler)",
		},
		access.RoutePermission{
			Path: "/api/v1/machine-templates/:id/start-session", Method: "POST",
			Role: access.RoleMember, Access: access.AccessRule{Type: access.SelfScoped},
			Description: "Start a terminal session of a library machine template, as a composed session (the handler checks the template may run in the organization; the plan chain the budget)",
		},
	)

	log.Println("=== Scenario permissions setup completed ===")

	// A platform operator carries `administrator` and not `member` — that is what
	// the role is for, since every real user is a member instead. The gateway
	// matches on the role alone, so a member-only policy locks the operator out
	// of routes the product plainly expects them to use.
	//
	// That is not hypothetical: seeding a scenario is an administrator route,
	// writing the vocabulary those scenario's scripts then depend on was not, so
	// a seed succeeded, its vocabulary was refused, and the scenario was left
	// referencing names that nothing defined.
	//
	// Only the gateway is widened here. Layer 2 still runs the member rule these
	// routes declare above, and the controller still verifies CanManageScenario.
	for _, route := range []struct{ path, method string }{
		{"/api/v1/scenarios/:id/lexicon", "GET"},
		{"/api/v1/scenarios/:id/lexicon", "PUT"},
		{"/api/v1/scenarios/:id/translation-coverage", "GET"},
		{"/api/v1/scenarios/:id/launch-check", "GET"},
		{"/api/v1/scenarios/health", "GET"},
		{"/api/v1/scenarios/:id/health", "GET"},
		{"/api/v1/scenarios/:id/steps/read-only", "GET"},
		{"/api/v1/scenarios/:id/steps/copy", "POST"},
		{"/api/v1/organizations/:id/machine-templates", "POST"},
		{"/api/v1/machine-templates/:id/usage", "GET"},
		{"/api/v1/machine-templates/:id/builds", "GET"},
		{"/api/v1/machine-templates/:id/test-boot", "POST"},
		{"/api/v1/machine-templates/:id/boots/:bootId", "GET"},
		{"/api/v1/machine-templates/:id/promote", "POST"},
		{"/api/v1/machine-templates/:id/history", "GET"},
		{"/api/v1/machine-templates/:id/start-session", "POST"},
		{"/api/v1/machine-templates/start-options", "GET"},
	} {
		access.ReconcilePolicy(enforcer, access.RoleAdministrator, route.path, route.method)
	}
}

// GuestRoute is a route a guest token may call.
type GuestRoute struct{ Method, Path string }

// GuestRoutes are the ONLY routes a guest of a public challenge may call, each
// on its own run only (:id is the run its token names): Layer 2 refuses a
// guest everywhere else. Each one is also declared for members above, whose
// rule (the run's owner) holds for the guest too.
var GuestRoutes = []GuestRoute{
	{"GET", "/api/v1/scenario-sessions/:id/info"},
	{"GET", "/api/v1/scenario-sessions/:id/current-step"},
	{"GET", "/api/v1/scenario-sessions/:id/step/:stepOrder"},
	{"GET", "/api/v1/scenario-sessions/:id/flags"},
	{"POST", "/api/v1/scenario-sessions/:id/verify"},
	{"POST", "/api/v1/scenario-sessions/:id/continue"},
	{"POST", "/api/v1/scenario-sessions/:id/submit-quiz"},
	{"POST", "/api/v1/scenario-sessions/:id/submit-flag"},
	{"POST", "/api/v1/scenario-sessions/:id/steps/:stepOrder/hints/:level/reveal"},
	{"POST", "/api/v1/scenario-sessions/:id/abandon"},
	{"POST", "/api/v1/scenario-sessions/:id/reprovision-step"},
	{"GET", "/api/v1/scenario-sessions/:id/agent"},
}

// withGuestAccess marks the declarations of GuestRoutes AllowGuest.
func withGuestAccess(perms ...access.RoutePermission) []access.RoutePermission {
	for i := range perms {
		perms[i].AllowGuest = slices.Contains(GuestRoutes, GuestRoute{perms[i].Method, perms[i].Path})
	}
	return perms
}

// registerGuestPolicies gives the guest role its Layer 1 grant on GuestRoutes.
func registerGuestPolicies(enforcer interfaces.EnforcerInterface) {
	for _, route := range GuestRoutes {
		access.ReconcilePolicy(enforcer, casdoor.GuestRole, route.Path, route.Method)
	}
}
