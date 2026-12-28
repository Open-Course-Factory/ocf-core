package scenarioHooks

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"soli/formations/src/auth/access"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// NewLearningPathHooks guard writes to the learning paths. Who writes them is
// the registration's access.
func NewLearningPathHooks(db *gorm.DB) []hooks.Hook {
	return []hooks.Hook{
		&learningPathSaveHook{db: db, BaseHook: hooks.BaseHook{
			Name: "learning_path_save", EntityName: "LearningPath", Enabled: true, Priority: 20,
			HookTypes: []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
		}},
	}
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
	if err := pathTitleProblem(path.Title); err != nil {
		return err
	}
	if !savesLabsOrPublicity(ctx.NewEntity) {
		return nil
	}
	if err := cmp.Or(tooManyLabsOnPath(path), labTwiceOnPath(path)); err != nil {
		return err
	}
	if err := h.labReadersWouldNotGet(path); err != nil {
		return err
	}
	if access.IsAdmin(ctx.UserRoles) {
		return nil
	}
	return h.labEditorMayNotAssign(path, ctx.UserID)
}

// labEditorMayNotAssign refuses a lab the editor may not put in front of a
// class (CanAssignScenarios).
func (h *learningPathSaveHook) labEditorMayNotAssign(path *models.LearningPath, userID string) error {
	var labs []models.Scenario
	if err := h.db.Where("id IN ?", path.ScenarioIDs).Find(&labs).Error; err != nil {
		return err
	}
	// The group service is unused on this path: CanRunScenario reads roles only.
	assignable, err := CanAssignScenarios(h.db, nil, labs, userID)
	if err != nil {
		return err
	}
	for i := range labs {
		if !assignable[labs[i].ID] {
			return entityErrors.NewForbiddenError(fmt.Sprintf("you may not assign the lab %q to a class", labs[i].Title))
		}
	}
	return nil
}

// savesLabsOrPublicity says whether a write sets what the lab checks read: a
// create does, an edit when it sends scenario_ids or is_public. A rename
// leaves alone a lab that left the catalogue since, which reads drop.
func savesLabsOrPublicity(entity any) bool {
	updates, isEdit := entity.(map[string]any)
	if !isEdit {
		return true
	}
	_, labs := updates["scenario_ids"]
	_, publicity := updates["is_public"]
	return labs || publicity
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
	if public, sent := updates["is_public"].(bool); sent {
		path.IsPublic = public
	}
	switch labs := updates["scenario_ids"].(type) {
	case nil: // not sent
	case string:
		if err := json.Unmarshal([]byte(labs), &path.ScenarioIDs); err != nil {
			return nil, notALabList()
		}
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

// labReadersWouldNotGet refuses a lab the path's readers would not get
// (models.LabsOnPath).
func (h *learningPathSaveHook) labReadersWouldNotGet(path *models.LearningPath) error {
	resolving, err := models.LabsOnPath(h.db, path)
	if err != nil {
		return err
	}
	for _, id := range path.ScenarioIDs {
		if !slices.Contains(resolving, id) {
			return entityErrors.NewValidationError("scenario_ids",
				fmt.Sprintf("scenario_ids: the lab %s does not exist, is archived, or is neither in the public catalogue nor, on an organization's path, one of its labs", id))
		}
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
