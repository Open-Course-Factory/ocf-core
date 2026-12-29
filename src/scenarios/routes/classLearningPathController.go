package scenarioController

import (
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"soli/formations/src/auth/access"
	entityErrors "soli/formations/src/entityManagement/errors"
	genericController "soli/formations/src/entityManagement/routes"
	genericServices "soli/formations/src/entityManagement/services"
	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// AssignLearningPathInput is the body of POST /teacher/groups/:groupId/learning-paths.
type AssignLearningPathInput struct {
	LearningPathID uuid.UUID  `json:"learning_path_id"`
	StartDate      *time.Time `json:"start_date"`
	Deadline       *time.Time `json:"deadline"`
	// Backend is the server the path's new assignments name, "" for any.
	Backend string `json:"backend"`
}

// AssignLearningPath godoc
// @Summary Assign a learning path to a class
// @Description Assigns every lab of the path to the class, with the path's dates; a lab the class already has keeps its assignment, which joins the path and takes its dates. Each new assignment goes through the assignment rules, as POST /scenario-assignments does.
// @Tags scenario-teacher
// @Accept json
// @Param groupId path string true "Group ID (UUID)"
// @Param body body AssignLearningPathInput true "The path and its dates"
// @Success 204
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Router /teacher/groups/{groupId}/learning-paths [post]
// @Security BearerAuth
func (tc *TeacherController) AssignLearningPath(c *gin.Context) {
	var input AssignLearningPathInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body: " + err.Error()})
		return
	}
	class, path, ok := tc.classAndPath(c, input.LearningPathID)
	if !ok {
		return
	}
	labs, err := models.LabsOnPath(tc.db, path)
	if err != nil {
		respondClassPathError(c, err)
		return
	}
	dates := services.PathDates{StartDate: input.StartDate, Deadline: input.Deadline}
	respondClassPathError(c, tc.assignPathLabs(c, class, path.ID, labs, dates, input.Backend))
}

// SetLearningPathDates godoc
// @Summary Set a class's dates for one of its learning paths
// @Description Writes the dates the body sends, start_date and deadline (RFC 3339; null clears one), on every lab the class runs in the path. A date the body leaves out stays as it is.
// @Tags scenario-teacher
// @Accept json
// @Param groupId path string true "Group ID (UUID)"
// @Param pathId path string true "Learning path ID (UUID)"
// @Param body body object true "start_date and/or deadline"
// @Success 204
// @Failure 404 {object} map[string]string
// @Router /teacher/groups/{groupId}/learning-paths/{pathId} [patch]
// @Security BearerAuth
func (tc *TeacherController) SetLearningPathDates(c *gin.Context) {
	groupID, pathID, ok := parseGroupPathParams(c)
	if !ok {
		return
	}
	dates, err := sentPathDates(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body: " + err.Error()})
		return
	}
	respondClassPathError(c, services.SetPathDatesInClass(tc.db, groupID, pathID, dates))
}

// sentPathDates are the date columns the body names, a null clearing one:
// what the request sent and nothing else, as the generic PATCH reads its
// body (RetainRequestedFields).
func sentPathDates(c *gin.Context) (map[string]any, error) {
	var body map[string]json.RawMessage
	if err := c.ShouldBindJSON(&body); err != nil {
		return nil, err
	}
	dates := map[string]any{}
	for _, column := range []string{"start_date", "deadline"} {
		raw, sent := body[column]
		if !sent {
			continue
		}
		var at *time.Time
		if err := json.Unmarshal(raw, &at); err != nil {
			return nil, fmt.Errorf("%s: %w", column, err)
		}
		dates[column] = at
	}
	return dates, nil
}

// DetachLearningPath godoc
// @Summary Take a learning path off a class
// @Description The path's labs stay assigned to the class, each on its own, with their dates and results.
// @Tags scenario-teacher
// @Param groupId path string true "Group ID (UUID)"
// @Param pathId path string true "Learning path ID (UUID)"
// @Success 204
// @Failure 404 {object} map[string]string
// @Router /teacher/groups/{groupId}/learning-paths/{pathId} [delete]
// @Security BearerAuth
func (tc *TeacherController) DetachLearningPath(c *gin.Context) {
	groupID, pathID, ok := parseGroupPathParams(c)
	if !ok {
		return
	}
	respondClassPathError(c, services.DetachPathFromClass(tc.db, groupID, pathID))
}

func parseGroupPathParams(c *gin.Context) (uuid.UUID, uuid.UUID, bool) {
	groupID, err := uuid.Parse(c.Param("groupId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid group ID"})
		return uuid.Nil, uuid.Nil, false
	}
	pathID, err := uuid.Parse(c.Param("pathId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid learning path ID"})
		return uuid.Nil, uuid.Nil, false
	}
	return groupID, pathID, true
}

