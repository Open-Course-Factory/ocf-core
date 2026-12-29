package scenarioHooks

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	auditModels "soli/formations/src/audit/models"
	"soli/formations/src/auth/access"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"
	scenarioServices "soli/formations/src/scenarios/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// learningPathSyncPriority runs the sync hook last of a path's Before-update
// hooks (lowest first): it commits the edit itself, so every check of the
// edit (the rule hook at 10, learning_path_save at 20) must have passed, and
// no hook after it may refuse what it already saved. A new Before-update hook
// on LearningPath goes below it. TestLearningPathHooks_TheSyncRunsLastOfTheBeforeUpdateHooks pins it.
const learningPathSyncPriority = 30

// NewLearningPathHooks guard writes to the learning paths. Who writes them is
// the registration's access.
func NewLearningPathHooks(db *gorm.DB) []hooks.Hook {
	return []hooks.Hook{
		&learningPathSaveHook{db: db, BaseHook: hooks.BaseHook{
			Name: "learning_path_save", EntityName: "LearningPath", Enabled: true, Priority: 20,
			HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
		}},
		&learningPathClassesSyncHook{db: db, BaseHook: hooks.BaseHook{
			Name: "learning_path_classes_sync", EntityName: "LearningPath", Enabled: true, Priority: learningPathSyncPriority,
			HookTypes: []hooks.HookType{hooks.BeforeUpdate},
		}},
		&learningPathAuditHook{db: db, BaseHook: hooks.BaseHook{
			Name: "learning_path_audit", EntityName: "LearningPath", Enabled: true, Priority: 20,
			HookTypes: []hooks.HookType{hooks.AfterCreate, hooks.AfterDelete},
		}},
		&learningPathDeleteHook{db: db, BaseHook: hooks.BaseHook{
			Name: "learning_path_delete", EntityName: "LearningPath", Enabled: true, Priority: 20,
			HookTypes: []hooks.HookType{hooks.BeforeDelete},
		}},
	}
}

// learningPathClassesSyncHook saves a path's edit, passes it on to the
// classes that run it (scenarioServices.SyncClassesWithPath) and audits both,
// in one transaction: when any of it fails, the edit is refused and nothing of
// it stays. It runs as a Before hook because an After hook's failure never
// reaches the client: the framework's own write that follows writes the same
// columns again.
type learningPathClassesSyncHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *learningPathClassesSyncHook) Execute(ctx *hooks.HookContext) error {
	before, beforeOK := ctx.OldEntity.(*models.LearningPath)
	updates, updatesOK := ctx.NewEntity.(map[string]any)
	if !beforeOK || !updatesOK {
		return fmt.Errorf("learning path sync: unexpected %T, %T", ctx.OldEntity, ctx.NewEntity)
	}
	return h.db.Transaction(func(tx *gorm.DB) error {
		after, err := saveEdit(tx, before.ID, updates)
		if err != nil {
			return err
		}
		return syncAndAuditEdit(tx, ctx.UserID, before, after)
	})
}

// saveEdit writes the edit and reads the path back as it now stands.
func saveEdit(tx *gorm.DB, pathID uuid.UUID, updates map[string]any) (*models.LearningPath, error) {
	if err := tx.Model(&models.LearningPath{}).Where("id = ?", pathID).Updates(updates).Error; err != nil {
		return nil, err
	}
	var after models.LearningPath
	return &after, tx.First(&after, "id = ?", pathID).Error
}

// syncAndAuditEdit passes the edit on to the classes, then audits it and,
// when new labs reached classes, its reach.
func syncAndAuditEdit(tx *gorm.DB, userID string, before, after *models.LearningPath) error {
	reached, err := scenarioServices.SyncClassesWithPath(tx, after, userID)
	if err != nil {
		return err
	}
	var edit pathAuditDetails
	pathStateBefore(&edit, before)
	pathStateAfter(&edit, after)
	if err := auditPathChange(tx, auditModels.AuditEventLearningPathUpdated, userID, after, edit); err != nil {
		return err
	}
	labsChanged := !slices.Equal(before.ScenarioIDs, after.ScenarioIDs)
	if !labsChanged || len(reached) == 0 {
		return nil // the classes read order and lock live: only new labs reach them
	}
	edit.ClassIDs = reached
	return auditPathChange(tx, auditModels.AuditEventLearningPathAppliedToClasses, userID, after, edit)
}

