package scenarioHooks

import (
	"log"
	"slices"

	"soli/formations/src/entityManagement/hooks"
	ttServices "soli/formations/src/terminalTrainer/services"

	"gorm.io/gorm"
)

// InitScenarioHooks registers all scenario-related hooks
func InitScenarioHooks(db *gorm.DB) {
	log.Println("Initializing scenario hooks...")

	// Hook for verifying group ownership before creating/deleting scenario assignments
	authorizationHook := NewScenarioAssignmentAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(authorizationHook); err != nil {
		log.Printf("Failed to register scenario assignment authorization hook: %v", err)
	} else {
		log.Println("Scenario assignment authorization hook registered")
	}

	if err := hooks.GlobalHookRegistry.RegisterHook(NewScenarioTagsHook(db)); err != nil {
		log.Printf("Failed to register scenario tags hook: %v", err)
	}

	// Hook for gating scenario PATCH/DELETE on manageable scenarios
	archivedHook := NewScenarioAssignmentArchivedHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(archivedHook); err != nil {
		log.Printf("Failed to register scenario assignment archived hook: %v", err)
	} else {
		log.Println("Scenario assignment archived hook registered")
	}

	backendHook := NewScenarioAssignmentBackendHook(db, ttServices.NewTerminalTrainerService(db).BackendPolicyFor)
	if err := hooks.GlobalHookRegistry.RegisterHook(backendHook); err != nil {
		log.Printf("Failed to register scenario assignment backend hook: %v", err)
	} else {
		log.Println("Scenario assignment backend hook registered")
	}

	courseHook := NewScenarioAssignmentCourseHook()
	if err := hooks.GlobalHookRegistry.RegisterHook(courseHook); err != nil {
		log.Printf("Failed to register scenario assignment course hook: %v", err)
	} else {
		log.Println("Scenario assignment course hook registered")
	}

	scenarioAuthHook := NewScenarioAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(scenarioAuthHook); err != nil {
		log.Printf("Failed to register scenario authorization hook: %v", err)
	} else {
		log.Println("Scenario authorization hook registered")
	}

	scenarioDeleteCleanupHook := NewScenarioDeleteCleanupHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(scenarioDeleteCleanupHook); err != nil {
		log.Printf("Failed to register scenario delete cleanup hook: %v", err)
	} else {
		log.Println("Scenario delete cleanup hook registered")
	}

	// Hook for verifying parent-scenario authorship before creating/updating/deleting steps
	scenarioArchiveAuthHook := NewScenarioArchiveAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(scenarioArchiveAuthHook); err != nil {
		log.Printf("Failed to register scenario archive authorization hook: %v", err)
	} else {
		log.Println("Scenario archive authorization hook registered")
	}

	stepAuthorizationHook := NewScenarioStepAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(stepAuthorizationHook); err != nil {
		log.Printf("Failed to register scenario step authorization hook: %v", err)
	} else {
		log.Println("Scenario step authorization hook registered")
	}

	if err := hooks.GlobalHookRegistry.RegisterHook(NewScenarioStepMachineHook(db)); err != nil {
		log.Printf("Failed to register scenario step machine hook: %v", err)
	}

	stepFlagHook := NewScenarioStepFlagHook()
	if err := hooks.GlobalHookRegistry.RegisterHook(stepFlagHook); err != nil {
		log.Printf("Failed to register scenario step flag hook: %v", err)
	} else {
		log.Println("Scenario step flag hook registered")
	}

	examLockHook := NewScenarioSessionExamLockHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(examLockHook); err != nil {
		log.Printf("Failed to register scenario session exam lock hook: %v", err)
	} else {
		log.Println("Scenario session exam lock hook registered")
	}

	quizScoringHook := NewScenarioStepQuizScoringHook()
	if err := hooks.GlobalHookRegistry.RegisterHook(quizScoringHook); err != nil {
		log.Printf("Failed to register scenario step quiz scoring hook: %v", err)
	} else {
		log.Println("Scenario step quiz scoring hook registered")
	}

	machineHook := NewScenarioMachineHook()
	if err := hooks.GlobalHookRegistry.RegisterHook(machineHook); err != nil {
		log.Printf("Failed to register scenario machine hook: %v", err)
	} else {
		log.Println("Scenario machine hook registered")
	}

	machineTemplateHook := NewScenarioMachineTemplateHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(machineTemplateHook); err != nil {
		log.Printf("Failed to register scenario machine template hook: %v", err)
	} else {
		log.Println("Scenario machine template hook registered")
	}

	for _, hook := range slices.Concat(NewMachineTemplateHooks(db), []hooks.Hook{NewScenarioImageRecipeHook(db)}, NewMachineTemplateCategoryHooks(db), NewLabTagHooks(db), NewLearningPathHooks(db), NewLearningPathFollowHooks(db), []hooks.Hook{NewPathAssignmentDatesHook()}) {
		if err := hooks.GlobalHookRegistry.RegisterHook(hook); err != nil {
			log.Printf("Failed to register %s hook: %v", hook.GetName(), err)
		}
	}

	// Lab machines, switches and cables are Member-writable: every write goes
	// through these.
	for _, hook := range NewLabTopologyHooks(db) {
		if err := hooks.GlobalHookRegistry.RegisterHook(hook); err != nil {
			log.Printf("Failed to register %s hook: %v", hook.GetName(), err)
		}
	}

	hintSyncHook := NewScenarioStepHintSyncHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(hintSyncHook); err != nil {
		log.Printf("Failed to register scenario step hint sync hook: %v", err)
	} else {
		log.Println("Scenario step hint sync hook registered")
	}

	// Translations are Member-writable, so every write operation on them needs
	// an authorization hook. Without one the entity is not weakly protected but
	// unprotected, and any learner could rewrite another trainer's content.
	translationAuthHook := NewScenarioStepTranslationAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(translationAuthHook); err != nil {
		log.Printf("Failed to register scenario step translation authorization hook: %v", err)
	} else {
		log.Println("Scenario step translation authorization hook registered")
	}

	scenarioTranslationAuthHook := NewScenarioTranslationAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(scenarioTranslationAuthHook); err != nil {
		log.Printf("Failed to register scenario translation authorization hook: %v", err)
	} else {
		log.Println("Scenario translation authorization hook registered")
	}

	// Hook stamping which version of a step each translation was written
	// against. Registered before the question hook only for readability; the
	// registry orders by priority, not by registration order.
	translationStampHook := NewScenarioStepTranslationStampHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(translationStampHook); err != nil {
		log.Printf("Failed to register scenario step translation stamp hook: %v", err)
	} else {
		log.Println("Scenario step translation stamp hook registered")
	}

	// Hook for verifying parent-scenario authorship before creating/updating/deleting step questions
	stepQuestionAuthorizationHook := NewScenarioStepQuestionAuthorizationHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(stepQuestionAuthorizationHook); err != nil {
		log.Printf("Failed to register scenario step question authorization hook: %v", err)
	} else {
		log.Println("Scenario step question authorization hook registered")
	}

	challengeScenarioHook := NewChallengeScenarioHook(db)
	if err := hooks.GlobalHookRegistry.RegisterHook(challengeScenarioHook); err != nil {
		log.Printf("Failed to register challenge scenario hook: %v", err)
	} else {
		log.Println("Challenge scenario hook registered")
	}

	log.Println("Scenario hooks initialization complete")
}