// assignPathLabs puts the class's assignments of the path's labs on it and
// creates the missing ones through the assignment entity, so each passes the
// assignment hooks.
func (tc *TeacherController) assignPathLabs(c *gin.Context, class *groupModels.ClassGroup, pathID uuid.UUID, labs []uuid.UUID, dates services.PathDates, backend string) error {
	taken, err := services.LabInAnotherPathOfClass(tc.db, class.ID, pathID, labs)
	if err != nil {
		return err
	}
	if taken != nil {
		return taken.Refusal()
	}
	created, err := tc.createMissingAssignments(c, class.ID, labs, dates, backend)
	if err == nil {
		err = services.PutClassAssignmentsOnPath(tc.db, class.ID, pathID, labs, dates)
	}
	if err != nil {
		// All or nothing: a lab refused leaves none of the path assigned. The
		// creates go through the assignment hooks, which read outside any
		// transaction of ours, so the ones made are taken back instead.
		if undoErr := tc.db.Unscoped().Where("id IN ?", created).Delete(&models.ScenarioAssignment{}).Error; undoErr != nil {
			slog.Error("failed to take back a refused path's assignments", "group_id", class.ID, "err", undoErr)
		}
	}
	return err
}

// createMissingAssignments assigns the class the labs it has no assignment
// of, through the assignment entity so each passes the assignment hooks, and
// answers those it created.
func (tc *TeacherController) createMissingAssignments(c *gin.Context, classID uuid.UUID, labs []uuid.UUID, dates services.PathDates, backend string) ([]uuid.UUID, error) {
	assigned, err := services.LabsAlreadyAssignedToClass(tc.db, classID, labs)
	if err != nil {
		return nil, err
	}
	assignments := genericServices.NewGenericService(tc.db, nil)
	var created []uuid.UUID
	for _, lab := range labs {
		if assigned[lab] {
			continue
		}
		input := dto.CreateScenarioAssignmentInput{ScenarioID: lab, GroupID: &classID, Scope: "group",
			StartDate: dates.StartDate, Deadline: dates.Deadline, IsActive: true, Backend: backend}
		row, err := assignments.CreateEntityWithUser(input, "ScenarioAssignment", c.GetString("userId"), c.GetStringSlice("userRoles")...)
		if err != nil {
			return created, err
		}
		if assignment, ok := row.(*models.ScenarioAssignment); ok {
			created = append(created, assignment.ID)
		}
	}
	return created, nil
}

// classAndPath loads the class of the request and the path, which the caller
// must be able to read and which must be the class's organization's or the
// platform's. On failure it has answered the request.
func (tc *TeacherController) classAndPath(c *gin.Context, pathID uuid.UUID) (*groupModels.ClassGroup, *models.LearningPath, bool) {
	groupID, err := uuid.Parse(c.Param("groupId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid group ID"})
		return nil, nil, false
	}
	class, ok := tc.classWhosePathsCallerSetsUp(c, groupID)
	if !ok {
		return nil, nil, false
	}
	var path models.LearningPath
	err = scenarioHooks.ReadableLearningPaths(tc.db, c.GetString("userId"), c.GetStringSlice("userRoles")).
		First(&path, "learning_paths.id = ?", pathID).Error
	if err != nil || !tc.pathBelongsWithClass(&path, class) {
		c.JSON(http.StatusNotFound, gin.H{"error": "learning path not found"})
		return nil, nil, false
	}
	return class, &path, true
}

// classWhosePathsCallerSetsUp loads the class when the caller may assign it
// paths: they may write paths in the organization its paths belong to
// (services.ClassPathOrganization, CanWriteLearningPathsIn, decision 2). On
// failure it has answered the request. Dating a class's path and taking it
// off are its manager's, as any edit of its assignments (CanManageAssignment),
// which the routes' GroupRole rule already holds them to.
func (tc *TeacherController) classWhosePathsCallerSetsUp(c *gin.Context, groupID uuid.UUID) (*groupModels.ClassGroup, bool) {
	var class groupModels.ClassGroup
	if err := tc.db.First(&class, "id = ?", groupID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "class not found"})
		return nil, false
	}
	if access.IsAdmin(c.GetStringSlice("userRoles")) {
		return &class, true
	}
	orgID, err := services.ClassPathOrganization(tc.db, class.ID)
	if err != nil {
		respondClassPathError(c, err)
		return nil, false
	}
	writes := false
	if orgID != nil {
		if writes, err = scenarioHooks.CanWriteLearningPathsIn(tc.db, c.GetString("userId"), *orgID); err != nil {
			respondClassPathError(c, err)
			return nil, false
		}
	}
	if !writes {
		c.JSON(http.StatusForbidden, gin.H{"error": "you may not set up learning paths in this class's organization"})
		return nil, false
	}
	return &class, true
}

// pathBelongsWithClass: a path of an organization goes to the classes whose
// paths belong there (services.ClassPathOrganization); a platform path goes
// anywhere.
func (tc *TeacherController) pathBelongsWithClass(path *models.LearningPath, class *groupModels.ClassGroup) bool {
	if path.OrganizationID == nil {
		return true
	}
	orgID, err := services.ClassPathOrganization(tc.db, class.ID)
	return err == nil && orgID != nil && *orgID == *path.OrganizationID
}

// respondClassPathError answers a class path route: no content on success, a
// refusal as the generic routes answer one (HandleEntityError), with its
// status and details.
func respondClassPathError(c *gin.Context, err error) {
	if err == nil {
		c.Status(http.StatusNoContent)
		return
	}
	if _, ok := stderrors.AsType[*entityErrors.EntityError](err); ok {
		genericController.HandleEntityError(c, err)
		return
	}
	if stderrors.Is(err, gorm.ErrRecordNotFound) || stderrors.Is(err, services.ErrPathNotInClass) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	slog.Error("class learning path route failed", "err", err)
	c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update the class's learning path"})
}