// learningPathAuditHook records a path's creation and deletion; an edit is
// recorded by learningPathClassesSyncHook, with its reach.
type learningPathAuditHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *learningPathAuditHook) Execute(ctx *hooks.HookContext) error {
	path, ok := ctx.NewEntity.(*models.LearningPath)
	if !ok {
		return fmt.Errorf("learning path audit: unexpected %T", ctx.NewEntity)
	}
	var details pathAuditDetails
	if ctx.HookType == hooks.AfterDelete {
		pathStateBefore(&details, path)
		return auditPathChange(h.db, auditModels.AuditEventLearningPathDeleted, ctx.UserID, path, details)
	}
	pathStateAfter(&details, path)
	return auditPathChange(h.db, auditModels.AuditEventLearningPathCreated, ctx.UserID, path, details)
}

// learningPathDeleteHook refuses to delete a path a class runs, as
// labTagDeleteHook refuses a tag a lab carries: the class would hold labs of a
// path that is gone. Taking the path off its classes first is their
// trainers' call.
type learningPathDeleteHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *learningPathDeleteHook) Execute(ctx *hooks.HookContext) error {
	path, ok := ctx.NewEntity.(*models.LearningPath)
	if !ok {
		return fmt.Errorf("learning path delete: unexpected %T", ctx.NewEntity)
	}
	classes, err := models.ClassesUsingPath(h.db, path.ID)
	if err != nil || len(classes) == 0 {
		return err
	}
	return pathInUse(classes)
}

// pathInUse is the refusal to delete a path classes run: reason path_in_use,
// their names and how many are archived, for the front to word.
func pathInUse(classes []models.ClassUsingPath) error {
	names, archived := make([]string, len(classes)), 0
	for i, class := range classes {
		names[i] = class.Name
		if class.Archived {
			archived++
		}
	}
	message := fmt.Sprintf("%d class(es) run this learning path, %d of them archived: take it off them before deleting it", len(classes), archived)
	return entityErrors.NewConflictError(message).
		WithDetails("reason", "path_in_use").WithDetails("classes", names).WithDetails("archived_count", archived)
}

type learningPathSaveHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func (h *learningPathSaveHook) Execute(ctx *hooks.HookContext) error {
	if created, ok := ctx.NewEntity.(*models.LearningPath); ok {
		created.CreatedByID = ctx.UserID
	}
	path, err := pathAsSaved(ctx)
	if err != nil {
		return err
	}
	if err := cmp.Or(pathTitleProblem(path.Title), pathDescriptionTooLong(path.Description)); err != nil {
		return err
	}
	if !savesLabsOrPublicity(ctx.NewEntity, ctx.OldEntity) {
		return nil
	}
	if err := cmp.Or(tooManyLabsOnPath(path), labTwiceOnPath(path)); err != nil {
		return err
	}
	return h.labTheEditorMayNotPutOnPath(path, access.Caller{UserID: ctx.UserID, Roles: ctx.UserRoles})
}

// savesLabsOrPublicity says whether a write sets what the lab checks read: a
// create does, an edit when it sends scenario_ids or changes is_public. The
// edit form sends is_public every time, so sending the stored value is no
// change: a rename leaves alone a lab that left the catalogue since, which
// reads drop. Read after keepOrganizationPathPrivate has had its say.
func savesLabsOrPublicity(entity, old any) bool {
	updates, isEdit := entity.(map[string]any)
	if !isEdit {
		return true
	}
	_, labs := updates["scenario_ids"]
	public, sent := updates["is_public"].(bool)
	stored, _ := old.(*models.LearningPath)
	return labs || (sent && stored != nil && public != stored.IsPublic)
}

// pathAsSaved is the path a write leaves: the new one, or the loaded one with
// an edit's labs and publicity applied, so publishing a draft checks the labs
// it already holds.
func pathAsSaved(ctx *hooks.HookContext) (*models.LearningPath, error) {
	switch entity := ctx.NewEntity.(type) {
	case *models.LearningPath:
		return entity, nil
	case map[string]any:
		old, ok := ctx.OldEntity.(*models.LearningPath)
		if !ok {
			return nil, fmt.Errorf("learning path edit: unexpected %T", ctx.OldEntity)
		}
		keepOrganizationPathPrivate(old, entity)
		return pathAfterEdit(*old, entity)
	}
	return nil, fmt.Errorf("learning path: unexpected %T", ctx.NewEntity)
}

