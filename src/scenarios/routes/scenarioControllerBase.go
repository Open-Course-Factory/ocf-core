package scenarioController

import (
	stderrors "errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/errors"
	groupServices "soli/formations/src/groups/services"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	"soli/formations/src/scenarios/utils"
	appUtils "soli/formations/src/utils"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// scenarioControllerBase holds dependencies and helpers shared by the four
// scenario controllers (main, management, launch, progress). They embed it so
// they can reach helpers such as getSessionIfOwned and canManageScenarioByID
// without duplication.
type scenarioControllerBase struct {
	db               *gorm.DB
	groupService     groupServices.GroupService
	seedService      *services.ScenarioSeedService
	importerService  *services.ScenarioImporterService
	exportService    *services.ScenarioExportService
	duplicateService *services.ScenarioDuplicateService
}

func newScenarioControllerBase(db *gorm.DB) scenarioControllerBase {
	return scenarioControllerBase{
		db:               db,
		groupService:     groupServices.NewGroupService(db),
		seedService:      services.NewScenarioSeedService(db),
		importerService:  services.NewScenarioImporterService(db),
		exportService:    services.NewScenarioExportService(db),
		duplicateService: services.NewScenarioDuplicateService(db),
	}
}

// canManageScenarioByID loads the scenario and answers whether the caller may
// manage it: a platform admin always may, anyone else through
// CanManageScenario (creator, org manager). It is the one rule behind PATCH,
// DELETE, archive and replacing by import, so a handler that must refuse on
// its own (defense in depth behind Layer 2) calls this rather than restating
// a narrower check. A missing scenario comes back as gorm.ErrRecordNotFound.
func (b *scenarioControllerBase) canManageScenarioByID(ctx *gin.Context, scenarioID uuid.UUID) (*models.Scenario, bool, error) {
	return b.scenarioByIDIf(ctx, scenarioID, scenarioHooks.CanManageScenario)
}

// canRunScenarioByID is canManageScenarioByID for CanRunScenario (manager, or
// teacher of the scenario's organisation): the rule behind every export.
func (b *scenarioControllerBase) canRunScenarioByID(ctx *gin.Context, scenarioID uuid.UUID) (*models.Scenario, bool, error) {
	return b.scenarioByIDIf(ctx, scenarioID, scenarioHooks.CanRunScenario)
}

func (b *scenarioControllerBase) scenarioByIDIf(ctx *gin.Context, scenarioID uuid.UUID, rule func(*gorm.DB, groupServices.GroupService, *models.Scenario, string) (bool, error)) (*models.Scenario, bool, error) {
	var scenario models.Scenario
	if err := b.db.Where("id = ?", scenarioID).First(&scenario).Error; err != nil {
		return nil, false, err
	}

	userRoles, _ := ctx.Get("userRoles")
	roles, _ := userRoles.([]string)
	if access.IsAdmin(roles) {
		return &scenario, true, nil
	}

	allowed, err := rule(b.db, b.groupService, &scenario, ctx.GetString("userId"))
	if err != nil {
		return nil, false, err
	}
	return &scenario, allowed, nil
}

// scenarioVerdicts applies a page rule (CanManageScenarios, CanRunScenarios)
// to the caller: a platform admin passes every rule.
func (b *scenarioControllerBase) scenarioVerdicts(ctx *gin.Context, scenarios []models.Scenario,
	rule func(*gorm.DB, groupServices.GroupService, []models.Scenario, string) (map[uuid.UUID]bool, error)) (map[uuid.UUID]bool, error) {
	if access.IsAdmin(ctx.GetStringSlice("userRoles")) {
		all := make(map[uuid.UUID]bool, len(scenarios))
		for _, s := range scenarios {
			all[s.ID] = true
		}
		return all, nil
	}
	return rule(b.db, b.groupService, scenarios, ctx.GetString("userId"))
}

// getSessionIfOwned loads a session by ID and checks that the authenticated user owns it.
func (b *scenarioControllerBase) getSessionIfOwned(ctx *gin.Context) (*models.ScenarioSession, error) {
	session, err := b.loadSession(ctx)
	if err != nil {
		return nil, err
	}

	if session.UserID != ctx.GetString("userId") {
		errors.Respond(ctx, http.StatusForbidden, "You do not own this session")
		return nil, fmt.Errorf("forbidden")
	}

	return session, nil
}

// getSessionIfReadable is getSessionIfOwned for read-only routes, where a
// platform administrator may also read anyone's session. The progress routes
// act on the run (verify, submit, reset), so they stay owner-only.
func (b *scenarioControllerBase) getSessionIfReadable(ctx *gin.Context) (*models.ScenarioSession, error) {
	if !access.IsAdmin(ctx.GetStringSlice("userRoles")) {
		return b.getSessionIfOwned(ctx)
	}
	return b.loadSession(ctx)
}

// loadSession loads the session named by the :id parameter. It answers the
// request itself when it returns an error.
func (b *scenarioControllerBase) loadSession(ctx *gin.Context) (*models.ScenarioSession, error) {
	sessionID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid session ID")
		return nil, err
	}

	var session models.ScenarioSession
	if err := b.db.First(&session, "id = ?", sessionID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return nil, err
	}
	services.DropForeignTerminal(b.db, &session)
	return &session, nil
}

