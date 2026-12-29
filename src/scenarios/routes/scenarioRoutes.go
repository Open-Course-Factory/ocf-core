package scenarioController

import (
	"github.com/gin-gonic/gin"

	auth "soli/formations/src/auth"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	paymentMiddleware "soli/formations/src/payment/middleware"
	scenarioMiddleware "soli/formations/src/scenarios/middleware"
	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"gorm.io/gorm"
)

// ScenarioRoutes registers the custom (non-CRUD) scenario endpoints
func ScenarioRoutes(router *gin.RouterGroup, db *gorm.DB) {
	controller := NewScenarioController(db)
	launchController := NewScenarioLaunchController(db)
	// Preparations a restart left waiting move again without anyone looking.
	launchController.preparations.kick()
	progressController := NewScenarioProgressController(db)
	managementController := NewScenarioManagementController(db)
	middleware := auth.NewAuthMiddleware(db)

	// Scenario management routes (admin/trainer)
	scenarioRoutes := router.Group("/scenarios")
	scenarioRoutes.POST("/import", middleware.AuthManagement(), controller.ImportScenario)
	scenarioRoutes.POST("/seed", middleware.AuthManagement(), controller.SeedScenario)
	scenarioRoutes.POST("/upload", middleware.AuthManagement(), controller.UploadScenario)
	scenarioRoutes.GET("/:id/export", middleware.AuthManagement(), controller.ExportScenario)
	scenarioRoutes.POST("/export", middleware.AuthManagement(), controller.ExportScenarios)
	scenarioRoutes.POST("/import-json", middleware.AuthManagement(), controller.ImportJSON)
	scenarioRoutes.POST("/:id/duplicate", middleware.AuthManagement(), controller.DuplicateScenario)
	scenarioRoutes.POST("/:id/preview", middleware.AuthManagement(), launchController.PreviewScenario)
	scenarioRoutes.GET("/:id/translation-coverage", middleware.AuthManagement(), controller.GetTranslationCoverage)
	scenarioRoutes.GET("/:id/launch-check", middleware.AuthManagement(), launchController.LaunchCheck)
	// Catalogue-wide, so it sits beside the scenarios rather than under one of
	// them: the faults it reports are the kind nobody goes looking for on a
	// scenario they already believe is fine.
	scenarioRoutes.GET("/health", middleware.AuthManagement(), controller.GetScenarioHealth)
	scenarioRoutes.GET("/local-machine-apps", middleware.AuthManagement(), controller.GetLocalMachineApps)
	scenarioRoutes.GET("/:id/health", middleware.AuthManagement(), controller.GetOneScenarioHealth)
	scenarioRoutes.GET("/:id/lexicon", middleware.AuthManagement(), controller.GetLexicon)
	scenarioRoutes.PUT("/:id/lexicon", middleware.AuthManagement(), controller.ReplaceLexicon)
	scenarioRoutes.GET("/:id/steps/read-only", middleware.AuthManagement(), controller.GetReadOnlySteps)
	scenarioRoutes.POST("/:id/steps/copy", middleware.AuthManagement(), controller.CopySteps)

	// Session routes (students)
	rateLimiter := scenarioMiddleware.PerUserRateLimit()
	sessionRoutes := router.Group("/scenario-sessions")
	sessionRoutes.GET("/available", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true},
		[]gin.HandlerFunc{middleware.AuthManagement()},
		launchController.GetAvailableScenarios,
	)...)
	sessionRoutes.GET("/my", middleware.AuthManagement(), launchController.GetMySessions)
	sessionRoutes.GET("/by-terminal/:terminalId", middleware.AuthManagement(), controller.GetSessionByTerminal)
	sessionRoutes.GET("/:id/info", middleware.AuthManagement(), controller.GetSessionInfo)
	sessionRoutes.GET("/:id/flags", middleware.AuthManagement(), progressController.GetSessionFlags)
	sessionRoutes.GET("/:id/current-step", middleware.AuthManagement(), progressController.GetCurrentStep)
	sessionRoutes.GET("/:id/step/:stepOrder", middleware.AuthManagement(), progressController.GetStepByOrder)
	sessionRoutes.POST("/:id/verify", middleware.AuthManagement(), rateLimiter, progressController.VerifyStep)
	sessionRoutes.POST("/:id/continue", middleware.AuthManagement(), rateLimiter, progressController.ContinueAfterGate)
	sessionRoutes.POST("/:id/test-verify", middleware.AuthManagement(), rateLimiter, progressController.TestVerifyScript)
	sessionRoutes.POST("/:id/submit-flag", middleware.AuthManagement(), rateLimiter, progressController.SubmitFlag)
	sessionRoutes.POST("/:id/submit-quiz", middleware.AuthManagement(), rateLimiter, progressController.SubmitQuiz)
	sessionRoutes.POST("/:id/steps/:stepOrder/hints/:level/reveal", middleware.AuthManagement(), progressController.RevealHint)
	sessionRoutes.POST("/:id/abandon", middleware.AuthManagement(), progressController.AbandonSession)
	sessionRoutes.POST("/:id/reprovision-step", middleware.AuthManagement(), rateLimiter, progressController.ReprovisionStep)
	sessionRoutes.POST("/:id/machines/:name/ports/:port", middleware.AuthManagement(), rateLimiter, progressController.SetLabPort)
	sessionRoutes.POST("/:id/skip-to-step", middleware.AuthManagement(), rateLimiter, progressController.SkipToStep)
	// No plan chain: the plan is resolved in the handler for the run's own
	// organization, never the one the request claims.
	sessionRoutes.POST("/:id/resume", middleware.AuthManagement(), launchController.ResumeScenario)
	sessionRoutes.POST("/:id/continue-on-servers", middleware.AuthManagement(), launchController.ContinueOnServers)
	agentController := NewLocalAgentController(db, services.Agents(), terminalServices.NewTerminalTrainerService(db).DeleteSession)
	sessionRoutes.GET("/:id/agent", middleware.AuthManagement(), agentController.ConnectAgent)
	// Asked by the front's nginx, which has no learner token: the answer
	// depends on the machine alone.
	router.GET("/local-machines/mirror-access", agentController.MirrorAccess)
	bootController := NewLocalMachineBootController(db)
	router.GET("/local-machines/boot-defaults", middleware.AuthManagement(), bootController.GetBootDefaults)
	router.PUT("/local-machines/boot-defaults", middleware.AuthManagement(), bootController.PutBootDefaults)
	// Budget enforcement is performed inside LaunchScenario via
	// QuotaService.CheckBudget; no middleware-level slot counter is needed.
	//
	// Host RAM capacity is checked when StartComposedSession places the session,
	// because only then are the scenario's resolved size (scenario.InstanceType +
	// distribution MinSizeKey + launch-time fallback) and its host known.
	sessionRoutes.POST("/launch", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true, RequirePlan: true},
		[]gin.HandlerFunc{middleware.AuthManagement()},
		launchController.LaunchScenario,
	)...)

	// Public challenges: no AuthManagement, anyone may call them. A guest
	// token is refused here like everywhere outside GuestRoutes.
	challengeCtrl := newChallengeController(db, launchController)
	publicRoutes := router.Group("/public")
	publicRoutes.GET("/challenges", allowPublicSiteOrigins, challengeCtrl.ListChallenges)
	publicRoutes.GET("/challenges/:number", allowPublicSiteOrigins, middleware.IdentifyIfPresent(), challengeCtrl.GetChallenge)
	publicRoutes.GET("/availability", allowPublicSiteOrigins, challengeCtrl.GetAvailability)
	publicRoutes.POST("/challenges/:number/start", middleware.IdentifyIfPresent(), challengeCtrl.StartChallenge)
	publicRoutes.POST("/challenges/:number/events", allowPublicSiteOrigins, challengeCtrl.RecordEvent)
	publicRoutes.GET("/og", challengeCtrl.GetOpenGraph)
	publicRoutes.GET("/challenges/:number/result.png", challengeCtrl.GetResultCard)
	publicRoutes.GET("/challenges/:number/card.png", challengeCtrl.GetChallengeCard)
	publicRoutes.GET("/challenges/:number/background.png", challengeCtrl.GetChallengeBackground)
	router.GET("/challenge-stats", middleware.AuthManagement(), challengeCtrl.GetStats)
	router.PUT("/challenges/:id/background", middleware.AuthManagement(), challengeCtrl.PutChallengeBackground)
	router.GET("/challenges/mailing-status", middleware.AuthManagement(), challengeCtrl.GetMailingStatus)
	subscriberCtrl := newChallengeSubscriberController(db)
	publicRoutes.POST("/challenge-subscribers", allowPublicSiteOrigins, subscriberCtrl.Subscribe)
	publicRoutes.POST("/challenge-subscribers/confirm", allowPublicSiteOrigins, subscriberCtrl.ConfirmSubscriber)
	publicRoutes.POST("/challenge-subscribers/unsubscribe", allowPublicSiteOrigins, subscriberCtrl.UnsubscribeSubscriber)
	publicRoutes.POST("/challenge-subscribers/one-click", subscriberCtrl.OneClickUnsubscribe)
	publicRoutes.POST("/challenge-subscribers/results", allowPublicSiteOrigins, subscriberCtrl.ListSubscriberResults)

	// Group-level scenario import/export routes (teachers/group admins)
	groupScenarioRoutes := router.Group("/groups/:groupId/scenarios")
	groupScenarioRoutes.GET("", middleware.AuthManagement(), managementController.ListGroupAvailableScenarios)
	groupScenarioRoutes.POST("", middleware.AuthManagement(), managementController.GroupCreateScenario)
	groupScenarioRoutes.POST("/:scenarioId/duplicate", middleware.AuthManagement(), managementController.GroupDuplicateScenario)
	groupScenarioRoutes.GET("/:scenarioId/export", middleware.AuthManagement(), managementController.GroupExportScenario)
	groupScenarioRoutes.POST("/import-json", middleware.AuthManagement(), managementController.GroupImportJSON)
	groupScenarioRoutes.POST("/upload", middleware.AuthManagement(), managementController.GroupUploadScenario)

	// Organization-level scenario management routes (org managers)
	router.GET("/organizations/:id/learning-path-labs", middleware.AuthManagement(), managementController.OrgLearningPathLabs)
	router.GET("/learning-path-labs", middleware.AuthManagement(), managementController.PlatformLearningPathLabs)
	orgScenarioRoutes := router.Group("/organizations/:id/scenarios")
	orgScenarioRoutes.GET("", middleware.AuthManagement(), managementController.OrgListScenarios)
	orgScenarioRoutes.POST("", middleware.AuthManagement(), managementController.OrgCreateScenario)
	orgScenarioRoutes.POST("/import-json", middleware.AuthManagement(), managementController.OrgImportJSON)
	orgScenarioRoutes.POST("/upload", middleware.AuthManagement(), managementController.OrgUploadScenario)
	orgScenarioRoutes.GET("/:scenarioId/export", middleware.AuthManagement(), managementController.OrgExportScenario)
	orgScenarioRoutes.DELETE("/:scenarioId", middleware.AuthManagement(), managementController.OrgDeleteScenario)
	orgScenarioRoutes.POST("/:scenarioId/duplicate", middleware.AuthManagement(), managementController.OrgDuplicateScenario)

	// Machine templates: what the generic entity routes cannot say
	templateCtrl := NewMachineTemplateController(db)
	router.POST("/organizations/:id/machine-templates", middleware.AuthManagement(), templateCtrl.OrgCreate)
	router.GET("/machine-templates/:id/usage", middleware.AuthManagement(), templateCtrl.Usage)
	router.GET("/machine-templates/:id/builds", middleware.AuthManagement(), templateCtrl.Builds)
	router.POST("/machine-templates/:id/test-boot", middleware.AuthManagement(), launchController.TestBootMachineTemplate)
	router.GET("/machine-templates/:id/boots/:bootId", middleware.AuthManagement(), launchController.GetMachineTemplateBoot)
	router.POST("/machine-templates/:id/promote", middleware.AuthManagement(), templateCtrl.Promote)
	router.GET("/machine-templates/:id/history", middleware.AuthManagement(), templateCtrl.History)
	router.GET("/machine-templates/start-options", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true, RequirePlan: true},
		[]gin.HandlerFunc{middleware.AuthManagement()},
		launchController.MachineTemplateStartOptions,
	)...)
	router.POST("/machine-templates/:id/start-session", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true, RequirePlan: true},
		[]gin.HandlerFunc{middleware.AuthManagement()},
		launchController.StartMachineTemplateSession,
	)...)

	// ProjectFile custom routes
	projectFileCtrl := NewProjectFileController(db)
	projectFileRoutes := router.Group("/project-files")
	projectFileRoutes.GET("/by-scenario/:scenarioId", middleware.AuthManagement(), projectFileCtrl.GetByScenario)
	projectFileRoutes.GET("/image/:scenarioId/*relPath", middleware.AuthManagement(), projectFileCtrl.GetImage)

	// An organization's archived participation reports
	archiveCtrl := NewParticipationArchiveController(db)
	router.GET("/organizations/:id/participation-archives", middleware.AuthManagement(), archiveCtrl.List)
	router.GET("/organizations/:id/participation-archives/:archiveId", middleware.AuthManagement(), archiveCtrl.Get)

	// Teacher dashboard routes
	teacherCtrl := NewTeacherController(db)
	teacherRoutes := router.Group("/teacher")
	teacherRoutes.GET("/groups", middleware.AuthManagement(), teacherCtrl.GetMyGroups)
	teacherRoutes.GET("/groups/:groupId/live-progress", middleware.AuthManagement(), teacherCtrl.GetGroupLiveProgress)
	teacherRoutes.GET("/groups/:groupId/participation-report", middleware.AuthManagement(), teacherCtrl.GetParticipationReport)
	teacherRoutes.GET("/groups/:groupId/assignments-progress", middleware.AuthManagement(), teacherCtrl.GetGroupAssignmentsProgress)
	teacherRoutes.GET("/groups/:groupId/scenarios/:scenarioId/results", middleware.AuthManagement(), teacherCtrl.GetScenarioResults)
	teacherRoutes.GET("/groups/:groupId/scenarios/:scenarioId/analytics", middleware.AuthManagement(), teacherCtrl.GetScenarioAnalytics)
	teacherRoutes.GET("/groups/:groupId/sessions/:sessionId/detail", middleware.AuthManagement(), teacherCtrl.GetSessionDetail)
	teacherRoutes.POST("/groups/:groupId/sessions/details", middleware.AuthManagement(), teacherCtrl.GetSessionDetailsBulk)
	teacherRoutes.GET("/groups/:groupId/sessions/:sessionId/commands", middleware.AuthManagement(), teacherCtrl.GetSessionCommands)
	teacherRoutes.POST("/groups/:groupId/sessions/:sessionId/skip-to-step", middleware.AuthManagement(), teacherCtrl.SkipToStep)
	teacherRoutes.POST("/groups/:groupId/sessions/:sessionId/validate-step", middleware.AuthManagement(), teacherCtrl.ValidateStep)
	teacherRoutes.POST("/groups/:groupId/scenarios/:scenarioId/bulk-start", middleware.AuthManagement(), teacherCtrl.BulkStartScenario)
	teacherRoutes.GET("/groups/:groupId/scenarios/:scenarioId/launch-check", middleware.AuthManagement(), launchController.ClassLaunchCheck)
	teacherRoutes.POST("/groups/:groupId/scenarios/:scenarioId/prepare", middleware.AuthManagement(), launchController.PrepareClassLab)
	teacherRoutes.GET("/groups/:groupId/scenarios/:scenarioId/prepare", middleware.AuthManagement(), launchController.ClassLabPreparation)
	teacherRoutes.DELETE("/groups/:groupId/scenarios/:scenarioId/prepare", middleware.AuthManagement(), launchController.CancelClassLabPreparation)
	teacherRoutes.POST("/groups/:groupId/scenarios/:scenarioId/reset-sessions", middleware.AuthManagement(), teacherCtrl.ResetGroupScenarioSessions)
	teacherRoutes.POST("/groups/:groupId/scenarios/:scenarioId/results/publish", middleware.AuthManagement(), teacherCtrl.PublishScenarioResults)
	teacherRoutes.DELETE("/groups/:groupId/scenarios/:scenarioId/results/publish", middleware.AuthManagement(), teacherCtrl.UnpublishScenarioResults)
	teacherRoutes.PUT("/groups/:groupId/scenarios/:scenarioId/step-gate", middleware.AuthManagement(), teacherCtrl.SetStepGate)
	teacherRoutes.POST("/groups/:groupId/learning-paths", middleware.AuthManagement(), teacherCtrl.AssignLearningPath)
	teacherRoutes.PATCH("/groups/:groupId/learning-paths/:pathId", middleware.AuthManagement(), teacherCtrl.SetLearningPathDates)
	teacherRoutes.DELETE("/groups/:groupId/learning-paths/:pathId", middleware.AuthManagement(), teacherCtrl.DetachLearningPath)
	teacherRoutes.POST("/groups/:groupId/sessions/:sessionId/allow-retake", middleware.AuthManagement(), teacherCtrl.AllowRetake)
}