// keepOrganizationPathPrivate writes an organization's path as never public:
// the edit's map reaches the database without models.LearningPath.BeforeSave
// knowing the row's organization.
func keepOrganizationPathPrivate(old *models.LearningPath, updates map[string]any) {
	if _, sent := updates["is_public"]; sent && old.OrganizationID != nil {
		updates["is_public"] = false
	}
}

// pathAfterEdit applies the columns the checks read. The generic edit
// JSON-encodes scenario_ids before the hooks run (serializer:json).
func pathAfterEdit(path models.LearningPath, updates map[string]any) (*models.LearningPath, error) {
	if title, sent := updates["title"].(string); sent {
		path.Title = title
	}
	if description, sent := updates["description"].(string); sent {
		path.Description = description
	}
	if public, sent := updates["is_public"].(bool); sent {
		path.IsPublic = public
	}
	switch labs := updates["scenario_ids"].(type) {
	case nil: // not sent
	case string:
		// Into a fresh list: the loaded path's is the edit's before.
		var edited []uuid.UUID
		if err := json.Unmarshal([]byte(labs), &edited); err != nil {
			return nil, notALabList()
		}
		path.ScenarioIDs = edited
	default:
		return nil, notALabList()
	}
	return &path, nil
}

func notALabList() error {
	return entityErrors.NewValidationError("scenario_ids", "scenario_ids: not a list of lab ids")
}

// pathTitleProblem refuses an empty title, and one longer than its column.
func pathTitleProblem(title string) error {
	if strings.TrimSpace(title) == "" {
		return entityErrors.NewValidationError("title", "title: a path needs a title")
	}
	if utf8.RuneCountInString(title) > models.MaxLearningPathTitleLength {
		return entityErrors.NewValidationError("title", fmt.Sprintf("title: at most %d characters", models.MaxLearningPathTitleLength))
	}
	return nil
}

func pathDescriptionTooLong(description string) error {
	if utf8.RuneCountInString(description) > models.MaxLearningPathDescriptionLength {
		return entityErrors.NewValidationError("description",
			fmt.Sprintf("description: at most %d characters", models.MaxLearningPathDescriptionLength))
	}
	return nil
}

func tooManyLabsOnPath(path *models.LearningPath) error {
	if len(path.ScenarioIDs) > models.MaxLabsOnPath {
		return entityErrors.NewValidationError("scenario_ids", fmt.Sprintf("scenario_ids: at most %d labs on a path", models.MaxLabsOnPath))
	}
	return nil
}

// labTwiceOnPath refuses a path that names a lab twice: its rank would not
// say where the learner stands.
func labTwiceOnPath(path *models.LearningPath) error {
	seen := map[uuid.UUID]bool{}
	for _, id := range path.ScenarioIDs {
		if seen[id] {
			return entityErrors.NewValidationError("scenario_ids", fmt.Sprintf("scenario_ids: the lab %s is there twice", id))
		}
		seen[id] = true
	}
	return nil
}

// NewLearningPathFollowHooks guard following a path. Whose follow it is, is
// the registration's access.
func NewLearningPathFollowHooks(db *gorm.DB) []hooks.Hook {
	return []hooks.Hook{&learningPathFollowHook{db: db, BaseHook: hooks.BaseHook{
		Name: "learning_path_follow", EntityName: "LearningPathFollow", Enabled: true, Priority: 20,
		HookTypes: []hooks.HookType{hooks.BeforeCreate},
	}}}
}

type learningPathFollowHook struct {
	db *gorm.DB
	hooks.BaseHook
}

// Execute runs after the rule hook has made the follow the caller's.
func (h *learningPathFollowHook) Execute(ctx *hooks.HookContext) error {
	follow, ok := ctx.NewEntity.(*models.LearningPathFollow)
	if !ok {
		return fmt.Errorf("learning path follow: unexpected %T", ctx.NewEntity)
	}
	readable, err := CanReadLearningPath(h.db, follow.UserID, ctx.UserRoles, follow.LearningPathID)
	if err != nil {
		return err
	}
	if !readable {
		return entityErrors.NewForbiddenError("you may not follow this learning path")
	}
	return h.alreadyFollowed(follow)
}

