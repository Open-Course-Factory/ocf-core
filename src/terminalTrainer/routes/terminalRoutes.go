package terminalController

import (
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"

	auth "soli/formations/src/auth"
	access "soli/formations/src/auth/access"
	configRepositories "soli/formations/src/configuration/repositories"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	paymentMiddleware "soli/formations/src/payment/middleware"
	terminalMiddleware "soli/formations/src/terminalTrainer/middleware"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"gorm.io/gorm"
)

func TerminalRoutes(router *gin.RouterGroup, db *gorm.DB) {
	terminalController := NewTerminalController(db)
	middleware := auth.NewAuthMiddleware(db)
	terminalService := terminalServices.NewTerminalTrainerService(db)
	terminalAccessMiddleware := terminalMiddleware.NewTerminalAccessMiddleware(db)

	// Layer 2 backstop for the group-widened session listing (#464): share the
	// handler's predicate so the declarative rule and GetUserSessions enforce the
	// same policy. With no group id in the query the route stays self-scoped and
	// the handler filters by userId itself, as SelfScoped routes always have.
	access.RegisterAccessEnforcer(GroupScopedSelf, func(ctx *gin.Context, rule access.AccessRule, userID string, roles []string) bool {
		groupID := ctx.Query(rule.Param)
		if groupID == "" {
			return true
		}
		if _, allowed := MayListGroupSessions(db, groupID, userID, access.IsAdmin(roles)); allowed {
			return true
		}
		ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error":  "Access denied",
			"detail": GroupManagerRefusal(db, groupID, userID),
		})
		return false
	})

	routes := router.Group("/terminals")

	// Console access requires terminal ownership (Layer 2 security check)
	routes.GET("/:id/console", middleware.AuthManagement(), terminalAccessMiddleware.RequireTerminalAccess(), terminalController.ConnectConsole)

	// Exposed ports: opt-in publication of a session port to a public URL via
	// Traefik. Mounted only when the operator has configured EXPOSE_DOMAIN +
	// TRAEFIK_PROVIDER_SECRET — see services.IsExposedPortsFeatureEnabled and
	// the plan doc's "disabled by default" contract. Without this, the
	// feature is entirely absent (404) rather than merely plan-gated.
	if terminalServices.IsExposedPortsFeatureEnabled() {
		routes.POST("/:id/exposed-ports", middleware.AuthManagement(), terminalAccessMiddleware.RequireTerminalAccess(), terminalController.CreateExposedPort)
		routes.GET("/:id/exposed-ports", middleware.AuthManagement(), terminalAccessMiddleware.RequireTerminalAccess(), terminalController.ListExposedPorts)
		routes.DELETE("/:id/exposed-ports/:portId", middleware.AuthManagement(), terminalAccessMiddleware.RequireTerminalAccess(), terminalController.DeleteExposedPort)
		// Platform admins see and can kill any exposure — the abuse handle.
		routes.GET("/admin/exposed-ports", middleware.AuthManagement(), terminalController.AdminListExposedPorts)
		routes.DELETE("/admin/exposed-ports/:portId", middleware.AuthManagement(), terminalController.AdminDeleteExposedPort)
	}

	// Supervision (#425): observe a learner's terminal + broker take-hand. The
	// controller derives the learner's group server-side and enforces manager+
	// (HasSupervisionAccess) plus the plan feature — hence AuthManagement only.
	routes.GET("/:id/supervise", middleware.AuthManagement(), terminalController.SuperviseSession)

	// Bulk operations for groups
	groupRoutes := router.Group("/class-groups")
	// Use effective plan middlewares for bulk creation validation.
	groupRoutes.POST("/:id/bulk-create-terminals", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{RequirePlan: true},
		[]gin.HandlerFunc{middleware.AuthManagement()},
		terminalController.BulkCreateTerminalsForGroup,
	)...)
	groupRoutes.GET("/:id/command-history", middleware.AuthManagement(), terminalController.GetGroupCommandHistory)
	groupRoutes.GET("/:id/command-history-stats", middleware.AuthManagement(), terminalController.GetGroupCommandHistoryStats)
	// Supervision (#425): a group's active member terminal sessions (manager+).
	groupRoutes.GET("/:id/terminal-sessions", middleware.AuthManagement(), terminalController.GetGroupTerminalSessions)
	// Trainer controls on class participants (#580): manager+ of the class,
	// enforced by Layer 2 and again by the handlers. Not plan-gated.
	groupRoutes.GET("/:id/participant-controls", middleware.AuthManagement(), terminalController.GetParticipantControls)
	groupRoutes.POST("/:id/participants/:userId/stop-sessions", middleware.AuthManagement(), terminalController.StopParticipantSessions)
	groupRoutes.PUT("/:id/participants/:userId/network", middleware.AuthManagement(), terminalController.SetParticipantNetwork)
	groupRoutes.PUT("/:id/participants/:userId/session-block", middleware.AuthManagement(), terminalController.SetParticipantSessionBlock)

	// Stop session (POST /:id/stop) is mounted declaratively as a "stop"
	// ActionConfig on the Terminal entity registration (its ownership gate is the
	// RequireTerminalAccess middleware carried in the action's Middlewares).
	//
	// Resume a stopped session. A stopped machine holds no CPU/RAM and is
	// not charged to the budget, so resuming charges it again: the handler
	// passes the resolved plan to StartSession, which runs the creation
	// path's transactional budget gate and answers its 403 when the session
	// no longer fits.
	//
	// What stays here:
	//   - RequireTerminalAccessAllowStopped: Layer 2 ownership.
	//   - InjectOrgContext / InjectEffectivePlan / RequirePlan: the plan the
	//     resume is charged against; the plan-validity gate still applies.
	//
	// Host RAM is checked by the handler, on the session's own host and at
	// its own size.
	routes.POST("/:id/start", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true, RequirePlan: true},
		[]gin.HandlerFunc{middleware.AuthManagement(), terminalAccessMiddleware.RequireTerminalAccessAllowStopped()},
		terminalController.StartSession,
	)...)
	// Permanently delete a session — ownership enforced via Layer 2,
	// StateStopped allowed.
	routes.DELETE("/:id", middleware.AuthManagement(), terminalAccessMiddleware.RequireTerminalAccessAllowStopped(), terminalController.DeleteSession)
	routes.GET("/user-sessions", middleware.AuthManagement(), terminalController.GetUserSessions)

	// Sync routes (Layer 2 security checks)
	routes.POST("/:id/sync", middleware.AuthManagement(), terminalAccessMiddleware.RequireTerminalAccess(), terminalController.SyncSession)
	routes.POST("/sync-all", middleware.AuthManagement(), terminalController.SyncAllSessions) // No terminal ID, no Layer 2 check
	routes.GET("/:id/status", middleware.AuthManagement(), terminalAccessMiddleware.RequireTerminalAccess(), terminalController.GetSessionStatus)
	routes.GET("/:id/access-status", middleware.AuthManagement(), terminalController.GetAccessStatus)

	// Command history routes (no terminal access middleware - handlers verify access internally,
	// and history must remain accessible for expired/stopped sessions)
	routes.DELETE("/my-history", middleware.AuthManagement(), terminalController.DeleteAllUserHistory)
	routes.GET("/:id/history", middleware.AuthManagement(), terminalController.GetSessionHistory)
	routes.DELETE("/:id/history", middleware.AuthManagement(), terminalController.DeleteSessionHistory)

	// Consent status (checks org/group-level consent policy)
	routes.GET("/consent-status", middleware.AuthManagement(), terminalController.GetConsentStatus)

	// Configuration (no terminal-specific access needed)
	routes.GET("/metrics", middleware.AuthManagement(), terminalController.GetServerMetrics)
	routes.GET("/backends", middleware.AuthManagement(), terminalController.GetBackends)
	routes.PATCH("/backends/:backendId/set-default", middleware.AuthManagement(), terminalController.SetDefaultBackend)

	// Enum service endpoints (admin only - for debugging and diagnostics)
	routes.GET("/enums/status", middleware.AuthManagement(), terminalController.GetEnumStatus)
	routes.POST("/enums/refresh", middleware.AuthManagement(), terminalController.RefreshEnums)

	// Composed session routes (Phase 4)
	routes.GET("/distributions", middleware.AuthManagement(), terminalController.GetDistributions)
	routes.GET("/sizes", middleware.AuthManagement(), terminalController.GetSizes)
	routes.GET("/admin/distribution-catalog", middleware.AuthManagement(), terminalController.GetDistributionCatalog)
	routes.PUT("/admin/distribution-catalog", middleware.AuthManagement(), terminalController.UpdateDistributionCatalog)
	routes.GET("/catalog-sizes", middleware.AuthManagement(), terminalController.GetCatalogSizes)
	routes.GET("/catalog-features", middleware.AuthManagement(), terminalController.GetCatalogFeatures)
	routes.GET("/session-options", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true, RequirePlan: true},
		[]gin.HandlerFunc{middleware.AuthManagement()},
		terminalController.GetSessionOptions,
	)...)
	// Budget enforcement (CPU/RAM cap from MaxCPU/MaxMemoryMB) is performed
	// inside StartComposedSession via QuotaService.CheckBudget; no
	// middleware-level slot counter is needed. Host RAM is checked there too,
	// on the host the session is placed on.
	routes.POST("/start-composed-session", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true, RequirePlan: true},
		[]gin.HandlerFunc{middleware.AuthManagement()},
		terminalController.StartComposedSession,
	)...)
	// Capacity check: same plan-resolution chain as start-composed-session;
	// this endpoint IS the check.
	routes.GET("/capacity-check", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true, RequirePlan: true},
		[]gin.HandlerFunc{middleware.AuthManagement()},
		terminalController.CapacityCheck,
	)...)
	// My usage snapshot — read-only personal-or-org view used by the dashboard
	// "Utilisation Actuelle" panel. Same middleware chain as session-options:
	// InjectOrgContext lets the handler read ?organization_id from context;
	// InjectEffectivePlan + RequirePlan ensure an active plan resolves before
	// the handler runs.
	routes.GET("/my-usage", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true, RequirePlan: true},
		[]gin.HandlerFunc{middleware.AuthManagement()},
		terminalController.MyTerminalUsage,
	)...)

	// Organization terminal sessions (for trainers/managers)
	orgRoutes := router.Group("/organizations")
	orgRoutes.GET("/:id/terminal-sessions", middleware.AuthManagement(), terminalController.GetOrganizationTerminalSessions)
	orgRoutes.GET("/:id/terminal-usage", middleware.AuthManagement(), terminalController.GetOrgTerminalUsage)
	orgRoutes.GET("/:id/disk-quota", middleware.AuthManagement(), terminalController.GetOrgDiskQuota)
	orgRoutes.GET("/:id/usage-export", middleware.AuthManagement(), terminalController.GetOrgUsageExport)

	// Incus UI reverse proxy (admin + org owner/manager only)
	// The cookie-to-header middleware extracts the JWT from the incus_token
	// cookie (set by the frontend iframe loader) and injects it as an
	// Authorization header so the standard auth middleware can validate it.
	// Build set of protected backends (admin-only for Incus UI proxy).
	// Includes the system default backend (from tt-backend) + any listed in incus_ui_protected_backends.
	protectedBackends := make(map[string]bool)
	// Get system default backend from tt-backend (single source of truth)
	if backends, err := terminalService.GetBackends(); err == nil {
		for _, b := range backends {
			if b.IsDefault {
				protectedBackends[b.ID] = true
				break
			}
		}
	}
	featureRepo := configRepositories.NewFeatureRepository(db)
	if f, err := featureRepo.GetFeatureByKey("incus_ui_protected_backends"); err == nil && f.Value != "" {
		for id := range strings.SplitSeq(f.Value, ",") {
			if id = strings.TrimSpace(id); id != "" {
				protectedBackends[id] = true
			}
		}
	}
	incusUIController := NewIncusUIController(db, os.Getenv("TERMINAL_TRAINER_URL"), protectedBackends, os.Getenv("TERMINAL_TRAINER_ADMIN_KEY"))

	// Layer 2 backstop for the Incus UI proxy: share the handler's predicate so
	// the declarative rule and ProxyIncusUI enforce the same policy (admin bypass
	// lives inside IsUserAuthorizedForBackend).
	access.RegisterAccessEnforcer(IncusBackendAccess, func(ctx *gin.Context, rule access.AccessRule, userID string, roles []string) bool {
		backendID := ctx.Param(rule.Param)
		if incusUIController.IsUserAuthorizedForBackend(userID, roles, backendID) {
			return true
		}
		ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error":  "Access denied",
			"detail": "You are not authorized to access this backend",
		})
		return false
	})

	incusUIRoutes := router.Group("/incus-ui")
	incusUIRoutes.Any("/:backendId/*path", incusCookieAuth(), middleware.AuthManagement(), incusUIController.ProxyIncusUI)
}

func UserTerminalKeyRoutes(router *gin.RouterGroup, db *gorm.DB) {
	userTerminalKeyController := NewUserTerminalKeyController(db)
	middleware := auth.NewAuthMiddleware(db)

	routes := router.Group("/user-terminal-keys")

	// Routes spécialisées
	routes.POST("/regenerate", middleware.AuthManagement(), userTerminalKeyController.RegenerateKey)
	routes.GET("/my-key", middleware.AuthManagement(), userTerminalKeyController.GetMyKey)
}