// rejectIfArchived answers the request and reports true when the scenario has
// been retired. Archiving stops new runs only — sessions already in flight are
// left to finish, so this belongs on the launch entry points and not on the
// session-progress routes.
func (b *scenarioControllerBase) rejectIfArchived(ctx *gin.Context, scenario *models.Scenario) bool {
	if !scenario.IsArchived() {
		return false
	}
	errors.Respond(ctx, http.StatusConflict, models.ErrScenarioArchived.Error())
	return true
}

// mayWriteLabsIn applies paymentServices.CanAuthorLabs to the caller for a new
// lab of orgID: every route that writes one (create, import, upload,
// duplicate) asks it before writing. It answers the request itself, 403 with
// reason plan_lacks_lab_authoring, when it returns false.
func (b *scenarioControllerBase) mayWriteLabsIn(ctx *gin.Context, orgID *uuid.UUID) bool {
	if paymentServices.CanAuthorLabs(b.db, ctx.GetString("userId"), ctx.GetStringSlice("userRoles"), orgID) {
		return true
	}
	respondLabWritingRefused(ctx)
	return false
}

// respondManageRefused answers 403 for a scenario the caller may not edit:
// the plan's refusal when only the plan stands in the way, message otherwise.
func (b *scenarioControllerBase) respondManageRefused(ctx *gin.Context, scenario *models.Scenario, message string) {
	if scenario != nil && scenarioHooks.RefusedForThePlan(b.db, scenario, ctx.GetString("userId")) {
		respondLabWritingRefused(ctx)
		return
	}
	errors.Respond(ctx, http.StatusForbidden, message)
}

// respondLabWritingRefused is the 403 of a lab write the plan refuses, with
// its reason code beside the message.
func respondLabWritingRefused(ctx *gin.Context) {
	ctx.JSON(http.StatusForbidden, gin.H{
		"error_code":    http.StatusForbidden,
		"error_message": "Your plan does not include writing labs",
		"reason":        paymentServices.LabAuthoringDeniedReason,
	})
}