// alreadyFollowed answers a second follow with a conflict; the unique index
// catches the one that races it.
func (h *learningPathFollowHook) alreadyFollowed(follow *models.LearningPathFollow) error {
	var live int64
	if err := h.db.Model(&models.LearningPathFollow{}).
		Where("user_id = ? AND learning_path_id = ?", follow.UserID, follow.LearningPathID).Count(&live).Error; err != nil {
		return err
	}
	if live > 0 {
		return entityErrors.NewConflictError("you already follow this learning path")
	}
	return nil
}

// labTheEditorMayNotPutOnPath refuses a lab outside AssignablePathLabs, the
// list the trainer's lab picker shows, asking only about the path's own labs.
func (h *learningPathSaveHook) labTheEditorMayNotPutOnPath(path *models.LearningPath, editor access.Caller) error {
	if len(path.ScenarioIDs) == 0 {
		return nil
	}
	candidates := models.LabsFrom(h.db, models.LabSourceOf(path)).Where("scenarios.id IN ?", path.ScenarioIDs)
	labs, err := assignableLabsAmong(h.db, editor, candidates)
	if err != nil {
		return err
	}
	allowed := map[uuid.UUID]bool{}
	for i := range labs {
		allowed[labs[i].ID] = true
	}
	for _, id := range path.ScenarioIDs {
		if !allowed[id] {
			return h.labRefused(id, editor)
		}
	}
	return nil
}

// labRefused names the refused lab in the error's details: its id, and its
// title when the editor may assign it (CanAssignScenario), so the error never
// tells the title of a lab they may not see, another organization's.
func (h *learningPathSaveHook) labRefused(id uuid.UUID, editor access.Caller) error {
	refusal := entityErrors.NewValidationError("scenario_ids",
		fmt.Sprintf("scenario_ids: the lab %s is not one you may put on this path", id)).WithDetails("scenario_id", id)
	var lab models.Scenario
	if err := h.db.Select("id", "title", "is_public", "organization_id", "created_by_id", "archived_at", "kind").
		Where("id = ?", id).Limit(1).Find(&lab).Error; err != nil || lab.ID == uuid.Nil {
		return cmp.Or(err, error(refusal))
	}
	visible, err := editorMaySeeLab(h.db, editor, &lab)
	if err != nil {
		return err
	}
	if visible {
		refusal = refusal.WithDetails("scenario_title", lab.Title)
	}
	return refusal
}

func editorMaySeeLab(db *gorm.DB, editor access.Caller, lab *models.Scenario) (bool, error) {
	if access.IsAdmin(editor.Roles) {
		return true, nil
	}
	// The group service is unused on this path: CanRunScenario reads roles only.
	return CanAssignScenario(db, nil, lab, editor.UserID)
}

// AssignablePathLabs is the one answer to "which labs may this editor put on
// a path drawing from source": the live labs the source holds
// (models.LabsFrom) that the editor may put in front of a class
// (CanAssignScenarios); an administrator, all of them. The trainer's lab
// picker lists them and the save hook checks each path against them.
func AssignablePathLabs(db *gorm.DB, editor access.Caller, source models.LabSource) ([]models.Scenario, error) {
	return assignableLabsAmong(db, editor, models.LabsFrom(db, source))
}

// assignableLabsAmong is AssignablePathLabs over candidates, a LabsFrom
// query, which the save narrows to the path's labs.
func assignableLabsAmong(db *gorm.DB, editor access.Caller, candidates *gorm.DB) ([]models.Scenario, error) {
	var labs []models.Scenario
	// The picker's fields, and those CanAssignScenarios reads: a column left
	// out here silently flips a verdict.
	if err := candidates.Select("scenarios.id", "scenarios.title", "scenarios.is_public", "scenarios.organization_id",
		"scenarios.created_by_id", "scenarios.archived_at", "scenarios.kind").
		Order("scenarios.title").Find(&labs).Error; err != nil {
		return nil, err
	}
	if access.IsAdmin(editor.Roles) {
		return labs, nil
	}
	// The group service is unused on this path: CanRunScenario reads roles only.
	assignable, err := CanAssignScenarios(db, nil, labs, editor.UserID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(labs, func(lab models.Scenario) bool { return !assignable[lab.ID] }), nil
}
