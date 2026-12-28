package scenarioController

import (
	"fmt"
	"log/slog"
	"net/http"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/errors"
	"soli/formations/src/entityManagement/hooks"
	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"
	appUtils "soli/formations/src/utils"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// scenarioManagementController handles the group-scoped and org-scoped scenario
// management endpoints: creating, uploading, importing, exporting, listing,
// deleting, and duplicating scenarios under a group or an organization. It
// embeds scenarioControllerBase to reach the shared db handle and helpers
// (canManageScenarioByID, rejectIfArchived). Platform-wide scenario CRUD and session-read
// handlers remain on scenarioController.
type scenarioManagementController struct {
	scenarioControllerBase
	deleteTerminal services.TerminalDeleteFunc
}

// NewScenarioManagementController creates a management controller with its
// service dependencies wired to the given database handle.
func NewScenarioManagementController(db *gorm.DB) *scenarioManagementController {
	return &scenarioManagementController{
		scenarioControllerBase: newScenarioControllerBase(db),
		deleteTerminal:         terminalServices.NewTerminalTrainerService(db).DeleteSession,
	}
}

// GroupExportScenario godoc
// @Summary Export a group scenario
// @Description Export a scenario assigned to a group as JSON or KillerCoda archive
// @Tags scenarios
// @Produce json
// @Produce application/zip
// @Param groupId path string true "Group ID"
// @Param scenarioId path string true "Scenario ID"
// @Param format query string false "Export format: json (default) or killerkoda"
// @Success 200 {object} dto.SeedScenarioInput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /groups/{groupId}/scenarios/{scenarioId}/export [get]
// @Security BearerAuth
func (sc *scenarioManagementController) GroupExportScenario(ctx *gin.Context) {
	groupID, err := uuid.Parse(ctx.Param("groupId"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid group ID")
		return
	}

	scenarioID, err := uuid.Parse(ctx.Param("scenarioId"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return
	}

	// Verify scenario is assigned to the group
	var assignment models.ScenarioAssignment
	if err := sc.db.Where("scenario_id = ? AND group_id = ? AND is_active = true",
		scenarioID, groupID).First(&assignment).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Scenario not assigned to this group")
		return
	}

	// Same rule as every other export (defense in depth behind Layer 2's
	// GroupRole gate): the assignment says the scenario is here, not that the
	// caller may take it away.
	if _, allowed, err := sc.canRunScenarioByID(ctx, scenarioID); err != nil || !allowed {
		if err != nil {
			slog.Error("failed to check scenario management access", "err", err)
		}
		errors.Respond(ctx, http.StatusForbidden, "You do not have permission to export this scenario")
		return
	}

	sc.writeScenarioExport(ctx, scenarioID)
}

// GroupImportJSON godoc
// @Summary Import a scenario into a group from JSON
// @Description Create or update a scenario from JSON and assign it to a group
// @Tags scenarios
// @Accept json
// @Produce json
// @Param groupId path string true "Group ID"
// @Param body body dto.SeedScenarioInput true "Scenario data"
// @Success 201 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 413 {object} errors.APIError
// @Failure 422 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /groups/{groupId}/scenarios/import-json [post]
// @Security BearerAuth
func (sc *scenarioManagementController) GroupImportJSON(ctx *gin.Context) {
	group, ok := sc.loadImportTargetGroup(ctx)
	if !ok {
		return
	}

	sc.importScenarioJSON(ctx, group.OrganizationID, &group.ID)
}

// loadImportTargetGroup loads the class a group-level import targets and
// answers the request itself when it cannot be used. A legacy class with no
// organization is refused: importing with a nil org makes the by-name upsert
// platform-wide, so a class manager could overwrite a platform scenario.
func (sc *scenarioManagementController) loadImportTargetGroup(ctx *gin.Context) (*groupModels.ClassGroup, bool) {
	groupID, err := uuid.Parse(ctx.Param("groupId"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid group ID")
		return nil, false
	}

	var group groupModels.ClassGroup
	if err := sc.db.First(&group, "id = ?", groupID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Group not found")
		return nil, false
	}

	if group.OrganizationID == nil {
		errors.Respond(ctx, http.StatusUnprocessableEntity, "This class belongs to no organization; scenarios cannot be imported into it")
		return nil, false
	}
	return &group, true
}

// GroupUploadScenario godoc
// @Summary Upload a scenario archive for a group
// @Description Upload a .zip or .tar.gz archive containing a KillerCoda-compatible scenario and assign it to a group
// @Tags scenarios
// @Accept multipart/form-data
// @Produce json
// @Param groupId path string true "Group ID"
// @Param file formData file true "Scenario archive (.zip, .tar.gz, or .tgz)"
// @Success 200 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 422 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /groups/{groupId}/scenarios/upload [post]
// @Security BearerAuth
func (sc *scenarioManagementController) GroupUploadScenario(ctx *gin.Context) {
	group, ok := sc.loadImportTargetGroup(ctx)
	if !ok {
		return
	}

	sc.importUploadedArchive(ctx, group.OrganizationID, &group.ID)
}

// OrgListScenarios godoc
// @Summary List organization scenarios
// @Description List all scenarios belonging to an organization
// @Tags scenarios
// @Produce json
// @Param id path string true "Organization ID"
// @Success 200 {array} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Router /organizations/{id}/scenarios [get]
// @Security BearerAuth
func (sc *scenarioManagementController) OrgListScenarios(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}

	// In-handler check (defense in depth — do not rely solely on Layer 2's
	// OrgRole gate). Admins bypass; everyone else must teach in this org.
	userID := ctx.GetString("userId")
	userRoles, _ := ctx.Get("userRoles")
	roles, _ := userRoles.([]string)
	if !access.IsAdmin(roles) {
		teaches, err := scenarioHooks.CanTeachInOrg(sc.db, orgID, userID)
		if err != nil || !teaches {
			errors.Respond(ctx, http.StatusForbidden, "Access denied")
			return
		}
	}

	var scenarios []models.Scenario
	if err := services.LabTopologyPreload(sc.db).Where("organization_id = ?", orgID).Preload("Steps").Find(&scenarios).Error; err != nil {
		slog.Error("failed to list org scenarios", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to list scenarios")
		return
	}

	manageable, err := sc.scenarioVerdicts(ctx, scenarios, scenarioHooks.CanManageScenarios)
	if err != nil {
		slog.Error("failed to check scenario management access", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to list scenarios")
		return
	}
	runnable, err := sc.scenarioVerdicts(ctx, scenarios, scenarioHooks.CanRunScenarios)
	if err != nil {
		slog.Error("failed to check scenario run access", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to list scenarios")
		return
	}
	output := make([]dto.ScenarioOutput, 0, len(scenarios))
	for i := range scenarios {
		out, err := scenarioRegistration.ScenarioToOutput(&scenarios[i])
		if err != nil {
			slog.Error("cannot render scenario", "scenario_id", scenarios[i].ID, "err", err)
			errors.Respond(ctx, http.StatusInternalServerError, "Failed to list scenarios")
			return
		}
		out.CanManage, out.CanRun = manageable[scenarios[i].ID], runnable[scenarios[i].ID]
		output = append(output, out)
	}
	if err := sc.fillTags(ctx, output); err != nil {
		slog.Error("cannot draw the scenarios' tags", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to list scenarios")
		return
	}
	ctx.JSON(http.StatusOK, output)
}

// OrgImportJSON godoc
// @Summary Import a scenario into an organization from JSON
// @Description Create or update a scenario from JSON and assign it to an organization
// @Tags scenarios
// @Accept json
// @Produce json
// @Param id path string true "Organization ID"
// @Param body body dto.SeedScenarioInput true "Scenario data"
// @Success 201 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /organizations/{id}/scenarios/import-json [post]
// @Security BearerAuth
func (sc *scenarioManagementController) OrgImportJSON(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}

	sc.importScenarioJSON(ctx, &orgID, nil)
}

// OrgCreateScenario creates a blank scenario inside an organization.
//
// Org managers can't POST to the platform-wide /scenarios endpoint
// (admin-only). They use this org-scoped variant; organization_id is
// taken from the path so the body cannot retarget another org.
//
// @Summary Create a scenario in an organization
// @Description Org-scoped scenario creation for managers/owners. organization_id comes from the path.
// @Tags scenarios
// @Accept json
// @Produce json
// @Param id path string true "Organization ID"
// @Param input body dto.CreateScenarioInput true "Scenario fields (organization_id is overridden by the path)"
// @Success 201 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /organizations/{id}/scenarios [post]
// @Security BearerAuth
func (sc *scenarioManagementController) OrgCreateScenario(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}

	var input dto.CreateScenarioInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	// Path is the source of truth for org scoping — never trust the body.
	input.OrganizationID = &orgID

	userID := ctx.GetString("userId")

	if !sc.mayWriteLabsIn(ctx, input.OrganizationID) {
		return
	}
	scenario := scenarioRegistration.ScenarioFromCreateInput(input)
	scenario.CreatedByID = userID
	if err := runScenarioBeforeCreateHooks(ctx, scenario); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	if err := sc.db.Create(scenario).Error; err != nil {
		slog.Error("failed to create org scenario", "err", err, "org_id", orgID)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to create scenario")
		return
	}

	sc.respondScenario(ctx, http.StatusCreated, scenario)
}

// runScenarioBeforeCreateHooks runs the checks the generic POST /scenarios
// runs before storing a scenario, so a create route of its own cannot skip them.
func runScenarioBeforeCreateHooks(ctx *gin.Context, scenario *models.Scenario) error {
	return hooks.GlobalHookRegistry.ExecuteHooks(&hooks.HookContext{
		EntityName: "Scenario",
		HookType:   hooks.BeforeCreate,
		NewEntity:  scenario,
		UserID:     ctx.GetString("userId"),
		UserRoles:  ctx.GetStringSlice("userRoles"),
		Context:    ctx.Request.Context(),
	})
}

// GroupCreateScenario creates a blank scenario inside a group's organization
// and auto-assigns it to the group.
//
// Group managers (typically teachers) can't POST to the platform-wide
// /scenarios endpoint and may not have org-manager role on the parent org.
// This endpoint mirrors OrgCreateScenario but takes a groupId path param,
// derives the organization_id from the group record, and additionally
// creates a ScenarioAssignment so the new scenario is immediately visible
// to the group (mirrors the auto-assignment block from GroupImportJSON).
//
// @Summary Create a scenario in a group
// @Description Group-scoped scenario creation for managers/owners. organization_id is derived from the group; auto-creates a group ScenarioAssignment.
// @Tags scenarios
// @Accept json
// @Produce json
// @Param groupId path string true "Group ID"
// @Param input body dto.CreateScenarioInput true "Scenario fields (organization_id is overridden by the group's org)"
// @Success 201 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /groups/{groupId}/scenarios [post]
// @Security BearerAuth
func (sc *scenarioManagementController) GroupCreateScenario(ctx *gin.Context) {
	groupID, err := uuid.Parse(ctx.Param("groupId"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid group ID")
		return
	}

	var input dto.CreateScenarioInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	// Look up the group to derive the organization scope.
	var group groupModels.ClassGroup
	if err := sc.db.First(&group, "id = ?", groupID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Group not found")
		return
	}

	// Path-derived org — never trust the body.
	input.OrganizationID = group.OrganizationID

	userID := ctx.GetString("userId")

	if !sc.mayWriteLabsIn(ctx, input.OrganizationID) {
		return
	}
	scenario := scenarioRegistration.ScenarioFromCreateInput(input)
	scenario.CreatedByID = userID
	if err := runScenarioBeforeCreateHooks(ctx, scenario); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	if err := sc.db.Create(scenario).Error; err != nil {
		slog.Error("failed to create group scenario", "err", err, "group_id", groupID)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to create scenario")
		return
	}

	// Auto-create a ScenarioAssignment so the new scenario is immediately
	// visible to the group (mirrors GroupImportJSON's behaviour).
	assignment := models.ScenarioAssignment{
		ScenarioID:  scenario.ID,
		GroupID:     &groupID,
		Scope:       "group",
		CreatedByID: userID,
		IsActive:    true,
	}
	if err := sc.db.Create(&assignment).Error; err != nil {
		slog.Error("failed to create scenario assignment for group", "err", err, "group_id", groupID, "scenario_id", scenario.ID)
		// Don't fail the whole request — the scenario was already created.
	}

	sc.respondScenario(ctx, http.StatusCreated, scenario)
}

// GroupDuplicateScenario godoc
// @Summary Copy a scenario for a class
// @Description Deep-copy a scenario the caller may see (their organisation's, or a public catalogue one) into the class's organisation and assign it to the class
// @Tags scenarios
// @Produce json
// @Param groupId path string true "Group ID"
// @Param scenarioId path string true "Source Scenario ID"
// @Success 201 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /groups/{groupId}/scenarios/{scenarioId}/duplicate [post]
// @Security BearerAuth
func (sc *scenarioManagementController) GroupDuplicateScenario(ctx *gin.Context) {
	groupID, err := uuid.Parse(ctx.Param("groupId"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid group ID")
		return
	}
	scenarioID, err := uuid.Parse(ctx.Param("scenarioId"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return
	}

	var group groupModels.ClassGroup
	if err := sc.db.First(&group, "id = ?", groupID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Group not found")
		return
	}

	userID := ctx.GetString("userId")

	// The copy lives where the class lives (path-derived org, like GroupCreateScenario).
	if !sc.mayCopyScenarioInto(ctx, scenarioID, group.OrganizationID) {
		return
	}
	newScenario, err := sc.duplicateService.DuplicateScenario(scenarioID, userID, ctx.GetStringSlice("userRoles"), group.OrganizationID)
	if respondNetworkRefused(ctx, err) {
		return
	}
	if err != nil {
		slog.Error("failed to duplicate scenario for group", "err", err, "group_id", groupID)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to duplicate scenario")
		return
	}

	assignment := models.ScenarioAssignment{
		ScenarioID:  newScenario.ID,
		GroupID:     &groupID,
		Scope:       "group",
		CreatedByID: userID,
		IsActive:    true,
	}
	if err := sc.db.Create(&assignment).Error; err != nil {
		slog.Error("failed to assign duplicated scenario to group", "err", err, "group_id", groupID, "scenario_id", newScenario.ID)
		// The copy exists; the teacher can still assign it by hand.
	}

	sc.respondScenario(ctx, http.StatusCreated, newScenario)
}

// OrgUploadScenario godoc
// @Summary Upload a scenario archive for an organization
// @Description Upload a .zip or .tar.gz archive containing a KillerCoda-compatible scenario for an organization
// @Tags scenarios
// @Accept multipart/form-data
// @Produce json
// @Param id path string true "Organization ID"
// @Param file formData file true "Scenario archive (.zip, .tar.gz, or .tgz)"
// @Success 200 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /organizations/{id}/scenarios/upload [post]
// @Security BearerAuth
func (sc *scenarioManagementController) OrgUploadScenario(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}

	sc.importUploadedArchive(ctx, &orgID, nil)
}

// OrgExportScenario godoc
// @Summary Export an organization scenario
// @Description Export a scenario belonging to an organization as JSON or KillerCoda archive
// @Tags scenarios
// @Produce json
// @Produce application/zip
// @Param id path string true "Organization ID"
// @Param scenarioId path string true "Scenario ID"
// @Param format query string false "Export format: json (default) or killerkoda"
// @Success 200 {object} dto.SeedScenarioInput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /organizations/{id}/scenarios/{scenarioId}/export [get]
// @Security BearerAuth
func (sc *scenarioManagementController) OrgExportScenario(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}

	scenarioID, err := uuid.Parse(ctx.Param("scenarioId"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return
	}

	if _, ok := sc.orgScenarioIf(ctx, orgID, scenarioID, sc.canRunScenarioByID, "export"); !ok {
		return
	}

	sc.writeScenarioExport(ctx, scenarioID)
}

// OrgDeleteScenario godoc
// @Summary Delete an organization scenario
// @Description Delete a scenario belonging to an organization and clean up its assignments
// @Tags scenarios
// @Param id path string true "Organization ID"
// @Param scenarioId path string true "Scenario ID"
// @Success 200 {object} gin.H
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Router /organizations/{id}/scenarios/{scenarioId} [delete]
// @Security BearerAuth
func (sc *scenarioManagementController) OrgDeleteScenario(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}

	scenarioID, err := uuid.Parse(ctx.Param("scenarioId"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return
	}

	scenario, ok := sc.orgScenarioIf(ctx, orgID, scenarioID, sc.canManageScenarioByID, "delete")
	if !ok {
		return
	}

	// Delete in a transaction: abandon active sessions, delete assignments, then scenario
	var abandoned []models.ScenarioSession
	if err := sc.db.Transaction(func(tx *gorm.DB) error {
		var err error
		if abandoned, err = services.CleanUpDeletedScenario(tx, scenarioID); err != nil {
			return err
		}
		if err := tx.Delete(scenario).Error; err != nil {
			return fmt.Errorf("delete scenario: %w", err)
		}
		return nil
	}); err != nil {
		slog.Error("failed to delete scenario", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to delete scenario")
		return
	}
	services.ReleaseTerminals(sc.db, sc.deleteTerminal, abandoned)

	ctx.JSON(http.StatusOK, gin.H{"message": "Scenario deleted successfully"})
}

// ListGroupAvailableScenarios godoc
// @Summary List scenarios available for a group
// @Description List all scenarios available to a group, including org-level and group-level assignments
// @Tags scenarios
// @Produce json
// @Param groupId path string true "Group ID"
// @Success 200 {array} gin.H
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Router /groups/{groupId}/scenarios [get]
// @Security BearerAuth
func (sc *scenarioManagementController) ListGroupAvailableScenarios(ctx *gin.Context) {
	groupID, err := uuid.Parse(ctx.Param("groupId"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid group ID")
		return
	}

	// Get the group to find its organization ID
	var group groupModels.ClassGroup
	if err := sc.db.First(&group, "id = ?", groupID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Group not found")
		return
	}

	// Collect scenarios with their source info
	type scenarioWithSource struct {
		Scenario models.Scenario
		Source   string
	}

	scenarioMap := make(map[uuid.UUID]*scenarioWithSource)

	// 1. Org-level scenarios: all scenarios belonging to the group's organization
	// These are available for assignment whether or not they have a ScenarioAssignment
	if group.OrganizationID != nil {
		var orgScenarios []models.Scenario
		if err := sc.db.Scopes(models.NotArchived).
			Where("organization_id = ?", group.OrganizationID).
			Preload("Steps").Preload("Machines.MachineTemplate").
			Find(&orgScenarios).Error; err != nil {
			slog.Error("failed to fetch org scenarios", "err", err)
			errors.Respond(ctx, http.StatusInternalServerError, "Failed to fetch scenarios")
			return
		}
		for _, s := range orgScenarios {
			scenarioMap[s.ID] = &scenarioWithSource{
				Scenario: s,
				Source:   "org",
			}
		}
	}

	// 2. Group-level scenarios (via ScenarioAssignment with scope="group")
	var groupAssignments []models.ScenarioAssignment
	if err := sc.db.Where("group_id = ? AND scope = ? AND is_active = true",
		groupID, "group").
		Preload("Scenario", models.NotArchived).Preload("Scenario.Steps").Preload("Scenario.Machines.MachineTemplate").
		Find(&groupAssignments).Error; err != nil {
		slog.Error("failed to fetch group scenario assignments", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to fetch scenarios")
		return
	}
	for _, a := range groupAssignments {
		if a.Scenario.ID != uuid.Nil {
			// Group assignment takes precedence over org assignment
			scenarioMap[a.Scenario.ID] = &scenarioWithSource{
				Scenario: a.Scenario,
				Source:   "group",
			}
		}
	}

	// 3. Public catalogue: offered to every class, unless the scenario already
	// reached the picker as org-owned or assigned — those sources take precedence
	var publicScenarios []models.Scenario
	if err := sc.db.Scopes(models.PublicCatalogue).
		Preload("Steps").Preload("Machines.MachineTemplate").
		Find(&publicScenarios).Error; err != nil {
		slog.Error("failed to fetch public scenarios", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to fetch scenarios")
		return
	}
	for _, s := range publicScenarios {
		if _, listed := scenarioMap[s.ID]; !listed {
			scenarioMap[s.ID] = &scenarioWithSource{
				Scenario: s,
				Source:   "public",
			}
		}
	}

	tags, err := services.LoadLabTagIndex(sc.db)
	if err != nil {
		slog.Error("cannot read the lab tags", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to fetch scenarios")
		return
	}
	locale := appUtils.RequestLocale(ctx)

	// Build output with source field
	output := make([]gin.H, 0, len(scenarioMap))
	for _, sw := range scenarioMap {
		scenarioOutput, err := scenarioRegistration.ScenarioToOutput(&sw.Scenario)
		if err != nil {
			slog.Error("cannot render scenario", "scenario_id", sw.Scenario.ID, "err", err)
			errors.Respond(ctx, http.StatusInternalServerError, "Failed to fetch scenarios")
			return
		}
		output = append(output, gin.H{
			"id":              scenarioOutput.ID,
			"name":            scenarioOutput.Name,
			"title":           scenarioOutput.Title,
			"description":     scenarioOutput.Description,
			"difficulty":      scenarioOutput.Difficulty,
			"tags":            tags.Refs(sw.Scenario.TagKeys, locale),
			"estimated_time_minutes": scenarioOutput.EstimatedTimeMinutes,
			"instance_type":   scenarioOutput.InstanceType,
			"os_type":         scenarioOutput.OsType,
			"source_type":     scenarioOutput.SourceType,
			"created_by_id":   scenarioOutput.CreatedByID,
			"organization_id": scenarioOutput.OrganizationID,
			"created_at":      scenarioOutput.CreatedAt,
			"updated_at":      scenarioOutput.UpdatedAt,
			"steps":           scenarioOutput.Steps,
			"source":          sw.Source,
		})
	}

	ctx.JSON(http.StatusOK, output)
}

// OrgDuplicateScenario godoc
// @Summary Duplicate an organization scenario
// @Description Create a deep copy of an organization scenario, or of a public catalogue scenario, into the organization
// @Tags scenarios
// @Produce json
// @Param id path string true "Organization ID"
// @Param scenarioId path string true "Source Scenario ID"
// @Success 201 {object} dto.ScenarioOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 500 {object} errors.APIError
// @Router /organizations/{id}/scenarios/{scenarioId}/duplicate [post]
// @Security BearerAuth
func (sc *scenarioManagementController) OrgDuplicateScenario(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}

	scenarioID, err := uuid.Parse(ctx.Param("scenarioId"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid scenario ID")
		return
	}

	if !sc.mayTeachInOrg(ctx, orgID) {
		return
	}
	// The source is the organisation's own scenario or a platform one the
	// caller can see — an org may copy the seeded catalogue to adapt it.
	if !sc.mayCopyScenarioInto(ctx, scenarioID, &orgID) {
		return
	}

	userID := ctx.GetString("userId")

	newScenario, err := sc.duplicateService.DuplicateScenario(scenarioID, userID, ctx.GetStringSlice("userRoles"), &orgID)
	if respondNetworkRefused(ctx, err) {
		return
	}
	if err != nil {
		slog.Error("failed to duplicate org scenario", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to duplicate scenario")
		return
	}

	sc.respondScenario(ctx, http.StatusCreated, newScenario)
}

// orgScenarioIf loads a scenario of the organization and checks it against
// allowed (canRunScenarioByID or canManageScenarioByID): the org routes open
// at the teacher rank, so the scenario-level rule is the handler's to apply.
// It answers the request itself when it returns false.
func (sc *scenarioManagementController) orgScenarioIf(ctx *gin.Context, orgID, scenarioID uuid.UUID, allowed func(*gin.Context, uuid.UUID) (*models.Scenario, bool, error), action string) (*models.Scenario, bool) {
	scenario, ok, err := allowed(ctx, scenarioID)
	if err != nil || scenario.OrganizationID == nil || *scenario.OrganizationID != orgID {
		if err != nil && err != gorm.ErrRecordNotFound {
			slog.Error("failed to check scenario access", "err", err)
		}
		errors.Respond(ctx, http.StatusNotFound, "Scenario not found in this organization")
		return nil, false
	}
	if !ok {
		sc.respondManageRefused(ctx, scenario, "You do not have permission to "+action+" this scenario")
		return nil, false
	}
	return scenario, true
}

// OrgLearningPathLabs godoc
// @Summary List the labs a trainer may put on a learning path
// @Description The labs the caller may put on a path of the organization (scenarioHooks.AssignablePathLabs): its own live labs and the public catalogue, those the caller may assign. Saving a path checks the same list. For those who may create the organization's paths: who teach there with a plan that runs classrooms.
// @Tags learning-paths
// @Produce json
// @Param id path string true "Organization ID"
// @Success 200 {array} dto.LearningPathLabOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Router /organizations/{id}/learning-path-labs [get]
// @Security BearerAuth
func (sc *scenarioManagementController) OrgLearningPathLabs(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	if !sc.mayWritePathsIn(ctx, orgID) {
		return
	}
	sc.respondPathLabs(ctx, models.LabSource{OrganizationID: orgID})
}

// mayWritePathsIn applies CanWriteLearningPathsIn, the rule creating a path
// checks, to the caller, platform admins excepted. It answers the request
// itself when it returns false.
func (sc *scenarioManagementController) mayWritePathsIn(ctx *gin.Context, orgID uuid.UUID) bool {
	if access.IsAdmin(ctx.GetStringSlice("userRoles")) {
		return true
	}
	writes, err := scenarioHooks.CanWriteLearningPathsIn(sc.db, ctx.GetString("userId"), orgID)
	if err != nil {
		slog.Error("failed to check whether the caller writes the organization's learning paths", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check whether you may write this organization's learning paths")
		return false
	}
	if !writes {
		errors.Respond(ctx, http.StatusForbidden, "You may not write this organization's learning paths")
		return false
	}
	return true
}

// PlatformLearningPathLabs godoc
// @Summary List the labs an administrator may put on a public learning path
// @Description The public catalogue's live labs (scenarioHooks.AssignablePathLabs), which saving a public path checks. Administrators only.
// @Tags learning-paths
// @Produce json
// @Success 200 {array} dto.LearningPathLabOutput
// @Failure 403 {object} errors.APIError
// @Router /learning-path-labs [get]
// @Security BearerAuth
func (sc *scenarioManagementController) PlatformLearningPathLabs(ctx *gin.Context) {
	sc.respondPathLabs(ctx, models.LabSource{Public: true})
}

// respondPathLabs answers the labs the caller may put on a path drawing from
// source, as both pickers list them.
func (sc *scenarioManagementController) respondPathLabs(ctx *gin.Context, source models.LabSource) {
	editor := access.Caller{UserID: ctx.GetString("userId"), Roles: ctx.GetStringSlice("userRoles")}
	labs, err := scenarioHooks.AssignablePathLabs(sc.db, editor, source)
	if err != nil {
		slog.Error("failed to list the labs a path may hold", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to list labs")
		return
	}
	out := make([]dto.LearningPathLabOutput, len(labs))
	for i, lab := range labs {
		out[i] = dto.LearningPathLabOutput{ID: lab.ID, Title: lab.Title, IsPublic: lab.IsPublic}
	}
	ctx.JSON(http.StatusOK, out)
}

// mayTeachInOrg applies CanTeachInOrg to the caller, platform admins excepted.
// It gates the copy route rather than an OrgRole rank, which would miss a
// plain member who manages one of the organisation's classes; CanSeeScenario
// alone would not do either, since anyone sees a public scenario. It answers
// the request itself when it returns false.
func (sc *scenarioManagementController) mayTeachInOrg(ctx *gin.Context, orgID uuid.UUID) bool {
	if access.IsAdmin(ctx.GetStringSlice("userRoles")) {
		return true
	}
	teaches, err := scenarioHooks.CanTeachInOrg(sc.db, orgID, ctx.GetString("userId"))
	if err != nil {
		slog.Error("failed to check whether the caller teaches in the organization", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check whether you teach in this organization")
		return false
	}
	if !teaches {
		errors.Respond(ctx, http.StatusForbidden, "You do not teach in this organization")
		return false
	}
	return true
}

// mayCopyScenarioInto applies mayWriteLabsIn on the target and
// CanCopyScenarioInto on the source to the caller, platform admins excepted,
// for both duplicate routes. A source the caller may not copy
// is reported as absent, so the route is no probe for other organisations'
// scenarios. It answers the request itself when it returns false.
func (sc *scenarioManagementController) mayCopyScenarioInto(ctx *gin.Context, scenarioID uuid.UUID, targetOrgID *uuid.UUID) bool {
	var source models.Scenario
	if err := sc.db.First(&source, "id = ?", scenarioID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
		return false
	}
	if access.IsAdmin(ctx.GetStringSlice("userRoles")) {
		return true
	}
	allowed, err := scenarioHooks.CanCopyScenarioInto(sc.db, sc.groupService, &source, targetOrgID, ctx.GetString("userId"))
	if err != nil {
		slog.Error("failed to check whether the scenario may be copied", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to duplicate scenario")
		return false
	}
	if !allowed {
		errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
		return false
	}
	return sc.mayWriteLabsIn(ctx, targetOrgID)
}

// fillTags draws the tags of a list of scenario outputs in the request's
// language (scenarioRegistration.FillScenarioTags).
func (sc *scenarioManagementController) fillTags(ctx *gin.Context, outputs []dto.ScenarioOutput) error {
	pointers := make([]*dto.ScenarioOutput, len(outputs))
	for i := range outputs {
		pointers[i] = &outputs[i]
	}
	return scenarioRegistration.FillScenarioTags(sc.db, appUtils.RequestLocale(ctx), pointers...)
}