// importUploadedArchive imports the scenario archive sent in the "file" form
// field under the given owner, optionally assigning it to a group, and answers
// the request. The caller has already run its authorization gate.
func (b *scenarioControllerBase) importUploadedArchive(ctx *gin.Context, orgID *uuid.UUID, assignToGroup *uuid.UUID) {
	if !b.mayWriteLabsIn(ctx, orgID) {
		return
	}
	userID := ctx.GetString("userId")

	file, err := ctx.FormFile("file")
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "File is required")
		return
	}

	if file.Size > 10*1024*1024 {
		errors.Respond(ctx, http.StatusBadRequest, "File size exceeds 10MB limit")
		return
	}

	filename := strings.ToLower(file.Filename)
	var ext string
	switch {
	case strings.HasSuffix(filename, ".tar.gz"):
		ext = ".tar.gz"
	case strings.HasSuffix(filename, ".tgz"):
		ext = ".tgz"
	case strings.HasSuffix(filename, ".zip"):
		ext = ".zip"
	default:
		errors.Respond(ctx, http.StatusBadRequest, "File must be .zip, .tar.gz, or .tgz")
		return
	}

	tmpFile, err := os.CreateTemp("", "scenario-upload-*"+ext)
	if err != nil {
		slog.Error("failed to create temp file", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to process upload")
		return
	}
	defer os.Remove(tmpFile.Name())

	src, err := file.Open()
	if err != nil {
		tmpFile.Close()
		slog.Error("failed to open uploaded file", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read uploaded file")
		return
	}

	_, err = io.Copy(tmpFile, src)
	src.Close()
	tmpFile.Close()
	if err != nil {
		slog.Error("failed to save uploaded file", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to save uploaded file")
		return
	}

	tmpDir, err := os.MkdirTemp("", "scenario-extract-*")
	if err != nil {
		slog.Error("failed to create temp dir", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to process upload")
		return
	}
	defer os.RemoveAll(tmpDir)

	if err := utils.ExtractArchive(tmpFile.Name(), tmpDir); err != nil {
		slog.Error("failed to extract archive", "err", err)
		errors.Respond(ctx, http.StatusBadRequest, fmt.Sprintf("Failed to extract archive: %s", err.Error()))
		return
	}

	scenarioDir, err := utils.FindIndexJSON(tmpDir)
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Archive must contain an index.json file")
		return
	}

	indexData, err := os.ReadFile(filepath.Join(scenarioDir, "index.json"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Archive must contain an index.json file")
		return
	}
	index, err := b.importerService.ParseIndexJSON(indexData)
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, fmt.Sprintf("Failed to import scenario: %s", err.Error()))
		return
	}
	if !b.mayImportOver(ctx, index.Title, orgID) {
		return
	}

	scenario, err := b.importerService.ImportFromDirectory(scenarioDir, userID, ctx.GetStringSlice("userRoles"), orgID, "upload")
	if err != nil {
		respondImportError(ctx, err)
		return
	}

	if assignToGroup != nil {
		b.ensureGroupAssignment(scenario.ID, *assignToGroup, userID)
	}

	var loaded models.Scenario
	if err := b.db.Preload("Machines.MachineTemplate.CompatibleInstanceTypes").Preload("Steps", func(db *gorm.DB) *gorm.DB {
		return db.Order("\"order\" ASC")
	}).First(&loaded, "id = ?", scenario.ID).Error; err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to reload scenario")
		return
	}

	b.respondScenario(ctx, http.StatusOK, &loaded)
}

// respondScenario writes scenario as the API's ScenarioOutput, its tags drawn
// in the request's language, or a 500 when it cannot: a scenario rendered
// without its machine would show it empty.
func (b *scenarioControllerBase) respondScenario(ctx *gin.Context, status int, scenario *models.Scenario) {
	out, err := scenarioRegistration.ScenarioToOutput(scenario)
	if err == nil {
		err = scenarioRegistration.FillScenarioTags(b.db, appUtils.RequestLocale(ctx), &out)
	}
	if err != nil {
		slog.Error("cannot render scenario", "scenario_id", scenario.ID, "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to load scenario")
		return
	}
	ctx.JSON(status, out)
}

// ensureGroupAssignment links a scenario to a group unless it already is. A
// failure is logged, not answered: the scenario itself was already written.
func (b *scenarioControllerBase) ensureGroupAssignment(scenarioID, groupID uuid.UUID, userID string) {
	var existing models.ScenarioAssignment
	if err := b.db.Where("scenario_id = ? AND group_id = ?", scenarioID, groupID).First(&existing).Error; err == nil {
		return
	}
	assignment := models.ScenarioAssignment{
		ScenarioID:  scenarioID,
		GroupID:     &groupID,
		Scope:       "group",
		CreatedByID: userID,
		IsActive:    true,
	}
	if err := b.db.Create(&assignment).Error; err != nil {
		slog.Error("failed to create scenario assignment", "err", err)
	}
}

// writeScenarioExport answers an export request in the format the query
// asks for. The caller has already run its authorization gate.
func (b *scenarioControllerBase) writeScenarioExport(ctx *gin.Context, scenarioID uuid.UUID) {
	switch ctx.DefaultQuery("format", "json") {
	case "json":
		export, err := b.exportService.ExportAsJSON(scenarioID)
		if err != nil {
			slog.Error("failed to export scenario as JSON", "err", err)
			errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
			return
		}
		ctx.JSON(http.StatusOK, export)

	case "killerkoda":
		zipBytes, filename, err := b.exportService.ExportAsArchive(scenarioID)
		if err != nil {
			slog.Error("failed to export scenario as archive", "err", err)
			errors.Respond(ctx, http.StatusNotFound, "Scenario not found")
			return
		}
		ctx.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		ctx.Data(http.StatusOK, "application/zip", zipBytes)

	default:
		errors.Respond(ctx, http.StatusBadRequest, "Invalid format. Use 'json' or 'killerkoda'")
	}
}

// maxScenarioJSONBytes caps a JSON scenario import, matching the 10 MB cap on
// archive uploads.
const maxScenarioJSONBytes = 10 * 1024 * 1024

// bindSeedScenarioInput decodes a JSON scenario import body of at most
// maxScenarioJSONBytes, answering the request itself when it cannot.
func bindSeedScenarioInput(ctx *gin.Context) (dto.SeedScenarioInput, bool) {
	var input dto.SeedScenarioInput
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxScenarioJSONBytes)
	if err := ctx.ShouldBindJSON(&input); err != nil {
		if _, ok := stderrors.AsType[*http.MaxBytesError](err); ok {
			errors.Respond(ctx, http.StatusRequestEntityTooLarge, "Scenario JSON exceeds 10MB limit")
		} else {
			errors.Respond(ctx, http.StatusBadRequest, err.Error())
		}
		return input, false
	}
	return input, true
}

// importScenarioJSON creates or updates a scenario from the JSON body under
// the given owner, optionally assigning it to a group, and answers the
// request. The caller has already run its authorization gate.
func (b *scenarioControllerBase) importScenarioJSON(ctx *gin.Context, orgID *uuid.UUID, assignToGroup *uuid.UUID) {
	if !b.mayWriteLabsIn(ctx, orgID) {
		return
	}
	input, ok := bindSeedScenarioInput(ctx)
	if !ok {
		return
	}

	if !b.mayImportOver(ctx, input.Title, orgID) {
		return
	}

	userID := ctx.GetString("userId")

	scenario, isUpdate, err := b.seedService.SeedScenario(input, userID, ctx.GetStringSlice("userRoles"), orgID)
	if err != nil {
		respondImportError(ctx, err)
		return
	}

	if assignToGroup != nil {
		b.ensureGroupAssignment(scenario.ID, *assignToGroup, userID)
	}

	statusCode := http.StatusCreated
	if isUpdate {
		statusCode = http.StatusOK
	}
	b.respondScenario(ctx, statusCode, scenario)
}

// mayImportOver refuses an import into an organization that would replace a
// scenario the caller may not manage. The importers upsert on
// services.FindScenarioToReplace (the slug of the title), so an import bearing
// a colleague's title rewrites the colleague's lab — editing it, which
// CanManageScenario owns.
// Platform imports (orgID nil) are admin-only and pass. It answers the request
// itself when it returns false.
func (b *scenarioControllerBase) mayImportOver(ctx *gin.Context, title string, orgID *uuid.UUID) bool {
	if orgID == nil {
		return true
	}
	existing, err := services.FindScenarioToReplace(b.db, title, orgID)
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return true
	}
	if err != nil {
		slog.Error("failed to look up the scenario an import would replace", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to import scenario")
		return false
	}
	_, allowed, err := b.canManageScenarioByID(ctx, existing.ID)
	if err != nil {
		slog.Error("failed to check scenario management access", "err", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to import scenario")
		return false
	}
	if !allowed {
		errors.Respond(ctx, http.StatusForbidden, "A scenario with this title already exists in the organization and you may not replace it")
		return false
	}
	return true
}

// respondImportError answers a failed import. Content the author got wrong is
// a 400 listing every problem, so it can be fixed in one pass; anything else
// is the server's failure.
func respondImportError(ctx *gin.Context, err error) {
	if contentErr, ok := stderrors.AsType[*services.ScenarioContentError](err); ok {
		ctx.JSON(http.StatusBadRequest, &errors.APIError{
			ErrorCode:    http.StatusBadRequest,
			ErrorMessage: fmt.Sprintf("The scenario has %d problem(s) to fix before it can be imported", len(contentErr.Problems)),
			Details:      contentErr.Problems,
		})
		return
	}
	if respondNetworkRefused(ctx, err) {
		return
	}
	if stderrors.Is(err, services.ErrServerTrialIsAdmins) {
		errors.Respond(ctx, http.StatusForbidden, err.Error())
		return
	}
	slog.Error("failed to import scenario", "err", err)
	errors.Respond(ctx, http.StatusInternalServerError, "Failed to import scenario")
}

// respondNetworkRefused answers 403 to a lab network the platform switch or
// the plan refuses (services.ErrLabTopologyRefused), and says it did.
func respondNetworkRefused(ctx *gin.Context, err error) bool {
	if !stderrors.Is(err, services.ErrLabTopologyRefused) {
		return false
	}
	errors.Respond(ctx, http.StatusForbidden, err.Error())
	return true
}
